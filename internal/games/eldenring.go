package games

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/sys"
)

// EldenRing supports the mods two friends need to play together:
//   - Seamless Co-op (SeamlessCoop folder + ersc_launcher.exe in Game)
//   - Elden Mod Loader (dinput8.dll in Game) and DLL mods for it (Game/mods)
//
// Mods for Mod Engine 2 (regulation.bin, parts, chr ...) are recognised
// but not installed yet.
type EldenRing struct{}

func (*EldenRing) ID() string          { return "eldenring" }
func (*EldenRing) Name() string        { return "Elden Ring" }
func (*EldenRing) AppID() int          { return 1245620 }
func (*EldenRing) Processes() []string { return []string{"eldenring.exe"} }

const (
	erCoopID   = "seamlesscoop"
	erLoaderID = "eldenmodloader"
	// The Elden Mod Loader is a dinput8.dll, which the game loads. Its
	// author switches it off by renaming the file, and so do we.
	erLoaderDLL = "dinput8.dll"
	erLoaderOff = erLoaderDLL + ".disabled"
	erLoaderIni = "mod_loader_config.ini"
)

// ErrNoCoopLauncher means Seamless Co-op is installed but the program that
// starts it is gone, which virus scanners sometimes do.
var ErrNoCoopLauncher = errors.New("ersc_launcher.exe is missing")

func (g *EldenRing) Locate(env *Env) Location {
	dir, via := steamLocate(env, g.ID(), g.AppID())
	if dir == "" {
		return Location{}
	}
	game := filepath.Join(dir, "Game")
	if !isDir(game) && exists(filepath.Join(dir, "eldenring.exe")) {
		// The user picked the Game folder itself.
		game = dir
		dir = filepath.Dir(dir)
	}
	if via == "custom" && !exists(filepath.Join(game, "eldenring.exe")) {
		return Location{} // not the Elden Ring folder
	}
	loc := Location{
		Found:   true,
		Root:    dir,
		ModsDir: game,
		Via:     via,
		GameDir: game,
		Backup:  filepath.Join(dir, "AnyInstall-Backup"),
		Allowed: []string{dir},
	}
	loc.Notes = g.startNotes(loc, runtime.GOOS)
	return loc
}

// loaderOn and loaderOff tell whether the Elden Mod Loader is in place and
// whether a switched off one is there.
func (g *EldenRing) loaderOn(loc Location) bool {
	return exists(filepath.Join(loc.GameDir, erLoaderDLL))
}

func (g *EldenRing) loaderOff(loc Location) bool {
	return exists(filepath.Join(loc.GameDir, erLoaderOff))
}

// loaderHint tells why DLL mods are not loaded: the Elden Mod Loader is
// missing or switched off.
func (g *EldenRing) loaderHint(loc Location) []Note {
	switch {
	case g.loaderOn(loc):
		return nil
	case g.loaderOff(loc):
		return []Note{note("warn", "er_loader_off")}
	}
	return []Note{note("warn", "needs_er_loader")}
}

func (g *EldenRing) hasCoop(loc Location) bool {
	return exists(filepath.Join(loc.GameDir, "SeamlessCoop", "ersc.dll"))
}

// startNotes tells how to start the game with the mods that are in place.
// Steam starts it with Easy Anti-Cheat, which keeps all of them out.
func (g *EldenRing) startNotes(loc Location, goos string) []Note {
	coop, loader := g.hasCoop(loc), g.loaderOn(loc)
	if goos == "windows" {
		if loader && !coop {
			return []Note{note("warn", "er_loader_eac")}
		}
		return nil // ersc_launcher.exe starts without the anti-cheat
	}
	if !coop && !loader {
		return nil
	}
	// Linux: only Steam can start the game with Proton, and it has one
	// field for launch options. So one line puts another program in the
	// place of the anti-cheat's and makes Wine load the loader's DLL.
	code, exe := "er_linux_coop", "ersc_launcher.exe"
	if !coop {
		code, exe = "er_linux_loader", "eldenring.exe"
	}
	option := `bash -c 'exec "${@/start_protected_game.exe/` + exe + `}"' -- %command%`
	if loader {
		option = `WINEDLLOVERRIDES="dinput8=n,b" ` + option
	}
	return []Note{note("warn", code, "option", option)}
}

// File types only FromSoftware games use. Mods for Mod Engine 2 consist of
// them (for example "parts/am_m_1000.partsbnd.dcx").
var fromSoftExts = map[string]bool{
	".dcx": true, ".bnd": true, ".partsbnd": true, ".chrbnd": true, ".anibnd": true,
	".objbnd": true, ".tpf": true, ".fmg": true, ".emevd": true, ".msb": true,
	".flver": true, ".gparam": true, ".fxr": true, ".hks": true,
	".me3": true, // a mod profile of me3, the successor of Mod Engine 2
}

// Files that make a download a program or installer rather than a DLL mod.
var programExts = map[string]bool{
	".exe": true, ".bat": true, ".cmd": true, ".sh": true, ".msi": true,
	".command": true, ".ps1": true,
}

func (g *EldenRing) Analyze(src archive.Source, entries []archive.Entry) []Found {
	bb := byBase(entries)
	base := fileBase(src.Path())
	me2 := []Found{{Kind: "me2", Name: base, ModID: strings.ToLower(base), Unsupported: "needs_modengine"}}

	// The Elden Ring launch files of Mod Engine 2 come first: a big
	// overhaul may bring its own copy of Seamless Co-op.
	if len(bb["launchmod_eldenring.bat"]) > 0 || len(bb["config_eldenring.toml"]) > 0 {
		return me2
	}

	if ersc := bb["ersc.dll"]; len(ersc) > 0 {
		coopDir := dirOf(ersc[0])
		root := dirOf(coopDir)
		var launcher string
		for _, l := range bb["ersc_launcher.exe"] {
			if launcher == "" || dirOf(l) == root {
				launcher = l
			}
		}
		return []Found{{
			Key: root, Kind: "coop", Name: "Seamless Co-op", ModID: erCoopID,
			Version: erVersion(base), HasCode: true,
			Parts: []string{coopDir, launcher},
		}}
	}

	named, other := namedEldenRing(base), otherSoulsGame(base)
	if other && !named {
		return nil
	}

	// Mod Engine for Dark Souls 3 and Sekiro is a dinput8.dll as well; it
	// comes with a modengine.ini.
	if d8 := bb[erLoaderDLL]; len(d8) > 0 && len(bb["modengine.ini"]) == 0 {
		root := dirOf(d8[0])
		hasIni, hasMods := len(bb[erLoaderIni]) > 0, false
		for _, e := range entries {
			if e.Dir && strings.EqualFold(path.Base(e.Name), "mods") && dirOf(e.Name) == root {
				hasMods = true
			}
		}
		if hasIni || hasMods {
			f := Found{Key: root, Kind: "loader", Name: "Elden Mod Loader", ModID: erLoaderID, Version: erVersion(base), HasCode: true, Parts: fileList(entries, root)}
			return []Found{unsureER(f, other || !hasIni && !named)}
		}
	}

	// Other FromSoftware games (Dark Souls, Sekiro, Armored Core) use the
	// same file types, so those only count for downloads named after Elden
	// Ring.
	if named {
		if len(bb["modengine2_launcher.exe"]) > 0 || len(bb["regulation.bin"]) > 0 {
			return me2
		}
		for _, e := range entries {
			if !e.Dir && fromSoftExts[strings.ToLower(path.Ext(e.Name))] {
				return me2
			}
		}
	}
	return dllMods(bb, entries, base)
}

var nightreign = regexp.MustCompile(`(?i)elden[ _.-]*ring[ _.-]*nightreign`)

// namedEldenRing reports whether a download's name mentions the game.
// Elden Ring Nightreign is a different game.
func namedEldenRing(base string) bool {
	b := strings.ToLower(nightreign.ReplaceAllString(base, ""))
	return strings.Contains(b, "elden") || strings.Contains(b, "erdtree")
}

var otherSouls = regexp.MustCompile(`(?i)nightreign|sekiro|dark[ _.-]*souls|armou?red[ _.-]*core|(^|[^a-z0-9])(ds[123]|dsr|ac6)([^a-z0-9]|$)`)

// otherSoulsGame reports whether a download's name mentions another game
// by the makers of Elden Ring.
func otherSoulsGame(base string) bool { return otherSouls.MatchString(base) }

// unsureER marks a download that may be for another game.
func unsureER(f Found, unsure bool) Found {
	if unsure {
		f.Unsure = true
		f.Notes = append(f.Notes, note("info", "er_unsure"))
	}
	return f
}

// Nexus Mods adds its number of the mod, the version with "-" and the
// upload time to file names: "UnlockTheFps-216-4-0-1652290000".
var nexusName = regexp.MustCompile(`-\d+-v?(\d+[0-9A-Za-z]*(?:-[0-9A-Za-z]+)*)-\d{10}$`)

// erVersion reads a version from a download's name. The files of Elden
// Ring mods do not tell it.
func erVersion(base string) string {
	if v := VersionFromName(base); v != "" {
		return v
	}
	if m := nexusName.FindStringSubmatch(base); m != nil {
		return strings.ReplaceAll(m[1], "-", ".")
	}
	return ""
}

// knownERMods are well-known DLL mods for the Elden Mod Loader, whose
// downloads carry no other sign of the game.
var knownERMods = map[string]bool{
	"adjustthefov": true, "disableruneloss": true, "fixthecamera": true, "increaseanimationdistance": true,
	"pausethegame": true, "removeblackbars": true, "removechromaticaberration": true, "removevignette": true,
	"skiptheintro": true, "unlockthefps": true,
}

// proxyDLLs stand in for a DLL of Windows or the graphics driver (ReShade,
// upscalers). They work only next to eldenring.exe, not as a mod.
var proxyDLLs = map[string]bool{
	"dxgi.dll": true, "d3d11.dll": true, "d3d12.dll": true, "winmm.dll": true, "version.dll": true,
	"winhttp.dll": true, "xinput1_3.dll": true, "xinput1_4.dll": true, "nvngx.dll": true,
}

// dllMods detects DLL mods for the Elden Mod Loader. Lots of downloads
// contain DLLs (programs, installers, mods for other games), so it needs a
// clear sign: the download is named after the game, the mod is known, or a
// DLL lies in a "mods" folder together with its config. With only the
// folder or only the config the mod is offered but not ticked.
func dllMods(bb map[string][]string, entries []archive.Entry, base string) []Found {
	if foreignMod(bb, entries) {
		return nil
	}
	var dlls, markers []string
	for _, e := range entries {
		if e.Dir {
			continue
		}
		name := strings.ToLower(e.Base())
		ext := path.Ext(name)
		if programExts[ext] || strings.HasSuffix(name, ".deps.json") || strings.HasSuffix(name, ".runtimeconfig.json") {
			return nil
		}
		if proxyDLLs[name] {
			return nil
		}
		if ext == ".dll" && name != erLoaderDLL && name != "ersc.dll" {
			dlls = append(dlls, e.Name)
			if i := indexModsDir(e.Name); i >= 0 {
				markers = append(markers, e.Name[:i]+"/x")
			} else {
				markers = append(markers, e.Name)
			}
		}
	}
	if len(dlls) == 0 || len(dlls) > 4 {
		return nil
	}
	// The loader only loads what lies directly in its mods folder. So DLLs
	// in separate folders are separate mods, or variants of one.
	var out []Found
	for _, key := range modRoots(markers) {
		var names []string
		known, config := false, false
		for _, d := range dlls {
			if !under(d, key) {
				continue
			}
			stem := strings.TrimSuffix(d, path.Ext(d))
			names = append(names, path.Base(stem))
			known = known || knownERMods[strings.ToLower(path.Base(stem))]
			stem = strings.ToLower(stem)
			for _, e := range entries {
				// X.ini, X.toml or a folder X next to X.dll.
				n := strings.ToLower(e.Name)
				config = config || !e.Dir && (n == stem+".ini" || n == stem+".toml" || strings.HasPrefix(n, stem+"/"))
			}
		}
		// Elden Mod Loader writes it like this; for other games it is "Mods".
		inMods := path.Base(key) == "mods"
		named := namedEldenRing(base)
		if !named && !known && !config && !inMods {
			continue
		}
		sort.Strings(names)
		f := Found{Key: key, Kind: "dllmod", Name: base, ModID: strings.ToLower(strings.Join(names, "+")), Version: erVersion(base), HasCode: true, Parts: fileList(entries, key)}
		if len(names) == 1 {
			f.Name = names[0]
		}
		out = append(out, unsureER(f, otherSoulsGame(base) || !named && !known && !(config && inMods)))
	}
	markVariants(out, func(f Found) string { return f.ModID })
	return out
}

// fileList returns the files below key as "path|size" for Found.Parts.
func fileList(entries []archive.Entry, key string) []string {
	var parts []string
	for _, e := range entries {
		if !e.Dir && under(e.Name, key) {
			rel := strings.TrimPrefix(strings.TrimPrefix(e.Name, key), "/")
			parts = append(parts, rel+"|"+strconv.FormatInt(e.Size, 10))
		}
	}
	return parts
}

// foreignMod reports whether a download is clearly a mod for another game
// (7 Days to Die, Minecraft, BepInEx/Unity games).
func foreignMod(bb map[string][]string, entries []archive.Entry) bool {
	for _, marker := range []string{"modinfo.xml", "fabric.mod.json", "quilt.mod.json", "pack.mcmeta", "mods.toml", "manifest.json", "bepinex.cfg"} {
		if len(bb[marker]) > 0 {
			return true
		}
	}
	for _, e := range entries {
		base := strings.ToLower(path.Base(e.Name))
		if strings.HasSuffix(base, ".jar") || (e.Dir && (base == "bepinex" || base == "plugins")) {
			return true
		}
	}
	return false
}

// indexModsDir returns the end of a "mods" path component in name (so that
// name[:i] is ".../mods"), or -1.
func indexModsDir(name string) int {
	parts := strings.Split(name, "/")
	pos := 0
	for _, p := range parts[:len(parts)-1] {
		pos += len(p)
		if strings.EqualFold(p, "mods") {
			return pos
		}
		pos++ // the slash
	}
	return -1
}

func (g *EldenRing) coopIni(loc Location) string {
	return filepath.Join(loc.GameDir, "SeamlessCoop", "ersc_settings.ini")
}

// CoopPassword returns the Seamless Co-op password and whether Seamless
// Co-op is installed.
func (g *EldenRing) CoopPassword(loc Location) (string, bool) {
	b, err := os.ReadFile(g.coopIni(loc))
	if err != nil {
		return "", exists(filepath.Join(loc.GameDir, "SeamlessCoop", "ersc.dll"))
	}
	return install.ParseIni(string(b))["cooppassword"], true
}

// SetCoopPassword writes the Seamless Co-op password.
func (g *EldenRing) SetCoopPassword(loc Location, pw string) error {
	p := g.coopIni(loc)
	b, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err // or all other settings would be lost
	}
	text := install.SetIniValue(string(b), "PASSWORD", "cooppassword", pw)
	// Written next to it and then renamed, so there is always a whole file.
	tmp := p + ".new"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	// Virus scanners keep a file open for a moment after it was written.
	for try := 0; ; try++ {
		if err = os.Rename(tmp, p); err == nil {
			return nil
		}
		if try == 5 {
			os.Remove(tmp)
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (g *EldenRing) Installed(loc Location, m *install.Manager) []Installed {
	var out []Installed
	game := loc.GameDir
	version := func(id string) string {
		if m == nil {
			return ""
		}
		return m.Version(id)
	}
	if g.hasCoop(loc) {
		it := Installed{
			ID: erCoopID, ModID: erCoopID, Kind: "coop", Name: "Seamless Co-op", Enabled: true, Version: version(erCoopID),
			Paths: []string{filepath.Join(game, "SeamlessCoop"), filepath.Join(game, "ersc_launcher.exe")},
		}
		if g.launcher(loc) == "" {
			it.Notes = append(it.Notes, note("warn", "coop_no_launcher"))
		}
		if pw, _ := g.CoopPassword(loc); pw == "" {
			it.Notes = append(it.Notes, note("warn", "coop_no_password"))
		}
		out = append(out, it)
	}
	loader := Installed{
		ID: erLoaderID, ModID: erLoaderID, Kind: "loader", Name: "Elden Mod Loader", Enabled: true, CanToggle: true, Version: version(erLoaderID),
		Paths: []string{filepath.Join(game, erLoaderDLL), filepath.Join(game, erLoaderIni)},
	}
	if g.loaderOn(loc) {
		out = append(out, loader)
	}
	if g.loaderOff(loc) {
		off := loader
		off.ID, off.Enabled = erLoaderID+"-off", false
		off.Paths = []string{filepath.Join(game, erLoaderOff), loader.Paths[1]}
		if g.loaderOn(loc) {
			off.Paths = off.Paths[:1] // the settings belong to the other one
		}
		out = append(out, off)
	}
	hint := g.loaderHint(loc)
	for _, d := range []struct {
		dir, id string
		on      bool
	}{{"mods", "dll:", true}, {"mods" + disabledSuffix, "dll-off:", false}} {
		dir := filepath.Join(game, d.dir)
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".dll") {
				continue
			}
			stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			it := Installed{
				ID: d.id + strings.ToLower(e.Name()), ModID: strings.ToLower(stem), Kind: "dllmod",
				Name: stem, Enabled: d.on, CanToggle: true, Notes: hint,
			}
			// The dll plus its config file or folder of the same name.
			for _, x := range ents {
				if belongsTo(x.Name(), stem) {
					it.Paths = append(it.Paths, filepath.Join(dir, x.Name()))
				}
			}
			out = append(out, it)
		}
	}
	return out
}

// belongsTo reports whether a file or folder in the mods folder is part of
// the DLL mod with the given name.
func belongsTo(name, stem string) bool {
	return strings.EqualFold(name, stem) || strings.EqualFold(strings.TrimSuffix(name, filepath.Ext(name)), stem)
}

// erFile is a file of a loader or DLL mod: its name in the download and
// size, where it goes, and whether that belongs to something switched off.
type erFile struct {
	src, dst string
	size     int64
	off      bool
}

// files tells where the files of a loader or DLL mod go. What the player
// has switched off is updated where it is now, so it stays switched off.
func (g *EldenRing) files(loc Location, f Found) []erFile {
	mods, modsOff := filepath.Join(loc.GameDir, "mods"), filepath.Join(loc.GameDir, "mods"+disabledSuffix)
	loaderOff := g.loaderOff(loc) && !g.loaderOn(loc)
	var out []erFile
	var offMods []string
	inMods := make([]string, len(f.Parts)) // path below the mods folder
	for i, p := range f.Parts {
		n := strings.LastIndexByte(p, '|')
		rel := p[:n]
		size, _ := strconv.ParseInt(p[n+1:], 10, 64)
		x := erFile{src: path.Join(f.Key, rel), dst: filepath.Join(loc.GameDir, filepath.FromSlash(rel)), size: size}
		if f.Kind == "dllmod" {
			inMods[i] = rel
			x.dst = filepath.Join(mods, filepath.FromSlash(rel))
		} else if len(rel) > 5 && strings.EqualFold(rel[:5], "mods/") {
			inMods[i] = rel[5:]
		} else if loaderOff && strings.EqualFold(rel, erLoaderDLL) {
			x.dst, x.off = filepath.Join(loc.GameDir, erLoaderOff), true
		}
		if r := inMods[i]; strings.EqualFold(path.Ext(r), ".dll") && !exists(filepath.Join(mods, r)) && exists(filepath.Join(modsOff, r)) {
			offMods = append(offMods, strings.TrimSuffix(r, path.Ext(r)))
		}
		out = append(out, x)
	}
	for i, r := range inMods {
		top, _, _ := strings.Cut(r, "/")
		for _, stem := range offMods {
			if r != "" && belongsTo(top, stem) {
				out[i].dst, out[i].off = filepath.Join(modsOff, filepath.FromSlash(r)), true
			}
		}
	}
	return out
}

func (g *EldenRing) Status(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
	switch f.Kind {
	case "me2":
		return StatusUnsupported, "", []Note{note("warn", "needs_modengine")}
	case "coop", "loader":
		for _, it := range inst {
			if it.ModID != f.ModID {
				continue
			}
			var notes []Note
			if !it.Enabled {
				notes = append(notes, note("info", "installed_disabled"))
			}
			if f.Version == "" {
				return StatusInstalled, it.Version, notes
			}
			return versionStatus(it.Version, f.Version), it.Version, notes
		}
		return StatusNew, "", nil
	case "dllmod":
		notes := g.loaderHint(loc)
		same, there, off := true, false, false
		for _, x := range g.files(loc, f) {
			if !strings.EqualFold(filepath.Ext(x.dst), ".dll") {
				continue
			}
			st, err := os.Stat(x.dst)
			there = there || err == nil
			same = same && err == nil && st.Size() == x.size
			off = off || x.off
		}
		if !there {
			return StatusNew, "", notes
		}
		if off {
			notes = append(notes, note("info", "installed_disabled"))
		}
		have, status := "", StatusUpdate
		if m != nil {
			have = m.Version(f.ModID)
		}
		switch {
		case have != "" && f.Version != "" && CompareVersions(f.Version, have) != 0:
			status = versionStatus(have, f.Version)
			if status == StatusOlder && same {
				status = StatusInstalled // the remembered number is wrong
			}
		case f.Version == "" || same:
			status = StatusInstalled
		}
		return status, have, append(notes, variantHint(f, status)...)
	}
	return StatusUnsupported, "", nil
}

// erSettings are config files that cannot be merged like an ini file. The
// player's file stays as it is.
var erSettings = []string{"*.toml", "*.cfg", "config.json", "settings.json"}

func (g *EldenRing) Plan(loc Location, inst []Installed, f Found) (install.Plan, error) {
	game := loc.GameDir
	var p install.Plan
	switch f.Kind {
	case "coop":
		coopDir, launcher := f.Parts[0], f.Parts[1]
		p.Ops = append(p.Ops, install.Op{
			Kind: install.ReplaceDir, Src: coopDir, Dst: filepath.Join(game, "SeamlessCoop"),
			Keep: []string{"ersc_settings.ini"}, // if the download has none
		})
		if launcher != "" {
			p.Ops = append(p.Ops, install.Op{Kind: install.PutFile, Src: launcher, Dst: filepath.Join(game, "ersc_launcher.exe")})
		}
		// Launcher name used by old versions.
		if old := filepath.Join(game, erOldLauncher); exists(old) {
			p.Ops = append(p.Ops, install.Op{Kind: install.Remove, Dst: old})
		}
		p.KeepIni = []string{g.coopIni(loc)}
	case "loader", "dllmod":
		off := false
		var single []install.Op
		for _, x := range g.files(loc, f) {
			off = off || x.off
			single = append(single, install.Op{Kind: install.PutFile, Src: x.src, Dst: x.dst, Keep: erSettings})
			if strings.EqualFold(filepath.Ext(x.dst), ".ini") {
				p.KeepIni = append(p.KeepIni, x.dst)
			}
		}
		if off {
			p.Ops = single
			break
		}
		dst := game
		if f.Kind == "dllmod" {
			dst = filepath.Join(game, "mods")
		}
		p.Ops = append(p.Ops, install.Op{Kind: install.MergeDir, Src: f.Key, Dst: dst, Keep: erSettings})
	default:
		return p, errUnsupported
	}
	return p, nil
}

func (g *EldenRing) SetEnabled(loc Location, it Installed, on bool) error {
	if it.Enabled == on {
		return nil // a second click on the switch
	}
	if it.Kind == "loader" {
		from, to := filepath.Join(loc.GameDir, erLoaderDLL), filepath.Join(loc.GameDir, erLoaderOff)
		if on {
			from, to = to, from
		}
		return Manager(loc).MoveAll([][2]string{{from, to}})
	}
	to := filepath.Join(loc.GameDir, "mods")
	if !on {
		to += disabledSuffix
	}
	var moves [][2]string
	for _, p := range it.Paths {
		moves = append(moves, [2]string{p, filepath.Join(to, filepath.Base(p))})
	}
	return Manager(loc).MoveAll(moves)
}

const erOldLauncher = "launch_elden_ring_seamlesscoop.exe"

// launcher returns the program that starts Seamless Co-op, or "".
func (g *EldenRing) launcher(loc Location) string {
	for _, name := range []string{"ersc_launcher.exe", erOldLauncher} {
		if p := filepath.Join(loc.GameDir, name); exists(p) {
			return p
		}
	}
	return ""
}

func (g *EldenRing) CanLaunch(Location) bool { return true }

// startProgram returns the program the start button runs: the launcher of
// Seamless Co-op if that is installed, or "" for the normal start through
// Steam. Outside of Windows only Steam can start the game; startNotes
// tells how it starts Seamless Co-op then.
func (g *EldenRing) startProgram(loc Location, goos string) (string, error) {
	if goos != "windows" {
		return "", nil
	}
	exe := g.launcher(loc)
	if exe == "" && g.hasCoop(loc) {
		// The normal game would start, and the friends would not find
		// each other.
		return "", ErrNoCoopLauncher
	}
	return exe, nil
}

func (g *EldenRing) Launch(loc Location) error {
	exe, err := g.startProgram(loc, runtime.GOOS)
	if err != nil {
		return err
	}
	if exe != "" {
		return sys.Start(exe)
	}
	return sys.Open("steam://rungameid/1245620")
}

func (g *EldenRing) Tips(loc Location, installed []Found) []Note {
	return g.tips(loc, installed, runtime.GOOS)
}

func (g *EldenRing) tips(loc Location, installed []Found, goos string) []Note {
	coop, dll := false, false
	for _, f := range installed {
		coop = coop || f.Kind == "coop"
		dll = dll || f.Kind == "dllmod"
	}
	var tips []Note
	if dll {
		tips = append(tips, g.loaderHint(loc)...)
	}
	tips = append(tips, g.startNotes(loc, goos)...)
	if coop && goos == "windows" {
		tips = append(tips, note("info", "tip_er_coop"))
	} else if coop {
		tips = append(tips, note("info", "tip_er_coop_linux"))
	}
	return tips
}
