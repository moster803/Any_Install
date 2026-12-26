package sys

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPickedFolder(t *testing.T) {
	want := `D:\Größe, Übung & 'Mods'`
	p, err := pickedFolder("OK " + base64.StdEncoding.EncodeToString([]byte(want)) + "\r\n")
	if err != nil || p != want {
		t.Errorf("%q, %v", p, err)
	}
	if _, err := pickedFolder("CANCEL\r\n"); !errors.Is(err, ErrCancelled) {
		t.Errorf("cancel: %v", err)
	}
	for _, out := range []string{"", "OK ", "New-Object : not allowed"} {
		if _, err := pickedFolder(out); !errors.Is(err, ErrNoPicker) {
			t.Errorf("%q: %v", out, err)
		}
	}
}

func TestOwnProcess(t *testing.T) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	exe, _ := os.Executable()
	// Not compared as text: the folder may have a short name (RUNNER~1).
	p := programPath(h)
	got, err1 := os.Stat(p)
	want, err2 := os.Stat(exe)
	if err1 != nil || err2 != nil || !os.SameFile(got, want) {
		t.Errorf("program = %q, want %q", p, exe)
	}
	if c := commandLine(h); !strings.Contains(c, filepath.Base(os.Args[0])) {
		t.Errorf("command line = %q", c)
	}
}

// What Windows really reports for an open file.
func TestErrorKindOfOpenFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Mod")
	os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, "a.dll"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for what, err := range map[string]error{
		"rename folder": os.Rename(dir, dir+"2"),
		"rename file":   os.Rename(f.Name(), f.Name()+"2"),
		"delete file":   os.Remove(f.Name()),
		"delete folder": os.RemoveAll(dir),
	} {
		if err == nil || ErrorKind(err) != "in_use" {
			t.Errorf("%s: %v -> %q", what, err, ErrorKind(err))
		}
	}
}
