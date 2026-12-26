package paths

import (
	"os"
	"path/filepath"
	"testing"
)

// Finding 134: "$HOME/" means that there is no download folder. The whole
// home folder must not be searched for mods then.
func TestXDGDownloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)        // Linux
	t.Setenv("USERPROFILE", home) // Windows
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DOWNLOAD_DIR", "")
	os.MkdirAll(filepath.Join(home, ".config"), 0o755)
	for value, want := range map[string]string{
		"$HOME/Downloads": filepath.Join(home, "Downloads"),
		"/mnt/dl":         "/mnt/dl",
		"$HOME":           "",
		"$HOME/":          "",
		"":                "",
	} {
		os.WriteFile(filepath.Join(home, ".config", "user-dirs.dirs"), []byte("# comment\nXDG_DOWNLOAD_DIR=\""+value+"\"\n"), 0o644)
		got := xdgDownloads()
		if got != "" {
			got = filepath.Clean(got)
			want = filepath.Clean(want)
		}
		if got != want {
			t.Errorf("%q: %q, want %q", value, got, want)
		}
	}
	os.Remove(filepath.Join(home, ".config", "user-dirs.dirs"))
	t.Setenv("XDG_DOWNLOAD_DIR", home+string(filepath.Separator))
	if got := xdgDownloads(); got != "" {
		t.Errorf("environment variable: %q", got)
	}
}
