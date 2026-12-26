// Package sys wraps the few operating system features the program needs:
// opening folders and links, starting programs, finding running games and
// showing a folder picker.
package sys

import "errors"

// Query describes a running game. A process matches if one of the fields
// fits.
type Query struct {
	Names []string // file names of programs, for example "eldenring.exe"
	Dirs  []string // the program lies in one of these folders
	Args  []string // a Java process whose command line contains this text
}

// GameRunning reports whether a process matches the query.
func GameRunning(q Query) bool {
	return Running(q.Names)
}

// ErrorKind tells what went wrong with a file, independent of the system's
// language: "in_use", "disk_full", "permission", "read_only",
// "path_too_long", or "" if it is something else.
func ErrorKind(err error) string {
	return ""
}

// ErrNoPicker is returned when no folder picker is available.
var ErrNoPicker = errors.New("no folder picker available")

// ErrCancelled is returned when the user closes the folder picker.
var ErrCancelled = errors.New("cancelled")
