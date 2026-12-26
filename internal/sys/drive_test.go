package sys

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSameDrive(t *testing.T) {
	dir := t.TempDir()
	if !SameDrive(dir, filepath.Join(dir, "not", "there", "yet")) {
		t.Error("a folder is on another drive than its parent")
	}
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/proc/self"); err == nil && SameDrive(dir, "/proc") {
			t.Error("/proc is on the same drive")
		}
	}
	KeepAwake()()
}
