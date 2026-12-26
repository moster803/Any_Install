package steam

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Finding 109: brackets in the path of a library, and libraries that only
// differ in upper and lower case.
func TestUnusualLibraryPaths(t *testing.T) {
	root := t.TempDir()
	steam := filepath.Join(root, "Steam")
	brackets := filepath.Join(root, "Games [SSD]")
	upper, lower := filepath.Join(root, "Library"), filepath.Join(root, "library")
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	write(filepath.Join(steam, "steamapps", "libraryfolders.vdf"),
		`"libraryfolders" { "0" { "path" "`+filepath.ToSlash(brackets)+`" } "1" { "path" "`+filepath.ToSlash(upper)+`" } "2" { "path" "`+filepath.ToSlash(lower)+`" } }`)
	game := func(lib, id string) {
		write(filepath.Join(lib, "steamapps", "appmanifest_"+id+".acf"), `"AppState" { "appid" "`+id+`" "name" "Game `+id+`" "installdir" "G`+id+`" }`)
		os.MkdirAll(filepath.Join(lib, "steamapps", "common", "G"+id), 0o755)
	}
	game(brackets, "1")
	game(upper, "2")
	game(lower, "3") // on Windows the same folder as upper

	t.Setenv("ANYINSTALL_STEAM", steam)
	s := Find()
	if s == nil {
		t.Fatal("steam not found")
	}
	libraries := 4
	if runtime.GOOS == "windows" {
		libraries = 3
	}
	if len(s.Libraries) != libraries {
		t.Errorf("libraries = %v", s.Libraries)
	}
	if apps := s.Apps(); len(apps) != 3 {
		t.Errorf("apps = %v", apps)
	}
}
