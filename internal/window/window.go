// Package window opens the user interface in an app window. On Windows it
// uses Microsoft Edge (part of Windows) in app mode, which looks like a
// normal program window and supports touch screens such as the ROG Ally.
// Chrome, Chromium or Brave work as well; the default browser is the last
// resort.
package window

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/sys"
)

// startTime is how long a browser may take to fail. One that is still
// running then has opened its window.
var startTime = 3 * time.Second

// openDefault opens the default browser; tests replace it.
var openDefault = sys.Open

// Open shows url. It returns the started browser process if it could start
// one in app mode, or nil if the default browser was used.
//
// It waits a moment to see whether the browser really starts: a broken or
// blocked one ends at once with an error, and the next one is tried. A
// browser that ends at once without an error is fine. It has handed the
// address over to the one that is already running.
func Open(url string) (*exec.Cmd, error) {
	if os.Getenv("ANYINSTALL_NO_BROWSER") != "" {
		return nil, nil
	}
	for _, exe := range candidates() {
		if exe == "" {
			continue
		}
		if _, err := os.Stat(exe); err != nil {
			if p, err := exec.LookPath(exe); err == nil {
				exe = p
			} else {
				continue
			}
		}
		cmd := exec.Command(exe, args(url, profileDir(exe))...)
		err := cmd.Start()
		if err == nil {
			ended := make(chan error, 1)
			go func() { ended <- cmd.Wait() }()
			select {
			case err = <-ended:
			case <-time.After(startTime):
			}
		}
		if err == nil {
			return cmd, nil
		}
		log.Printf("window: %s: %v", exe, err)
	}
	return nil, openDefault(url)
}

// flatpakExports are the folders with the start scripts of Flatpak apps.
func flatpakExports() []string {
	home, _ := os.UserHomeDir()
	return []string{"/var/lib/flatpak/exports/bin", filepath.Join(home, ".local", "share", "flatpak", "exports", "bin")}
}

// profileDir returns the folder for the browser's own data, so that the
// app window is separate from the player's normal browser. Sandboxed
// browsers on Linux can only use their own folder.
func profileDir(exe string) string {
	home, _ := os.UserHomeDir()
	name := filepath.Base(exe)
	for _, dir := range flatpakExports() {
		if filepath.Dir(exe) == dir {
			return filepath.Join(home, ".var", "app", name, "cache", "AnyInstall", "window")
		}
	}
	if strings.HasPrefix(exe, "/snap/bin/") {
		return filepath.Join(home, "snap", name, "common", "AnyInstall", "window")
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "AnyInstall", "window")
}

func args(url, profile string) []string {
	a := []string{
		"--app=" + url,
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-features=Translate,msEdgeSidebarV2,msHubApps,msWebAppsSideloadedAppDefaultProfile",
		"--disable-sync",
	}
	w, h := sys.ScreenSize()
	switch {
	case w > 0 && (w < 1200 || h < 760):
		// Small screens and handhelds like the ROG Ally: use all of it.
		a = append(a, "--start-maximized")
	case w > 0:
		ww, wh := min(1120, w-80), min(800, h-110) // leave room for the taskbar
		a = append(a, "--window-size="+strconv.Itoa(ww)+","+strconv.Itoa(wh),
			"--window-position="+strconv.Itoa((w-ww)/2)+","+strconv.Itoa((h-wh-40)/2))
	default:
		a = append(a, "--window-size=1120,780")
	}
	return a
}

func candidates() []string {
	if runtime.GOOS == "windows" {
		var out []string
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			out = append(out,
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(base, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			)
		}
		return out
	}
	out := []string{
		os.Getenv("ANYINSTALL_BROWSER"),
		"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
		"microsoft-edge", "microsoft-edge-stable", "brave-browser", "brave",
	}
	for _, id := range []string{"org.chromium.Chromium", "com.google.Chrome", "com.microsoft.Edge", "com.brave.Browser"} {
		for _, dir := range flatpakExports() {
			out = append(out, filepath.Join(dir, id))
		}
	}
	return out
}
