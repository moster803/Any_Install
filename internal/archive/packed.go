package archive

import (
	"archive/zip"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/nwaples/rardecode/v2"
)

// ErrMethod is returned for archives that are fine, but packed with a
// method this program cannot read. 7-Zip can unpack them.
var ErrMethod = errors.New("archive uses an unsupported compression method")

// member is one entry of an archive, as listed by the library of its format.
type member struct {
	name string
	size int64 // unpacked, -1 if the archive does not tell
	dir  bool
	mode fs.FileMode
	crc  uint32 // checksum the library does not verify itself, 0 = none
	// data is the index of the member that holds the content. It is
	// another one if a rar archive stores identical files only once.
	data int
}

// packed is a zip, 7z or rar archive. The formats only differ in how the
// members are listed and opened.
type packed struct {
	path, kind string
	members    []member
	// err says why the archive cannot be used although it could be opened:
	// unsafe names or a password.
	err error
	// openAt opens the content of a member. It is fastest if it is called
	// in the order of the archive.
	openAt func(i int) (io.ReadCloser, error)
	closer func() error
}

func (p *packed) Path() string { return p.path }
func (p *packed) Kind() string { return p.kind }
func (p *packed) Close() error { return p.closer() }

// setMembers takes over the list of members and gives them their final
// names. All other methods use only these names. Members without a name
// are left out.
func (p *packed) setMembers(list []member) {
	// Jars are never unpacked, and Java does tell "a" and "A" apart.
	jar := p.kind == "jar" || p.kind == "mrpack"
	dirs := folders{}
	files := map[string]string{} // final name in lower case -> stored name
	for i := range list {
		m := &list[i]
		if m.name == "" {
			continue
		}
		name, ok := CleanName(m.name)
		if !ok {
			p.err = ErrUnsafe
			return
		}
		if name == "" || Ignored(name) || m.mode.Type()&^fs.ModeDir != 0 {
			m.name = "" // the root itself, junk, a link or a device
			continue
		}
		m.name = name
		if jar {
			continue
		}
		if onWindows {
			m.name = windowsName(name)
		}
		if m.dir {
			m.name = dirs.path(m.name)
			continue
		}
		m.name = path.Join(dirs.path(path.Dir(m.name)), path.Base(m.name))
		// Two files that only got the same name by windowsName: one of
		// them would be lost without a word.
		low := strings.ToLower(m.name)
		if other, ok := files[low]; ok && onWindows && !strings.EqualFold(other, name) {
			p.err = ErrUnsafe
			return
		}
		files[low] = name
	}
	for i := range list {
		// Some programs store folders like empty files.
		if m := &list[i]; m.size == 0 && m.name != "" && dirs[strings.ToLower(m.name)] == m.name {
			m.dir = true
		}
	}
	p.members = list
}

func (p *packed) Entries() ([]Entry, error) {
	if p.err != nil {
		return nil, p.err
	}
	out := make([]Entry, 0, len(p.members))
	for _, m := range p.members {
		if m.name != "" {
			out = append(out, Entry{Name: m.name, Size: max(m.size, 0), Dir: m.dir})
		}
	}
	return addImplicitDirs(out), nil
}

// ReadFiles reads all files in one pass, and nothing behind the last one.
func (p *packed) ReadFiles(names []string, maxSize int64) (out map[string][]byte, err error) {
	defer tidy(&err)
	if p.err != nil {
		return nil, p.err
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	out = map[string][]byte{}
	readers := map[int][]string{} // member with the content -> wanted names
	for _, m := range p.members {
		if want[m.name] && !m.dir && m.name != "" && m.size <= maxSize {
			readers[m.data] = append(readers[m.data], m.name)
		}
	}
	for i := range p.members {
		if len(readers[i]) == 0 {
			continue
		}
		b, err := p.read(i, maxSize)
		if err != nil {
			return out, err
		}
		if int64(len(b)) > maxSize {
			continue // the archive did not tell the size
		}
		for _, n := range readers[i] {
			out[n] = b
		}
	}
	return out, nil
}

func (p *packed) read(i int, maxSize int64) ([]byte, error) {
	r, err := p.open(i)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, maxSize+1))
}

// Extract unpacks in one pass, and nothing behind the last file it needs.
func (p *packed) Extract(prefix, dst string) (err error) {
	defer tidy(&err)
	if p.err != nil {
		return p.err
	}
	found := prefix == ""
	targets := map[int][]string{} // member with the content -> paths below dst
	for _, m := range p.members {
		rel, ok := relUnder(m.name, prefix)
		if m.name == "" || !ok {
			continue
		}
		found = true
		if m.dir {
			if err := makeDir(dst, rel); err != nil {
				return err
			}
			continue
		}
		targets[m.data] = append(targets[m.data], rel)
	}
	if !found {
		return fmt.Errorf("%s: %w", prefix, os.ErrNotExist)
	}
	for i, m := range p.members {
		for n, rel := range targets[i] {
			if first := targets[i][0]; n > 0 {
				if rel == first || onWindows && strings.EqualFold(rel, first) {
					continue // copying a file onto itself would empty it
				}
				// The same content once more, now from the disk.
				if err := copyWithin(dst, first, rel, m.mode); err != nil {
					return err
				}
				continue
			}
			r, err := p.open(i)
			if err != nil {
				return err
			}
			err = writeFile(dst, rel, m.mode, r)
			r.Close()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func copyWithin(dst, from, to string, mode fs.FileMode) error {
	src := dst
	if from != "" {
		var err error
		if src, err = SafeJoin(dst, from); err != nil {
			return err
		}
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFile(dst, to, mode, f)
}

// open opens the content of member i. Reading it to the end fails if it is
// not what the archive announced, which not every library checks.
func (p *packed) open(i int) (io.ReadCloser, error) {
	m := p.members[i]
	rc, err := p.openAt(i)
	if err != nil {
		return nil, err
	}
	r := &checkedReader{ReadCloser: rc, name: m.name, left: m.size, known: m.size >= 0, want: m.crc}
	if m.crc != 0 {
		r.crc = crc32.NewIEEE()
	}
	return r, nil
}

type checkedReader struct {
	io.ReadCloser
	name  string
	left  int64
	known bool
	crc   hash.Hash32
	want  uint32
}

func (r *checkedReader) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	r.left -= int64(n)
	if r.crc != nil {
		r.crc.Write(b[:n])
	}
	if r.known && r.left < 0 || errors.Is(err, io.EOF) && r.known && r.left > 0 {
		return n, fmt.Errorf("%w: %s has the wrong size", ErrDamaged, r.name)
	}
	if errors.Is(err, io.EOF) && r.crc != nil && r.crc.Sum32() != r.want {
		return n, fmt.Errorf("%w: wrong checksum in %s", ErrDamaged, r.name)
	}
	return n, err
}

// tidy is deferred around everything that uses the archive libraries. It
// turns a crash on a broken archive into an error, and tells the cause of
// other errors where it is known. Errors of the disk stay as they are.
func tidy(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%w: %v", ErrDamaged, r)
		return
	}
	e := *err
	if e == nil {
		return
	}
	for _, known := range []error{ErrUnsafe, ErrEncrypted, ErrDamaged, ErrWrongType, ErrMultiPart, ErrMethod, fs.ErrNotExist} {
		if errors.Is(e, known) {
			return
		}
	}
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	var errno syscall.Errno
	switch {
	case errors.As(e, &pathErr), errors.As(e, &linkErr), errors.As(e, &errno):
	case errors.Is(e, rardecode.ErrArchiveEncrypted), errors.Is(e, rardecode.ErrArchivedFileEncrypted):
		*err = ErrEncrypted
	case errors.Is(e, zip.ErrAlgorithm), errors.Is(e, rardecode.ErrUnsupportedDecoder),
		errors.Is(e, rardecode.ErrUnknownDecoder), errors.Is(e, rardecode.ErrDictionaryTooLarge),
		strings.Contains(e.Error(), "unsupported compression"): // 7z has no error value for it
		*err = fmt.Errorf("%w: %v", ErrMethod, e)
	default:
		*err = fmt.Errorf("%w: %v", ErrDamaged, e)
	}
}
