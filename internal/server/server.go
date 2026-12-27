// Package server serves the user interface and its JSON API on
// 127.0.0.1. Every API call needs the random token from the start URL, and
// requests from other hosts are refused, so other websites cannot talk to
// the program.
package server

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/steam"
	"github.com/moster803/Any_Install/internal/sys"
)

// Settings are stored in settings.json in the data folder.
type Settings struct {
	Lang         string            `json:"lang,omitempty"`
	Game         string            `json:"game,omitempty"`
	GamePaths    map[string]string `json:"gamePaths,omitempty"`
	ExtraFolders []string          `json:"extraFolders,omitempty"`
}

// Server is the running program.
type Server struct {
	Version  string
	DataDir  string
	Download string
	Token    string

	web       fs.FS
	mu        sync.Mutex   // guards settings
	opMu      sync.Mutex   // one install, removal or undo at a time
	importsMu sync.RWMutex // dropped-in files are replaced only while nobody reads them; lock opMu first
	settings  Settings
	cache     downloadCache
	client    *http.Client

	life     lifecycle
	progress progress
}

// New creates a server.
func New(version, dataDir, downloads string, web fs.FS) *Server {
	s := &Server{
		Version:  version,
		DataDir:  dataDir,
		Download: downloads,
		Token:    randomToken(),
		web:      web,
		client:   &http.Client{Timeout: 30 * time.Second},
	}
	s.life.start(time.Now())
	s.loadSettings()
	s.loadCache()
	s.cleanImports()
	return s
}

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) settingsPath() string { return filepath.Join(s.DataDir, "settings.json") }

func (s *Server) loadSettings() {
	b, err := os.ReadFile(s.settingsPath())
	if err == nil {
		_ = json.Unmarshal(b, &s.settings)
	}
	if s.settings.GamePaths == nil {
		s.settings.GamePaths = map[string]string{}
	}
}

func (s *Server) saveSettings() error {
	if err := os.MkdirAll(s.DataDir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s.settings, "", "  ")
	return os.WriteFile(s.settingsPath(), b, 0o644)
}

// env collects what the games need to find themselves.
func (s *Server) env() *games.Env {
	s.mu.Lock()
	custom := map[string]string{}
	for k, v := range s.settings.GamePaths {
		custom[k] = v
	}
	s.mu.Unlock()
	return &games.Env{Steam: steam.Find(), Custom: custom, HTTP: s.client}
}

// Listen starts serving on a random local port and returns the start URL.
// The URL contains the access key, so it must not be written to the log.
func (s *Server) Listen(port int) (string, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	srv := &http.Server{
		Handler:           s.handler(addr),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("server: %v", err)
		}
	}()
	return "http://" + addr + "/?t=" + s.Token, nil
}

func (s *Server) handler(addr string) http.Handler {
	mux := http.NewServeMux()
	api := map[string]http.HandlerFunc{
		"GET /api/ping":         s.handlePing,
		"POST /api/bye":         s.handleBye,
		"GET /api/state":        s.handleState,
		"POST /api/settings":    s.handleSettings,
		"POST /api/game-path":   s.handleGamePath,
		"POST /api/folders":     s.handleFolders,
		"GET /api/scan":         s.handleScan,
		"GET /api/installed":    s.handleInstalled,
		"GET /api/progress":     s.handleProgress,
		"POST /api/open":        s.handleOpen,
		"POST /api/launch":      s.handleLaunch,
		"GET /api/cover/{game}": s.handleCover,
		// These change files. The program must not end in the middle.
		"POST /api/install":        s.changing(s.remembered(s.handleInstall)),
		"POST /api/toggle":         s.changing(s.handleToggle),
		"POST /api/remove":         s.changing(s.handleRemove),
		"POST /api/purge":          s.changing(s.handlePurge),
		"POST /api/repair":         s.changing(s.handleRepair),
		"POST /api/undo":           s.changing(s.handleUndo),
		"POST /api/coop-password":  s.changing(s.handleCoopPassword),
		"POST /api/fabric":         s.changing(s.handleFabric),
		"POST /api/import":         s.changing(s.handleImport),
		"POST /api/forget-imports": s.changing(s.handleForgetImports),
	}
	for pattern, h := range api {
		mux.HandleFunc(pattern, h)
	}
	mux.Handle("GET /", http.FileServerFS(s.web))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only our own address: protects against DNS rebinding.
		if r.Host != addr && r.Host != strings.Replace(addr, "127.0.0.1", "localhost", 1) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			tok := r.Header.Get("X-Token")
			if tok == "" {
				tok = r.URL.Query().Get("t") // images and sendBeacon cannot set headers
			}
			if tok != s.Token {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// apiError is sent to the interface, which shows a translated text for
// Code and Detail as technical information.
type apiError struct {
	Code   string            `json:"error"`
	Detail string            `json:"detail,omitempty"`
	Params map[string]string `json:"params,omitempty"`
}

func fail(w http.ResponseWriter, status int, code string, err error, params ...string) {
	e := apiError{Code: code}
	if err != nil {
		e.Detail = err.Error()
		log.Printf("%s: %v", code, err)
	}
	if len(params) > 1 {
		e.Params = map[string]string{}
		for i := 0; i+1 < len(params); i += 2 {
			e.Params[params[i]] = params[i+1]
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(e)
}

// errorCode maps an error to a code the interface can translate.
func errorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, archive.ErrEncrypted):
		return "encrypted"
	case errors.Is(err, archive.ErrUnsafe):
		return "unsafe"
	case errors.Is(err, archive.ErrMultiPart):
		return "multi_part"
	case errors.Is(err, archive.ErrWrongType):
		return "wrong_type"
	case errors.Is(err, archive.ErrDamaged):
		return "broken"
	case errors.Is(err, archive.ErrMethod):
		return "archive_method"
	case errors.Is(err, install.ErrDriveMissing):
		return "drive_missing"
	case errors.Is(err, install.ErrOutside):
		return "outside"
	case errors.Is(err, install.ErrNothingToUndo):
		return "nothing_to_undo"
	case errors.Is(err, games.ErrLauncherNotRun):
		return "launcher_not_run"
	case errors.Is(err, games.ErrLauncherRunning):
		return "launcher_running"
	case errors.Is(err, games.ErrOtherLauncher):
		return "other_launcher"
	case errors.Is(err, games.ErrOffline):
		return "offline"
	case errors.Is(err, games.ErrNoVersion):
		return "no_version"
	case errors.Is(err, games.ErrStartGameFirst):
		return "start_game_first"
	case errors.Is(err, games.ErrNoCoopLauncher):
		return "no_coop_launcher"
	}
	// in_use, disk_full, permission, read_only, path_too_long
	if kind := sys.ErrorKind(err); kind != "" {
		return kind
	}
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "permission"
	case errors.Is(err, fs.ErrExist):
		return "exists"
	case errors.Is(err, zip.ErrFormat), errors.Is(err, zip.ErrChecksum), errors.Is(err, io.ErrUnexpectedEOF):
		return "broken"
	}
	// Only the innermost message counts. The ones around it can contain
	// paths and names of mods ("Badlands").
	msg := strings.ToLower(innermost(err).Error())
	switch {
	case strings.Contains(msg, "being used by another process"):
		return "in_use"
	case strings.Contains(msg, "no space left"), strings.Contains(msg, "not enough space"):
		return "disk_full"
	case strings.Contains(msg, "unsupported"):
		return "failed" // not damaged, just unknown
	}
	for _, lib := range []string{"zip:", "sevenzip:", "rardecode:", "lzma:", "flate:", "bzip2", "zstd"} {
		if strings.HasPrefix(msg, lib) {
			return "broken"
		}
	}
	return "failed"
}

// innermost follows the wrapped errors to the first cause.
func innermost(err error) error {
	for {
		var next error
		switch e := err.(type) {
		case interface{ Unwrap() error }:
			next = e.Unwrap()
		case interface{ Unwrap() []error }:
			if list := e.Unwrap(); len(list) > 0 {
				next = list[len(list)-1]
			}
		}
		if next == nil {
			return err
		}
		err = next
	}
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}

// gameFor locates a game from a request parameter.
func (s *Server) gameFor(id string) (games.Game, games.Location, bool) {
	g := games.ByID(id)
	if g == nil {
		return nil, games.Location{}, false
	}
	loc := g.Locate(s.env())
	return g, loc, loc.Found
}
