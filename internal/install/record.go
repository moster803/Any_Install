package install

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Files and folders below Manager.Root:
//
//	<id>/record.json    a finished change
//	<id>/journal.jsonl  a change that is running or was cut off: the Record
//	                    without entries, then one Entry per line
//	<id>/files/         what the change replaced or removed
//	<id>/moves.json     mods switched on or off after this change
//	<id>/undone         numbers of the entries that are already undone
//	.staging-<id>/      unpacked files on their way; may be deleted
//	bin/<id>/           what the player had changed when it was undone
const (
	recordFile    = "record.json"
	journalFile   = "journal.jsonl"
	movesFile     = "moves.json"
	undoneFile    = "undone"
	stagingPrefix = ".staging-"
	binFolder     = "bin"
)

// errLocked: another running program (or another part of this one) is
// working on the same change.
var errLocked = errors.New("this change is still running")

func (m *Manager) dir(id string) string     { return filepath.Join(m.Root, id) }
func (m *Manager) staging(id string) string { return filepath.Join(m.Root, stagingPrefix+id) }

// inside reports whether p is dir or lies below it, and returns the rest
// of the path (with its leading separator).
func inside(p, dir string) (rest string, ok bool) {
	if len(p) < len(dir) || !equalPath(p[:len(dir)], dir) {
		return "", false
	}
	rest = p[len(dir):]
	return rest, rest == "" || os.IsPathSeparator(rest[0])
}

func equalPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// internal reports whether p is one of the manager's own files, like
// versions.json. The player never edits those.
func (m *Manager) internal(p string) bool {
	_, ok := inside(p, m.Root)
	return ok
}

// short makes a path next to the backup folder relative to it, so that
// undo still works after the game was moved to another drive. Other paths
// stay complete.
func (m *Manager) short(p string) string {
	if rel, err := filepath.Rel(filepath.Dir(m.Root), p); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return p
}

// full is the reverse of short. Complete paths, also those of another
// system (a game folder used from Windows and Linux), stay as they are.
func (m *Manager) full(p string) string {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || len(p) > 2 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return p
	}
	return filepath.Join(filepath.Dir(m.Root), filepath.FromSlash(p))
}

// writeFileAtomic replaces a file in one step, so it is never half written.
func writeFileAtomic(p string, data []byte) error {
	tmp := p + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		// Or a power cut leaves an empty file under the new name. A drive
		// that cannot do that is no reason to stop.
		_ = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		w := newPatience()
		err = w.rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// startJournal creates the journal of a new change. It stays open and
// locked as long as the change is running.
func (tx *Tx) startJournal() error {
	f, err := os.OpenFile(filepath.Join(tx.dir, journalFile), os.O_CREATE|os.O_EXCL|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	tx.journal = f
	// A drive that cannot lock files is no reason to stop: Recover then
	// takes the change for running and leaves it alone.
	_ = lockFile(f, true)
	return tx.log(tx.rec)
}

func (tx *Tx) log(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.journal.Write(append(b, '\n'))
	return err
}

// add notes a step before it is carried out, so it can be taken back even
// if the program is ended in the middle of it.
func (tx *Tx) add(e Entry) error {
	e.From = tx.from
	line := e
	line.Dst = tx.m.short(e.Dst)
	if err := tx.log(line); err != nil {
		return err
	}
	tx.rec.Entries = append(tx.rec.Entries, e)
	return nil
}

func (tx *Tx) closeJournal() {
	if tx.journal != nil {
		unlockFile(tx.journal)
		tx.journal.Close()
		tx.journal = nil
	}
}

// writeRecord turns the running change into a finished one.
func (tx *Tx) writeRecord() error {
	r := tx.rec
	r.Unfinished = false
	r.Entries = make([]Entry, len(tx.rec.Entries))
	for i, e := range tx.rec.Entries {
		if !e.CreatedDir && !tx.m.internal(e.Dst) {
			e.State = state(e.Dst)
		}
		e.Dst = tx.m.short(e.Dst)
		r.Entries[i] = e
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(tx.dir, recordFile), b)
}

// load reads a change: the record of a finished one, or the journal of one
// that was cut off. A change that is still running is not returned.
func (m *Manager) load(id string) (Record, bool) {
	r, finished := readRecord(filepath.Join(m.dir(id), recordFile))
	if !finished {
		var ok bool
		if m.busy(id) {
			return r, false
		}
		if r, ok = readJournal(filepath.Join(m.dir(id), journalFile)); !ok {
			return r, false
		}
	}
	if st, err := os.Stat(filepath.Join(m.dir(id), undoneFile)); err == nil && st.Size() > 0 {
		// The undo was cut off, Recover finishes it.
		r.Unfinished, r.halfUndone = true, finished
	}
	r.ID = id
	for i := range r.Entries {
		r.Entries[i].Dst = m.full(r.Entries[i].Dst)
	}
	if len(r.Mods) == 0 {
		r.Mods = m.guessNames(r)
	}
	return r, true
}

func readRecord(p string) (r Record, ok bool) {
	b, err := os.ReadFile(p)
	return r, err == nil && json.Unmarshal(b, &r) == nil
}

func readJournal(p string) (r Record, ok bool) {
	f, err := os.Open(p)
	if err != nil {
		return r, false
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if dec.Decode(&r) != nil {
		return r, false // cut off before the first step
	}
	r.Unfinished = true
	for {
		var e Entry
		if dec.Decode(&e) != nil || e.Dst == "" {
			return r, true // the end, or a line that was cut off
		}
		r.Entries = append(r.Entries, e)
	}
}

// guessNames names a change that was cut off before the names of its mods
// were known.
func (m *Manager) guessNames(r Record) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range r.Entries {
		name := filepath.Base(e.Dst)
		if e.CreatedDir || m.internal(e.Dst) || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// busy reports whether a change is being made or undone right now, by this
// program or another one.
func (m *Manager) busy(id string) bool {
	for _, name := range []string{journalFile, undoneFile} {
		f, err := os.OpenFile(filepath.Join(m.dir(id), name), os.O_RDWR, 0)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return true
		}
		err = lockFile(f, false)
		if err == nil {
			unlockFile(f)
		}
		f.Close()
		if err != nil {
			return true
		}
	}
	return false
}

// History returns the changes that can be undone, newest first. It also
// lists changes that were cut off, see Recover.
func (m *Manager) History() []Record {
	dirs, err := os.ReadDir(m.Root)
	if err != nil {
		return nil
	}
	var out []Record
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if r, ok := m.load(d.Name()); ok {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seq != out[j].Seq {
			return out[i].Seq > out[j].Seq
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// discard deletes the backup of a change. The folder is renamed first, so
// a locked file cannot leave half a backup in the history; what is left
// over is deleted by Recover.
func (m *Manager) discard(id string) error {
	old := m.staging(id) + ".old"
	os.RemoveAll(old)
	w := newPatience()
	if err := w.rename(m.dir(id), old); err != nil {
		return err
	}
	os.RemoveAll(old)
	return nil
}

// prune deletes old backups beyond Keep.
func (m *Manager) prune() {
	if m.Keep <= 0 {
		return
	}
	h := m.History()
	for i := m.Keep; i < len(h); i++ {
		_ = m.discard(h[i].ID)
	}
}

// ---------- switching mods on and off ----------

// moveGroup is one call of MoveAll: pairs of {from, to}.
type moveGroup [][2]string

func (m *Manager) readMoves(id string) []moveGroup {
	var groups []moveGroup
	b, err := os.ReadFile(filepath.Join(m.dir(id), movesFile))
	if err != nil || json.Unmarshal(b, &groups) != nil {
		return nil
	}
	return mapMoves(groups, m.full)
}

func (m *Manager) writeMoves(id string, groups []moveGroup) error {
	p := filepath.Join(m.dir(id), movesFile)
	if len(groups) == 0 {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(mapMoves(groups, m.short))
	if err != nil {
		return err
	}
	return writeFileAtomic(p, b)
}

func mapMoves(groups []moveGroup, f func(string) string) []moveGroup {
	out := make([]moveGroup, len(groups))
	for i, g := range groups {
		for _, mv := range g {
			out[i] = append(out[i], [2]string{f(mv[0]), f(mv[1])})
		}
	}
	return out
}
