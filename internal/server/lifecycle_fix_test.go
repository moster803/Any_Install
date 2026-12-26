package server

import (
	"io"
	"net/http"
	"testing"
	"time"
)

// clock drives a lifecycle like the main loop does: a look every 2 seconds.
type clock struct {
	l   lifecycle
	now time.Time
}

func newClock() *clock {
	c := &clock{now: time.Now()}
	c.l.start(c.now)
	return c
}

// run lets time pass and reports after how long the program would end, or
// -1 if it goes on.
func (c *clock) run(d time.Duration) time.Duration {
	for t := time.Duration(0); t < d; t += 2 * time.Second {
		c.now = c.now.Add(2 * time.Second)
		if c.l.shouldExit(c.now) {
			return t + 2*time.Second
		}
	}
	return -1
}

func TestNoExitWhileSomethingIsChanged(t *testing.T) {
	c := newClock()
	c.l.ping("a", c.now)
	if !c.l.begin() {
		t.Fatal("change refused")
	}
	c.l.bye("a", c.now)
	if after := c.run(30 * time.Minute); after >= 0 {
		t.Fatalf("ended %v after the window was closed, in the middle of an install", after)
	}
	c.l.end()
	if after := c.run(time.Minute); after < 0 || after > 4*time.Second {
		t.Errorf("after the install: ended after %v", after)
	}
	if c.l.begin() {
		t.Error("a change was started although the program is ending")
	}
	if c.l.ping("b", c.now) {
		t.Error("a second start must not count on a program that is ending")
	}
}

func TestExitAfterClosing(t *testing.T) {
	for _, id := range []string{"a", ""} { // "": an interface without page ids
		c := newClock()
		c.l.ping(id, c.now)
		c.l.bye(id, c.now)
		if after := c.run(time.Minute); after < 8*time.Second || after > 12*time.Second {
			t.Errorf("page %q closed: ended after %v", id, after)
		}
		c = newClock()
		c.l.ping(id, c.now)
		c.l.bye(id, c.now)
		c.now = c.now.Add(time.Second)
		c.l.ping(id, c.now) // reloaded
		if after := c.run(2 * time.Minute); after >= 0 {
			t.Errorf("page %q reloaded: ended after %v", id, after)
		}
		if after := c.run(5 * time.Minute); after < 0 {
			t.Errorf("page %q crashed: never ended", id)
		}
	}
	if c := newClock(); c.run(150*time.Second) >= 0 || c.run(time.Minute) < 0 {
		t.Error("a window that never opens must end the program after 3 minutes")
	}
}

// On Windows the clock goes on during sleep. The window needs time to
// answer after waking up, also if it had not opened yet.
func TestNoExitAfterSleep(t *testing.T) {
	for _, opened := range []bool{true, false} {
		c := newClock()
		c.run(4 * time.Second)
		if opened {
			c.l.ping("a", c.now)
		}
		for i := 0; i < 3; i++ {
			c.now = c.now.Add(8 * time.Hour)
			if after := c.run(30 * time.Second); after >= 0 {
				t.Fatalf("opened %v: ended %v after waking up", opened, after)
			}
		}
		c.l.ping("a", c.now)
		if after := c.run(2 * time.Minute); after >= 0 {
			t.Errorf("opened %v: ended although the page is back", opened)
		}
	}
	c := newClock()
	c.l.ping("a", c.now)
	c.l.bye("a", c.now)
	c.now = c.now.Add(8 * time.Hour)
	if after := c.run(time.Minute); after < 0 || after > 10*time.Second {
		t.Errorf("closed just before sleeping: ended after %v", after)
	}
}

func TestClosingOneOfTwoWindows(t *testing.T) {
	c := newClock()
	c.l.ping("first", c.now)
	c.run(time.Minute)
	// The program is started again, a second window opens and is closed.
	// The first one is in the background and only answers once a minute.
	c.l.ping("first", c.now)
	c.l.ping(PageOpening, c.now)
	c.l.ping("second", c.now)
	c.l.bye("second", c.now)
	if after := c.run(58 * time.Second); after >= 0 {
		t.Fatalf("closing the second window ended the program after %v", after)
	}
	c.l.ping("first", c.now)
	c.l.bye("first", c.now)
	if after := c.run(time.Minute); after < 0 || after > 12*time.Second {
		t.Errorf("both closed: ended after %v", after)
	}
}

func TestSecondStartWhileEnding(t *testing.T) {
	c := newClock()
	c.l.ping("a", c.now)
	c.l.bye("a", c.now)
	c.run(4 * time.Second)
	c.l.ping(PageOpening, c.now) // the new window takes a while
	if after := c.run(time.Minute); after >= 0 {
		t.Fatalf("ended after %v although a window is about to open", after)
	}
}

// The real way: the window is closed while a file is still being copied.
func TestCloseDuringRequest(t *testing.T) {
	s, base, _ := testServer(t)
	body, w := io.Pipe()
	done := make(chan int)
	go func() {
		req, _ := http.NewRequest("POST", base+"/api/import?name=slow.zip", body)
		req.Header.Set("X-Token", s.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	if _, err := w.Write([]byte("PK")); err != nil {
		t.Fatal(err)
	}
	running := func() int { s.life.mu.Lock(); defer s.life.mu.Unlock(); return s.life.running }
	for i := 0; i < 100 && running() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	call(t, s, "GET", base+"/api/ping?id=x", nil, nil)
	call(t, s, "POST", base+"/api/bye?id=x", nil, nil)
	now := time.Now()
	for i := 1; i < 60; i++ {
		if s.life.shouldExit(now.Add(time.Duration(i) * 2 * time.Second)) {
			t.Fatal("the program would end in the middle")
		}
	}
	w.Close()
	if code := <-done; code != http.StatusOK {
		t.Errorf("import: %d", code)
	}
	if running() != 0 {
		t.Error("the finished request still counts")
	}
}
