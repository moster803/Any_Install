// Package install applies install plans as transactions. Everything that
// gets replaced or removed is moved into a backup folder first, so every
// transaction can be undone.
package install

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
)

// OpKind says what an Op does.
type OpKind string

const (
	// ReplaceDir extracts the source folder Src into Dst. An existing Dst
	// is moved to the backup first.
	ReplaceDir OpKind = "replace-dir"
	// MergeDir extracts Src into Dst file by file. Only files that exist
	// in both are backed up and replaced.
	MergeDir OpKind = "merge-dir"
	// PutFile extracts the single file Src to Dst.
	PutFile OpKind = "put-file"
	// PutSelf copies the downloaded file itself (a jar or a resource pack)
	// to Dst.
	PutSelf OpKind = "put-self"
	// Remove moves Dst into the backup.
	Remove OpKind = "remove"
)

// Op is one step of a plan. Src is a name inside the source, Dst a full
// path on disk.
type Op struct {
	Kind OpKind
	Src  string
	Dst  string
	// Keep names files whose installed copy survives, so an update does not
	// reset the player's settings. A pattern without "/" matches the file
	// name at any depth ("config.json", "*.cfg"), "config/" matches
	// everything below that folder, and any other pattern matches the whole
	// path below Dst. Upper and lower case do not matter.
	//
	// ReplaceDir takes over a matching old file only if the download does
	// not bring a file at the same place. MergeDir and PutFile leave a
	// matching file that is already there as it is.
	Keep []string
	// Prefer names settings (JSON) of a ReplaceDir whose installed copy wins
	// even if the download brings its own, as long as it has all settings
	// the new version knows.
	Prefer []string
}

// Kept reports whether rel (a path below Op.Dst with "/") matches one of
// the Keep patterns.
func Kept(patterns []string, rel string) bool {
	rel = strings.ToLower(filepath.ToSlash(rel))
	for _, p := range patterns {
		p = strings.ToLower(p)
		switch {
		case strings.HasSuffix(p, "/"):
			if strings.HasPrefix(rel, p) {
				return true
			}
		case strings.Contains(p, "/"):
			if ok, _ := path.Match(p, rel); ok {
				return true
			}
		default:
			if ok, _ := path.Match(p, path.Base(rel)); ok {
				return true
			}
		}
	}
	return false
}

// Plan is everything needed to install one mod.
type Plan struct {
	Ops []Op
	// KeepIni lists ini files whose existing values should survive an
	// update (for example the Seamless Co-op password).
	KeepIni []string
}

// Entry records one change so it can be undone.
type Entry struct {
	Dst        string `json:"dst"`
	Backup     string `json:"backup,omitempty"` // relative to the record folder
	CreatedDir bool   `json:"createdDir,omitempty"`
	// State is what Dst looked like at the end of the change. If it is
	// different when the change is undone, the player changed something
	// there, and it goes to the bin instead of being deleted.
	State string `json:"state,omitempty"`
	// Removed: Dst was only taken away, nothing came in its place at that
	// moment. Size is how big it was.
	Removed bool  `json:"removed,omitempty"`
	Size    int64 `json:"size,omitempty"`
	// From is the download it came from, its name and size. Old versions did
	// not note it.
	From string `json:"from,omitempty"`
}

// Record describes a transaction that can be undone.
type Record struct {
	ID string `json:"id"`
	// Seq is a running number that orders the changes, also when the clock
	// is set back or two happen in the same second. Records of old versions
	// have none and count as older.
	Seq    int       `json:"seq,omitempty"`
	Game   string    `json:"game"`
	Action string    `json:"action"` // "install", "remove" or "repair"
	Time   time.Time `json:"time"`
	Mods   []string  `json:"mods"`
	// Old names the overhaul this change has removed with all its mods.
	Old     string  `json:"old,omitempty"`
	Entries []Entry `json:"entries"`
	// Unfinished: the program was ended in the middle of the change, or a
	// failed change could not be taken back completely. Undoing it (or
	// Recover) finishes that.
	Unfinished bool `json:"unfinished,omitempty"`
	// halfUndone: the change itself was finished, only its undo was not.
	halfUndone bool
	// SavedTo is set by UndoLast: the folder with the files the player had
	// changed or added since the change, "" if there were none.
	SavedTo string `json:"-"`
}

// Manager keeps the backups of one game.
type Manager struct {
	// Root is the backup folder, e.g. "<mods parent>/AnyInstall-Backup".
	Root string
	// Allowed lists the folders the manager may change. Any path outside
	// of them is refused, as a last line of defence.
	Allowed []string
	// Keep is how many transactions are kept for undo.
	Keep int
}

// ErrOutside is returned when a plan would touch a path outside of the
// game's folders.
var ErrOutside = errors.New("path outside of the game folders")

// ErrNothingToUndo is returned by UndoLast when there is no backup.
var ErrNothingToUndo = errors.New("nothing to undo")

// ErrDriveMissing is returned when a folder is a link to a place that does
// not exist, for example on a drive that is not connected.
var ErrDriveMissing = errors.New("folder links to a drive that is not connected")

func (m *Manager) check(p string) error {
	clean := filepath.Clean(p)
	for _, a := range m.Allowed {
		a = filepath.Clean(a)
		rel, err := filepath.Rel(a, clean)
		if err != nil || rel == "." {
			continue
		}
		if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrOutside, p)
}

// Tx is a running transaction. It has to be ended with Commit or Rollback.
type Tx struct {
	m       *Manager
	rec     Record
	dir     string
	staging string
	counter int
	journal *os.File
	wait    patience
	from    string // see Entry.From
	done    bool
}

func newID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Begin starts a transaction.
func (m *Manager) Begin(game, action string) (*Tx, error) {
	id := newID()
	tx := &Tx{m: m, rec: Record{ID: id, Seq: 1, Game: game, Action: action, Time: time.Now(), Unfinished: true}, wait: newPatience()}
	if h := m.History(); len(h) > 0 {
		tx.rec.Seq = h[0].Seq + 1
	}
	tx.dir = m.dir(id)
	tx.staging = m.staging(id)
	if err := os.MkdirAll(tx.dir, 0o755); err != nil {
		return nil, err
	}
	if err := tx.startJournal(); err != nil {
		tx.closeJournal()
		os.RemoveAll(tx.dir)
		return nil, err
	}
	return tx, nil
}

func (tx *Tx) next(base string) string {
	tx.counter++
	return fmt.Sprintf("%d-%s", tx.counter, base)
}

// backup moves p into the record folder and records it.
func (tx *Tx) backup(p string) error { return tx.backupAs(p, Entry{}) }

func (tx *Tx) backupAs(p string, e Entry) error {
	if err := tx.m.check(p); err != nil {
		return err
	}
	rel := filepath.Join("files", tx.next(filepath.Base(p)))
	dst := filepath.Join(tx.dir, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// If moving fails, dst does not exist and undo skips the entry.
	e.Dst, e.Backup = p, filepath.ToSlash(rel)
	if err := tx.add(e); err != nil {
		return err
	}
	// After a power cut the journal must know where the old file is. A
	// drive that cannot do that is no reason to stop.
	_ = tx.journal.Sync()
	return tx.wait.move(p, dst)
}

// place moves a staged file or folder to dst, backing up whatever was
// there before.
func (tx *Tx) place(staged, dst string) error {
	if err := tx.m.check(dst); err != nil {
		return err
	}
	// Parent folders first, so that undo (which runs backwards) removes
	// the file before it tries to remove the then empty folders.
	if err := tx.mkdirs(filepath.Dir(dst)); err != nil {
		return err
	}
	_, err := os.Lstat(dst)
	switch {
	case err == nil:
		// On undo the new content is deleted and this backup is put back.
		err = tx.backup(dst)
	case os.IsNotExist(err):
		err = tx.add(Entry{Dst: dst})
	}
	if err != nil {
		return err
	}
	copied, err := tx.wait.bring(staged, dst)
	if copied {
		os.RemoveAll(staged) // what is left goes with the staging folder
	}
	return err
}

// mkdirs creates missing parent folders and records them, so that undo
// can remove them again if they end up empty.
func (tx *Tx) mkdirs(dir string) error {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		d := missing[i]
		if err := tx.m.check(d); err != nil {
			return err
		}
		err := os.Mkdir(d, 0o755)
		if os.IsExist(err) {
			// Not our folder, so undo must not remove it: a link that leads
			// nowhere, or someone else was faster.
			if _, err := os.Stat(d); err != nil {
				return fmt.Errorf("%w: %s", ErrDriveMissing, d)
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := tx.add(Entry{Dst: d, CreatedDir: true}); err != nil {
			os.Remove(d)
			return err
		}
	}
	return nil
}

func (tx *Tx) stage() (string, error) {
	tx.counter++
	d := filepath.Join(tx.staging, fmt.Sprint(tx.counter))
	return d, os.MkdirAll(filepath.Dir(d), 0o755)
}

// Apply runs a plan against a source.
func (tx *Tx) Apply(src archive.Source, plan Plan) error {
	kept := map[string]map[string]string{}
	for _, ini := range plan.KeepIni {
		b, err := tx.wait.read(ini)
		if err == nil {
			kept[ini] = parseIni(string(b), true)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	for _, op := range plan.Ops {
		if err := tx.apply(src, op); err != nil {
			return err
		}
	}
	for ini, old := range kept {
		b, err := tx.wait.read(ini)
		if os.IsNotExist(err) {
			continue // the new version has none
		}
		if err != nil {
			return err // going on would reset the player's settings
		}
		merged := MergeIni(string(b), old)
		if err := tx.wait.try(func() error { return os.WriteFile(ini, []byte(merged), 0o644) }); err != nil {
			return err
		}
	}
	return nil
}

func (tx *Tx) apply(src archive.Source, op Op) error {
	if err := tx.m.check(op.Dst); err != nil {
		return err
	}
	switch op.Kind {
	case Remove:
		if _, err := os.Lstat(op.Dst); err != nil {
			return nil
		}
		return tx.backupAs(op.Dst, Entry{Removed: true, Size: SizeOf(op.Dst)})

	case ReplaceDir:
		st, err := tx.stage()
		if err != nil {
			return err
		}
		if err := src.Extract(op.Src, st); err != nil {
			return err
		}
		if _, err := os.Stat(st); err != nil {
			if err := os.MkdirAll(st, 0o755); err != nil {
				return err
			}
		}
		if err := carryOver(op, st); err != nil {
			return err
		}
		return tx.place(st, op.Dst)

	case PutFile:
		st, err := tx.stage()
		if err != nil {
			return err
		}
		if err := src.Extract(op.Src, st); err != nil {
			return err
		}
		if info, err := os.Stat(st); err != nil || info.IsDir() {
			return fmt.Errorf("file %s not found in download", op.Src)
		}
		if _, err := os.Lstat(op.Dst); err == nil && Kept(op.Keep, filepath.Base(op.Dst)) {
			return nil
		}
		return tx.place(st, op.Dst)

	case PutSelf:
		st, err := tx.stage()
		if err != nil {
			return err
		}
		if err := archive.CopyFile(src.Path(), st); err != nil {
			return err
		}
		return tx.place(st, op.Dst)

	case MergeDir:
		st, err := tx.stage()
		if err != nil {
			return err
		}
		if err := src.Extract(op.Src, st); err != nil {
			return err
		}
		var files []string
		err = filepath.WalkDir(st, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, f := range files {
			rel, _ := filepath.Rel(st, f)
			if _, err := os.Lstat(filepath.Join(op.Dst, rel)); err == nil && Kept(op.Keep, rel) {
				continue
			}
			if err := tx.place(f, filepath.Join(op.Dst, rel)); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unknown operation %q", op.Kind)
}

// carryOver copies the files of the installed folder that op.Keep names
// into the staged new folder, unless the download brings its own.
func carryOver(op Op, staged string) error {
	if len(op.Keep)+len(op.Prefer) == 0 {
		return nil
	}
	return filepath.WalkDir(op.Dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == op.Dst {
				return nil // nothing installed yet
			}
			return err
		}
		rel, _ := filepath.Rel(op.Dst, p)
		prefer := Kept(op.Prefer, rel)
		if d.IsDir() || !prefer && !Kept(op.Keep, rel) {
			return nil
		}
		to := filepath.Join(staged, rel)
		if _, err := os.Lstat(to); err == nil && !(prefer && sameSettings(p, to)) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return archive.CopyFile(p, to)
	})
}

// sameSettings reports whether an installed JSON file has all settings of
// the new one, so that the new version can work with it.
func sameSettings(have, fresh string) bool {
	var v [2]any
	for i, p := range []string{have, fresh} {
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &v[i]) != nil {
			return false
		}
	}
	return hasAll(v[0], v[1])
}

func hasAll(have, fresh any) bool {
	f, ok := fresh.(map[string]any)
	if !ok {
		return reflect.TypeOf(have) == reflect.TypeOf(fresh)
	}
	h, ok := have.(map[string]any)
	for k, x := range f {
		y, there := h[k]
		if !there || !hasAll(y, x) {
			return false
		}
	}
	return ok
}

// WriteFile writes data to dst as part of the transaction: undo brings
// back what was there before.
func (tx *Tx) WriteFile(dst string, data []byte) error {
	staged, err := tx.stage()
	if err != nil {
		return err
	}
	if err := os.WriteFile(staged, data, 0o644); err != nil {
		return err
	}
	return tx.place(staged, dst)
}

// Replaces notes which overhaul the transaction removes with all its mods,
// see Record.Old.
func (tx *Tx) Replaces(name string) { tx.rec.Old = name }

// From notes which download the next changes come from, see Entry.From. ""
// ends that.
func (tx *Tx) From(download string) { tx.from = download }

// Commit finishes the transaction and keeps its backup for undo. If that
// fails, for example because the drive is full, everything is rolled back
// before the error is returned.
func (tx *Tx) Commit(mods []string) error {
	if tx.done {
		return errors.New("transaction already ended")
	}
	os.RemoveAll(tx.staging)
	tx.rec.Mods = mods
	if len(tx.rec.Entries) > 0 {
		if err := tx.writeRecord(); err != nil {
			return errors.Join(err, tx.Rollback())
		}
	}
	tx.done = true
	tx.closeJournal()
	if len(tx.rec.Entries) == 0 {
		_ = tx.m.discard(tx.rec.ID)
		return nil
	}
	os.Remove(filepath.Join(tx.dir, journalFile))
	tx.m.prune()
	return nil
}
