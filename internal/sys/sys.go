// Package sys wraps the few operating system features the program needs:
// opening folders and links, starting programs, finding running games and
// showing a folder picker.
package sys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Query describes a running game. A process matches if one of the fields
// fits.
type Query struct {
	Names []string // file names of programs, for example "eldenring.exe"
	Dirs  []string // the program lies in one of these folders
	Args  []string // a Java process whose command line contains this text
}

// ErrNoPicker is returned when no folder picker is available.
var ErrNoPicker = errors.New("no folder picker available")

// ErrCancelled is returned when the user closes the folder picker.
var ErrCancelled = errors.New("cancelled")

// FreeSpace returns how many bytes can still be written at p, which need
// not exist yet. ok is false if the system does not tell.
func FreeSpace(p string) (free int64, ok bool) {
	if p = existing(p); p == "" {
		return 0, false
	}
	return freeSpace(p)
}

// SameDrive reports whether two places, which need not exist yet, are
// surely on the same drive. Links lead to where they point.
func SameDrive(a, b string) bool {
	a, b = existing(a), existing(b)
	if a == "" || b == "" {
		return false
	}
	x, ok := drive(a)
	y, ok2 := drive(b)
	return ok && ok2 && x == y
}

// existing returns p or the closest folder above it that exists.
func existing(p string) string {
	for {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		up := filepath.Dir(p)
		if up == p {
			return ""
		}
		p = up
	}
}

// demo: "AnyInstall --demo" only pretends to have games, so it must not
// start real ones.
func demo() bool { return os.Getenv("ANYINSTALL_DEMO") != "" }

// Open opens a folder in the file manager or a link (also steam://) with
// the program that is registered for it.
func Open(target string) error {
	if strings.Contains(target, "://") {
		if demo() && strings.HasPrefix(target, "steam:") {
			return nil
		}
		return openLink(target)
	}
	if _, err := os.Stat(target); err != nil {
		return err
	}
	return openFolder(filepath.Clean(target))
}

// Start runs a program in its own folder.
func Start(exe string) error {
	if demo() {
		return nil
	}
	return start(exe)
}

// ---------- finding running games ----------

// matcher is a Query prepared for comparing it with many processes. Upper
// and lower case and the kind of slash do not matter.
type matcher struct {
	names map[string]bool
	dirs  []string
	args  []string
	self  string // our own program, which may lie in the game folder
}

func fold(p string) string {
	return strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
}

func newMatcher(q Query) matcher {
	m := matcher{names: map[string]bool{}}
	for _, n := range q.Names {
		if n != "" {
			m.names[strings.ToLower(n)] = true
		}
	}
	for _, d := range q.Dirs {
		if d == "" {
			continue
		}
		m.dirs = append(m.dirs, fold(filepath.Clean(d)))
		// The system reports the real place of a linked folder.
		if real, err := filepath.EvalSymlinks(d); err == nil {
			m.dirs = append(m.dirs, fold(real))
		}
	}
	for _, a := range q.Args {
		if a != "" {
			m.args = append(m.args, fold(a))
		}
	}
	if exe, err := os.Executable(); err == nil {
		m.self = fold(exe)
	}
	return m
}

// inDirs reports whether a program lies in one of the game's folders.
func (m matcher) inDirs(program string) bool {
	p := fold(program)
	if p == m.self {
		return false
	}
	for _, d := range m.dirs {
		if strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			return true
		}
	}
	return false
}

func (m matcher) inArgs(commandLine string) bool {
	c := fold(commandLine)
	for _, a := range m.args {
		if strings.Contains(c, a) {
			return true
		}
	}
	return false
}

func isJava(name string) bool {
	switch strings.ToLower(name) {
	case "java", "javaw", "java.exe", "javaw.exe":
		return true
	}
	return false
}
