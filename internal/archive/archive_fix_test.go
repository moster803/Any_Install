package archive

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwaples/rardecode/v2"
)

// ---------- helpers ----------

func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// file writes a file into a new folder and returns its path.
func file(t *testing.T, name string, content []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// open opens an archive that has to be fine. It is closed after the test.
func open(t *testing.T, p string) *packed {
	t.Helper()
	src, err := Open(p)
	if err != nil {
		t.Fatalf("Open(%s): %v", filepath.Base(p), err)
	}
	t.Cleanup(func() { src.Close() })
	return src.(*packed)
}

// failure opens an archive, lists and unpacks it, and returns the first
// error. After an error in between, the next steps must fail as well.
func failure(t *testing.T, p string) error {
	t.Helper()
	src, err := Open(p)
	if err != nil {
		return err
	}
	defer src.Close()
	_, listErr := src.Entries()
	err = src.Extract("", t.TempDir())
	if listErr != nil {
		if err == nil {
			t.Errorf("%s: Entries reports %q, but Extract nothing", filepath.Base(p), listErr)
		}
		return listErr
	}
	return err
}

// soon fails the test if f takes unusually long.
func soon(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: still busy after 20 seconds", what)
	}
}

func list(t *testing.T, src Source) string {
	t.Helper()
	ents, err := src.Entries()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(names(ents), ",")
}

// tree returns the files below dir with their content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		if !de.Type().IsRegular() {
			t.Errorf("%s is not a normal file", p)
			return nil
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func unpacked(t *testing.T, src Source, prefix string) map[string]string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	if err := src.Extract(prefix, out); err != nil {
		t.Fatalf("Extract(%q): %v", prefix, err)
	}
	return tree(t, out)
}

func same(t *testing.T, got, want map[string]string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("files:\n got %q\nwant %q", got, want)
	}
}

type item struct {
	name, content string
	change        func(*zip.FileHeader)
}

// zipOf makes a zip with exactly the given names, without the help of the
// zip package that would fix them.
func zipOf(t *testing.T, items ...item) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, it := range items {
		n := uint64(len(it.content))
		h := &zip.FileHeader{Name: it.name, CRC32: crc32.ChecksumIEEE([]byte(it.content)),
			CompressedSize64: n, UncompressedSize64: n}
		if it.change != nil {
			it.change(h)
		}
		w, err := zw.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, it.content)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// windowsRules switches the rules for names on Windows on or off.
func windowsRules(t *testing.T, on bool) {
	old := onWindows
	onWindows = on
	t.Cleanup(func() { onWindows = old })
}

// ---------- what a file really is (28, 112) ----------

// A download that is not what its name says must give an error at once. A
// renamed zip or a web page called .rar once kept the program busy forever.
func TestFilesThatAreNoArchive(t *testing.T) {
	random := make([]byte, 1<<20)
	rand.New(rand.NewSource(1)).Read(random)
	random[0] = 0xff
	html := []byte("<!DOCTYPE html><html><body>Please log in to download this file</body></html>")
	cases := map[string]struct {
		content []byte
		want    error
	}{
		"page":        {html, ErrWrongType},
		"random":      {random, ErrWrongType},
		"text":        {[]byte("R"), ErrWrongType},
		"nearly rar":  {[]byte("Rar!\x1a something else that goes on and on"), ErrWrongType},
		"empty":       {nil, ErrDamaged},
		"zeros":       {make([]byte, 3<<20), ErrDamaged},
		"program":     {append([]byte("MZ"), random...), ErrWrongType},
		"only rar id": {[]byte("Rar!\x1a\x07\x01\x00"), ErrDamaged},
		"rar + junk":  {append([]byte("Rar!\x1a\x07\x01\x00"), random...), ErrDamaged},
		"rar 3 + junk": {append([]byte("Rar!\x1a\x07\x00"), random...),
			ErrDamaged},
		"only 7z id": {[]byte("7z\xbc\xaf\x27\x1c"), ErrDamaged},
		"7z + junk":  {append([]byte("7z\xbc\xaf\x27\x1c"), random...), ErrDamaged},
		"zip + junk": {append([]byte("PK\x03\x04"), random...), ErrDamaged},
	}
	for name, c := range cases {
		for _, ext := range []string{".rar", ".7z", ".zip"} {
			p := file(t, "mod"+ext, c.content)
			soon(t, name+ext, func() {
				if err := failure(t, p); !errors.Is(err, c.want) {
					t.Errorf("%s as %s: %v, want %v", name, ext, err, c.want)
				}
			})
		}
	}
	for _, ext := range []string{".jar", ".mrpack"} {
		if err := failure(t, file(t, "mod"+ext, html)); !errors.Is(err, ErrWrongType) {
			t.Errorf("page as %s: %v", ext, err)
		}
	}
}

func TestHugeEmptyDownload(t *testing.T) {
	for _, ext := range []string{".rar", ".7z", ".zip"} {
		p := file(t, "mod"+ext, nil)
		if err := os.Truncate(p, 100<<20); err != nil {
			t.Fatal(err)
		}
		soon(t, ext, func() {
			if err := failure(t, p); !errors.Is(err, ErrDamaged) {
				t.Errorf("%s: %v, want ErrDamaged", ext, err)
			}
		})
	}
}

// The start of a real archive, like after an interrupted download, for every
// possible length.
func TestCutOffArchives(t *testing.T) {
	zipped := zipOf(t, item{name: "Mod/ModInfo.xml", content: "<xml/>"}, item{name: "Mod/b.txt", content: "b"})
	for name, content := range map[string][]byte{
		"a.rar": sample(t, "rar5-dups.rar"), "b.rar": sample(t, "rar3-solid.rar"),
		"c.7z": sample(t, "backpack.7z"), "d.zip": zipped,
	} {
		p := filepath.Join(t.TempDir(), name)
		soon(t, name, func() {
			silent := 0
			for n := range content {
				if err := os.WriteFile(p, content[:n], 0o644); err != nil {
					t.Error(err)
					return
				}
				err := failure(t, p)
				if err == nil {
					silent++
				} else if !errors.Is(err, ErrDamaged) && n >= 8 { // too short to say what it is
					t.Errorf("%s, first %d bytes: %v, want ErrDamaged", name, n, err)
				}
			}
			// The old rar format has no reliable mark at its end. Cut off
			// exactly between two of its parts (after the header, each of
			// the two files), it is an archive with less files.
			if name != "b.rar" && silent > 0 || silent > 3 {
				t.Errorf("%s: %d cuts not noticed", name, silent)
			}
		})
	}
}

// Many downloads only have the wrong ending. They are opened as what they
// are.
func TestWrongExtension(t *testing.T) {
	zipped := zipOf(t, item{name: "Mod/ModInfo.xml", content: "<xml/>"})
	for _, c := range []struct {
		name    string
		content []byte
		kind    string // must not say "zip" unless a game could use the file as it is
		entries string
	}{
		{"mod.rar", zipped, "rar", "Mod/,Mod/ModInfo.xml"},
		{"mod.7z", zipped, "7z", "Mod/,Mod/ModInfo.xml"},
		{"mod.zip", zipped, "zip", "Mod/,Mod/ModInfo.xml"},
		{"mod.jar", zipped, "jar", "Mod/,Mod/ModInfo.xml"},
		{"MOD.RAR", sample(t, "backpack.7z"), "7z", "Config/,Config/items.xml,ModInfo.xml"},
		{"mod.zip", sample(t, "backpack.7z"), "7z", "Config/,Config/items.xml,ModInfo.xml"},
		{"mod.zip", sample(t, "rar5-solid.rar"), "rar", "stest1.txt,stest2.txt"},
		{"mod.7z", sample(t, "rar3-solid.rar"), "rar", "stest1.txt,stest2.txt"},
	} {
		src := open(t, file(t, c.name, c.content))
		if src.Kind() != c.kind || list(t, src) != c.entries {
			t.Errorf("%s: kind %s, entries %s, want %s, %s", c.name, src.Kind(), list(t, src), c.kind, c.entries)
		}
		if got := unpacked(t, src, ""); len(got) == 0 {
			t.Errorf("%s: nothing unpacked", c.name)
		}
	}
	// A jar with a start script in front is still a jar.
	open(t, file(t, "mod.jar", append([]byte("#!/bin/sh\nexec java -jar \"$0\"\n"), zipped...)))
}

// ---------- names (30, 42) ----------

func unicodePath(stored, real string) func(*zip.FileHeader) {
	return func(h *zip.FileHeader) {
		x := []byte{0x75, 0x70, byte(5 + len(real)), 0, 1}
		x = binary.LittleEndian.AppendUint32(x, crc32.ChecksumIEEE([]byte(stored)))
		h.Extra = append([]byte{0xfe, 0xca, 1, 0, 'x'}, append(x, real...)...)
	}
}

func TestUmlautsInZips(t *testing.T) {
	const old = "Gr\x94\xe1ere Stapel/" // "Größere Stapel" in code page 850 and 437
	src := open(t, file(t, "mod.zip", zipOf(t,
		item{name: old + "ModInfo.xml", content: "1"},
		item{name: old + "\x84.png", content: "2"},
		item{name: old + "\x94.png", content: "3"},
		item{name: old + "\x8e\x99\x9a\x81.txt", content: "4"},
		item{name: "Übung/schön.txt", content: "5"}, // UTF-8, but not marked as such
		item{name: "caf\x82.txt", content: "6", change: unicodePath("caf\x82.txt", "Café Ω.txt")},
		item{name: "d\x82j\x85.txt", content: "7", change: unicodePath("another name", "wrong.txt")},
	)))
	want := map[string]string{
		"Größere Stapel/ModInfo.xml": "1",
		"Größere Stapel/ä.png":       "2",
		"Größere Stapel/ö.png":       "3",
		"Größere Stapel/ÄÖÜü.txt":    "4",
		"Übung/schön.txt":            "5",
		"Café Ω.txt":                 "6",
		"déjà.txt":                   "7",
	}
	same(t, unpacked(t, src, ""), want)
	// The name has to be found again with what Entries returned.
	if got := unpacked(t, src, "Größere Stapel"); len(got) != 4 {
		t.Errorf("files of the mod: %q", got)
	}
	data, err := src.ReadFiles([]string{"Größere Stapel/ModInfo.xml"}, 100)
	if err != nil || string(data["Größere Stapel/ModInfo.xml"]) != "1" {
		t.Errorf("ReadFiles = %q, %v", data, err)
	}
	if n := len(cp850Runes); n != 128 {
		t.Errorf("the table has %d characters", n)
	}
}

func TestNamesForWindows(t *testing.T) {
	for in, want := range map[string]string{
		"Mod/What?.xml":          "Mod/What_.xml",
		`a<b>c:d"e|f*g`:          "a_b_c_d_e_f_g",
		"Mod/tab\there":          "Mod/tab_here",
		"Mod. /x...":             "Mod__/x___",
		"NUL":                    "_NUL",
		"Mod/con.txt/aux":        "Mod/_con.txt/_aux",
		"com1.tar.gz":            "_com1.tar.gz",
		"LPT² .x":                "_LPT² .x",
		"nul .txt":               "_nul .txt",
		"CONIN$":                 "_CONIN$",
		"Console/Auxiliary/com0": "Console/Auxiliary/_com0",
		"company/Größe.xml":      "company/Größe.xml",
		".hidden/a.b":            ".hidden/a.b",
	} {
		got := windowsName(in)
		if got != want {
			t.Errorf("windowsName(%q) = %q, want %q", in, got, want)
		}
		if !filepath.IsLocal(filepath.FromSlash(got)) {
			t.Errorf("%q is still not a normal name", got)
		}
	}

	windowsRules(t, true)
	src := open(t, file(t, "mod.zip", zipOf(t,
		item{name: "Mod/ModInfo.xml", content: "1"},
		item{name: "Mod/What?.xml", content: "2"},
		item{name: "Mod/note:1.txt", content: "3"},
		item{name: "Mod/aux/NUL", content: "4"},
	)))
	same(t, unpacked(t, src, "Mod"), map[string]string{
		"ModInfo.xml": "1", "What_.xml": "2", "note_1.txt": "3", "_aux/_NUL": "4"})
	if got := list(t, src); !strings.Contains(got, "Mod/What_.xml") {
		t.Errorf("entries = %s", got)
	}

	// Two different files must not silently become one.
	p := file(t, "clash.zip", zipOf(t, item{name: "Mod/a?.txt", content: "1"}, item{name: "Mod/a*.txt", content: "2"}))
	if err := failure(t, p); !errors.Is(err, ErrUnsafe) {
		t.Errorf("clash: %v, want ErrUnsafe", err)
	}
}

func TestSafeJoinRefusesDevices(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has device names")
	}
	for _, n := range []string{"NUL", "a/con", "file.txt:stream"} {
		if p, err := SafeJoin(t.TempDir(), n); !errors.Is(err, ErrUnsafe) {
			t.Errorf("SafeJoin(%q) = %q, %v", n, p, err)
		}
	}
}

// ---------- damage (31) ----------

func TestBroken7zDoesNotEndTheProgram(t *testing.T) {
	for _, f := range []string{"broken-panic.7z", "broken-memory.7z"} {
		if err := failure(t, filepath.Join("testdata", f)); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v, want ErrDamaged", f, err)
		}
	}
}

// Whatever byte is wrong, there is an error or the right content, but never
// a crash or wrong files.
func TestOneWrongByte(t *testing.T) {
	for _, name := range []string{"backpack.7z", "rar5-dups.rar", "rar3-solid.rar"} {
		content := sample(t, name)
		want := unpacked(t, open(t, filepath.Join("testdata", name)), "")
		p := filepath.Join(t.TempDir(), name)
		soon(t, name, func() {
			for i := range content {
				b := bytes.Clone(content)
				b[i] ^= 0xff
				if err := os.WriteFile(p, b, 0o644); err != nil {
					t.Error(err)
					return
				}
				if failure(t, p) != nil {
					continue
				}
				if got := unpacked(t, open(t, p), ""); fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("%s, byte %d: no error, but other files", name, i)
				}
			}
		})
	}
}

func TestTidy(t *testing.T) {
	crash := func() (err error) {
		defer tidy(&err)
		var none []int
		return fmt.Errorf("%d", none[len(none)])
	}
	if err := crash(); !errors.Is(err, ErrDamaged) {
		t.Errorf("crash: %v", err)
	}
	full := &fs.PathError{Op: "write", Path: "x", Err: errors.New("disk full")}
	for _, c := range []struct{ in, want error }{
		{full, full},
		{zip.ErrChecksum, ErrDamaged},
		{io.ErrUnexpectedEOF, ErrDamaged},
		{zip.ErrAlgorithm, ErrMethod},
		{rardecode.ErrArchivedFileEncrypted, ErrEncrypted},
		{fmt.Errorf("x: %w", ErrUnsafe), ErrUnsafe},
	} {
		err := c.in
		if tidy(&err); !errors.Is(err, c.want) || c.in == full && errors.Is(err, ErrDamaged) {
			t.Errorf("tidy(%v) = %v, want %v", c.in, err, c.want)
		}
	}
}

// Half of the files is not success.
func TestDamageInTheMiddle(t *testing.T) {
	content := zipOf(t, item{name: "Mod/ModInfo.xml", content: "<xml/>"}, item{name: "Mod/b.txt", content: "bbbbbb"})
	content = bytes.Replace(content, []byte("bbbbbb"), []byte("bbXbbb"), 1)
	src := open(t, file(t, "mod.zip", content))
	if err := src.Extract("Mod", t.TempDir()); !errors.Is(err, ErrDamaged) {
		t.Errorf("Extract: %v, want ErrDamaged", err)
	}
	data, err := src.ReadFiles([]string{"Mod/ModInfo.xml", "Mod/b.txt"}, 100)
	if !errors.Is(err, ErrDamaged) || len(data) != 1 {
		t.Errorf("ReadFiles = %q, %v", data, err)
	}
}

// ---------- passwords (32) ----------

func TestPasswordIsReportedByEntries(t *testing.T) {
	for _, f := range []string{"enc.7z", "enc-list.7z", "rar5-psw.rar", "rar3-hpsw.rar"} {
		if err := failure(t, filepath.Join("testdata", f)); !errors.Is(err, ErrEncrypted) {
			t.Errorf("%s: %v, want ErrEncrypted", f, err)
		}
	}
	p := file(t, "mod.zip", zipOf(t,
		item{name: "Mod/readme.txt", content: "the password is on the web page"},
		item{name: "Mod/ModInfo.xml", content: "????????????", change: func(h *zip.FileHeader) { h.Flags |= 1 }}))
	if err := failure(t, p); !errors.Is(err, ErrEncrypted) {
		t.Errorf("zip: %v, want ErrEncrypted", err)
	}
}

// ---------- speed (34) ----------

// watch notes which members get unpacked.
func watch(p *packed) *[]string {
	var opened []string
	next := p.openAt
	p.openAt = func(i int) (io.ReadCloser, error) {
		opened = append(opened, p.members[i].name)
		return next(i)
	}
	return &opened
}

// In a solid archive everything before a file has to be unpacked, so one
// pass has to be enough, in the order of the archive.
func TestOnlyWhatIsNeededIsUnpacked(t *testing.T) {
	p := file(t, "mod.zip", zipOf(t,
		item{name: "A/1", content: "1"}, item{name: "B/2", content: "2"}, item{name: "A/3", content: "3"},
		item{name: "B/4", content: "4"}, item{name: "C/big", content: strings.Repeat("x", 500)}))
	src := open(t, p)
	opened := watch(src)
	data, err := src.ReadFiles([]string{"B/4", "missing", "C/big", "A/1"}, 100)
	if err != nil || len(data) != 2 || string(data["B/4"]) != "4" {
		t.Errorf("ReadFiles = %q, %v", data, err)
	}
	if got := fmt.Sprint(*opened); got != "[A/1 B/4]" {
		t.Errorf("opened for ReadFiles: %s", got)
	}
	*opened = nil
	same(t, unpacked(t, src, "A"), map[string]string{"1": "1", "3": "3"})
	if got := fmt.Sprint(*opened); got != "[A/1 A/3]" {
		t.Errorf("opened for Extract: %s", got)
	}
}

func TestSolidRarGoesOn(t *testing.T) {
	for _, name := range []string{"rar3-solid.rar", "rar5-solid.rar"} {
		p := filepath.Join("testdata", name)
		files, err := rardecode.List(p)
		if err != nil {
			t.Fatal(err)
		}
		s := &solidRar{path: p, files: files}
		read := func(i int) string {
			r, err := s.open(i)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		first := read(0)
		rc := s.rc
		second := read(1)
		if s.rc != rc {
			t.Errorf("%s: started again for the second file", name)
		}
		if read(0) != first || read(1) != second || len(first) != 2048 || len(second) != 2048 {
			t.Errorf("%s: other content after going back", name)
		}
		if err := s.close(); err != nil {
			t.Error(err)
		}
	}
}

// ---------- rare contents (37, 38, 39) ----------

func TestFoldersStoredLikeFiles(t *testing.T) {
	src := open(t, file(t, "mod.zip", zipOf(t,
		item{name: `Mod\`}, item{name: `Mod\Config\`}, item{name: "Mod/Assets"},
		item{name: `Mod\Config\a.xml`, content: "a"},
		item{name: "Mod/Assets/b.png", content: "b"},
		item{name: "Mod/empty.txt"})))
	if got := list(t, src); got != "Mod/,Mod/Assets/,Mod/Assets/b.png,Mod/Config/,Mod/Config/a.xml,Mod/empty.txt" {
		t.Errorf("entries = %s", got)
	}
	same(t, unpacked(t, src, "Mod"), map[string]string{"Config/a.xml": "a", "Assets/b.png": "b", "empty.txt": ""})
}

func TestUnknownMethodIsReportedByEntries(t *testing.T) {
	p := file(t, "mod.zip", zipOf(t,
		item{name: "Mod/ModInfo.xml", content: "<xml/>"},
		item{name: "Mod/a.bin", content: "?", change: func(h *zip.FileHeader) { h.Method = 14 }})) // LZMA
	if err := failure(t, p); !errors.Is(err, ErrMethod) {
		t.Errorf("got %v, want ErrMethod", err)
	}
}

func TestLinksInArchives(t *testing.T) {
	outside := t.TempDir()
	link := func(h *zip.FileHeader) { h.SetMode(fs.ModeSymlink | 0o777) }
	src := open(t, file(t, "mod.zip", zipOf(t,
		item{name: "Mod/ModInfo.xml", content: "1"},
		item{name: "Mod/pipe", change: func(h *zip.FileHeader) { h.SetMode(fs.ModeNamedPipe | 0o644) }},
		item{name: "Mod/out", content: filepath.ToSlash(outside), change: link},
		item{name: "Mod/out/evil.txt", content: "2"})))
	same(t, unpacked(t, src, ""), map[string]string{"Mod/ModInfo.xml": "1", "Mod/out/evil.txt": "2"})
	if got := tree(t, outside); len(got) != 0 {
		t.Errorf("written through a link: %q", got)
	}
	// Links and junctions of Windows.
	src = open(t, filepath.Join("testdata", "rar5-symlink-win.rar"))
	if got := unpacked(t, src, ""); len(got) != 1 || got["content/file.txt"] == "" {
		t.Errorf("rar: %q", got)
	}
}

func TestFolderSpelledInTwoWays(t *testing.T) {
	content := zipOf(t,
		item{name: "MyMod/ModInfo.xml", content: "1"},
		item{name: "mymod/Config/items.xml", content: "2"},
		item{name: "MYMOD/config/blocks.xml", content: "3"},
		item{name: "mymod/Empty/"})
	src := open(t, file(t, "mod.zip", content))
	if got := list(t, src); got != "MyMod/,MyMod/Config/,MyMod/Config/blocks.xml,MyMod/Config/items.xml,MyMod/Empty/,MyMod/ModInfo.xml" {
		t.Errorf("entries = %s", got)
	}
	same(t, unpacked(t, src, "MyMod"), map[string]string{
		"ModInfo.xml": "1", "Config/items.xml": "2", "Config/blocks.xml": "3"})
	// Java programs do tell the spellings apart.
	if got := list(t, open(t, file(t, "mod.jar", content))); !strings.Contains(got, "mymod/Config/items.xml") {
		t.Errorf("jar: %s", got)
	}
}

func TestFilesThatDifferOnlyInCase(t *testing.T) {
	windowsRules(t, true)
	src := open(t, file(t, "mod.zip", zipOf(t,
		item{name: "Mod/readme.txt", content: "old and longer"}, item{name: "Mod/README.TXT", content: "new"})))
	got := unpacked(t, src, "Mod")
	if runtime.GOOS == "windows" && (len(got) != 1 || got["readme.txt"] != "new") {
		t.Errorf("files: %q, want only the last one", got)
	}
}

func TestRarReferences(t *testing.T) {
	for name, count := range map[string]int{"rar5-dups.rar": 9, "rar5-hlink.rar": 3} {
		src := open(t, filepath.Join("testdata", name))
		got := unpacked(t, src, "")
		if len(got) != count {
			t.Errorf("%s: %d files, want %d", name, len(got), count)
		}
		var all []string
		for f, content := range got {
			all = append(all, f)
			if len(content) != 2048 || content != got["stest1.txt"] {
				t.Errorf("%s: %s has %d bytes", name, f, len(content))
			}
		}
		// One reference alone, without the file it stands for.
		slices.Sort(all)
		last := all[len(all)-1]
		one := filepath.Join(t.TempDir(), path.Base(last))
		if err := src.Extract(last, one); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(one); string(b) != got["stest1.txt"] {
			t.Errorf("%s: %s alone has %d bytes", name, last, len(b))
		}
		data, err := src.ReadFiles([]string{last}, 4096)
		if err != nil || string(data[last]) != got["stest1.txt"] {
			t.Errorf("%s: ReadFiles(%s) = %d bytes, %v", name, last, len(data[last]), err)
		}
	}
}

// A reference may even have the name of the file it stands for.
func TestReferenceToItself(t *testing.T) {
	windowsRules(t, true)
	p := &packed{members: []member{{name: "a", size: 4}, {name: "a", size: 4}, {name: "b/c", size: 4}}}
	p.openAt = func(int) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("text")), nil }
	same(t, unpacked(t, p, ""), map[string]string{"a": "text", "b/c": "text"})
}

// ---------- split archives (40) ----------

func TestSplitArchives(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, content []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	multi := func(p string) {
		t.Helper()
		if err := failure(t, p); !errors.Is(err, ErrMultiPart) {
			t.Errorf("%s: %v, want ErrMultiPart", filepath.Base(p), err)
		}
	}

	// rar: the first part works if the others are there.
	one := put("Mod.part1.rar", sample(t, "vol.part1.rar"))
	multi(one)
	two := put("Mod.part2.rar", sample(t, "vol.part2.rar"))
	multi(two)
	if got := unpacked(t, open(t, one), "Vol"); len(got["big.bin"]) != 5000 || got["last.txt"] != "last" {
		t.Errorf("rar parts: %d files", len(got))
	}
	// The old format: a volume, but not the first one.
	multi(put("Old.part2.rar", []byte("Rar!\x1a\x07\x00\xf1\xfb\x73\x01\x00\x0d\x00\x00\x00\x00\x00\x00\x00")))

	// 7z
	whole := sample(t, "backpack.7z")
	one = put("Pack.7z.001", whole[:100])
	multi(one)
	put("Pack.7z.002", whole[100:200])
	multi(one)
	put("Pack.7z.003", whole[200:])
	same(t, unpacked(t, open(t, one), ""), unpacked(t, open(t, filepath.Join("testdata", "backpack.7z")), ""))
	multi(filepath.Join(dir, "Pack.7z.002"))

	// zip
	zipped := zipOf(t, item{name: "Mod/ModInfo.xml", content: "<xml/>"}, item{name: "Mod/b", content: strings.Repeat("b", 999)})
	multi(put("Split.zip.001", zipped[:300]))
	multi(put("Split.zip", zipped[300:])) // the last part of .z01 and .zip
	put("Other.z01", zipped[:300])
	multi(put("Other.zip", zipped))
	multi(filepath.Join(dir, "Other.z01"))
	multi(put("Mod.r00", []byte("Rar!")))

	for name, want := range map[string]bool{
		"a.7z.001": true, "A.ZIP.001": true, "a.7z.002": false, "a.001": false, "a.r00": false, "a.z01": false,
	} {
		if SupportedExt(name) != want {
			t.Errorf("SupportedExt(%q) = %v", name, !want)
		}
	}
}

// ---------- the rest ----------

func TestUnknownPrefix(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Mod")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join("testdata", "backpack.7z"), filepath.Join("testdata", "rar5-solid.rar"),
		file(t, "mod.zip", zipOf(t, item{name: "Mod/a", content: "a"}))} {
		src, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := src.Extract("Other", t.TempDir()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v, want ErrNotExist", filepath.Base(p), err)
		}
		src.Close()
	}
}

// Links in a mod folder may lead anywhere on the computer.
func TestLinksInFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need special rights on Windows")
	}
	secret := filepath.Join(t.TempDir(), "secret")
	os.MkdirAll(secret, 0o755)
	os.WriteFile(filepath.Join(secret, "key"), []byte("x"), 0o644)
	dir := filepath.Join(t.TempDir(), "Mod")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "ModInfo.xml"), []byte("1"), 0o644)
	for name, to := range map[string]string{"folder": secret, "file": filepath.Join(secret, "key")} {
		if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	src, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := list(t, src); got != "Mod/,Mod/ModInfo.xml" {
		t.Errorf("entries = %s", got)
	}
	same(t, unpacked(t, src, "Mod"), map[string]string{"ModInfo.xml": "1"})
	data, err := src.ReadFiles([]string{"Mod/file", "Mod/folder/key"}, 100)
	if err != nil || len(data) != 0 {
		t.Errorf("ReadFiles = %q, %v", data, err)
	}
	for _, prefix := range []string{"Mod/file", "Mod/folder", "Mod/folder/key"} {
		if err := src.Extract(prefix, filepath.Join(t.TempDir(), "out")); err == nil {
			t.Errorf("Extract(%q) followed a link", prefix)
		}
	}
}

// Windows does not delete a file that is still open somewhere, and the
// program moves used downloads away.
func TestNothingStaysOpen(t *testing.T) {
	samples, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range samples {
		if !SupportedExt(s.Name()) {
			continue
		}
		content := sample(t, s.Name())
		for _, name := range []string{s.Name(), "wrong name.zip", "wrong name.rar", "wrong name.7z"} {
			p := file(t, name, content)
			if src, err := Open(p); err == nil {
				src.Entries()
				src.ReadFiles([]string{"stest1.txt", "ModInfo.xml"}, 4096)
				src.Extract("", t.TempDir())
				if err := src.Close(); err != nil {
					t.Errorf("%s: Close: %v", name, err)
				}
			}
			// Linux would delete it anyway, but tells what is open.
			fds, _ := filepath.Glob("/proc/self/fd/*")
			for _, fd := range fds {
				if to, _ := os.Readlink(fd); to == p {
					t.Errorf("%s as %s is still open", s.Name(), name)
				}
			}
			if err := os.Remove(p); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

func TestTrimExt(t *testing.T) {
	for in, want := range map[string]string{"Mod.7z.001": "Mod", "Mod.zip": "Mod", "Mod 1.2.zip": "Mod 1.2", "Mod.001": "Mod", "Mod": "Mod"} {
		if got := TrimExt(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
