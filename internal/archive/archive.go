// Package archive gives read access to mod downloads: zip, 7z and rar
// archives, Minecraft jars and plain folders. All formats share one small
// interface, and every write path is checked so that no file can end up
// outside the destination folder.
package archive

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
)

// Entry is one file or folder inside a source. Name always uses "/" and
// never starts with "/" or contains "..".
type Entry struct {
	Name string
	Size int64
	Dir  bool
}

// Base returns the last element of the entry name.
func (e Entry) Base() string { return path.Base(e.Name) }

// Source is a downloaded mod: an archive or a folder.
type Source interface {
	// Path is the location on disk.
	Path() string
	// Kind is one of "zip", "7z", "rar", "jar", "mrpack", "dir" or "file".
	// "zip" and "jar" mean that the file is one and is also named like one,
	// so a game can use it without unpacking.
	Kind() string
	// Entries lists every file and folder (folders implied by file paths
	// are included).
	Entries() ([]Entry, error)
	// ReadFiles returns the content of the named files. Files bigger than
	// maxSize are skipped. Missing files are simply absent from the map.
	ReadFiles(names []string, maxSize int64) (map[string][]byte, error)
	// Extract writes every file below prefix ("" = everything) into dst,
	// with prefix removed from the path. If prefix names a single file,
	// that file is written to dst itself. A prefix that is not in the
	// source gives os.ErrNotExist.
	Extract(prefix, dst string) error
	Close() error
}

// ErrUnsafe is returned for archives with entries that try to escape the
// destination folder (absolute paths, "..", drive letters).
var ErrUnsafe = errors.New("archive contains unsafe paths")

// ErrEncrypted is returned for password protected archives.
var ErrEncrypted = errors.New("archive is password protected")

// ErrDamaged is returned for incomplete or broken archives.
var ErrDamaged = errors.New("archive is damaged")

// ErrWrongType is returned for files that are something else than their
// name says, like a web page saved as "mod.rar".
var ErrWrongType = errors.New("file is not the type its name says")

// ErrMultiPart is returned for a part of a split archive that cannot be
// read by itself, or whose other parts are missing.
var ErrMultiPart = errors.New("part of a multi-part archive")

// SupportedExt reports whether a file extension can be opened.
func SupportedExt(name string) bool {
	name = strings.ToLower(name)
	switch filepath.Ext(name) {
	case ".zip", ".7z", ".rar", ".jar", ".mrpack":
		return true
	case ".001":
		// The first part of an archive split with 7-Zip. The other parts
		// belong to it and are not listed.
		return strings.HasSuffix(name, ".7z.001") || strings.HasSuffix(name, ".zip.001")
	}
	return ModFileExt(name)
}

// TrimExt returns a file name without its extension; "Mod.7z.001" has two.
func TrimExt(name string) string {
	if ext := filepath.Ext(name); ext == ".001" && SupportedExt(name) {
		name = strings.TrimSuffix(name, ext)
	}
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// ModFileExt reports whether a file is a mod by itself, without an
// archive around it: Unreal Engine paks, plugin DLLs, truck simulator
// .scs files and Sims 4 packages and scripts.
func ModFileExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pak", ".utoc", ".ucas", ".dll", ".scs", ".package", ".ts4script":
		return true
	}
	return false
}

// partName matches the names of the parts of a split archive: Mod.part2.rar,
// Mod.r00, Mod.z01, Mod.7z.002. For .partN.rar the number is captured.
var partName = regexp.MustCompile(`(?i)\.(?:part0*(\d+)\.rar|[rsz]\d\d|(?:7z|zip|rar)\.\d{3})$`)

// Open opens a file or folder as a Source. What an archive is gets decided
// by its content, because downloads are often named wrongly.
func Open(p string) (Source, error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return &dirSource{root: p}, nil
	}
	name := strings.ToLower(filepath.Base(p))
	ext := filepath.Ext(name)
	switch {
	case ext == ".zip", ext == ".jar", ext == ".mrpack", ext == ".7z", ext == ".rar",
		strings.HasSuffix(name, ".7z.001"):
		return openArchive(p, ext, st)
	case partName.MatchString(name):
		return nil, ErrMultiPart
	case ModFileExt(p):
		return &fileSource{path: p, size: st.Size()}, nil
	}
	return nil, fmt.Errorf("unsupported file type %q", ext)
}

func openArchive(p, ext string, st fs.FileInfo) (_ Source, err error) {
	defer tidy(&err)
	// Reading from a pipe or a device could wait forever.
	if !st.Mode().IsRegular() && st.Mode()&fs.ModeIrregular == 0 {
		return nil, ErrWrongType
	}
	head, err := readHead(p)
	if err != nil {
		return nil, err
	}
	starts := func(magic string) bool { return strings.HasPrefix(string(head), magic) }
	onlyZip := ext == ".jar" || ext == ".mrpack"
	switch {
	case starts("PK\x03\x04"), starts("PK\x05\x06"), ext == ".zip" && starts("PK"):
		// Games can use a zip as it is only if it is also named like
		// one, so the kind follows the name: a zip named "Pack.rar" has
		// to be unpacked like a rar.
		return openZip(p, strings.TrimPrefix(ext, "."), true)
	case starts("7z\xbc\xaf\x27\x1c") && !onlyZip:
		return open7z(p)
	case starts("Rar!\x1a\x07") && !onlyZip:
		return openRar(p, st, head)
	case len(bytes.Trim(head, "\x00")) == 0:
		// Nothing or only zeros: a download that never finished.
		return nil, fmt.Errorf("%w: the file is empty", ErrDamaged)
	case ext == ".zip", onlyZip:
		// A zip may have something in front of it, like the start script
		// of a jar. Its table of contents is at the end.
		return openZip(p, strings.TrimPrefix(ext, "."), false)
	}
	return nil, ErrWrongType
}

// readHead returns the first bytes of a file, less if it is shorter.
func readHead(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 16)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return head[:n], nil
}

// CleanName normalises an entry name from an archive. It returns ok=false
// for names that are unsafe to extract.
func CleanName(name string) (string, bool) {
	n := strings.ReplaceAll(name, "\\", "/")
	if n == "" || strings.ContainsRune(n, 0) {
		return "", false
	}
	if strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') {
		return "", false
	}
	n = strings.TrimSuffix(n, "/")
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", false
		}
	}
	n = path.Clean(n)
	if n == "." || n == "" {
		return "", true // the archive root itself, harmless but no entry
	}
	if strings.HasPrefix(n, "../") || n == ".." {
		return "", false
	}
	return n, true
}

// Ignored reports whether an entry is OS junk that should never be
// installed or used for detection.
func Ignored(name string) bool {
	for _, part := range strings.Split(name, "/") {
		switch strings.ToLower(part) {
		case "__macosx", ".ds_store", "thumbs.db", "desktop.ini":
			return true
		}
	}
	return false
}

// SafeJoin joins an archive-relative name onto dst and makes sure the
// result stays inside dst.
func SafeJoin(dst, rel string) (string, error) {
	clean, ok := CleanName(rel)
	// On Windows IsLocal also refuses device names (NUL) and colons, which
	// would write into a hidden stream of another file.
	if !ok || clean == "" || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", ErrUnsafe
	}
	full := filepath.Join(dst, filepath.FromSlash(clean))
	r, err := filepath.Rel(dst, full)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", ErrUnsafe
	}
	return full, nil
}

// relUnder returns the part of name below prefix. ok is false if name is
// not below prefix.
func relUnder(name, prefix string) (string, bool) {
	if prefix == "" {
		return name, true
	}
	if name == prefix {
		return "", true
	}
	if strings.HasPrefix(name, prefix+"/") {
		return name[len(prefix)+1:], true
	}
	return "", false
}

// addImplicitDirs completes a list of entries with the parent folders of
// every entry, because many archives do not store folder entries.
func addImplicitDirs(entries []Entry) []Entry {
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		seen[e.Name] = true
	}
	out := entries
	for _, e := range entries {
		dir := path.Dir(e.Name)
		for dir != "." && dir != "/" && !seen[dir] {
			seen[dir] = true
			out = append(out, Entry{Name: dir, Dir: true})
			dir = path.Dir(dir)
		}
	}
	return out
}

// writeFile extracts one entry to disk below dst. An empty rel means the
// entry itself was requested, and it is written to dst directly.
func writeFile(dst, rel string, mode fs.FileMode, r io.Reader) error {
	full := dst
	if rel != "" {
		var err error
		if full, err = SafeJoin(dst, rel); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	// Start scripts of Linux mod loaders (start_game_bepinex.sh) often
	// lose their executable flag in zips made on Windows.
	if mode&0o111 != 0 || strings.EqualFold(filepath.Ext(full), ".sh") {
		perm = 0o755
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, counted{r}); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Unpacked counts the bytes written by Extract since the program was
// started, for a progress display.
var Unpacked atomic.Int64

type counted struct{ io.Reader }

func (c counted) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	Unpacked.Add(int64(n))
	return n, err
}

func makeDir(dst, rel string) error {
	if rel == "" {
		return os.MkdirAll(dst, 0o755)
	}
	full, err := SafeJoin(dst, rel)
	if err != nil {
		return err
	}
	return os.MkdirAll(full, 0o755)
}
