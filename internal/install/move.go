package install

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/sys"
)

// Names that only exist while a folder is copied to another drive. They
// are left behind only when the program is ended in that moment.
const (
	partSuffix = ".anyinstall-part" // a copy that is not complete yet
	oldSuffix  = ".anyinstall-old"  // already copied, about to be deleted
)

// Tests replace these to imitate other drives and locked files.
var (
	osRename    = os.Rename
	osRemove    = os.Remove
	osRemoveAll = os.RemoveAll
)

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// patience repeats file operations that fail because another program has
// the file open for a moment. On Windows the virus scanner looks into every
// new file. A step that works in the end gives the full time to the next
// one, so a pack with many mods survives many short locks. Files that stay
// locked do not add up.
type patience struct{ left time.Duration }

const patienceTime = 3 * time.Second

func newPatience() patience { return patience{left: patienceTime} }

func (w *patience) try(f func() error) error {
	for wait := 50 * time.Millisecond; ; wait *= 2 {
		err := f()
		if err == nil {
			w.left = patienceTime
			return nil
		}
		if w.left <= 0 || sys.ErrorKind(err) != "in_use" {
			return err
		}
		wait = min(wait, w.left)
		time.Sleep(wait)
		w.left -= wait
	}
}

func (w *patience) rename(src, dst string) error {
	return w.try(func() error { return osRename(src, dst) })
}

func (w *patience) read(p string) (b []byte, err error) {
	err = w.try(func() (err error) {
		b, err = os.ReadFile(p)
		return err
	})
	return b, err
}

// bring puts src at dst, which must be free: by renaming or, between
// drives, by copying. dst never exists half: it is either complete or not
// there. After copying, src still exists and copied is true.
func (w *patience) bring(src, dst string) (copied bool, err error) {
	err = w.rename(src, dst)
	if err == nil || !crossDrive(err) {
		return false, err
	}
	part := dst + partSuffix
	os.RemoveAll(part)
	if err = copyAll(src, part, false); err == nil {
		err = w.rename(part, dst)
	}
	if err != nil {
		os.RemoveAll(part)
		return false, err
	}
	return true, nil
}

// move moves src to dst, which must be free. It does all or nothing: if it
// fails, src is as it was and dst does not exist. Only if a half deleted
// src cannot be repaired, the complete copy stays at dst.
//
// Windows does not rename a folder as long as a file inside is open. So a
// folder that was copied to another drive is renamed before it is deleted:
// if a file is in use, that shows before anything is lost.
func (w *patience) move(src, dst string) error {
	copied, err := w.bring(src, dst)
	if err != nil || !copied {
		return err
	}
	dropCopy := func() {
		// Renamed first, so that a half deleted copy never looks complete.
		if osRename(dst, dst+partSuffix) == nil {
			os.RemoveAll(dst + partSuffix)
		}
	}
	if st, err := os.Lstat(src); err == nil && !st.IsDir() {
		if err := w.try(func() error { return osRemove(src) }); err != nil {
			dropCopy()
			return err
		}
		return nil
	}
	old := src + oldSuffix
	os.RemoveAll(old)
	if err := w.rename(src, old); err != nil {
		dropCopy()
		return err
	}
	if err := w.try(func() error { return osRemoveAll(old) }); err != nil {
		if copyAll(dst, old, true) == nil && osRename(old, src) == nil {
			dropCopy()
		}
		return err
	}
	return nil
}

// copyAll copies a file, a link or a whole folder with its links and
// times. With onlyMissing it leaves files alone that are already there.
func copyAll(src, dst string, onlyMissing bool) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(to, info.Mode().Perm()|0o700)
		}
		if onlyMissing && exists(to) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case !info.Mode().IsRegular():
			return fmt.Errorf("%s: this kind of file cannot be copied", p)
		}
		return copyFile(p, to, info)
	})
}

func copyFile(src, dst string, info fs.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm()|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
	return nil
}

// stateAbsent is the state of a path that does not exist.
const stateAbsent = "absent"

// state describes a file or folder by its names, sizes and times, so that
// a later change can be noticed without reading everything. It is "" when
// that is not possible.
func state(p string) string {
	info, err := os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		return stateAbsent
	case err != nil:
		return ""
	case !info.IsDir():
		return fileState(info)
	}
	h := sha256.New()
	err = filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p, f)
		// Windows itself puts files like Thumbs.db into folders.
		if d.IsDir() || archive.Ignored(filepath.ToSlash(rel)) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\n", filepath.ToSlash(rel), fileState(info))
		return nil
	})
	if err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// Whole seconds, because not every file system stores more.
func fileState(info fs.FileInfo) string {
	return fmt.Sprintf("%d-%d", info.Size(), info.ModTime().Unix())
}

// Move is exported for moving a mod to another folder without a Manager.
// Switching mods on and off goes through MoveAll.
func Move(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if exists(dst) {
		return fmt.Errorf("%s: %w", dst, fs.ErrExist)
	}
	w := newPatience()
	return w.move(src, dst)
}
