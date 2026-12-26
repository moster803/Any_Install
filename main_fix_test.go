package main

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWithoutToken(t *testing.T) {
	if got := withoutToken("http://127.0.0.1:1234/?t=secret"); got != "http://127.0.0.1:1234" {
		t.Error(got)
	}
}

func TestLogIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps user folders private itself")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "anyinstall.log")
	os.WriteFile(p, []byte("from an older version\n"), 0o644)
	defer log.SetOutput(log.Writer())
	setupLog(dir)
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", st.Mode(), err)
	}
}
