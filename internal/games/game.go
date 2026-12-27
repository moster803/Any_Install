// Package games knows, for every supported game, what a mod looks like,
// where it has to go and how to tell what is already installed.
package games

import (
	"cmp"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/steam"
	"github.com/moster803/Any_Install/internal/sys"
)

// Note is a message for the user. The text is looked up in the user
// interface by Code, so the backend stays language independent.
type Note struct {
	Code   string            `json:"code"`
	Level  string            `json:"level"` // "info", "warn" or "error"
	Params map[string]string `json:"params,omitempty"`
	// Untick: the mod is offered, but the user has to tick it.
	Untick bool `json:"-"`
}

func note(level, code string, kv ...string) Note {
	n := Note{Code: code, Level: level}
	if len(kv) > 0 {
		n.Params = map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			n.Params[kv[i]] = kv[i+1]
		}
	}
	return n
}

// Found is a mod detected inside a download. It only depends on the
// download itself, so it can be cached.
type Found struct {
	Key         string   `json:"key"` // folder or file inside the download ("" = all of it)
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	ModID       string   `json:"modId"`
	Version     string   `json:"version,omitempty"`
	HasCode     bool     `json:"hasCode,omitempty"`
	Loader      string   `json:"loader,omitempty"`    // Minecraft: fabric, quilt, forge, neoforge
	MCVersion   string   `json:"mcVersion,omitempty"` // Minecraft version requirement as written by the mod
	Deps        []string `json:"deps,omitempty"`
	Unsupported string   `json:"unsupported,omitempty"` // reason code
	Notes       []Note   `json:"notes,omitempty"`       // hints that only depend on the download
	// Also lists further mod loaders the same jar works with (Minecraft).
	Also []LoaderReq `json:"also,omitempty"`
	// Unsure means the download may as well be for another game, so it is
	// offered but not ticked.
	Unsure bool `json:"unsure,omitempty"`
	// Variant is the label of one of several alternatives in the same
	// download, for example "Option A - Large".
	Variant string `json:"variant,omitempty"`
	// Overhaul: the mod changes the whole game (7 Days to Die), so it takes
	// the place of another one, see MakeRoom.
	Overhaul bool `json:"overhaul,omitempty"`
	// Group joins alternatives of which only one may be installed at a
	// time. Mods with the same ModID are alternatives in any case, so it is
	// only needed for alternatives with different ids.
	Group  string   `json:"group,omitempty"`
	Folder string   `json:"-"` // suggested folder or file name
	Parts  []string `json:"-"` // game specific details for planning
}

// Installed is a mod that is already in the game.
type Installed struct {
	ID        string   `json:"id"`
	ModID     string   `json:"modId"`
	Name      string   `json:"name"`
	Version   string   `json:"version,omitempty"`
	Kind      string   `json:"kind"`
	Enabled   bool     `json:"enabled"`
	Builtin   bool     `json:"builtin,omitempty"`
	Overhaul  bool     `json:"overhaul,omitempty"` // see Found.Overhaul
	CanToggle bool     `json:"canToggle"`
	Loader    string   `json:"loader,omitempty"`
	MCVersion string   `json:"mcVersion,omitempty"`
	MCLabel   string   `json:"mcLabel,omitempty"`
	Notes     []Note   `json:"notes,omitempty"`
	Paths     []string `json:"-"` // everything that belongs to the mod
	files     []string // The Sims 4: the mod files below Paths
	fresh     bool     // put in by the install that is running
	deps      []string // Minecraft: other mods this one cannot run without
	Size      int64    `json:"-"`
	// Also lists further mod loaders the same jar works with (Minecraft).
	Also []LoaderReq `json:"also,omitempty"`
}

// Location is where a game and its mods live on this computer.
type Location struct {
	Found   bool   `json:"found"`
	Root    string `json:"root"`             // game folder (or .minecraft)
	ModsDir string `json:"modsDir"`          // the folder shown to the user
	Via     string `json:"via"`              // "steam", "custom" or "default"
	Proton  bool   `json:"proton,omitempty"` // Linux: the Windows version of the game runs through Proton
	System  string `json:"system,omitempty"` // mod system of a generic game (SysBepInEx ...)
	Notes   []Note `json:"notes,omitempty"`
	// Refused is set for games whose mods need a real mod manager. It
	// says why; Found is false then.
	Refused string `json:"refused,omitempty"`
	// Prefix is the Proton prefix when the mods folder lies inside one.
	// Nothing is written there before Proton has set it up.
	Prefix string `json:"-"`
	// WaitStart: the game has to be started once before mods can go in,
	// because it creates the mods folder itself.
	WaitStart bool `json:"-"`
	// Backup is where backups are kept. It should be on the same drive as
	// the mods so that moving is instant.
	Backup string `json:"-"`
	// Allowed are the folders an install may change.
	Allowed []string `json:"-"`
	// GameDir is the Steam game folder (may differ from Root).
	GameDir string `json:"-"`
}

// Env gives games access to the computer.
type Env struct {
	Steam  *steam.Steam
	Custom map[string]string // game id -> folder chosen by the user
	HTTP   *http.Client
}

// Game is one supported game.
type Game interface {
	ID() string
	Name() string
	AppID() int // Steam app id, 0 if not a Steam game
	Locate(env *Env) Location
	Analyze(src archive.Source, entries []archive.Entry) []Found
	Installed(loc Location, m *install.Manager) []Installed
	Status(loc Location, inst []Installed, f Found, m *install.Manager) (status, installedVersion string, notes []Note)
	Plan(loc Location, inst []Installed, f Found) (install.Plan, error)
	SetEnabled(loc Location, it Installed, on bool) error
	CanLaunch(loc Location) bool
	Launch(loc Location) error
	Processes() []string
	// Tips are shown after an install, for example how to play together.
	Tips(loc Location, installed []Found) []Note
}

var errUnsupported = errors.New("this kind of mod is not supported yet")

// Status values.
const (
	StatusNew         = "new"
	StatusUpdate      = "update"
	StatusInstalled   = "installed"
	StatusOlder       = "older"
	StatusUnsupported = "unsupported"
)

// All returns every supported game in display order.
func All() []Game {
	return []Game{&SevenDays{}, &EldenRing{}, &Minecraft{}}
}

// ByID finds a game: one of All, or "steam-<app id>" for any other Steam
// game.
func ByID(id string) Game {
	for _, g := range All() {
		if g.ID() == id {
			return g
		}
	}
	if n, ok := strings.CutPrefix(id, genericPrefix); ok {
		if appID, err := strconv.Atoi(n); err == nil && appID > 0 && !specialAppIDs[appID] && strconv.Itoa(appID) == n {
			return NewGeneric(appID)
		}
	}
	return nil
}

// Manager returns the backup manager for a location.
func Manager(loc Location) *install.Manager {
	return &install.Manager{Root: loc.Backup, Allowed: loc.Allowed, Keep: 10}
}

// Running reports whether the game is running. Its files must not be
// changed then: Windows locks them, and a half finished change breaks mods.
func Running(g Game, loc Location) bool {
	q := sys.Query{Names: g.Processes()}
	if loc.GameDir != "" {
		q.Dirs = append(q.Dirs, loc.GameDir)
	}
	if x, ok := g.(interface{ ProcessQuery(Location) sys.Query }); ok {
		q = x.ProcessQuery(loc)
	}
	return sys.GameRunning(q)
}

// ---------- shared helpers ----------

// steamLocate finds a Steam game, honouring a folder chosen by the user.
func steamLocate(env *Env, id string, appID int) (dir, via string) {
	if p := env.Custom[id]; p != "" {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p, "custom"
		}
	}
	if env.Steam != nil {
		if app, ok := env.Steam.App(appID); ok {
			return app.Dir, "steam"
		}
	}
	return "", ""
}

// names returns a lookup from lower-case base name to entry names.
func byBase(entries []archive.Entry) map[string][]string {
	m := map[string][]string{}
	for _, e := range entries {
		if e.Dir {
			continue
		}
		b := strings.ToLower(e.Base())
		m[b] = append(m[b], e.Name)
	}
	return m
}

func dirOf(name string) string {
	d := path.Dir(name)
	if d == "." {
		return ""
	}
	return d
}

func under(name, prefix string) bool {
	return prefix == "" || name == prefix || strings.HasPrefix(name, prefix+"/")
}

var copySuffix = regexp.MustCompile(`\s*\(\d+\)$`)

// fileBase returns a download's file name without extension and without
// the " (1)" browsers add when the same file is downloaded again.
func fileBase(p string) string {
	b := filepath.Base(p)
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		b = archive.TrimExt(b)
	}
	if t := copySuffix.ReplaceAllString(b, ""); t != "" {
		b = t
	}
	return b
}

var versionInName = regexp.MustCompile(`(?i)(?:^|[\s_\-.(\[]v?|v)(\d+(?:\.\d+){1,3}[a-z]?)`)

// VersionFromName guesses a version from a file name like
// "Seamless Co-op v1.8.6.zip" or "NeuesHUD_1.3.zip".
func VersionFromName(name string) string {
	m := versionInName.FindAllStringSubmatch(name, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

// SafeFolderName makes a string usable as a folder name on Windows and
// Linux.
func SafeFolderName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case strings.ContainsRune(`<>:"/\|?*`, r), r < 32:
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ". ")
	if out == "" {
		out = "Mod"
	}
	if archive.IsDevice(out) {
		out = "_" + out // Windows has no folder "NUL" or "Aux.1"
	}
	return out
}

// preRelease are words that mark a version before the release: 1.2-beta
// comes before 1.2. Any other text counts as an addition to it ("2.1a",
// "1.2-hotfix1").
var preRelease = map[string]bool{
	"alpha": true, "beta": true, "pre": true, "prerelease": true, "preview": true,
	"rc": true, "snapshot": true, "nightly": true, "dev": true,
}

// CompareVersions compares two version strings piece by piece. Numbers
// are compared as numbers. It returns -1, 0 or 1.
//
// Text after a "+" names the build ("0.6.13+mc1.21.1"). It only counts if
// everything before it is the same.
func CompareVersions(a, b string) int {
	mainA, buildA, _ := strings.Cut(a, "+")
	mainB, buildB, _ := strings.Cut(b, "+")
	if c := compareParts(versionParts(mainA), versionParts(mainB)); c != 0 {
		return c
	}
	return compareParts(versionParts(buildA), versionParts(buildB))
}

func compareParts(a, b []string) int {
	// The numbers at the start first: a missing one counts as 0
	// ("1.21" == "1.21.0" < "1.21.1"), whatever text follows.
	na, nb := leadingNumbers(a), leadingNumbers(b)
	for i := 0; i < na || i < nb; i++ {
		x, y := "0", "0"
		if i < na {
			x = a[i]
		}
		if i < nb {
			y = b[i]
		}
		if c := comparePart(x, y); c != 0 {
			return c
		}
	}
	a, b = a[na:], b[nb:]
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y string
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if c := comparePart(x, y); c != 0 {
			return c
		}
	}
	return 0
}

func leadingNumbers(parts []string) int {
	for i, p := range parts {
		if _, err := strconv.Atoi(p); err != nil {
			return i
		}
	}
	return len(parts)
}

// comparePart compares one piece of a version. From old to new: a
// pre-release word, nothing (or 0), other text, a number.
func comparePart(x, y string) int {
	rank := func(s string) (rank, n int) {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return 3, n
		} else if err == nil || s == "" {
			return 1, 0
		}
		if preRelease[s] {
			return 0, 0
		}
		return 2, 0
	}
	rx, nx := rank(x)
	ry, ny := rank(y)
	switch {
	case rx != ry:
		return cmp.Compare(rx, ry)
	case nx != ny:
		return cmp.Compare(nx, ny)
	case rx == 1 || rx == 3:
		return 0 // "01" is 1, and nothing is 0
	}
	return strings.Compare(x, y)
}

func versionParts(v string) []string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(v, "v")
	var parts []string
	var cur strings.Builder
	digit := false
	flush := func() {
		if cur.Len() > 0 {
			parts = append(parts, cur.String())
			cur.Reset()
		}
	}
	for _, r := range v {
		switch {
		case r == '.' || r == '-' || r == '_' || r == '+' || r == ' ':
			flush()
		case unicode.IsDigit(r):
			if !digit {
				flush()
			}
			digit = true
			cur.WriteRune(r)
		default:
			if digit {
				flush()
			}
			digit = false
			cur.WriteRune(r)
		}
	}
	flush()
	return parts
}

// versionStatus compares a download with an installed version. A download
// without a version number counts as installed: nobody can tell whether it
// is newer, and as an update it would be offered again after every install.
func versionStatus(have, got string) string {
	switch {
	case got == "":
		return StatusInstalled
	case have == "":
		return StatusUpdate
	}
	switch CompareVersions(got, have) {
	case 1:
		return StatusUpdate
	case -1:
		return StatusOlder
	}
	return StatusInstalled
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func dirSize(p string) int64 {
	var n int64
	_ = filepath.Walk(p, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n += info.Size()
		}
		return nil
	})
	return n
}
