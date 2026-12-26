//go:build !windows

package sys

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func openLink(target string) error   { return xdgOpen(target) }
func openFolder(target string) error { return xdgOpen(target) }

// xdgOpen waits a moment to see whether it worked: xdg-open ends with an
// error if there is no program for the link. On some desktops it stays
// open as long as the program it started.
func xdgOpen(target string) error {
	cmd := exec.Command("xdg-open", target)
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(3 * time.Second):
		return nil
	}
}

func start(exe string) error {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// GameRunning reports whether a process matches the query. Games running
// through Proton are Wine processes; there the command line tells the
// name and place of the game ("Z:\home\me\...\eldenring.exe").
func GameRunning(q Query) bool {
	m := newMatcher(q)
	self := strconv.Itoa(os.Getpid())
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		if filepath.Base(p) == self {
			continue
		}
		cmdline, _ := os.ReadFile(filepath.Join(p, "cmdline"))
		args := strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00")
		program := linuxPath(args[0])
		exe, _ := os.Readlink(filepath.Join(p, "exe"))
		exe = strings.TrimSuffix(exe, " (deleted)")
		comm, _ := os.ReadFile(filepath.Join(p, "comm"))
		if m.names[strings.ToLower(strings.TrimSpace(string(comm)))] ||
			m.names[strings.ToLower(filepath.Base(program))] ||
			m.names[strings.ToLower(filepath.Base(exe))] {
			return true
		}
		if m.inDirs(exe) || m.inDirs(program) {
			return true
		}
		// Proton's own helpers name the game further back.
		for _, a := range args[1:] {
			if strings.HasSuffix(strings.ToLower(a), ".exe") && m.inDirs(linuxPath(a)) {
				return true
			}
		}
		if (isJava(filepath.Base(program)) || isJava(filepath.Base(exe))) && m.inArgs(strings.Join(args, " ")) {
			return true
		}
	}
	return false
}

// linuxPath turns a path from inside Wine into a Linux path. Drive Z: is
// the whole computer.
func linuxPath(p string) string {
	if len(p) > 2 && (p[0] == 'Z' || p[0] == 'z') && p[1] == ':' {
		p = p[2:]
	}
	return strings.ReplaceAll(p, `\`, "/")
}

// ErrorKind tells what went wrong with a file, independent of the system's
// language: "in_use", "disk_full", "permission", "read_only",
// "path_too_long", or "" if it is something else.
func ErrorKind(err error) string {
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "disk_full"
	case errors.Is(err, syscall.EROFS):
		return "read_only"
	case errors.Is(err, syscall.EBUSY), errors.Is(err, syscall.ETXTBSY):
		return "in_use"
	case errors.Is(err, syscall.ENAMETOOLONG):
		return "path_too_long"
	case errors.Is(err, fs.ErrPermission):
		return "permission"
	}
	return ""
}

func freeSpace(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Blocks == 0 {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

func drive(p string) (uint64, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(p, &st); err != nil {
		return 0, false
	}
	return uint64(st.Dev), true
}

// KeepAwake is only needed on Windows; under Linux the page does it.
func KeepAwake() (release func()) { return func() {} }

// PickFolder uses zenity or kdialog when available.
func PickFolder(title string) (string, error) {
	var cmd *exec.Cmd
	if p, err := exec.LookPath("zenity"); err == nil {
		cmd = exec.Command(p, "--file-selection", "--directory", "--title="+title)
	} else if p, err := exec.LookPath("kdialog"); err == nil {
		cmd = exec.Command(p, "--getexistingdirectory", os.Getenv("HOME"), "--title", title)
	} else {
		return "", ErrNoPicker
	}
	out, err := cmd.Output()
	p := strings.TrimSpace(string(out))
	if err != nil || p == "" {
		return "", ErrCancelled
	}
	return p, nil
}

// ScreenSize is unknown on Linux; the window manager decides.
func ScreenSize() (int, int) { return 0, 0 }

// MessageBox prints to stderr and, because a program started by double
// click has no terminal, also shows a message with the first tool found.
func MessageBox(title, text string) {
	os.Stderr.WriteString(title + ": " + text + "\n")
	for _, c := range [][]string{
		{"zenity", "--info", "--no-markup", "--title=" + title, "--text=" + text},
		{"kdialog", "--title", title, "--msgbox", text},
		{"notify-send", title, text},
	} {
		if cmd := exec.Command(c[0], c[1:]...); cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
			return
		}
	}
}
