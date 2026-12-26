package sys

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests copy their own program and start it as a pretend game.
func TestMain(m *testing.M) {
	if os.Getenv("SYS_TEST_GAME") != "" {
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// runGame starts a copy of this program at p.
func runGame(t *testing.T, p string, args ...string) *exec.Cmd {
	t.Helper()
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(p, args...)
	cmd.Env = append(os.Environ(), "SYS_TEST_GAME=1")
	launch(t, cmd)
	return cmd
}

func launch(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
}

func TestGameRunning(t *testing.T) {
	dir := t.TempDir()
	game := filepath.Join(dir, "Common", "My Game")
	byDir := Query{Names: []string{"launcher.exe"}, Dirs: []string{game}}
	if GameRunning(byDir) || GameRunning(Query{}) {
		t.Fatal("nothing is running yet")
	}
	cmd := runGame(t, filepath.Join(game, "bin", exe("anyinstall-test-game")))
	for _, q := range []Query{
		byDir,
		{Names: []string{strings.ToUpper(exe("anyinstall-test-game"))}},
		{Dirs: []string{"", strings.ToUpper(game) + string(filepath.Separator)}},
	} {
		if !GameRunning(q) {
			t.Errorf("not found: %+v", q)
		}
	}
	for _, q := range []Query{
		{Dirs: []string{filepath.Join(dir, "Common", "My")}}, // only the start of the name
		{Dirs: []string{""}, Names: []string{""}, Args: []string{""}},
		{Args: []string{"anyinstall-test-game"}}, // not a Java process
	} {
		if GameRunning(q) {
			t.Errorf("wrongly found: %+v", q)
		}
	}
	if runtime.GOOS != "windows" { // links need special rights there
		link := filepath.Join(dir, "link")
		os.Symlink(filepath.Join(dir, "Common"), link)
		if !GameRunning(Query{Dirs: []string{filepath.Join(link, "My Game")}}) {
			t.Error("not found through a linked library")
		}
	}
	cmd.Process.Kill()
	cmd.Wait()
	if GameRunning(byDir) {
		t.Error("still found after the game was closed")
	}
}

func TestGameRunningJava(t *testing.T) {
	dir := t.TempDir()
	mc := filepath.Join(dir, "Roaming", ".minecraft")
	// Longer than the first buffer on Windows.
	runGame(t, filepath.Join(dir, "runtime", exe("javaw")), "-cp", strings.Repeat("x", 9000), "--gameDir", mc, "--ümlaut")
	if !GameRunning(Query{Args: []string{mc}}) {
		t.Error("Minecraft not found by its command line")
	}
	if !GameRunning(Query{Args: []string{"--ÜMLAUT"}}) {
		t.Error("end of the command line not found")
	}
	if GameRunning(Query{Args: []string{mc + "2"}}) {
		t.Error("found another Minecraft folder")
	}
}

func TestGameRunningProton(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Proton only exists on Linux")
	}
	dir := t.TempDir()
	game := filepath.Join(dir, "common", "ELDEN RING", "Game")
	b, _ := os.ReadFile(os.Args[0])
	wine := filepath.Join(dir, "proton", "wine64-preloader")
	os.MkdirAll(filepath.Dir(wine), 0o755)
	os.WriteFile(wine, b, 0o755)
	inWine := "Z:" + strings.ReplaceAll(filepath.Join(game, "eldenring.exe"), "/", `\`)
	for _, args := range [][]string{
		{inWine, "-x"},
		{"python3", "proton", "waitforexitandrun", filepath.Join(game, "eldenring.exe")},
	} {
		cmd := &exec.Cmd{Path: wine, Args: args, Env: append(os.Environ(), "SYS_TEST_GAME=1")}
		launch(t, cmd)
		if !GameRunning(Query{Dirs: []string{game}}) {
			t.Errorf("not found by folder: %v", args)
		}
		cmd.Process.Kill()
		cmd.Wait()
	}
	// An editor or file manager that shows the folder is not the game.
	launch(t, &exec.Cmd{Path: wine, Args: []string{"editor", filepath.Join(game, "Mods", "a.xml"), game}, Env: append(os.Environ(), "SYS_TEST_GAME=1")})
	if GameRunning(Query{Dirs: []string{game}}) {
		t.Error("an editor counts as the game")
	}
}

func TestErrorKind(t *testing.T) {
	num := func(windows, other syscall.Errno) error {
		if runtime.GOOS == "windows" {
			return windows
		}
		return other
	}
	denied := num(5, syscall.EACCES)
	moving := "permission"
	if runtime.GOOS == "windows" {
		moving = "in_use" // that is what Windows says when a file inside is open
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{errors.New("something else"), ""},
		{fs.ErrNotExist, ""},
		{&fs.PathError{Op: "write", Path: "x", Err: num(112, syscall.ENOSPC)}, "disk_full"},
		{&fs.PathError{Op: "write", Path: "x", Err: num(39, syscall.EDQUOT)}, "disk_full"},
		{&fs.PathError{Op: "open", Path: "x", Err: num(32, syscall.ETXTBSY)}, "in_use"},
		{&os.LinkError{Op: "rename", Old: "x", New: "y", Err: num(33, syscall.EBUSY)}, "in_use"},
		{&fs.PathError{Op: "open", Path: "x", Err: num(19, syscall.EROFS)}, "read_only"},
		{&fs.PathError{Op: "open", Path: "x", Err: num(206, syscall.ENAMETOOLONG)}, "path_too_long"},
		{&fs.PathError{Op: "mkdir", Path: "x", Err: denied}, "permission"},
		{&os.LinkError{Op: "rename", Old: "x", New: "y", Err: denied}, moving},
		{&fs.PathError{Op: "unlinkat", Path: "x", Err: denied}, moving},
	} {
		if got := ErrorKind(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
		if c.err != nil {
			if got := ErrorKind(fmt.Errorf("mod: %w", errors.Join(c.err))); got != c.want {
				t.Errorf("wrapped %v: %q, want %q", c.err, got, c.want)
			}
		}
	}
}

// Finding 133: the demo started the real game.
func TestDemoStartsNothing(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing could be started anyway
	t.Setenv("ANYINSTALL_DEMO", "x")
	if err := Open("steam://rungameid/251570"); err != nil {
		t.Errorf("Open tried to start Steam: %v", err)
	}
	if err := Start(filepath.Join(t.TempDir(), "game.exe")); err != nil {
		t.Errorf("Start tried to start a program: %v", err)
	}
}

func TestOpenMissingFolder(t *testing.T) {
	if err := Open(filepath.Join(t.TempDir(), "not there")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v", err)
	}
}

func TestOpenReportsFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if Open("https://example.invalid") == nil {
		t.Error("no error without xdg-open")
	}
	os.WriteFile(filepath.Join(bin, "xdg-open"), []byte("#!/bin/sh\nexit 4\n"), 0o755)
	if Open("https://example.invalid") == nil {
		t.Error("no error although xdg-open failed")
	}
	os.WriteFile(filepath.Join(bin, "xdg-open"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	if err := Open("https://example.invalid"); err != nil {
		t.Error(err)
	}
}
