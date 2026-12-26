package server

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
)

// spyGame counts how often a download is really read.
type spyGame struct {
	games.Game
	n     int
	panic bool
}

func (g *spyGame) Analyze(src archive.Source, entries []archive.Entry) []games.Found {
	g.n++
	if g.panic {
		panic("runtime error: makeslice: len out of range")
	}
	return g.Game.Analyze(src, entries)
}

func sourceOf(t *testing.T, p string) source {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return source{path: p, info: info}
}

func TestPanicInALibraryIsABrokenDownload(t *testing.T) {
	s, _, env := testServer(t)
	p := filepath.Join(env["ANYINSTALL_DOWNLOADS"], "kaputt.zip")
	makeZip(t, p, time.Hour, map[string]string{"A/ModInfo.xml": info7d("A", "1")})
	g := &spyGame{Game: games.ByID("7dtd"), panic: true}
	if a := s.analyze(g, sourceOf(t, p)); a.err != "broken" || len(a.found) != 0 {
		t.Fatalf("%+v", a)
	}
	if _, err := s.findMod(g, p, "A", map[string]analysis{}); errorCode(err) != "broken" {
		t.Errorf("install: %v", err)
	}
	g.panic = false
	if a := s.analyze(g, sourceOf(t, p)); a.err != "" || len(a.found) != 1 {
		t.Errorf("the error was remembered: %+v", a)
	}
}

func TestDownloadsAreReadOnce(t *testing.T) {
	defer func(d time.Duration) { slowRead = d }(slowRead)
	slowRead = 0 // everything goes into the cache file
	s, _, env := testServer(t)
	p := filepath.Join(env["ANYINSTALL_DOWNLOADS"], "Mod.zip")
	makeZip(t, p, time.Hour, map[string]string{"A/ModInfo.xml": info7d("A", "1"), "A/a.dll": "MZ"})
	g := &spyGame{Game: games.ByID("7dtd")}
	want := s.analyze(g, sourceOf(t, p))
	if s.analyze(g, sourceOf(t, p)); g.n != 1 {
		t.Errorf("read %d times", g.n)
	}
	s.saveCache()

	again := New("test", s.DataDir, s.Download, nil)
	got := again.analyze(g, sourceOf(t, p))
	if g.n != 1 {
		t.Error("read again after a restart")
	}
	if !reflect.DeepEqual(got.found, want.found) || !reflect.DeepEqual(got.prints, want.prints) || !got.found[0].HasCode {
		t.Errorf("from the file: %+v\nwant %+v", got, want)
	}
	newer := New("test2", s.DataDir, s.Download, nil)
	if newer.analyze(g, sourceOf(t, p)); g.n != 2 {
		t.Error("another version of the program may see more in a download")
	}
	makeZip(t, p, time.Minute, map[string]string{"A/ModInfo.xml": info7d("A", "2")})
	if a := again.analyze(g, sourceOf(t, p)); g.n != 3 || a.found[0].Version != "2" {
		t.Errorf("a new file of the same name: %+v", a.found)
	}
	// A damaged file is no reason to stop.
	putFile(t, filepath.Join(s.DataDir, storedCacheName), "nonsense")
	New("test", s.DataDir, s.Download, nil)
}

// The cache file is written with gob, which skips fields that are not
// exported. Then a mod would look different after a restart.
func TestFoundCanBeStored(t *testing.T) {
	for _, x := range []any{games.Found{}, games.Note{}} {
		typ := reflect.TypeOf(x)
		for i := 0; i < typ.NumField(); i++ {
			if !typ.Field(i).IsExported() {
				t.Errorf("%s.%s is not exported and would be lost in the cache file", typ, typ.Field(i).Name)
			}
		}
	}
}

// solidSource is an archive in which reading a file is slow.
type solidSource struct {
	archive.Source
	reads int
	files map[string][]byte
	err   error
}

func (*solidSource) Kind() string { return "7z" }
func (x *solidSource) ReadFiles(names []string, maxSize int64) (map[string][]byte, error) {
	x.reads++
	out := map[string][]byte{}
	for _, n := range names {
		if b, ok := x.files[n]; ok && int64(len(b)) <= maxSize {
			out[n] = b
		}
	}
	return out, x.err
}

func TestSmallFilesAreSharedBetweenGames(t *testing.T) {
	src := &solidSource{files: map[string][]byte{"a.json": []byte("{}"), "big.dll": make([]byte, maxSmallFile+1)}}
	c := &cachedSource{Source: src, d: new(downloadCache).get("", "")}
	for i := 0; i < 3; i++ {
		if got, _ := c.ReadFiles([]string{"a.json"}, 100); string(got["a.json"]) != "{}" {
			t.Fatalf("got %v", got)
		}
	}
	if src.reads != 1 {
		t.Errorf("read %d times", src.reads)
	}
	if got, _ := c.ReadFiles([]string{"a.json"}, 1); len(got) != 0 {
		t.Error("the size limit has to hold for remembered files too")
	}
	c.ReadFiles([]string{"big.dll"}, 1<<30)
	if len(c.d.small) != 1 {
		t.Error("big files must not stay in memory")
	}
	src.err = archive.ErrEncrypted
	if _, err := c.ReadFiles([]string{"other"}, 100); !errors.Is(err, archive.ErrEncrypted) || c.readErr == nil {
		t.Error("the error is lost")
	}
}

func TestChangesInsideAFolderAreSeen(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	info := filepath.Join(dl, "Pack", "Mods", "ModX", "ModInfo.xml")
	putFile(t, filepath.Join(dl, "Pack", "Mods", "ModX", "x.txt"), "still unpacking")
	if mods := scanMods(t, s, base, "7dtd"); len(mods) != 0 {
		t.Fatalf("%+v", mods)
	}
	// The date of the folder Pack stays the same from here on.
	putFile(t, info, info7d("ModX", "1.0"))
	if mods := scanMods(t, s, base, "7dtd"); len(mods) != 1 || mods[0].Version != "1.0" {
		t.Fatalf("after unpacking: %+v", mods)
	}
	putFile(t, info, info7d("ModX", "2.0"))
	later := time.Now().Add(time.Second)
	os.Chtimes(info, later, later)
	if mods := scanMods(t, s, base, "7dtd"); len(mods) != 1 || mods[0].Version != "2.0" {
		t.Errorf("after unpacking a new version over it: %+v", mods)
	}
}

func TestDamagedFileInsideAZip(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	p := filepath.Join(dl, "Hud.zip")
	makeZip(t, p, time.Hour, map[string]string{"Hud/ModInfo.xml": info7d("Hud", "1.0")})
	b, _ := os.ReadFile(p)
	i := 30 + len("Hud/ModInfo.xml") + 5 // in the middle of the compressed data
	b[i] ^= 0xff
	b[i+1] ^= 0xff
	os.WriteFile(p, b, 0o644)
	var r struct{ Items, Others []itemView }
	call(t, s, "GET", base+"/api/scan?game=7dtd", nil, &r)
	if len(r.Items) != 0 || len(r.Others) != 1 || r.Others[0].Error != "broken" {
		t.Errorf("items %+v, others %+v", r.Items, r.Others)
	}
}
