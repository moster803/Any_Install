package server

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/paths"
)

func coopFiles(content string) map[string]string {
	return map[string]string{
		"SeamlessCoop/ersc.dll":          content,
		"SeamlessCoop/ersc_settings.ini": "[PASSWORD]\ncooppassword = \n",
		"ersc_launcher.exe":              "MZ",
	}
}

func eldenDir(env map[string]string) string {
	return filepath.Join(env["ANYINSTALL_STEAM"], "steamapps", "common", "ELDEN RING", "Game")
}

func installedVersion(t *testing.T, s *Server, base, game, name string) string {
	t.Helper()
	var r struct{ Items []games.Installed }
	call(t, s, "GET", base+"/api/installed?game="+game, nil, &r)
	for _, it := range r.Items {
		if it.Name == name {
			return "v" + it.Version
		}
	}
	return "gone"
}

// nextSecond keeps two changes apart: the newest one is found by its time.
func nextSecond() { time.Sleep(1100 * time.Millisecond) }

func TestVersionFollowsUndoAndRemove(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	const name = "Seamless Co-op"
	makeZip(t, filepath.Join(dl, "Seamless Co-op v1.8.5.zip"), time.Hour, coopFiles("185"))
	if code, r := installMods(t, s, base, "eldenring", scanMods(t, s, base, "eldenring")...); code != http.StatusOK || r.Installed[0].Status != "new" || r.Installed[0].Replaced {
		t.Fatalf("%d %+v", code, r)
	}
	makeZip(t, filepath.Join(dl, "Seamless Co-op v1.8.6.zip"), time.Minute, coopFiles("186"))
	nextSecond()
	code, r := installMods(t, s, base, "eldenring", ticked(scanMods(t, s, base, "eldenring"))...)
	if code != http.StatusOK || len(r.Installed) != 1 || r.Installed[0].Status != "update" || !r.Installed[0].Replaced || r.Installed[0].Previous != "1.8.5" {
		t.Fatalf("%d %+v", code, r)
	}
	if v := installedVersion(t, s, base, "eldenring", name); v != "v1.8.6" {
		t.Errorf("after the update: %s", v)
	}
	if code := call(t, s, "POST", base+"/api/undo", m{"game": "eldenring"}, nil); code != http.StatusOK {
		t.Fatalf("undo: %d", code)
	}
	if v := installedVersion(t, s, base, "eldenring", name); v != "v1.8.5" {
		t.Errorf("after undo: %s, on disk %s", v, readFile(filepath.Join(eldenDir(env), "SeamlessCoop", "ersc.dll")))
	}
	if up := one(t, scanMods(t, s, base, "eldenring"), "Seamless Co-op v1.8.6.zip"); up.Status != "update" || !up.Checked {
		t.Errorf("the update is not offered again: %+v", up)
	}

	if code := call(t, s, "POST", base+"/api/remove", m{"game": "eldenring", "id": "seamlesscoop"}, nil); code != http.StatusOK {
		t.Fatalf("remove: %d", code)
	}
	putFile(t, filepath.Join(eldenDir(env), "SeamlessCoop", "ersc.dll"), "put there by hand")
	if v := installedVersion(t, s, base, "eldenring", name); v != "v" {
		t.Errorf("the version of the removed mod is still remembered: %s", v)
	}
}

func TestDownloadWithoutVersion(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	makeZip(t, filepath.Join(dl, "Seamless Co-op v1.8.5.zip"), time.Hour, coopFiles("185"))
	installMods(t, s, base, "eldenring", scanMods(t, s, base, "eldenring")...)
	clearDownloads(t, env)
	// A friend sends the file along.
	makeZip(t, filepath.Join(dl, "ersc.zip"), time.Minute, coopFiles("from a friend"))
	for i := 0; i < 2; i++ {
		x := one(t, scanMods(t, s, base, "eldenring"), "ersc.zip")
		if x.Status != "installed" || x.Checked || !x.Selectable || !x.Reinstall {
			t.Fatalf("round %d: %+v", i, x)
		}
		code, r := installMods(t, s, base, "eldenring", x)
		if code != http.StatusOK || r.Installed[0].Status != "installed" || !r.Installed[0].Replaced {
			t.Fatalf("round %d: %d %+v", i, code, r)
		}
		if v := installedVersion(t, s, base, "eldenring", "Seamless Co-op"); v != "v" {
			t.Errorf("round %d: version %s", i, v)
		}
	}
	if got := readFile(filepath.Join(eldenDir(env), "SeamlessCoop", "ersc.dll")); got != "from a friend" {
		t.Errorf("on disk: %s", got)
	}
}

func TestStatusIsTheOneBeforeTheInstall(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	putFile(t, filepath.Join(eldenDir(env), "mods", "Roll.dll"), "MZ old")
	makeZip(t, filepath.Join(dl, "Elden Ring Roll.zip"), time.Hour, map[string]string{"Roll.dll": "MZ new one"})
	makeZip(t, filepath.Join(dl, "Elden Ring Jump.zip"), time.Hour, map[string]string{"Jump.dll": "MZ"})
	// Nobody knows whether Roll without a version number is newer, so it is
	// not ticked. The player ticks it here.
	code, r := installMods(t, s, base, "eldenring", scanMods(t, s, base, "eldenring")...)
	got := map[string]string{}
	for _, x := range r.Installed {
		got[x.Name] = fmt.Sprint(x.Status, " ", x.Replaced)
	}
	if code != http.StatusOK || got["Roll"] != "installed true" || got["Jump"] != "new false" {
		t.Errorf("%d %v", code, got)
	}
}

func TestErrorNamesTheMod(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	makeZip(t, filepath.Join(dl, "Good.zip"), time.Hour, map[string]string{"Good/ModInfo.xml": info7d("Good", "1.0")})
	bad := filepath.Join(dl, "Bad.zip")
	makeZip(t, bad, time.Minute, map[string]string{"Bad/ModInfo.xml": info7d("Bad", "1.0"), "Bad/zz.txt": strings.Repeat("abc", 100)})
	b, _ := os.ReadFile(bad)
	at := strings.LastIndex(string(b[:len(b)/2+40]), "Bad/zz.txt") // the local header of the second file
	if at < 0 {
		t.Fatal("test file looks different than expected")
	}
	for i := at + 11; i < at+16; i++ {
		b[i] ^= 0xff
	}
	os.WriteFile(bad, b, 0o644)
	mods := scanMods(t, s, base, "7dtd")
	code, r := installMods(t, s, base, "7dtd", one(t, mods, "Good.zip"), one(t, mods, "Bad.zip"))
	if code == http.StatusOK || r.Error != "broken" || r.Params["mod"] != "Bad" {
		t.Errorf("%d %+v", code, r)
	}
	if v := installedVersion(t, s, base, "7dtd", "Good"); v != "gone" {
		t.Errorf("nothing may be left of a failed install: Good %s", v)
	}
}

func TestFailedRollbackIsReported(t *testing.T) {
	s, _, _ := testServer(t)
	dir := t.TempDir()
	mgr := &install.Manager{Root: filepath.Join(dir, "Backup"), Allowed: []string{dir}, Keep: 10}
	mod := filepath.Join(dir, "Mods", "HUD")
	putFile(t, filepath.Join(mod, "a.txt"), "old")
	tx, err := mgr.Begin("7dtd", "install")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Apply(nil, install.Plan{Ops: []install.Op{{Kind: install.Remove, Dst: mod}}}); err != nil {
		t.Fatal(err)
	}
	// Now the old mod cannot be put back. (On Windows the journal is open,
	// so the whole folder cannot be deleted.)
	filepath.WalkDir(mgr.Root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "a.txt" {
			os.RemoveAll(filepath.Dir(p))
			return fs.SkipDir
		}
		return nil
	})
	w := httptest.NewRecorder()
	s.abort(w, tx, mgr, archive.ErrDamaged, "HUD")
	var e apiError
	json.Unmarshal(w.Body.Bytes(), &e)
	if w.Code != http.StatusInternalServerError || e.Code != "rollback_failed" || e.Params["mod"] != "HUD" || e.Params["cause"] != "broken" || e.Params["folder"] != mgr.Root {
		t.Errorf("%d %+v", w.Code, e)
	}
	// Commit takes a failed change back itself. When that did not work, a
	// second Rollback has nothing left to do and must not hide it.
	tx, err = mgr.Begin("7dtd", "install")
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	s.abort(w, tx, mgr, fmt.Errorf("%w: %w", install.ErrIncomplete, archive.ErrMethod), "HUD")
	e = apiError{}
	json.Unmarshal(w.Body.Bytes(), &e)
	if e.Code != "rollback_failed" || e.Params["cause"] != "archive_method" {
		t.Errorf("incomplete: %d %+v", w.Code, e)
	}
}

// TestHelperProcess pretends to be a running game: the test program is
// copied to the name of the game and started with ANYINSTALL_TEST_GAME.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("ANYINSTALL_TEST_GAME") != "" {
		time.Sleep(time.Minute)
	}
}

func runAs(t *testing.T, name string) (stop func()) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), name)
	if err := archive.CopyFile(exe, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(p, "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "ANYINSTALL_TEST_GAME=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := false
	stop = func() {
		if !done {
			done = true
			cmd.Process.Kill()
			cmd.Wait()
		}
	}
	t.Cleanup(stop)
	time.Sleep(200 * time.Millisecond)
	return stop
}

func TestNothingIsChangedWhileTheGameRuns(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("processes are only looked up on Windows and Linux")
	}
	s, base, env := testServer(t)
	mods := filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods")
	putFile(t, filepath.Join(eldenDir(env), "SeamlessCoop", "ersc.dll"), "MZ")
	ini := filepath.Join(eldenDir(env), "SeamlessCoop", "ersc_settings.ini")
	putFile(t, ini, "[PASSWORD]\ncooppassword = old\n")
	refused := func(want, api string, body m) {
		t.Helper()
		var e apiError
		if code := call(t, s, "POST", base+"/api/"+api, body, &e); code != http.StatusConflict || e.Code != want {
			t.Errorf("%s: %d %+v, want %s", api, code, e, want)
		}
	}
	stop := runAs(t, "7DaysToDie.exe")
	refused("game_running", "toggle", m{"game": "7dtd", "id": "u:NeuesHUD", "on": false})
	refused("game_running", "repair", m{"game": "7dtd", "id": "u:Taschenlampe"})
	refused("game_running", "remove", m{"game": "7dtd", "id": "u:NeuesHUD"})
	refused("game_running", "undo", m{"game": "7dtd"})
	stop()
	if _, err := os.Stat(filepath.Join(mods, "NeuesHUD", "ModInfo.xml")); err != nil {
		t.Errorf("changed anyway: %v", err)
	}
	runAs(t, "eldenring.exe")
	refused("game_running", "coop-password", m{"password": "new"})
	if !strings.Contains(readFile(ini), "old") {
		t.Error("the password was changed anyway")
	}
}

// The state that is asked for may be there already, for example after a
// change in the Explorer or in another window.
func TestToggleToTheSameState(t *testing.T) {
	s, base, env := testServer(t)
	hud := func() games.Installed {
		t.Helper()
		var inst struct{ Items []games.Installed }
		call(t, s, "GET", base+"/api/installed?game=7dtd", nil, &inst)
		for _, it := range inst.Items {
			if it.ModID == "NeuesHUD" {
				return it
			}
		}
		t.Fatal("the mod is gone")
		return games.Installed{}
	}
	for _, on := range []bool{true, false, false, true} {
		if code := call(t, s, "POST", base+"/api/toggle", m{"game": "7dtd", "id": hud().ID, "on": on}, nil); code != http.StatusOK || hud().Enabled != on {
			t.Errorf("on = %v: %d, %+v", on, code, hud())
		}
	}
	if _, err := os.Stat(filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods", "NeuesHUD", "ModInfo.xml")); err != nil {
		t.Error(err)
	}
	if code := call(t, s, "POST", base+"/api/toggle", m{"game": "7dtd", "id": "u:NoSuchMod", "on": false}, nil); code != http.StatusNotFound {
		t.Errorf("unknown mod: %d", code)
	}
}

func TestDroppedPackStaysUntilAllIsInstalled(t *testing.T) {
	s, base, env := testServer(t)
	clearDownloads(t, env)
	pack := filepath.Join(t.TempDir(), "x.zip")
	makeZip(t, pack, time.Hour, map[string]string{"A/ModInfo.xml": info7d("A", "1.0"), "B/ModInfo.xml": info7d("B", "1.0")})
	copied := importFile(t, s, base, "Pack.zip", pack)
	byName := func(name string) listed {
		t.Helper()
		for _, x := range scanMods(t, s, base, "7dtd") {
			if x.Name == name && x.Path == copied {
				return x
			}
		}
		t.Fatalf("%s is not listed", name)
		return listed{}
	}
	restart := func() bool {
		New("test", s.DataDir, s.Download, nil)
		_, err := os.Stat(copied)
		return err == nil
	}
	installMods(t, s, base, "7dtd", byName("A"))
	if b := byName("B"); !b.Checked {
		t.Errorf("B: %+v", b)
	}
	if !restart() {
		t.Fatal("the pack was deleted although B is not installed")
	}
	nextSecond()
	installMods(t, s, base, "7dtd", byName("B"))
	byName("B") // still there, so that it can be installed again after an undo
	call(t, s, "POST", base+"/api/undo", m{"game": "7dtd"}, nil)
	if b := byName("B"); b.Status != "new" {
		t.Errorf("after undo: %+v", b)
	}
	if !restart() {
		t.Fatal("deleted although B was undone")
	}
	installMods(t, s, base, "7dtd", byName("B"))
	if restart() {
		t.Error("all mods are installed, the copy is not needed anymore")
	}
	if ents, _ := os.ReadDir(s.importsDir()); len(ents) != 0 {
		t.Errorf("left over: %v", ents)
	}
}

func TestDroppedFileIsFoundByItsPath(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	hud := filepath.Join(dl, "Hud.zip")
	makeZip(t, hud, time.Hour, map[string]string{"Hud/ModInfo.xml": info7d("Hud", "1.0")})
	photos := filepath.Join(t.TempDir(), "p.zip")
	makeZip(t, photos, time.Hour, map[string]string{"foto.jpg": "x"})
	broken := filepath.Join(t.TempDir(), "b.zip")
	b, _ := os.ReadFile(hud)
	putFile(t, broken, string(b[:len(b)-30])) // the download was cut off
	page := filepath.Join(t.TempDir(), "w.zip")
	putFile(t, page, "<!DOCTYPE html><html>")
	where := func(p string) (string, string) {
		var r struct{ Items, Others []itemView }
		call(t, s, "GET", base+"/api/scan?game=7dtd", nil, &r)
		for _, it := range r.Items {
			if it.Path == p {
				return "items", it.Error
			}
		}
		for _, it := range r.Others {
			if it.Path == p {
				return "others", it.Error
			}
		}
		return "nowhere", ""
	}
	// Also when the same file lies in the download folder.
	if list, _ := where(importFile(t, s, base, "Hud.zip", hud)); list != "items" {
		t.Errorf("mod: %s", list)
	}
	if list, _ := where(importFile(t, s, base, "Photos.zip", photos)); list != "others" {
		t.Errorf("no mod: %s", list)
	}
	if list, code := where(importFile(t, s, base, "Broken.zip", broken)); list != "others" || code != "broken" {
		t.Errorf("broken: %s %s", list, code)
	}
	if list, code := where(importFile(t, s, base, "Page.zip", page)); list != "others" || code != "wrong_type" {
		t.Errorf("web page: %s %s", list, code)
	}
}

func TestImportWaitsForReaders(t *testing.T) {
	s, base, _ := testServer(t)
	from := filepath.Join(t.TempDir(), "x.zip")
	makeZip(t, from, time.Hour, map[string]string{"A/ModInfo.xml": info7d("A", "1.0")})
	p := importFile(t, s, base, "A.zip", from)
	makeZip(t, from, time.Hour, map[string]string{"A/ModInfo.xml": info7d("A", "2.0"), "A/new.txt": "x"})
	old := readFile(p)
	s.importsMu.RLock() // a scan is reading it
	b, _ := os.ReadFile(from)
	done := make(chan bool)
	go func() {
		req, _ := http.NewRequest("POST", base+"/api/import?name=A.zip", strings.NewReader(string(b)))
		req.Header.Set("X-Token", s.Token)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
		close(done)
	}()
	select {
	case <-done:
		t.Error("the import did not wait")
	case <-time.After(300 * time.Millisecond):
	}
	if readFile(p) != old {
		t.Error("replaced while it was being read")
	}
	s.importsMu.RUnlock()
	<-done
	if readFile(p) != string(b) {
		t.Error("the new file did not arrive")
	}
}

func TestForgetOnlyDeletesDroppedFiles(t *testing.T) {
	s, base, _ := testServer(t)
	from := filepath.Join(t.TempDir(), "x.zip")
	makeZip(t, from, time.Hour, map[string]string{"foto.jpg": "x"})
	p := importFile(t, s, base, "x.zip", from)
	settings := filepath.Join(s.DataDir, "settings.json")
	putFile(t, settings, "{}")
	sep := string(filepath.Separator)
	for _, bad := range []string{"", ".", s.DataDir, s.importsDir(), s.importsDir() + sep + "..", s.importsDir() + sep + ".",
		s.importsDir() + sep + ".." + sep + "settings.json", s.importsDir() + sep + ".installed.json", from} {
		if code := call(t, s, "POST", base+"/api/forget-imports", m{"path": bad}, nil); code != http.StatusBadRequest {
			t.Errorf("%q: %d", bad, code)
		}
	}
	if readFile(settings) != "{}" || readFile(p) == "<missing>" || readFile(from) == "<missing>" {
		t.Fatal("something was deleted")
	}
	if code := call(t, s, "POST", base+"/api/forget-imports", m{"path": p}, nil); code != http.StatusOK || readFile(p) != "<missing>" {
		t.Errorf("%d", code)
	}
}

func TestErrorCodes(t *testing.T) {
	pathErr := func(p string, err error) error { return &fs.PathError{Op: "open", Path: p, Err: err} }
	for _, c := range []struct {
		err  error
		want string
	}{
		{archive.ErrDamaged, "broken"},
		{fmt.Errorf("x: %w", archive.ErrWrongType), "wrong_type"},
		{fmt.Errorf("x: %w", archive.ErrMultiPart), "multi_part"},
		{fmt.Errorf("x: %w", archive.ErrEncrypted), "encrypted"},
		{zip.ErrFormat, "broken"},
		{fmt.Errorf("x: %w", io.ErrUnexpectedEOF), "broken"},
		{errors.New("rardecode: bad volume number"), "broken"},
		{errors.New("sevenzip: checksum error"), "broken"},
		{zip.ErrAlgorithm, "failed"},
		{pathErr("/x/Badlands/a.xml", errors.New("something else")), "failed"},
		{pathErr("/x/Badlands/a.xml", errors.New("no space left on device")), "disk_full"},
		{fmt.Errorf("mod %q not found in %s", "Bad", "/checksum/corrupt.zip"), "failed"},
		{pathErr("/x", fs.ErrPermission), "permission"},
		{fmt.Errorf("x: %w", fs.ErrExist), "exists"},
		{games.ErrStartGameFirst, "start_game_first"},
	} {
		if got := errorCode(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

func TestTypedPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ANYINSTALL_TEST_DIR", dir)
	games7 := filepath.Join(dir, "7 Days To Die")
	for in, want := range map[string]string{
		"":                                    "",
		"  ":                                  "",
		`"` + games7 + `"`:                    games7,
		"  " + games7 + "  ":                  games7,
		` "` + games7 + `" `:                  games7,
		games7 + string(os.PathSeparator):     games7,
		"%ANYINSTALL_TEST_DIR%/7 Days To Die": games7,
		"~":                                   filepath.Clean(paths.Home()),
		"~/Games/x":                           filepath.Join(paths.Home(), "Games", "x"),
		dir + "/100%/x%y":                     filepath.Join(dir, "100%", "x%y"),
	} {
		if got := typedPath(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	s, base, _ := testServer(t)
	os.MkdirAll(games7, 0o755)
	var r struct{ ExtraFolders []string }
	if code := call(t, s, "POST", base+"/api/folders", m{"add": `"` + games7 + `"`}, &r); code != http.StatusOK || len(r.ExtraFolders) != 1 || r.ExtraFolders[0] != games7 {
		t.Errorf("%d %+v", code, r)
	}
	if code := call(t, s, "POST", base+"/api/folders", m{"add": "."}, nil); code != http.StatusBadRequest {
		t.Errorf("a relative folder: %d", code)
	}
}
