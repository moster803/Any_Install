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

// Removed returns the names of the mod folders a change has removed and how
// much room they take up in the backup.
func (r Record) Removed() (folders []string, bytes int64) {
	for _, e := range r.Entries {
		if e.Removed {
			folders = append(folders, filepath.Base(e.Dst))
			bytes += e.Size
		}
	}
	return folders, bytes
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
	write := func(r Record) error {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		return writeFileAtomic(p, b)
	}
	bin := m.staging(id) + ".old"
	os.RemoveAll(bin)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	// The record first: undo takes a backup that is missing for one that is
	// back in its place already.
	some := r
	some.Entries, some.Old = keep, ""
	if err := write(some); err != nil {
		return err
	}
	// Moved away before anything is deleted. Windows does not move a folder
	// with an open file in it: then all of them go back.
	w := newPatience()
	var moved [][2]string
	for i, rel := range old {
		if rel = filepath.FromSlash(rel); !filepath.IsLocal(rel) {
			continue
		}
		from, to := filepath.Join(m.dir(id), rel), filepath.Join(bin, fmt.Sprint(i))
		if err := w.rename(from, to); err != nil && !os.IsNotExist(err) {
			for _, x := range moved {
				_ = w.rename(x[1], x[0])
			}
			if back := write(r); back != nil {
				return back
			}
			return err
		}
		moved = append(moved, [2]string{from, to})
	}
	os.RemoveAll(bin)
	return nil
}
