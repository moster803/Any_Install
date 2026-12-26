// Any Install finds game mods in the download folder and installs them in
// the right place. Run it, and a window opens.
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/demo"
	"github.com/moster803/Any_Install/internal/paths"
	"github.com/moster803/Any_Install/internal/server"
	"github.com/moster803/Any_Install/internal/sys"
	"github.com/moster803/Any_Install/internal/window"
)

// version is set when building a release.
var version = "dev"

//go:embed web
var webFS embed.FS

type instance struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func main() {
	port := flag.Int("port", 0, "port for the local server (0 = random)")
	noWindow := flag.Bool("no-window", false, "do not open a window, only print the address")
	showVersion := flag.Bool("version", false, "print the version")
	demoMode := flag.Bool("demo", false, "try the program with example games and mods (nothing real is changed)")
	flag.Parse()
	if *showVersion {
		fmt.Println("Any Install", version)
		return
	}
	if *noWindow {
		os.Setenv("ANYINSTALL_NO_BROWSER", "1")
	}
	if *demoMode {
		root := filepath.Join(os.TempDir(), "AnyInstall-Demo")
		os.RemoveAll(root)
		env, err := demo.Build(root)
		if err != nil {
			sys.MessageBox("Any Install", "Demo: "+err.Error())
			os.Exit(1)
		}
		for k, v := range env {
			os.Setenv(k, v)
		}
		fmt.Println("Demo:", root)
	}

	dataDir := paths.DataDir()
	setupLog(dataDir)
	log.Printf("Any Install %s starting, data in %s", version, dataDir)

	// Already running? Then just show the existing window again.
	instFile := filepath.Join(dataDir, "instance.json")
	if v := runningVersion(instFile); v != "" && v != version && !waitForEnd(instFile, v) {
		return
	}
	if inst, ok := running(instFile); ok {
		log.Printf("already running, process %d", inst.PID)
		if _, err := window.Open(inst.URL); err != nil {
			sys.MessageBox("Any Install", "Any Install läuft bereits: "+inst.URL)
		}
		return
	}

	web, _ := fs.Sub(webFS, "web")
	srv := server.New(version, dataDir, paths.DownloadsDir(), web)
	url, err := srv.Listen(*port)
	if err != nil {
		log.Printf("listen: %v", err)
		sys.MessageBox("Any Install", "Any Install konnte nicht starten:\n"+err.Error())
		os.Exit(1)
	}
	b, _ := json.Marshal(instance{URL: url, Token: srv.Token, PID: os.Getpid()})
	_ = os.WriteFile(instFile, b, 0o600)
	_ = os.Chmod(instFile, 0o600) // a file left over from before keeps its rights
	defer os.Remove(instFile)

	fmt.Println("Any Install läuft / is running:", url)
	log.Printf("listening on %s", withoutToken(url)) // the log gets sent around
	if _, err := window.Open(url); err != nil {
		log.Printf("window: %v", err)
		sys.MessageBox("Any Install", "Bitte öffne diese Adresse im Browser / Please open in your browser:\n"+url)
	}

	if os.Getenv("ANYINSTALL_NO_BROWSER") != "" {
		select {} // headless mode for tests: run until killed
	}
	for !srv.ShouldExit() {
		time.Sleep(2 * time.Second)
	}
	log.Printf("window closed, exiting")
}

// waitForEnd asks the user to close the window of an older (or newer) Any
// Install, and waits until that is done. Showing its window instead would
// look as if the new version had changed nothing.
func waitForEnd(instFile, other string) bool {
	text := "Any Install %s läuft noch. Installiert es gerade etwas, warte erst, bis es fertig ist. Schließe dann sein Fenster und klicke hier auf OK. Any Install %s startet danach von selbst.\n\n" +
		"Any Install %[1]s is still running. If it is installing something, wait until that is finished. Then close its window and click OK here. Any Install %[2]s starts by itself after that."
	// It ends some seconds after its window was closed, or after three
	// minutes if the window crashed.
	for _, wait := range []int{30, 30, 200} {
		sys.MessageBox("Any Install", fmt.Sprintf(text, other, version))
		for range wait {
			if v := runningVersion(instFile); v == "" || v == version {
				return true
			}
			time.Sleep(time.Second)
		}
	}
	log.Printf("version %s is still running", other)
	sys.MessageBox("Any Install", fmt.Sprintf("Any Install %s arbeitet noch. Versuch es in ein paar Minuten noch einmal. Hilft das nicht, starte den Computer neu.\n\n"+
		"Any Install %[1]s is still working. Try again in a few minutes. If that does not help, restart the computer.", other))
	return false
}

// runningVersion returns the version of the instance that runs already, or
// "" if there is none. Unlike a ping, asking for the state does not keep a
// program alive whose window was just closed.
func runningVersion(instFile string) string {
	var st struct {
		Version string `json:"version"`
	}
	_, resp := ask(instFile, "/api/state", 10*time.Second)
	if resp == nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&st) != nil {
		return ""
	}
	return st.Version
}

// running checks whether another instance answers. That one then waits for
// the new window.
func running(instFile string) (instance, bool) {
	inst, resp := ask(instFile, "/api/ping?id="+server.PageOpening, 2*time.Second)
	if resp == nil {
		return inst, false
	}
	resp.Body.Close()
	return inst, resp.StatusCode == http.StatusOK
}

// ask sends a request to the instance that wrote instFile. The response is
// nil if it does not answer.
func ask(instFile, path string, wait time.Duration) (instance, *http.Response) {
	var inst instance
	b, err := os.ReadFile(instFile)
	if err != nil || json.Unmarshal(b, &inst) != nil || inst.URL == "" {
		return inst, nil
	}
	req, err := http.NewRequest("GET", withoutToken(inst.URL)+path, nil)
	if err != nil {
		return inst, nil
	}
	req.Header.Set("X-Token", inst.Token)
	resp, err := (&http.Client{Timeout: wait}).Do(req)
	if err != nil {
		return inst, nil
	}
	return inst, resp
}

// withoutToken cuts the access key off a start URL.
func withoutToken(url string) string {
	base, _, _ := strings.Cut(url, "/?t=")
	return base
}

// setupLog writes a small log file that can be sent along with a problem
// report.
func setupLog(dataDir string) {
	p := filepath.Join(dataDir, "anyinstall.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		os.Rename(p, p+".old")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_ = os.Chmod(p, 0o600) // logs of older versions could be read by everyone
	log.SetOutput(io.MultiWriter(f, os.Stderr))
}
