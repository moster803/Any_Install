package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
)

// Browsers do not reveal where a file dropped onto the window lies, so it
// is copied into the imports folder. The copy is only deleted when all of
// its mods are installed, and not before the next start, so that it is
// still there after an undo.

func (s *Server) importsDir() string { return filepath.Join(s.DataDir, "imports") }

// doneFile lists the copies that are not needed anymore: file name -> id
// of the game they were installed for. Names with a dot in front are not
// listed as downloads.
func (s *Server) doneFile() string { return filepath.Join(s.importsDir(), ".installed.json") }

func (s *Server) doneImports() map[string]string {
	done := map[string]string{}
	if b, err := os.ReadFile(s.doneFile()); err == nil {
		_ = json.Unmarshal(b, &done)
	}
	return done
}

func (s *Server) saveDoneImports(done map[string]string) {
	b, _ := json.Marshal(done)
	if len(done) == 0 {
		os.Remove(s.doneFile())
	} else if err := os.WriteFile(s.doneFile(), b, 0o644); err != nil {
		log.Printf("imports: %v", err)
	}
}

// cleanImports runs at the start of the program.
func (s *Server) cleanImports() {
	s.changeDoneImports(func(done map[string]string) {
		for name := range done {
			p := filepath.Join(s.importsDir(), name)
			if !s.isImport(p) {
				delete(done, name)
			} else if err := os.Remove(p); err == nil || os.IsNotExist(err) {
				delete(done, name)
			}
		}
	})
	// Copies that were interrupted.
	ents, _ := os.ReadDir(s.importsDir())
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".new-") || strings.HasSuffix(e.Name(), ".part") {
			os.Remove(filepath.Join(s.importsDir(), e.Name()))
		}
	}
}

// markImports notes the dropped-in files of which every mod is installed
// now. The caller holds opMu.
func (s *Server) markImports(g games.Game, loc games.Location, m *install.Manager, inst []games.Installed, mods []wantedMod) {
	done := s.doneImports()
	changed := false
	for _, x := range mods {
		name := filepath.Base(x.src.path)
		if !x.src.imported || done[name] != "" {
			continue
		}
		// Variants count as installed when one of them is.
		open := map[string]bool{}
		for _, f := range s.analyze(g, x.src).found {
			status, _, _ := g.Status(loc, inst, f, m)
			id := groupOf(f, "")
			switch {
			case status == games.StatusInstalled || status == games.StatusOlder || justInstalled(mods, x.src.path, id):
				open[id] = false
			case status == games.StatusNew || status == games.StatusUpdate:
				if _, seen := open[id]; !seen {
					open[id] = true
				}
			}
		}
		all := true
		for _, o := range open {
			all = all && !o
		}
		if all {
			done[name] = g.ID()
			changed = true
		}
	}
	if changed {
		s.saveDoneImports(done)
	}
}

func justInstalled(mods []wantedMod, p, group string) bool {
	for _, x := range mods {
		if x.src.path == p && groupOf(x.f, "") == group {
			return true
		}
	}
	return false
}

// unmarkImports keeps the files of a game after an undo: their mods may be
// gone again.
func (s *Server) unmarkImports(g games.Game) {
	s.changeDoneImports(func(done map[string]string) {
		for name, id := range done {
			if id == g.ID() {
				delete(done, name)
			}
		}
	})
}

func (s *Server) changeDoneImports(change func(map[string]string)) {
	done := s.doneImports()
	n := len(done)
	if change(done); len(done) != n {
		s.saveDoneImports(done)
	}
}

// isImport makes sure that a path is a dropped-in file and nothing else in
// the data folder.
func (s *Server) isImport(p string) bool {
	p = filepath.Clean(p)
	return samePath(filepath.Dir(p), s.importsDir()) && !strings.HasPrefix(filepath.Base(p), ".")
}

// handleImport stores a file dropped onto the window. The page scans again
// afterwards and finds the file by its path, among the mods or among the
// other files.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(filepath.Clean("/" + r.URL.Query().Get("name")))
	name = strings.TrimLeft(name, ".") // hidden files are not listed
	if name == "" || name == string(filepath.Separator) || !archive.SupportedExt(name) {
		fail(w, http.StatusBadRequest, "unsupported_file", nil, "file", name)
		return
	}
	bad := func(err error) { fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", name) }
	if err := os.MkdirAll(s.importsDir(), 0o755); err != nil {
		bad(err)
		return
	}
	f, err := os.CreateTemp(s.importsDir(), ".new-*")
	if err != nil {
		bad(err)
		return
	}
	_, err = io.Copy(f, r.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	dst := filepath.Join(s.importsDir(), name)
	if err == nil {
		err = s.placeImport(f.Name(), dst)
	}
	if err != nil {
		os.Remove(f.Name())
		bad(err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": dst, "file": name})
}

// placeImport moves a complete copy to its name. A file of the same name is
// replaced, but not while an install or a scan is reading it.
func (s *Server) placeImport(tmp, dst string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	err := os.Rename(tmp, dst)
	// A virus scanner holds new files for a moment.
	for i := 0; i < 10 && err != nil; i++ {
		time.Sleep(200 * time.Millisecond)
		err = os.Rename(tmp, dst)
	}
	if err == nil {
		s.changeDoneImports(func(done map[string]string) { delete(done, filepath.Base(dst)) })
	}
	return err
}

// handleForgetImports deletes the copy of a dropped-in file.
func (s *Server) handleForgetImports(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	if !s.isImport(req.Path) {
		fail(w, http.StatusBadRequest, "failed", nil)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.importsMu.Lock()
	defer s.importsMu.Unlock()
	p := filepath.Clean(req.Path)
	if err := os.RemoveAll(p); err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", filepath.Base(p))
		return
	}
	s.changeDoneImports(func(done map[string]string) { delete(done, filepath.Base(p)) })
	writeJSON(w, map[string]any{"ok": true})
}
