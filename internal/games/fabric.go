package games

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/sys"
)

// Fabric is set up the same way the official Fabric installer does it: a
// version file from Fabric's meta server goes into .minecraft/versions and
// a profile is added to the Minecraft Launcher. The launcher downloads
// Minecraft and the libraries itself on the first start.

var launcherProfileFiles = []string{"launcher_profiles.json", "launcher_profiles_microsoft_store.json"}

// ErrLauncherNotRun means the Minecraft Launcher has never been started,
// so there is no profile file to add Fabric to.
var ErrLauncherNotRun = errors.New("minecraft launcher has not been started yet")

// ErrLauncherRunning means the Minecraft Launcher is open. It keeps its
// profiles in memory and may overwrite the new one.
var ErrLauncherRunning = errors.New("minecraft launcher is running")

// ErrOtherLauncher means the game folder belongs to another launcher,
// where Fabric has to be set up.
var ErrOtherLauncher = errors.New("mod loaders are set up in the other launcher")

// launcherRunning is a variable so that tests do not depend on the
// programs running on the computer.
var launcherRunning = func() bool {
	return sys.GameRunning(sys.Query{Names: []string{"MinecraftLauncher.exe", "Minecraft.exe", "minecraft-launcher"}})
}

// ErrNoVersion means no Minecraft version fits the mods.
var ErrNoVersion = errors.New("no fitting Minecraft version found")

// ErrOffline means Fabric's servers could not be reached.
var ErrOffline = errors.New("fabric servers not reachable")

func fabricMeta() []string {
	if m := os.Getenv("ANYINSTALL_FABRIC_META"); m != "" {
		return []string{strings.TrimSuffix(m, "/") + "/"}
	}
	return []string{"https://meta.fabricmc.net/", "https://meta2.fabricmc.net/", "https://meta3.fabricmc.net/"}
}

func fetchJSON(client *http.Client, p string, v any) error {
	var lastErr error = ErrOffline
	for _, base := range fabricMeta() {
		resp, err := client.Get(base + p)
		if err != nil {
			lastErr = ErrOffline
			continue
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("fabric meta %s: %s", p, resp.Status)
			continue
		}
		return json.Unmarshal(b, v)
	}
	return lastErr
}

type gameVersion struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

// pickMC chooses the Minecraft version to set up. In this order it wants
// a version that suits
//   - as many of the mods to install as possible (reqs, their requirements)
//   - as many of the mods that are already there as possible (installed)
//   - a mod that names it (see namesVersion)
//   - the player, who has it already (have)
//
// and of those the newest one.
func pickMC(reqs, installed []string, have map[string]bool, versions []gameVersion) string {
	matching := func(reqs []string, v string) (n int) {
		for _, r := range reqs {
			if ok, _ := MatchMC(r, v); ok {
				n++
			}
		}
		return n
	}
	best := ""
	var score [6]int
	for _, v := range versions { // newest first
		if !v.Stable {
			continue
		}
		s := [6]int{matching(reqs, v.Version), matching(installed, v.Version)}
		if len(reqs) > 0 && s[0] == 0 {
			continue
		}
		for _, r := range reqs {
			if namesVersion(r, v.Version) {
				s[2]++
			}
			if tooNew(r, v.Version) {
				s[3]--
			}
			for _, p := range strings.Fields(r) {
				if base, ok := strings.CutPrefix(p, ">="); ok && strings.Count(base, ".") == 2 && CompareVersions(base, "26") < 0 && CompareVersions(strings.TrimSuffix(base, "-"), v.Version) == 0 {
					s[5]++
				}
			}
		}
		if len(reqs) == 0 {
			for _, r := range installed {
				if tooNew(r, v.Version) {
					s[1]--
				}
			}
		}
		if have[v.Version] {
			s[4] = 1
		}
		if best == "" || slices.Compare(s[:], score[:]) > 0 {
			best, score = v.Version, s
		}
	}
	return best
}

// tooNew: since 26.1 Minecraft is built differently, and mods for older
// versions do not run on it, also if they write just ">=1.21.5".
func tooNew(req, version string) bool {
	if CompareVersions(version, "26") < 0 {
		return false
	}
	ok, known := MatchMC(req, "1.21.11")
	return ok && known
}

// namesVersion reports whether a requirement like "~1.21.1" names this
// version. It allows newer ones too, but up to 1.21 the third number could
// change enough to break mods, so the named version is the safe choice.
// Since 26.1 it only counts bug fixes.
func namesVersion(req, version string) bool {
	for _, p := range strings.FieldsFunc(req, func(r rune) bool { return r == ' ' || r == '|' }) {
		if base, ok := strings.CutPrefix(p, "~"); ok && CompareVersions(base, "26") < 0 && CompareVersions(base, version) == 0 {
			return true
		}
	}
	return false
}

// FabricResult tells the user which profile to pick in the launcher.
type FabricResult struct {
	Profile string `json:"profile"` // name shown in the launcher
	Version string `json:"version"` // version id in .minecraft/versions
	MC      string `json:"mc"`
	Loader  string `json:"loader"`
}

// SetupFabric installs Fabric for the Minecraft version mc. If mc is empty,
// pickMC chooses one; req then holds the requirements of the mods to
// install, one per line. A Fabric for another Minecraft version that is
// already set up stays as it is.
func (g *Minecraft) SetupFabric(loc Location, client *http.Client, req, mc string) (FabricResult, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	if otherLauncher(loc) {
		return FabricResult{}, ErrOtherLauncher
	}
	var hasProfiles bool
	for _, f := range launcherProfileFiles {
		hasProfiles = hasProfiles || exists(filepath.Join(loc.Root, f))
	}
	if !hasProfiles {
		return FabricResult{}, ErrLauncherNotRun
	}
	if launcherRunning() {
		return FabricResult{}, ErrLauncherRunning
	}

	if mc == "" {
		var games []gameVersion
		if err := fetchJSON(client, "v2/versions/game", &games); err != nil {
			return FabricResult{}, err
		}
		reqs := strings.FieldsFunc(req, func(r rune) bool { return r == '\n' })
		var installed []string
		for _, it := range g.Installed(loc, nil) {
			if it.Enabled && it.Loader == "fabric" {
				installed = append(installed, it.MCVersion)
			}
		}
		have := map[string]bool{}
		for _, p := range Profiles(loc.Root) {
			have[p.MC] = true
		}
		mc = pickMC(reqs, installed, have, games)
		if mc == "" {
			return FabricResult{}, ErrNoVersion
		}
	}

	var loaders []struct {
		Loader struct {
			Version string `json:"version"`
			Stable  bool   `json:"stable"`
		} `json:"loader"`
	}
	if err := fetchJSON(client, "v2/versions/loader/"+mc, &loaders); err != nil {
		return FabricResult{}, err
	}
	if len(loaders) == 0 {
		return FabricResult{}, ErrNoVersion
	}
	loader := loaders[0].Loader.Version
	for _, l := range loaders {
		if l.Loader.Stable {
			loader = l.Loader.Version
			break
		}
	}

	var profile map[string]any
	if err := fetchJSON(client, "v2/versions/loader/"+mc+"/"+loader+"/profile/json", &profile); err != nil {
		return FabricResult{}, err
	}
	id, _ := profile["id"].(string)
	if id == "" {
		id = "fabric-loader-" + loader + "-" + mc
	}
	vdir := filepath.Join(loc.Root, "versions", id)
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		return FabricResult{}, err
	}
	b, _ := json.Marshal(profile)
	if err := replaceFile(filepath.Join(vdir, id+".json"), b); err != nil {
		return FabricResult{}, err
	}
	os.Remove(filepath.Join(vdir, id+".jar"))

	name := "fabric-loader-" + mc
	for _, f := range launcherProfileFiles {
		if err := addLauncherProfile(filepath.Join(loc.Root, f), name, id); err != nil && !errors.Is(err, os.ErrNotExist) {
			return FabricResult{}, fmt.Errorf("%s: %w", f, err)
		}
	}
	_ = os.MkdirAll(loc.ModsDir, 0o755)
	return FabricResult{Profile: name, Version: id, MC: mc, Loader: loader}, nil
}

// addLauncherProfile adds the profile name to a profile file of the
// Minecraft Launcher or points it to another version. Everything else in
// the file stays exactly as it is, and the old file is kept as a copy.
func addLauncherProfile(file, name, versionID string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	// RawMessage keeps the parts we do not know as they were written.
	var all, profiles, entry map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return err
	}
	if p := all["profiles"]; p != nil {
		if err := json.Unmarshal(p, &profiles); err != nil {
			return err
		}
	}
	if e := profiles[name]; e != nil {
		if err := json.Unmarshal(e, &entry); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if entry == nil {
		entry = map[string]json.RawMessage{
			"name": quoteJSON(name), "type": quoteJSON("custom"), "created": quoteJSON(now), "icon": quoteJSON("Furnace"),
		}
	}
	entry["lastVersionId"] = quoteJSON(versionID)
	entry["lastUsed"] = quoteJSON(now)
	if profiles == nil {
		profiles = map[string]json.RawMessage{}
	}
	if all == nil {
		all = map[string]json.RawMessage{}
	}
	if profiles[name], err = encodeJSON(entry); err != nil {
		return err
	}
	if all["profiles"], err = encodeJSON(profiles); err != nil {
		return err
	}
	out, err := encodeJSON(all)
	if err != nil {
		return err
	}
	if err := keepCopy(file, raw); err != nil {
		return err
	}
	return replaceFile(file, out)
}

func quoteJSON(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// encodeJSON is like json.MarshalIndent, but leaves characters like "<" in
// Java arguments as they are.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return bytes.TrimSpace(buf.Bytes()), err
}

const (
	copySuffixName = ".anyinstall-" // <file>.anyinstall-20261226-153045
	copiesKept     = 5
)

// keepCopy saves the old content of a file next to it and deletes the
// oldest copies.
func keepCopy(file string, content []byte) error {
	prefix := filepath.Base(file) + copySuffixName
	if err := replaceFile(file+copySuffixName+time.Now().Format("20060102-150405"), content); err != nil {
		return err
	}
	ents, err := os.ReadDir(filepath.Dir(file)) // sorted by name, so by time
	if err != nil {
		return err
	}
	var copies []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) && !e.IsDir() {
			copies = append(copies, filepath.Join(filepath.Dir(file), e.Name()))
		}
	}
	for len(copies) > copiesKept {
		os.Remove(copies[0])
		copies = copies[1:]
	}
	return nil
}

// replaceFile writes a file in one step: whatever happens, there is either
// the old content or the new one.
func replaceFile(file string, content []byte) error {
	if p, err := filepath.EvalSymlinks(file); err == nil {
		file = p // keep a link and change the file it points to
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(file); err == nil {
		mode = st.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".anyinstall-*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	// On Windows a virus scanner may hold the file for a moment.
	for i := 0; err == nil; i++ {
		if err = os.Rename(f.Name(), file); err == nil {
			return nil
		}
		if i < 10 && runtime.GOOS == "windows" {
			time.Sleep(100 * time.Millisecond)
			err = nil
		}
	}
	os.Remove(f.Name())
	return err
}
