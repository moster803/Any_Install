package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
)

// A pack that does not fit on the drive is refused before anything is
// unpacked, and the interface learns how much is missing.
func TestInstallChecksSpace(t *testing.T) {
	s, base, env := testServer(t)
	old := freeSpace
	t.Cleanup(func() { freeSpace = old })
	free := int64(150 << 20)
	freeSpace = func(string) (int64, bool) { return free, true }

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
