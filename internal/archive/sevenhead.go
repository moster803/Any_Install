package archive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/bodgit/sevenzip"
)

// joined reads several pieces of files as if they were one file.
type joined []*io.SectionReader

func (j joined) size() (n int64) {
	for _, s := range j {
		n += s.Size()
	}
	return n
}

func (j joined) ReadAt(b []byte, off int64) (int, error) {
	n := 0
	for _, s := range j {
		if off >= s.Size() {
			off -= s.Size()
			continue
		}
		k, err := s.ReadAt(b[n:], off)
		n += k
		if n == len(b) {
			return n, nil
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return n, err
		}
		off = 0
	}
	return n, io.EOF
}

// openParts opens a file, and if it is the first part of a split archive
// (.001) all the others with it.
func openParts(p string, split bool) (io.ReaderAt, int64, func() error, error) {
	var parts joined
	var files []*os.File
	closeAll := func() error {
		var errs []error
		for _, f := range files {
			errs = append(errs, f.Close())
		}
		return errors.Join(errs...)
	}
	for n := 1; n == 1 || split; n++ {
		name := p
		if n > 1 {
			name = fmt.Sprintf("%s%03d", strings.TrimSuffix(p, "001"), n)
		}
		f, err := os.Open(name)
		if n > 1 && errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			closeAll()
			return nil, 0, nil, err
		}
		files = append(files, f)
		st, err := f.Stat()
		if err != nil {
			closeAll()
			return nil, 0, nil, err
		}
		parts = append(parts, io.NewSectionReader(f, 0, st.Size()))
	}
	return parts, parts.size(), closeAll, nil
}

// maxHeader7z is far more than the list of files of any mod needs.
const maxHeader7z = 256 << 20

// check7z makes sure that the list of files at the end of a 7z archive is
// intact before the library reads it. The library reserves memory for the
// numbers it finds there before it looks at the checksum. After a single
// damaged byte that can be more than the computer has, which ends the whole
// program and cannot be caught.
//
// The archive begins with a 32 byte header that says where the list is.
func check7z(r io.ReaderAt, size int64) error {
	const start = 32
	head := make([]byte, start)
	if _, err := r.ReadAt(head, 0); err != nil {
		return err
	}
	le := binary.LittleEndian
	off, n, sum := le.Uint64(head[12:]), le.Uint64(head[20:]), le.Uint32(head[28:])
	rest := uint64(size - start)
	switch {
	case crc32.ChecksumIEEE(head[12:]) != le.Uint32(head[8:]):
		return fmt.Errorf("%w: wrong checksum of the 7z header", ErrDamaged)
	case off > rest || n > rest-off || n > maxHeader7z:
		return fmt.Errorf("%w: the 7z file is too short", ErrDamaged)
	case n == 0:
		return nil // no files at all
	}
	list := make([]byte, n)
	if _, err := r.ReadAt(list, start+int64(off)); err != nil {
		return err
	}
	if crc32.ChecksumIEEE(list) != sum {
		return fmt.Errorf("%w: wrong checksum of the 7z file list", ErrDamaged)
	}
	const packedList = 0x17
	if list[0] != packedList {
		return nil
	}

	// The list is packed itself, and what was read so far only describes
	// where and how. This description has the form of a normal archive with
	// one file, so the library can unpack that "file" if it gets a small
	// list of its own around it: main streams, one file with the name "h".
	own := append([]byte{0x01, 0x04}, list[1:]...)
	own = append(own, 0x05, 1, 0x11, 5, 0, 'h', 0, 0, 0, 0, 0)
	le.PutUint64(head[12:], rest) // right behind the real end
	le.PutUint64(head[20:], uint64(len(own)))
	le.PutUint32(head[28:], crc32.ChecksumIEEE(own))
	le.PutUint32(head[8:], crc32.ChecksumIEEE(head[12:]))
	view := joined{
		io.NewSectionReader(bytes.NewReader(head), 0, start),
		io.NewSectionReader(r, start, size-start),
		io.NewSectionReader(bytes.NewReader(own), 0, int64(len(own))),
	}
	zr, err := sevenzip.NewReader(view, view.size())
	if err != nil {
		return err
	}
	if len(zr.File) != 1 || zr.File[0].UncompressedSize > maxHeader7z {
		return fmt.Errorf("%w: absurd size of the 7z file list", ErrDamaged)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	h := crc32.NewIEEE()
	if _, err := io.Copy(h, rc); err != nil {
		return err
	}
	if want := zr.File[0].CRC32; want != 0 && h.Sum32() != want {
		return fmt.Errorf("%w: wrong checksum of the 7z file list", ErrDamaged)
	}
	return nil
}
