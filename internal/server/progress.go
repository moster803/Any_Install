package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/sys"
)

// progress tells how far the running install is. Overhauls of 7 Days to Die
// have more than ten gigabytes, and nobody waits minutes for a spinner.
type progress struct {
	mu           sync.Mutex
	start, total int64 // bytes, total is 0 when nothing is installed
}

func (p *progress) set(total int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.start, p.total = archive.Unpacked.Load(), total
}

// handleProgress does not wait for opMu, which the install holds.
func (s *Server) handleProgress(w http.ResponseWriter, _ *http.Request) {
	s.progress.mu.Lock()
	defer s.progress.mu.Unlock()
	done := min(archive.Unpacked.Load()-s.progress.start, s.progress.total)
	writeJSON(w, map[string]int64{"done": done, "total": s.progress.total})
}

// spaceError means that the drive is too full for an install.
type spaceError struct {
	dir        string
	need, free int64
}

func (e *spaceError) Error() string {
	return fmt.Sprintf("%s: %d bytes needed, %d free", e.dir, e.need, e.free)
}

// Small installs are not checked, as some drives do not tell the truth.
const checkSpaceFrom = 100 << 20

var freeSpace = sys.FreeSpace

// roomFor reports whether the drives of the game have room for an install.
// The files are unpacked next to the backups and then moved into place, so
// both places count. What gets replaced stays as a backup.
func roomFor(root string, plans []install.Plan, bytes, files int64) *spaceError {
	need := bytes + files*4096 // every file fills whole blocks
	if need < checkSpaceFrom {
		return nil
	}
	dirs := []string{root}
	if len(plans) > 0 && len(plans[0].Ops) > 0 {
		dirs = append(dirs, plans[0].Ops[0].Dst)
	}
	for _, dir := range dirs {
		if free, ok := freeSpace(dir); ok && free < need {
			return &spaceError{dir, need, free}
		}
	}
	return nil
}

// sizeOf adds up the files a plan takes from a download.
func sizeOf(src source, entries []archive.Entry, plan install.Plan) (bytes, files int64) {
	for _, op := range plan.Ops {
		switch op.Kind {
		case install.Remove:
			continue
		case install.PutSelf:
			bytes += src.info.Size()
			files++
			continue
		}
		for _, e := range entries {
			if !e.Dir && (op.Src == "" || e.Name == op.Src || strings.HasPrefix(e.Name, op.Src+"/")) {
				bytes += e.Size
				files++
			}
		}
	}
	return bytes, files
}

// prepare finds out how much an install will write. What cannot be told
// here, the install itself will find out.
func (s *Server) prepare(g games.Game, loc games.Location, inst []games.Installed, root string, want []wantedMod, opened sources) *spaceError {
	entries := map[string][]archive.Entry{}
	var plans []install.Plan
	var bytes, files int64
	for _, x := range want {
		plan, err := g.Plan(loc, inst, x.f)
		if err != nil {
			continue
		}
		list, ok := entries[x.src.path]
		if !ok {
			if src, err := opened.open(x.src.path); err == nil {
				list, _ = src.Entries()
			}
			entries[x.src.path] = list
		}
		b, n := sizeOf(x.src, list, plan)
		bytes, files = bytes+b, files+n
		plans = append(plans, plan)
	}
	if err := roomFor(root, plans, bytes, files); err != nil {
		return err
	}
	s.progress.set(bytes)
	return nil
}
