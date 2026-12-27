package install

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// SizeOf returns how big a file or folder is.
func SizeOf(p string) int64 {
	var n int64
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			n += info.Size()
		}
		return nil
	})
	return n
}

// Removed returns how many mods a change has removed and how much room they
// take up in the backup.
func (r Record) Removed() (mods int, bytes int64) {
	for _, e := range r.Entries {
		if e.Removed {
			mods++
			bytes += e.Size
		}
	}
	return mods, bytes
}

// Purge deletes what a finished change has removed, to make room on the
// drive. Undoing the change still works, but does not bring that back. A
// change that did nothing else leaves the history.
func (m *Manager) Purge(id string) error {
	p := filepath.Join(m.dir(id), recordFile)
	if filepath.Base(id) != id || m.busy(id) {
		return errLocked
	}
	r, ok := readRecord(p)
	if st, err := os.Stat(filepath.Join(m.dir(id), undoneFile)); !ok || err == nil && st.Size() > 0 {
		return ErrNothingToUndo // gone, or its undo was cut off
	}
	var keep []Entry
	var old []string
	left := false
	for _, e := range r.Entries {
		if e.Removed {
			old = append(old, e.Backup)
			continue
		}
		keep = append(keep, e)
		left = left || !e.CreatedDir && !m.internal(m.full(e.Dst))
	}
	if len(old) == 0 {
		return nil
	}
	if !left {
		m.passMoves(id, m.readMoves(id))
		return m.discard(id)
	}
	// The record first: undo takes a backup that is missing for one that is
	// back in its place already.
	r.Entries, r.Old = keep, ""
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(p, b); err != nil {
		return err
	}
	// Moved away first, so that Recover deletes what is in use now.
	bin := m.staging(id) + ".old"
	os.RemoveAll(bin)
	_ = os.MkdirAll(bin, 0o755)
	w := newPatience()
	for i, rel := range old {
		if rel = filepath.FromSlash(rel); filepath.IsLocal(rel) {
			_ = w.rename(filepath.Join(m.dir(id), rel), filepath.Join(bin, fmt.Sprint(i)))
		}
	}
	os.RemoveAll(bin)
	return nil
}
