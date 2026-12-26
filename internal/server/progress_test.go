package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
)

// A pack that does not fit on the drive is refused before anything is
// unpacked, and the interface learns how much is missing.
func TestInstallChecksSpace(t *testing.T) {
	s, base, env := testServer(t)
	old := freeSpace
	t.Cleanup(func() { freeSpace = old })
	free := int64(150 << 20)
	asked := ""
	freeSpace = func(p string) (int64, bool) { asked = p; return free, true }

	dl := clearDownloads(t, env)
	files := map[string]string{"Mods/Big/ModInfo.xml": info7d("Big", "1"), "Mods/Big/data.bin": strings.Repeat("\x00", 200<<20)}
	makeZip(t, filepath.Join(dl, "Big.zip"), 0, files)
	mods := filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods")
	body := map[string]any{"game": "7dtd", "items": []any{map[string]string{"path": filepath.Join(dl, "Big.zip"), "key": "Mods/Big"}}}

	var e apiError
	if code := call(t, s, "POST", base+"/api/install", body, &e); code != 409 || e.Code != "no_space" || e.Params["free"] != "157286400" || e.Params["need"] == "" {
		t.Fatalf("answer %d %+v", code, e)
	}
	if _, err := os.Stat(filepath.Join(mods, "Big")); err == nil {
		t.Error("the mod was installed anyway")
	}

	if filepath.Base(asked) != "AnyInstall-Backup" {
		t.Errorf("asked for the space at %s", asked)
	}

	free = 1 << 30
	before := archive.Unpacked.Load()
	if code := call(t, s, "POST", base+"/api/install", body, &e); code != 200 {
		t.Fatalf("answer %d %+v", code, e)
	}
	if n := archive.Unpacked.Load() - before; n < 200<<20 {
		t.Errorf("only %d bytes counted for the progress display", n)
	}
	if _, err := os.Stat(filepath.Join(mods, "Big", "data.bin")); err != nil {
		t.Error(err)
	}
}

// The backup folder is on another drive than the mods: each mod only
// passes through there, so two of them do not add up.
func TestRoomForOtherDrive(t *testing.T) {
	oldFree, oldSame := freeSpace, sameDrive
	t.Cleanup(func() { freeSpace, sameDrive = oldFree, oldSame })
	freeSpace = func(string) (int64, bool) { return 500 << 20, true }
	mods := []modSize{{"d/A", 400 << 20}, {"d/B", 300 << 20}}
	for _, same := range []bool{true, false} {
		sameDrive = func(string, string) bool { return same }
		err := roomFor("c", mods)
		if same && (err == nil || err.need != 700<<20) || !same && err != nil {
			t.Errorf("same drive %v: %v", same, err)
		}
	}
	mods[0].need = 600 << 20
	if err := roomFor("c", mods); err == nil || err.need != 600<<20 {
		t.Errorf("the biggest mod does not fit through: %v", err)
	}
}

// A mod that is a single file goes into place in one piece.
func TestProgressCountsSingleFile(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	p := filepath.Join(dl, "big.jar")
	makeZip(t, p, 0, map[string]string{"fabric.mod.json": `{"schemaVersion":1,"id":"big","version":"1"}`})
	st, _ := os.Stat(p)
	before := archive.Unpacked.Load()
	body := map[string]any{"game": "minecraft", "items": []any{map[string]string{"path": p, "key": firstKey(t, s, base, "minecraft", p)}}}
	if code := call(t, s, "POST", base+"/api/install", body, nil); code != 200 {
		t.Fatalf("answer %d", code)
	}
	if n := archive.Unpacked.Load() - before; n < st.Size() {
		t.Errorf("%d bytes counted, want %d", n, st.Size())
	}
}

func firstKey(t *testing.T, s *Server, base, game, p string) string {
	t.Helper()
	var scan scanResp
	call(t, s, "GET", base+"/api/scan?game="+game, nil, &scan)
	for _, it := range scan.Items {
		if it.Path == p {
			return it.Mods[0].Key
		}
	}
	t.Fatalf("%s not found in %+v", p, scan)
	return ""
}

// Standby cuts the connection of the page. The program goes on, and the
// page gets the answer later.
func TestAnswerIsKept(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	p := filepath.Join(dl, "A.zip")
	makeZip(t, p, 0, map[string]string{"A/ModInfo.xml": info7d("A", "1")})
	key := firstKey(t, s, base, "7dtd", p)
	type state struct {
		Run    string
		Answer *struct {
			Status int
			Body   struct{ Installed []struct{ Name string } }
		}
	}
	ask := func(run string) (st state) {
		call(t, s, "GET", base+"/api/progress?run="+run, nil, &st)
		return st
	}

	s.opMu.Lock() // the install takes long
	ctx, cut := context.WithCancel(context.Background())
	b, _ := json.Marshal(map[string]any{"game": "7dtd", "items": []any{map[string]string{"path": p, "key": key}}})
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/api/install", bytes.NewReader(b))
	req.Header.Set("X-Token", s.Token)
	req.Header.Set("X-Run", "one")
	gone := make(chan bool)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
		close(gone)
	}()
	until := time.Now().Add(5 * time.Second)
	for ask("one").Run != "one" && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if st := ask("one"); st.Run != "one" || st.Answer != nil {
		t.Errorf("while it runs: %+v", st)
	}
	cut()
	<-gone
	s.opMu.Unlock()

	st := ask("one")
	for ; st.Answer == nil && time.Now().Before(until); st = ask("one") {
		time.Sleep(10 * time.Millisecond)
	}
	if st.Run != "" || st.Answer == nil || st.Answer.Status != 200 || len(st.Answer.Body.Installed) != 1 {
		t.Errorf("afterwards: %+v", st)
	}
	if st := ask("two"); st.Answer != nil {
		t.Error("answer of another install")
	}
	// The browser sends the order once more: nothing is installed again.
	_, loc, _ := s.gameFor("7dtd")
	before := len(games.Manager(loc).History())
	req, _ = http.NewRequest("POST", base+"/api/install", bytes.NewReader(b))
	req.Header.Set("X-Token", s.Token)
	req.Header.Set("X-Run", "one")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var again struct{ Installed []struct{ Name string } }
	json.NewDecoder(resp.Body).Decode(&again)
	if resp.StatusCode != 200 || len(again.Installed) != 1 || len(games.Manager(loc).History()) != before || before != 1 {
		t.Errorf("sent again: %d %+v, %d changes", resp.StatusCode, again, before)
	}
}

// Two windows install something, one after the other.
func TestTwoInstallsAtOnce(t *testing.T) {
	s, base, _ := testServer(t)
	p := &s.progress
	one, _ := p.begin("one")
	p.begin("two")
	ask := func(q string) string {
		var out struct {
			Run    string
			Answer *struct{ Status int }
		}
		call(t, s, "GET", base+"/api/progress"+q, nil, &out)
		if out.Answer != nil {
			return fmt.Sprint(out.Answer.Status)
		}
		return out.Run
	}
	if a, b, c, d := ask(""), ask("?run=one"), ask("?run=two"), ask("?run=x"); a != "one" || b != "one" || c != "two" || d != "" {
		t.Errorf("both open: %q %q %q %q", a, b, c, d)
	}
	p.end(one, 200, []byte("{}"))
	if a, b, c := ask(""), ask("?run=one"), ask("?run=two"); a != "two" || b != "200" || c != "two" {
		t.Errorf("one ended: %q %q %q", a, b, c)
	}
}

func TestProgress(t *testing.T) {
	s, base, _ := testServer(t)
	ask := func() (p struct{ Done, Total int64 }) {
		if code := call(t, s, "GET", base+"/api/progress", nil, &p); code != 200 {
			t.Fatalf("answer %d", code)
		}
		return p
	}
	if p := ask(); p.Total != 0 || p.Done != 0 {
		t.Errorf("nothing is installed, but progress is %+v", p)
	}
	// The install holds this lock all the time.
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.progress.set(1000)
	archive.Unpacked.Add(400)
	if p := ask(); p.Total != 1000 || p.Done != 400 {
		t.Errorf("progress = %+v, want 400 of 1000", p)
	}
	archive.Unpacked.Add(4000)
	if p := ask(); p.Done != 1000 {
		t.Errorf("progress = %+v, more than everything", p)
	}
}

// A big pack and the folder it was unpacked into, under another name. The
// second scan may not look at the whole folder once for every mod.
func TestScanOfPackAndUnpackedFolderIsQuick(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	files := map[string]string{}
	for i := range 80 {
		files[fmt.Sprintf("Mods/M%d/ModInfo.xml", i)] = info7d(fmt.Sprintf("M%d", i), "1")
		for j := range 60 {
			files[fmt.Sprintf("Mods/M%d/Config/f%d.xml", i, j)] = "x"
		}
	}
	makeZip(t, filepath.Join(dl, "Pack.zip"), 0, files)
	for name, content := range files {
		p := filepath.Join(dl, "Unpacked", filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	call(t, s, "GET", base+"/api/scan?game=7dtd", nil, nil)
	start := time.Now()
	call(t, s, "GET", base+"/api/scan?game=7dtd", nil, nil)
	if d := time.Since(start); d > 400*time.Millisecond {
		t.Errorf("the second scan took %v", d)
	}
}
