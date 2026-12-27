package install

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// keepBins is how many folders with changed files are kept in the bin.
const keepBins = 5

// ErrIncomplete is returned by Rollback (and Commit) when a failed change
// could not be taken back completely. The backup is kept, the change stays
// in the history, and undoing it finishes the job.
var ErrIncomplete = errors.New("the change could not be taken back completely")

// Rollback undoes everything this transaction did so far. After Commit it
// does nothing.
func (tx *Tx) Rollback() error {
	if tx.done {
		return nil
	}
	tx.done = true
	// The change may have failed because its waiting time was used up.
	u := undoing{m: tx.m, r: &tx.rec, own: true, wait: newPatience()}
	err := u.run(true)
	tx.closeJournal()
	if err != nil {
		// The journal stays and makes this a change that Undo can finish.
		return fmt.Errorf("%w: %w", ErrIncomplete, err)
	}
	_ = tx.m.discard(tx.rec.ID)
	return nil
}

// UndoLast reverts the newest change. If it fails, it can be repeated: what
// is already undone stays undone, and nothing is lost.
//
// Mods that were switched on or off since then are switched back first.
// What the player changed or added since then is moved to a bin folder, and
// Record.SavedTo names it.
func (m *Manager) UndoLast() (*Record, error) {
	h := m.History()
	if len(h) == 0 {
		return nil, ErrNothingToUndo
	}
	r := h[0]
	u := undoing{m: m, r: &r, wait: newPatience()}
	if err := u.run(true); err != nil {
		return nil, err
	}
	u.finish()
	return &r, nil
}

// Recover cleans up after a program that was ended in the middle of a
// change: it takes the change back and deletes left over unpacked files.
// Call it before looking at the installed mods and never while the game is
// running. It leaves changes alone that are running right now, also those
// of a second Any Install, and is quick if there is nothing to do.
//
// If a file is in use it returns the error; the change then stays in the
// history, and the next Recover or UndoLast finishes it. There is no error
// when only an undo cannot be finished, or when the game is somewhere else
// now: that may never work, and must not stop everything else for good.
func (m *Manager) Recover() error {
	var failed error
	for _, r := range m.History() {
		// Only the newest changes: undoing one from below would disturb
		// what was installed on top of it.
		if !r.Unfinished {
			break
		}
		u := undoing{m: m, r: &r, wait: newPatience()}
		if err := u.run(false); err != nil {
			if !errors.Is(err, errLocked) && !errors.Is(err, ErrOutside) && !r.halfUndone {
				failed = err
			}
			break
		}
		u.finish()
	}
	ents, _ := os.ReadDir(m.Root)
	for _, e := range ents {
		if id, ok := strings.CutPrefix(e.Name(), stagingPrefix); ok && !m.busy(strings.TrimSuffix(id, ".old")) {
			os.RemoveAll(filepath.Join(m.Root, e.Name()))
		}
	}
	return failed
}

// undoing takes back the steps of one change.
type undoing struct {
	m    *Manager
	r    *Record
	own  bool // Rollback: everything there was put there a moment ago
	wait patience

	log     *os.File          // the file "undone"
	extra   map[string]string // a second place where an entry's Dst was moved to
	changed map[string]bool   // entries whose Dst the player changed
	cleared map[string]bool   // Dst that this run already restored once
	rest    []moveGroup       // switches of mods this change has nothing to do with
	held    int
}

func (u *undoing) run(wait bool) error {
	done, err := u.open(wait)
	if err != nil {
		return err
	}
	defer u.close()
	// Unpacked files are not needed any more. This also makes room if the
	// drive is full.
	os.RemoveAll(u.m.staging(u.r.ID))
	defer os.RemoveAll(u.m.staging(u.r.ID))

	u.cleared = map[string]bool{}
	u.changed = map[string]bool{}
	if !u.own {
		if err := u.switchBack(done); err != nil {
			return err
		}
		// All before the first step, because the steps change what is there.
		for i, e := range u.r.Entries {
			if !done[i] && !e.CreatedDir && !u.m.internal(e.Dst) {
				u.changed[e.Dst] = e.State == "" || state(e.Dst) != e.State
			}
		}
	}

	again := u.restored()
	var firstErr error
	var failed []string
	for i := len(u.r.Entries) - 1; i >= 0; i-- {
		e := u.r.Entries[i]
		// An earlier step at the same place has to wait for this one.
		if done[i] || again[i] || related(e.Dst, failed) {
			continue
		}
		if err := u.entry(e); err != nil {
			failed = append(failed, e.Dst)
			if firstErr == nil || errors.Is(firstErr, ErrOutside) {
				firstErr = err // one that may go away is more useful
			}
			continue
		}
		if u.log != nil {
			fmt.Fprintln(u.log, i)
			_ = u.log.Sync() // see Tx.backup
		}
	}
	return firstErr
}

// restored finds steps that must not be taken back once more after a power
// cut has spoiled the list of finished ones: a new file was put where an
// older step had moved the old one (or its folder) away, and that one is
// back already.
func (u *undoing) restored() map[int]bool {
	out := map[int]bool{}
	var back []string
	for i, e := range u.r.Entries {
		switch {
		case e.CreatedDir:
		case e.Backup == "":
			out[i] = related(e.Dst, back)
		case !exists(filepath.Join(u.m.dir(u.r.ID), filepath.FromSlash(e.Backup))):
			back = append(back, e.Dst)
		}
	}
	return out
}

func related(p string, list []string) bool {
	for _, q := range list {
		if _, ok := inside(p, q); ok {
			return true
		}
		if _, ok := inside(q, p); ok {
			return true
		}
	}
	return false
}

// open locks the list of finished steps and reads it.
func (u *undoing) open(wait bool) (map[int]bool, error) {
	done := map[int]bool{}
	dir := u.m.dir(u.r.ID)
	f, err := os.OpenFile(filepath.Join(dir, undoneFile), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		if !exists(dir) {
			return nil, ErrNothingToUndo // someone else just finished it
		}
		return done, nil // a full drive must not stop the undo
	}
	if err := lockFile(f, wait); errors.Is(err, errLocked) {
		f.Close()
		return nil, err
	}
	u.log = f
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if n, err := strconv.Atoi(sc.Text()); err == nil {
			done[n] = true
		}
	}
	return done, nil
}

func (u *undoing) close() {
	if u.log != nil {
		unlockFile(u.log)
		u.log.Close()
		u.log = nil
	}
}

// entry takes back one step. If it fails, everything is as before.
func (u *undoing) entry(e Entry) error {
	if err := u.m.check(e.Dst); err != nil {
		return err
	}
	// Left over when the program was ended while copying between drives.
	os.RemoveAll(e.Dst + partSuffix)
	os.RemoveAll(e.Dst + oldSuffix)
	if e.CreatedDir {
		// Only succeeds if empty, which is intended. The player may have
		// put a link in its place; that stays.
		if st, err := os.Lstat(e.Dst); err == nil && st.IsDir() {
			os.Remove(e.Dst)
		}
		return nil
	}
	backup := ""
	if e.Backup != "" {
		backup = filepath.Join(u.m.dir(u.r.ID), filepath.FromSlash(e.Backup))
		if !exists(backup) {
			// Already put back, or the change was cut off before this step.
			// What is at Dst now is the only copy.
			return nil
		}
	}

	// What is there now goes aside, and is only deleted after the old
	// version is back.
	var aside [][2]string
	putBack := func() {
		for _, a := range aside {
			_ = u.wait.move(a[1], a[0])
		}
	}
	places := []string{e.Dst}
	if p := u.extra[e.Dst]; p != "" {
		places = append(places, p)
	}
	for _, p := range places {
		if !exists(p) {
			continue
		}
		to, err := u.asidePath(e.Dst, p)
		if err == nil {
			err = u.wait.move(p, to)
		}
		if err != nil {
			putBack()
			return err
		}
		aside = append(aside, [2]string{p, to})
	}
	if backup != "" {
		err := os.MkdirAll(filepath.Dir(e.Dst), 0o755)
		if err == nil {
			_, err = u.wait.bring(backup, e.Dst)
		}
		if err != nil {
			putBack()
			return err
		}
		// Still there after copying to another drive. Renamed first, so that
		// a half deleted backup never counts as one.
		if osRename(backup, backup+oldSuffix) == nil {
			os.RemoveAll(backup + oldSuffix)
		}
	}
	u.cleared[e.Dst] = true
	return nil
}

// asidePath returns where the content of p goes: into the bin if the
// player changed it, otherwise into the staging folder, which is deleted.
func (u *undoing) asidePath(dst, p string) (string, error) {
	if u.changed[dst] && !u.cleared[dst] {
		dir := u.bin()
		to := filepath.Join(dir, filepath.Base(p))
		for i := 2; exists(to); i++ {
			to = filepath.Join(dir, strconv.Itoa(i)+"-"+filepath.Base(p))
		}
		return to, os.MkdirAll(dir, 0o755)
	}
	dir := u.m.staging(u.r.ID)
	u.held++
	return filepath.Join(dir, "old-"+strconv.Itoa(u.held)), os.MkdirAll(dir, 0o755)
}

func (u *undoing) bin() string { return filepath.Join(u.m.Root, binFolder, u.r.ID) }

// SavedTo returns the folder with the files that were changed or added
// after the change with this id, which is undone by now, or "".
func (m *Manager) SavedTo(id string) string {
	u := undoing{m: m, r: &Record{ID: id}}
	if id == "" || !exists(u.bin()) {
		return ""
	}
	return u.bin()
}

// switchBack moves mods of this change that were switched on or off since
// then back to where the change left them.
//
// Steps in done were taken back earlier. What the player switched since
// then stays.
func (u *undoing) switchBack(done map[int]bool) error {
	groups := u.m.readMoves(u.r.ID)
	mine := make([]bool, len(groups))
	for n, e := range u.r.Entries {
		if done[n] || e.CreatedDir || u.m.internal(e.Dst) {
			continue
		}
		places := []string{e.Dst} // where it was since then
		for i, g := range groups {
			for _, mv := range g {
				for _, at := range places {
					if rest, ok := inside(at, mv[0]); ok {
						mine[i] = true
						if to := mv[1] + rest; !slices.Contains(places, to) {
							places = append(places, to)
						}
						break
					}
					if _, ok := inside(mv[0], at); ok {
						mine[i] = true // a part of it was moved
					}
				}
			}
		}
	}
	u.extra = map[string]string{}
	for i := len(groups) - 1; i >= 0; i-- {
		if !mine[i] {
			u.rest = append([]moveGroup{groups[i]}, u.rest...)
			continue
		}
		var back moveGroup
		for _, mv := range groups[i] {
			switch {
			case u.m.check(mv[0]) != nil || u.m.check(mv[1]) != nil || !exists(mv[1]):
				// deleted or moved by hand
			case exists(mv[0]):
				// Something else took its place. entry removes both.
				u.extra[mv[0]] = mv[1]
			default:
				back = append(back, [2]string{mv[1], mv[0]})
			}
		}
		if err := u.wait.moveAll(back); err != nil {
			return err
		}
	}
	return nil
}

// finish removes a change that is completely undone from the history.
func (u *undoing) finish() {
	m := u.m
	m.passMoves(u.r.ID, u.rest)
	if m.discard(u.r.ID) != nil {
		// Some file is in use. Without these two it is out of the history.
		os.Remove(filepath.Join(m.dir(u.r.ID), recordFile))
		os.Remove(filepath.Join(m.dir(u.r.ID), journalFile))
	}
	if exists(u.bin()) {
		u.r.SavedTo = u.bin()
		m.pruneBin(u.r.ID)
	}
}

// passMoves gives switches of mods to the change before id, which is about
// to leave the history.
func (m *Manager) passMoves(id string, moves []moveGroup) {
	if len(moves) == 0 {
		return
	}
	h := m.History()
	for i := range h {
		if h[i].ID == id && i+1 < len(h) {
			older := h[i+1].ID
			_ = m.writeMoves(older, append(m.readMoves(older), moves...))
		}
	}
}

// pruneBin deletes the oldest folders in the bin, but never keepID.
func (m *Manager) pruneBin(keepID string) {
	type item struct {
		name string
		time int64
	}
	var items []item
	ents, _ := os.ReadDir(filepath.Join(m.Root, binFolder))
	for _, e := range ents {
		if info, err := e.Info(); err == nil && e.Name() != keepID {
			items = append(items, item{e.Name(), info.ModTime().UnixNano()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].time > items[j].time })
	for i := keepBins - 1; i < len(items); i++ {
		os.RemoveAll(filepath.Join(m.Root, binFolder, items[i].name))
	}
}

// MoveAll switches a mod on or off: it moves all pairs {from, to} or none.
// When one move fails, the ones done so far are moved back, so a mod is
// never half switched off. A pair that is already moved is fine.
//
// The moves are remembered, so that undoing the last change still finds
// its files.
func (m *Manager) MoveAll(moves [][2]string) error {
	var todo moveGroup
	for _, mv := range moves {
		if equalPath(filepath.Clean(mv[0]), filepath.Clean(mv[1])) {
			continue
		}
		from, to := exists(mv[0]), exists(mv[1])
		switch {
		case from && to:
			return fmt.Errorf("%s: %w", mv[1], fs.ErrExist)
		case from:
			todo = append(todo, mv)
		case !to:
			return fmt.Errorf("%s: %w", mv[0], fs.ErrNotExist)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	if h := m.History(); len(h) > 0 {
		// Written before moving: a move that is noted but did not happen
		// does no harm, the other way round undo would miss the files.
		id := h[0].ID
		if err := m.writeMoves(id, append(m.readMoves(id), todo)); err != nil {
			return err
		}
	}
	w := newPatience()
	return w.moveAll(todo)
}

// moveAll moves all pairs or none.
func (w *patience) moveAll(moves moveGroup) error {
	for i, mv := range moves {
		err := os.MkdirAll(filepath.Dir(mv[1]), 0o755)
		if err == nil {
			err = w.move(mv[0], mv[1])
		}
		if err != nil {
			for j := i - 1; j >= 0; j-- {
				if back := w.move(moves[j][1], moves[j][0]); back != nil {
					err = errors.Join(err, back)
				}
			}
			return err
		}
	}
	return nil
}
