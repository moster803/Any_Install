package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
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
	start, total int64         // bytes, total is 0 when nothing is installed
	runs         []*installRun // the latest ones, oldest first
}

// installRun is an install and what it told the page that started it.
// Standby cuts that connection, and then the page asks for it again.
type installRun struct {
	id     string          // chosen by the page
	ended  chan struct{}   // closed when the answer is there
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

func (r *installRun) running() bool { return r.Status == 0 }

// begin remembers a new install. known is true if this id was there before:
// a browser may send an order again when the connection breaks.
func (p *progress) begin(id string) (r *installRun, known bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r := p.find(id); r != nil {
		return r, true
	}
	r = &installRun{id: id, ended: make(chan struct{})}
	p.runs = append(p.runs, r)
	if len(p.runs) > 10 && !p.runs[0].running() {
		p.runs = p.runs[1:]
	}
	return r, false
}

func (p *progress) end(r *installRun, status int, body []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !json.Valid(body) {
		status, body = http.StatusInternalServerError, []byte(`{"error":"failed"}`)
	}
	r.Status, r.Body = status, body
	close(r.ended)
}

// find returns the install with this id, or nil. The caller holds mu.
func (p *progress) find(id string) *installRun {
	for _, r := range p.runs {
		if r.id == id {
			return r
		}
	}
	return nil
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
		id := r.Header.Get("X-Run")
		if id == "" {
			h(w, r)
			return
		}
		run, known := s.progress.begin(id)
		if known {
			<-run.ended
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(run.Status)
			_, _ = w.Write(run.Body)
			return
		}
		a := &answerWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() { s.progress.end(run, a.status, a.body.Bytes()) }()
		h(a, r)
	}
}

func (p *progress) set(total int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.start, p.total = archive.Unpacked.Load(), total
}

// handleProgress does not wait for opMu, which the install holds. It tells
// about the install the page asks for, or else about the running one.
func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	p := &s.progress
	p.mu.Lock()
	defer p.mu.Unlock()
	resp := map[string]any{"done": min(archive.Unpacked.Load()-p.start, p.total), "total": p.total, "run": ""}
	run := p.find(r.URL.Query().Get("run"))
	if run == nil && !r.URL.Query().Has("run") {
		// One after the other, so the oldest is the one that runs.
		if i := slices.IndexFunc(p.runs, (*installRun).running); i >= 0 {
			run = p.runs[i]
		}
	}
	if run != nil && run.running() {
		resp["run"] = run.id
	} else if run != nil {
		resp["answer"] = run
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
// here, the install itself will find out. gone are mods the install takes
// out first.
func (s *Server) prepare(g games.Game, loc games.Location, inst, gone []games.Installed, root string, want []wantedMod, opened sources) *spaceError {
	entries := map[string][]archive.Entry{}
	var mods []modSize
	var total, moved int64
	for _, it := range gone {
		for _, p := range it.Paths {
			if !sameDrive(root, p) { // has to be copied into the backup
				moved += install.SizeOf(p)
			}
		}
	}
	inst = games.Without(inst, gone)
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
	if moved > 0 {
		mods = append(mods, modSize{root, moved})
	}
	if err := roomFor(root, mods); err != nil {
		return err
	}
	s.progress.set(total)
	return nil
}
