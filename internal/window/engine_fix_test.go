package window

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests copy their own program and use it as a pretend browser. What
// it does stands in a file next to it.
func TestMain(m *testing.M) {
	exe, _ := os.Executable()
	b, err := os.ReadFile(exe + ".exitcode")
	if err != nil {
		os.Exit(m.Run())
	}
	os.WriteFile(exe+".started", []byte(strings.Join(os.Args[1:], "\n")), 0o644)
	code, err := strconv.Atoi(string(b))
	if err != nil {
		time.Sleep(time.Minute) // the window stays open
	}
	os.Exit(code)
}

// browsers sets up pretend browsers: name -> exit code, "open" for one
// whose window stays open, "broken" for a file that is no program.
func browsers(t *testing.T, how map[string]string) (started func(name string) bool, usedDefault *bool) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	if runtime.GOOS == "windows" {
		for _, env := range []string{"ProgramFiles(x86)", "LocalAppData"} {
			t.Setenv(env, "")
		}
		t.Setenv("ProgramFiles", dir)
		path = func(name string) string {
			return map[string]string{
				"first":  filepath.Join(dir, "Microsoft", "Edge", "Application", "msedge.exe"),
				"second": filepath.Join(dir, "Google", "Chrome", "Application", "chrome.exe"),
			}[name]
		}
	} else {
		t.Setenv("PATH", dir)
		t.Setenv("HOME", dir)
		t.Setenv("ANYINSTALL_BROWSER", path("first"))
		second := path
		path = func(name string) string {
			if name == "second" {
				name = "chromium"
			}
			return second(name)
		}
	}
	t.Setenv("ANYINSTALL_NO_BROWSER", "")
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	for name, code := range how {
		p := path(name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		content := b
		if code == "broken" {
			content = []byte("not a program")
		}
		if err := os.WriteFile(p, content, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(p+".exitcode", []byte(code), 0o644)
	}
	usedDefault = new(bool)
	oldDefault, oldTime := openDefault, startTime
	openDefault = func(string) error { *usedDefault = true; return nil }
	startTime = 2500 * time.Millisecond
	t.Cleanup(func() { openDefault, startTime = oldDefault, oldTime })
	return func(name string) bool {
		_, err := os.Stat(path(name) + ".started")
		return err == nil
	}, usedDefault
}

// Finding 121: a browser that ends at once with an error counted as opened.
func TestOpenTriesTheNextBrowser(t *testing.T) {
	for _, c := range []struct {
		name          string
		first, second string
		wantSecond    bool
		wantDefault   bool
	}{
		{"window stays open", "open", "open", false, false},
		{"already running, hands over", "0", "open", false, false},
		{"first one fails", "21", "open", true, false},
		{"first one cannot start", "broken", "0", true, false},
		{"both fail", "21", "1", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			started, usedDefault := browsers(t, map[string]string{"first": c.first, "second": c.second})
			cmd, err := Open("http://127.0.0.1:1/?t=x")
			if err != nil {
				t.Fatal(err)
			}
			if cmd != nil {
				defer func() {
					cmd.Process.Kill()
					time.Sleep(200 * time.Millisecond) // Open already waits for the end
				}()
			}
			if started("second") != c.wantSecond || *usedDefault != c.wantDefault {
				t.Errorf("second browser: %v, default browser: %v", started("second"), *usedDefault)
			}
			if (cmd == nil) != c.wantDefault {
				t.Errorf("cmd = %v", cmd)
			}
		})
	}
}

func TestOpenWithoutAnyBrowser(t *testing.T) {
	_, usedDefault := browsers(t, nil)
	if cmd, err := Open("http://127.0.0.1:1/"); err != nil || cmd != nil || !*usedDefault {
		t.Errorf("cmd=%v err=%v default=%v", cmd, err, *usedDefault)
	}
}

// Finding 128: browsers from Flatpak and Snap cannot see ~/.cache.
func TestProfileDirOfSandboxedBrowsers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("only on Linux")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	for exe, want := range map[string]string{
		"/var/lib/flatpak/exports/bin/com.brave.Browser":                              ".var/app/com.brave.Browser/cache/AnyInstall/window",
		filepath.Join(home, ".local/share/flatpak/exports/bin/org.chromium.Chromium"): ".var/app/org.chromium.Chromium/cache/AnyInstall/window",
		"/snap/bin/chromium": "snap/chromium/common/AnyInstall/window",
		"/usr/bin/chromium":  ".cache/AnyInstall/window",
	} {
		if got := profileDir(exe); got != filepath.Join(home, want) {
			t.Errorf("%s: %s", exe, got)
		}
	}
}
