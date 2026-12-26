package server

import (
	"net/http"
	"sync"
	"time"
)

// The program ends when its window is closed. It only knows that from the
// pages it serves: each one sends a sign of life every few seconds and
// says goodbye when it is closed.

// PageOpening is the page id that stands for a window that is about to
// open: at the start, and when the program is started a second time.
const PageOpening = "opening"

const (
	// A minimised window still sends a sign of life about once a minute.
	pageTimeout = 3 * time.Minute
	// A reload says goodbye too, but is back within a second.
	byeDelay = 8 * time.Second
	// The main loop looks every 2 seconds. A much longer pause means that
	// the computer was asleep.
	maxTick = 10 * time.Second
)

type lifecycle struct {
	mu      sync.Mutex
	pages   map[string]time.Duration // page id -> last sign of life
	byeAt   time.Duration
	running int  // requests that change files right now
	closing bool // the program is about to end

	// awake is a clock that stands still while the computer sleeps. On
	// Windows the normal one goes on, so after waking up every page would
	// seem to be gone.
	awake    time.Duration
	lastTick time.Time
}

func (l *lifecycle) start(now time.Time) {
	l.lastTick = now
	l.pages = map[string]time.Duration{PageOpening: 0}
	l.byeAt = -byeDelay - 1 // nobody has said goodbye yet
}

func (l *lifecycle) tick(now time.Time) time.Duration {
	if d := now.Sub(l.lastTick); d > 0 {
		l.awake += min(d, maxTick)
	}
	l.lastTick = now
	return l.awake
}

// ping notes a sign of life. It returns false if the program is ending.
func (l *lifecycle) ping(id string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing {
		return false
	}
	t := l.tick(now)
	// The expected window is there when a new page shows up. Pages without
	// an id cannot be told apart.
	if _, known := l.pages[id]; !known || id == "" {
		delete(l.pages, PageOpening)
	}
	l.pages[id] = t
	return true
}

func (l *lifecycle) bye(id string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.pages, id)
	l.byeAt = l.tick(now)
}

// shouldExit reports whether all windows are gone and nothing is being
// changed. After that no change is started anymore.
func (l *lifecycle) shouldExit(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.tick(now)
	for id, last := range l.pages {
		if t-last > pageTimeout {
			delete(l.pages, id)
		}
	}
	if l.running > 0 || len(l.pages) > 0 || t-l.byeAt <= byeDelay {
		return false
	}
	l.closing = true
	return true
}

func (l *lifecycle) begin() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing {
		return false
	}
	l.running++
	return true
}

func (l *lifecycle) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running--
}

// ShouldExit reports whether the program can end. The main loop asks every
// few seconds.
func (s *Server) ShouldExit() bool { return s.life.shouldExit(time.Now()) }

// changing wraps a handler that changes files: the program does not end
// while one is running, also when the window was closed long ago.
func (s *Server) changing(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.life.begin() {
			fail(w, http.StatusServiceUnavailable, "offline_app", nil)
			return
		}
		defer s.life.end()
		h(w, r)
	}
}

// pageID is the id a page has given itself, so that closing one of several
// windows does not end the program. Requests without one still work.
func pageID(r *http.Request) string {
	id := r.URL.Query().Get("id")
	return id[:min(len(id), 64)]
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	if !s.life.ping(pageID(r), time.Now()) {
		fail(w, http.StatusServiceUnavailable, "offline_app", nil)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "version": s.Version})
}

func (s *Server) handleBye(w http.ResponseWriter, r *http.Request) {
	s.life.bye(pageID(r), time.Now())
	w.WriteHeader(http.StatusNoContent)
}
