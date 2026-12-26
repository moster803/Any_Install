package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moster803/Any_Install/internal/demo"
	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
)

type m map[string]any

// listed is one mod of a scan together with its download.
type listed struct {
	Path, File string
	modView
}

func scanMods(t *testing.T, s *Server, base, game string) []listed {
	t.Helper()
	var r struct{ Items []itemView }
	if code := call(t, s, "GET", base+"/api/scan?game="+game, nil, &r); code != http.StatusOK {
		t.Fatalf("scan: %d", code)
	}
	var out []listed
	for _, it := range r.Items {
		for _, x := range it.Mods {
			out = append(out, listed{it.Path, it.File, x})
		}
	}
	return out
}

type installResp struct {
	Error     string            `json:"error"`
	Detail    string            `json:"detail"`
	Params    map[string]string `json:"params"`
	Installed []installResult   `json:"installed"`
	Skipped   []skippedMod      `json:"skipped"`
}

func installMods(t *testing.T, s *Server, base, game string, mods ...listed) (int, installResp) {
	t.Helper()
	items := []m{}
	for _, x := range mods {
		items = append(items, m{"path": x.Path, "key": x.Key})
	}
	var r installResp
	code := call(t, s, "POST", base+"/api/install", m{"game": game, "items": items}, &r)
	return code, r
}

func ticked(mods []listed) (out []listed) {
	for _, x := range mods {
		if x.Checked {
			out = append(out, x)
		}
	}
	return out
}

func one(t *testing.T, mods []listed, file string) listed {
	t.Helper()
	for _, x := range mods {
		if x.File == file {
			return x
		}
	}
	t.Fatalf("%s is not listed: %+v", file, mods)
	return listed{}
}

func clearDownloads(t *testing.T, env map[string]string) string {
	t.Helper()
	dl := env["ANYINSTALL_DOWNLOADS"]
	ents, _ := os.ReadDir(dl)
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(dl, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	return dl
}

// makeZip writes a download that is some time old.
func makeZip(t *testing.T, p string, age time.Duration, files map[string]string) {
	t.Helper()
	if err := demo.WriteZip(p, files); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func putFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func info7d(name, version string) string {
	return `<xml><Name value="` + name + `"/><DisplayName value="` + name + `"/><Version value="` + version + `"/></xml>`
}

func hasNote(notes []games.Note, code string) bool {
	for _, n := range notes {
		if n.Code == code {
			return true
		}
	}
	return false
}

func TestScanOfEmptyDownloadsIsAList(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	for _, file := range []string{"", "Urlaubsfotos.zip"} {
		if file != "" {
			makeZip(t, filepath.Join(dl, file), time.Hour, map[string]string{"foto.jpg": "x"})
		}
		for _, game := range []string{"7dtd", "eldenring", "minecraft", "steam-413150"} {
			var r map[string]json.RawMessage
			call(t, s, "GET", base+"/api/scan?game="+game, nil, &r)
			if string(r["items"]) != "[]" || !strings.HasPrefix(string(r["others"]), "[") {
				t.Errorf("%s with %q: items %s, others %s", game, file, r["items"], r["others"])
			}
		}
	}
}

func TestOnlyTheNewestVersionIsTicked(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	// The version counts, not the date: 1.2 was downloaded later.
	makeZip(t, filepath.Join(dl, "SuperHUD_1.3.zip"), 48*time.Hour, map[string]string{"SuperHUD/ModInfo.xml": info7d("SuperHUD", "1.3")})
	makeZip(t, filepath.Join(dl, "SuperHUD_1.2.zip"), time.Minute, map[string]string{"SuperHUD/ModInfo.xml": info7d("SuperHUD", "1.2")})
	mods := scanMods(t, s, base, "7dtd")
	if got := ticked(mods); len(mods) != 2 || len(got) != 1 || got[0].Version != "1.3" {
		t.Fatalf("ticked %+v of %+v", got, mods)
	}
	old, neu := one(t, mods, "SuperHUD_1.2.zip"), one(t, mods, "SuperHUD_1.3.zip")
	if !old.Selectable || !hasNote(old.Notes, "newer_download") || hasNote(neu.Notes, "newer_download") {
		t.Errorf("old %+v, new %+v", old, neu)
	}
	if old.Group != "superhud" || old.Group != neu.Group {
		t.Errorf("groups %q and %q", old.Group, neu.Group)
	}

	// Both requested anyway, in either order: the newest one is installed.
	file := filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods", "SuperHUD", "ModInfo.xml")
	for _, order := range [][]listed{{neu, old}, {old, neu}, {neu, old, neu}} {
		code, r := installMods(t, s, base, "7dtd", order...)
		if code != http.StatusOK || !strings.Contains(readFile(file), `"1.3"`) {
			t.Fatalf("%d, on disk: %s", code, readFile(file))
		}
		if len(r.Installed) != 1 || len(r.Skipped) != 1 || r.Skipped[0].Version != "1.2" || r.Skipped[0].Reason != "older_version" {
			t.Errorf("answer: %+v", r)
		}
	}
	// Only the old one: the user knows what they do.
	if code, r := installMods(t, s, base, "7dtd", old); code != http.StatusOK || len(r.Installed) != 1 || r.Installed[0].Status != "older" || r.Installed[0].Previous != "1.3" {
		t.Errorf("only the old one: %d %+v", code, r)
	}
}

func TestVersionlessDownloads(t *testing.T) {
	src := func(age time.Duration) source {
		p := filepath.Join(t.TempDir(), "x.zip")
		makeZip(t, p, age, nil)
		info, _ := os.Stat(p)
		return source{path: p, info: info}
	}
	old, mid, young := src(3*time.Hour), src(2*time.Hour), src(time.Hour)
	for _, c := range []struct {
		name string
		list []candidate
		want int
	}{
		{"version beats date", []candidate{{"1.2", young}, {"1.3", old}}, 1},
		{"same version: the younger", []candidate{{"1.3", old}, {"1.3", young}}, 1},
		{"without versions: the younger", []candidate{{"", old}, {"", young}}, 1},
		{"younger without a version", []candidate{{"1.3", old}, {"", young}}, 1},
		{"older without a version", []candidate{{"", old}, {"1.3", mid}, {"1.2", young}}, 1},
		{"equal: the first", []candidate{{"1.0", mid}, {"1.0", mid}}, 0},
	} {
		if got := newest(c.list); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestVariantsAreListedNextToEachOther(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	slots := func(n string) map[string]string {
		return map[string]string{"Bag/ModInfo.xml": info7d("Bag", "1.0"), "Bag/Config/x.xml": `<set slots="` + n + `"/>`}
	}
	// In separate downloads, with files of the same size.
	makeZip(t, filepath.Join(dl, "Bag 60 slots.zip"), 2*time.Hour, slots("60"))
	makeZip(t, filepath.Join(dl, "Bag 96 slots.zip"), time.Hour, slots("96"))
	mods := scanMods(t, s, base, "7dtd")
	if len(mods) != 2 || len(ticked(mods)) != 1 || !one(t, mods, "Bag 96 slots.zip").Checked {
		t.Errorf("separate downloads: %+v", mods)
	}
	// In one download.
	clearDownloads(t, env)
	makeZip(t, filepath.Join(dl, "Hud.zip"), time.Hour, map[string]string{
		"Option A/Hud/ModInfo.xml": info7d("Hud", "1.0"), "Option A/Hud/x.xml": "LARGE",
		"Option B/Hud/ModInfo.xml": info7d("Hud", "1.0"), "Option B/Hud/x.xml": "SMALL",
	})
	mods = scanMods(t, s, base, "7dtd")
	if len(mods) != 2 || len(ticked(mods)) != 1 {
		t.Fatalf("one download: %+v", mods)
	}
	code, r := installMods(t, s, base, "7dtd", mods...)
	if code != http.StatusOK || len(r.Installed) != 1 || len(r.Skipped) != 1 || r.Skipped[0].Reason != "same_target" {
		t.Errorf("both requested: %d %+v", code, r)
	}
	if got := readFile(filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods", "Hud", "x.xml")); got != "LARGE" {
		t.Errorf("installed %q, the first one was asked for first", got)
	}
}

func TestUnpackedFolderIsStillMerged(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	files := map[string]string{"Hud/ModInfo.xml": info7d("Hud", "1.0"), "Hud/Config/a.xml": "<a/>"}
	makeZip(t, filepath.Join(dl, "Hud-v1.zip"), time.Hour, files)
	// "Extract here" gives a folder with another name, "Extract to" one
	// with the name of the archive.
	for name, text := range files {
		putFile(t, filepath.Join(dl, filepath.FromSlash(name)), text)
		putFile(t, filepath.Join(dl, "Hud-v1", filepath.FromSlash(name)), text)
	}
	if mods := scanMods(t, s, base, "7dtd"); len(mods) != 1 || mods[0].File != "Hud-v1.zip" {
		t.Errorf("listed: %+v", mods)
	}
}

func TestTwoModsWithTheSameFolder(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	makeZip(t, filepath.Join(dl, "a.zip"), time.Hour, map[string]string{"HUD/ModInfo.xml": info7d("Compass", "1.0")})
	makeZip(t, filepath.Join(dl, "b.zip"), time.Minute, map[string]string{"HUD/ModInfo.xml": info7d("Healthbar", "1.0")})
	mods := scanMods(t, s, base, "7dtd")
	code, r := installMods(t, s, base, "7dtd", one(t, mods, "a.zip"), one(t, mods, "b.zip"))
	if code != http.StatusOK {
		t.Fatalf("%d %+v", code, r)
	}
	if len(r.Installed)+len(r.Skipped) != 2 {
		t.Errorf("answer: %+v", r)
	}
	// Every mod that is reported as installed has to be there.
	var inst struct{ Items []games.Installed }
	call(t, s, "GET", base+"/api/installed?game=7dtd", nil, &inst)
	for _, x := range r.Installed {
		there := false
		for _, it := range inst.Items {
			there = there || it.ModID == x.Name
		}
		if !there {
			t.Errorf("%s is reported as installed, but gone", x.Name)
		}
	}
	for _, x := range r.Skipped {
		if x.Reason != "same_target" {
			t.Errorf("reason: %q", x.Reason)
		}
	}
}

func TestTargets(t *testing.T) {
	dir := t.TempDir()
	in := func(p string) string { return filepath.Join(dir, filepath.FromSlash(p)) }
	w := targets{}
	w.add(install.Plan{Ops: []install.Op{
		{Kind: install.ReplaceDir, Dst: in("Mods/A")},
		{Kind: install.PutFile, Dst: in("r6/lib.reds")}, {Kind: install.PutFile, Dst: in("r6/a.reds")},
		{Kind: install.MergeDir, Dst: in("BepInEx")},
	}})
	for _, c := range []struct {
		name string
		ops  []install.Op
		want bool
	}{
		{"the same folder", []install.Op{{Kind: install.ReplaceDir, Dst: in("Mods/A")}}, true},
		{"the folder is emptied first", []install.Op{{Kind: install.Remove, Dst: in("Mods/A")}, {Kind: install.PutFile, Dst: in("Mods/A/x.dll")}}, true},
		{"another folder", []install.Op{{Kind: install.ReplaceDir, Dst: in("Mods/AB")}}, false},
		{"a shared library", []install.Op{{Kind: install.PutFile, Dst: in("r6/lib.reds")}, {Kind: install.PutFile, Dst: in("r6/b.reds")}}, false},
		{"the same file only", []install.Op{{Kind: install.PutFile, Dst: in("r6/a.reds")}}, true},
		{"a plugin after its loader", []install.Op{{Kind: install.ReplaceDir, Dst: in("BepInEx/plugins/B")}}, false},
	} {
		if got := w.taken(install.Plan{Ops: c.ops}); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func importFile(t *testing.T, s *Server, base, name, from string) string {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", base+"/api/import?name="+name, bytes.NewReader(b))
	req.Header.Set("X-Token", s.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var r struct{ Path string }
	if json.Unmarshal(body, &r); resp.StatusCode != http.StatusOK || r.Path == "" {
		t.Fatalf("import: %d %s", resp.StatusCode, body)
	}
	return r.Path
}
