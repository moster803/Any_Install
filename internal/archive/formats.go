package archive

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
)

// ---------- zip, jar, mrpack ----------

// openZip opens a zip. atStart is false if something else comes before the
// first entry.
func openZip(p, kind string, atStart bool) (Source, error) {
	// Mod.zip is the last part if Mod.z01 lies next to it.
	if _, err := os.Stat(strings.TrimSuffix(p, filepath.Ext(p)) + ".z01"); err == nil {
		return nil, ErrMultiPart
	}
	rc, err := zip.OpenReader(p)
	if err != nil {
		if !atStart && errors.Is(err, zip.ErrFormat) {
			return nil, ErrWrongType
		}
		return nil, err
	}
	if !atStart && len(rc.File) > 0 {
		// Without its other parts, the last part of a split zip still has
		// the list of all files, but not the files.
		if _, err := rc.File[0].DataOffset(); err != nil {
			rc.Close()
			return nil, ErrMultiPart
		}
	}
	rc.RegisterDecompressor(deflate64, newInflate64)
	z := &packed{path: p, kind: kind, closer: rc.Close}
	z.openAt = func(i int) (io.ReadCloser, error) { return rc.File[i].Open() }
	list := make([]member, len(rc.File))
	for i, f := range rc.File {
		dir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "\\")
		list[i] = member{name: zipName(f), size: int64(f.UncompressedSize64), dir: dir, mode: f.Mode(), data: i}
	}
	z.setMembers(list)
	for i, m := range z.members {
		if z.err != nil || m.dir || m.name == "" {
			continue
		}
		switch f := rc.File[i]; {
		case f.Flags&0x1 != 0:
			z.err = ErrEncrypted
		case f.Method != zip.Store && f.Method != zip.Deflate && f.Method != deflate64:
			z.err = fmt.Errorf("%w: zip method %d", ErrMethod, f.Method)
		}
	}
	return z, nil
}

// ---------- 7z ----------

func init() {
	// The library asks for a password in no other way than failing on the
	// garbage it gets without one, or not even that. Encrypted data is
	// refused where it would be decrypted.
	sevenzip.RegisterDecompressor([]byte{0x06, 0xf1, 0x07, 0x01},
		func([]byte, uint64, []io.ReadCloser) (io.ReadCloser, error) { return nil, ErrEncrypted })
}

func open7z(p string) (_ Source, err error) {
	split := strings.EqualFold(filepath.Ext(p), ".001")
	r, size, closer, err := openParts(p, split)
	if err != nil {
		return nil, err
	}
	done := false
	defer func() {
		if !done { // also after a crash of the library
			closer()
		}
	}()
	if err := check7z(r, size); err != nil {
		if split && !errors.Is(err, ErrEncrypted) {
			return nil, fmt.Errorf("%w: %v", ErrMultiPart, err)
		}
		return nil, err
	}
	zr, err := sevenzip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	z := &packed{path: p, kind: "7z", closer: closer}
	z.openAt = func(i int) (io.ReadCloser, error) { return zr.File[i].Open() }
	list := make([]member, len(zr.File))
	for i, f := range zr.File {
		list[i] = member{name: f.Name, size: int64(f.UncompressedSize), dir: f.FileInfo().IsDir(),
			mode: f.Mode(), crc: f.CRC32, data: i}
	}
	z.setMembers(list)
	if z.err == nil {
		z.err = try7z(zr)
	}
	done = true
	return z, nil
}

// try7z opens the first file of the first few streams, without unpacking
// it. The list of files does not tell if they need a password or an
// unknown method, and the user should learn that before installing.
func try7z(zr *sevenzip.Reader) (err error) {
	defer tidy(&err)
	last, tried := -1, 0
	for _, f := range zr.File {
		if f.UncompressedSize == 0 || f.Stream == last {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		rc.Close()
		last = f.Stream
		if tried++; tried == 16 {
			break
		}
	}
	return nil
}

// ---------- rar ----------

func openRar(p string, st fs.FileInfo, head []byte) (_ Source, err error) {
	// The volume flags of the old format, which the library does not tell:
	// 1 = part of a split archive, 0x100 = its first part.
	flags := 0
	if len(head) >= 12 && head[6] == 0 {
		flags = int(head[10]) | int(head[11])<<8
	}
	follows := false
	if m := partName.FindStringSubmatch(filepath.Base(p)); m != nil && m[1] != "1" {
		follows = true
		if flags&0x101 == 1 {
			return nil, ErrMultiPart
		}
	}
	// List reads only the headers, also in solid archives.
	files, err := rardecode.List(p)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, rardecode.ErrBadVolumeNumber),
		follows && errors.Is(err, rardecode.ErrInvalidFileBlock):
		return nil, fmt.Errorf("%w: %v", ErrMultiPart, err)
	default:
		return nil, err
	}

	z := &packed{path: p, kind: "rar", closer: func() error { return nil }}
	z.openAt = func(i int) (io.ReadCloser, error) { return files[i].Open() }
	list := make([]member, len(files))
	index := map[string]int{}
	packedSize, solid := int64(0), false
	for i, f := range files {
		packedSize += f.PackedSize
		solid = solid || f.Solid
		if f.Encrypted || f.HeaderEncrypted {
			z.err = ErrEncrypted
		}
		m := member{name: decodeName(f.Name), size: f.UnPackedSize, dir: f.IsDir, mode: f.Mode(), data: i}
		if f.UnKnownSize {
			m.size = -1
		}
		switch f.LinkType {
		case rardecode.LinkTypeNone:
		case rardecode.LinkTypeHardLink, rardecode.LinkTypeFileCopy:
			// The same content as an earlier file, stored only there.
			t, ok := index[f.LinkTarget]
			if !ok && z.err == nil {
				z.err = fmt.Errorf("%w: %s stands for a missing file", ErrDamaged, m.name)
			}
			m.data = list[t].data
		default:
			m.mode |= fs.ModeSymlink
		}
		if f.Version > 0 {
			m.name = "" // an old version of a file that is stored again
		} else {
			index[f.Name] = i
		}
		list[i] = m
	}
	// The old format has no mark at its end, so the list of an incomplete
	// download looks fine.
	if z.err == nil && flags&1 == 0 && packedSize > st.Size() && head[6] == 0 {
		z.err = fmt.Errorf("%w: the file is too short", ErrDamaged)
	}
	if solid {
		s := &solidRar{path: p, files: files}
		z.openAt, z.closer = s.open, s.close
	}
	if z.err == nil {
		z.setMembers(list)
	}
	return z, nil
}

// solidRar reads the files of a solid archive, where each file needs the
// ones before it. It goes on behind the file read last as long as it can,
// instead of starting again at the front.
type solidRar struct {
	path  string
	files []*rardecode.File
	rc    *rardecode.ReadCloser
	next  int // index of the file that comes next in rc
}

func (s *solidRar) open(i int) (io.ReadCloser, error) {
	if s.rc == nil || i < s.next {
		s.close()
		rc, err := rardecode.OpenReader(s.path)
		if err != nil {
			return nil, err
		}
		s.rc, s.next = rc, 0
	}
	for s.next <= i {
		h, err := s.rc.Next()
		if errors.Is(err, io.EOF) || err == nil && h.Name != s.files[s.next].Name {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			s.close()
			return nil, err
		}
		s.next++
	}
	return io.NopCloser(s.rc), nil
}

func (s *solidRar) close() error {
	if s.rc == nil {
		return nil
	}
	rc := s.rc
	s.rc = nil
	return rc.Close()
}

// ---------- plain folders ----------

// dirSource treats an already unpacked folder like an archive whose top
// entry is the folder itself, so "Downloads/MyMod/ModInfo.xml" becomes
// "MyMod/ModInfo.xml".
type dirSource struct {
	root string
}

// Limits that keep scanning of huge folders (a whole game, a photo
// collection) cheap. Mod folders are far smaller, except for overhauls of
// 7 Days to Die with some ten thousand files.
const (
	maxDirEntries = 20000
	maxModEntries = 150000
)

// DirLimit tells when to stop looking at a folder.
type DirLimit struct{ n, max int }

// Over counts a file of the folder and reports whether that was too many.
func (l *DirLimit) Over(name string) bool {
	if l.max == 0 {
		l.max = maxDirEntries
	}
	if strings.EqualFold(name, "ModInfo.xml") {
		l.max = maxModEntries
	}
	l.n++
	return l.n > l.max
}

var errTooBig = errors.New("folder too big")

func (d *dirSource) Path() string { return d.root }
func (d *dirSource) Kind() string { return "dir" }
func (d *dirSource) Close() error { return nil }

func (d *dirSource) base() string { return filepath.Base(d.root) }

// linkOrDevice reports whether the entry p of a folder is something else
// than a normal file or folder. Links are never followed, because they may
// lead out of the folder.
func linkOrDevice(p string, t fs.FileMode) bool {
	if t&fs.ModeIrregular != 0 && t&fs.ModeDir == 0 {
		// On Windows this is a junction, which is a link to a folder, or
		// a file of a cloud drive, which can be read like any other.
		st, err := os.Stat(p)
		return err != nil || st.IsDir()
	}
	return t&^(fs.ModeDir|fs.ModeIrregular) != 0
}

func (d *dirSource) Entries() ([]Entry, error) {
	base := d.base()
	out := []Entry{{Name: base, Dir: true}}
	var limit DirLimit
	err := filepath.WalkDir(d.root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == d.root {
			return nil
		}
		if linkOrDevice(p, de.Type()) {
			return nil
		}
		rel, _ := filepath.Rel(d.root, p)
		name := base + "/" + filepath.ToSlash(rel)
		if Ignored(name) {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		var size int64
		if !de.IsDir() {
			if info, err := de.Info(); err == nil {
				size = info.Size()
			}
		}
		out = append(out, Entry{Name: name, Size: size, Dir: de.IsDir()})
		if limit.Over(de.Name()) {
			return errTooBig
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *dirSource) local(name string) (string, bool) {
	rel, ok := relUnder(name, d.base())
	if !ok {
		return "", false
	}
	if rel == "" {
		return d.root, true
	}
	if _, err := SafeJoin(d.root, rel); err != nil {
		return "", false
	}
	p := d.root
	for _, part := range strings.Split(rel, "/") {
		p = filepath.Join(p, part)
		if st, err := os.Lstat(p); err != nil || linkOrDevice(p, st.Mode().Type()) {
			return "", false
		}
	}
	return p, true
}

func (d *dirSource) ReadFiles(want []string, maxSize int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, n := range want {
		p, ok := d.local(n)
		if !ok {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || st.Size() > maxSize {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		out[n] = b
	}
	return out, nil
}

func (d *dirSource) Extract(prefix, dst string) error {
	if prefix == "" {
		// Everything means the folder itself, including its name, just
		// like the entry names returned by Entries.
		return copyTree(d.root, filepath.Join(dst, d.base()))
	}
	src, ok := d.local(prefix)
	if !ok {
		return os.ErrNotExist
	}
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeFile(dst, "", st.Mode(), f)
	}
	return copyTree(src, dst)
}

// copyTree copies a folder recursively, without links and OS junk.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if linkOrDevice(p, de.Type()) {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		if Ignored(filepath.ToSlash(rel)) {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		to := filepath.Join(dst, rel)
		if de.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		info, err := de.Info()
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeFile(to, "", info.Mode(), f)
	})
}

// CopyFile copies a single file (used for jars and resource packs that are
// installed as they are).
func CopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, counted{in}); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ---------- single mod files ----------

// fileSource is a mod that is one file, like a .pak or a .dll. Its only
// entry is the file name.
type fileSource struct {
	path string
	size int64
}

func (f *fileSource) Path() string { return f.path }
func (f *fileSource) Kind() string { return "file" }
func (f *fileSource) Close() error { return nil }

func (f *fileSource) name() string { return filepath.Base(f.path) }

func (f *fileSource) Entries() ([]Entry, error) {
	return []Entry{{Name: f.name(), Size: f.size}}, nil
}

func (f *fileSource) ReadFiles(want []string, maxSize int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, n := range want {
		if n != f.name() || f.size > maxSize {
			continue
		}
		b, err := os.ReadFile(f.path)
		if err != nil {
			return nil, err
		}
		out[n] = b
	}
	return out, nil
}

func (f *fileSource) Extract(prefix, dst string) error {
	if prefix == "" {
		dst = filepath.Join(dst, f.name())
	} else if prefix != f.name() {
		return os.ErrNotExist
	}
	in, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFile(dst, "", 0o644, in)
}
