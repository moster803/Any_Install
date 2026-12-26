package server

import (
	"bytes"
	"encoding/json"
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
	start, total int64  // bytes, total is 0 when nothing is installed
	run          string // id of the running install, chosen by the page
	last         answer // of the install before
}

// answer is what an install told the page that started it. Standby cuts
// that connection, and then the page asks for it again.
type answer struct {
	run    string
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// answerWriter keeps a copy of an answer.
type answerWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *answerWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *answerWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

// remembered wraps the handler that installs: it can take long, so the
// computer stays awake, and the answer is kept for a page that lost it.
func (s *Server) remembered(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer sys.KeepAwake()()
		run := r.Header.Get("X-Run")
		p := &s.progress
		p.mu.Lock()
		p.run = run
		p.mu.Unlock()
		a := &answerWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.run == run {
				p.run = ""
			}
			p.last = answer{run, a.status, a.body.Bytes()}
		}()
		h(a, r)
	}
}

func (p *progress) set(total int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.start, p.total = archive.Unpacked.Load(), total
}

// handleProgress does not wait for opMu, which the install holds.
func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	p := &s.progress
	p.mu.Lock()
	defer p.mu.Unlock()
	resp := map[string]any{"done": min(archive.Unpacked.Load()-p.start, p.total), "total": p.total, "run": p.run}
	if run := r.URL.Query().Get("run"); run != "" && run == p.last.run && json.Valid(p.last.Body) {
		resp["answer"] = p.last
	}
	writeJSON(w, resp)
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

var (
	freeSpace = sys.FreeSpace
	sameDrive = sys.SameDrive
)

// modSize is what one mod needs on the drive it goes to.
type modSize struct {
	dst  string
	need int64
}

// roomFor reports whether there is room for an install. Each mod is
// unpacked next to the backups in root and then moved into place. What it
// replaces stays as a backup, so on the same drive nothing gets free. On
// another drive nobody knows beforehand how much that is, and a wrong "no"
// would be worse than an install that stops and takes itself back.
func roomFor(root string, mods []modSize) *spaceError {
	var stay, pass int64
	for _, m := range mods {
		if sameDrive(root, m.dst) {
			stay += m.need
		} else {
			pass = max(pass, m.need) // one after the other
		}
	}
	need := stay + pass
	if need < checkSpaceFrom {
		return nil
	}
	if free, ok := freeSpace(root); ok && free < need {
		return &spaceError{root, need, free}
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
	var mods []modSize
	var total int64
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
		size, files := sizeOf(x.src, list, plan)
		total += size
		if len(plan.Ops) > 0 {
			mods = append(mods, modSize{plan.Ops[0].Dst, size + files*4096}) // every file fills whole blocks
		}
	}
	if err := roomFor(root, mods); err != nil {
		return err
	}
	s.progress.set(total)
	return nil
}
