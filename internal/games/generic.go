package games

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/steam"
	"github.com/moster803/Any_Install/internal/sys"
)

// Generic is any Steam game with a mod system Any Install recognises
// (see inspect), or one of the games in the profiles table. It does not
// know which downloads belong to the game, so the user ticks them.
type Generic struct {
	appID int
	app   steam.App
	lay   layout
	prof  *profile
	// loc is what Locate found.
	loc Location
	// lists are the folders whose content "Meine Mods" shows. Locate
	// fills them.
	lists []modList
	// before are the mods Installed saw first, see markFresh.
	before map[string]bool
}

// modList is a folder with one mod per entry, and the folder switched off
// mods are moved to. It must lie outside of everything the game loads.
type modList struct {
	dir, disabled string
	// describe reads name, id and version of an entry. Without it, the
	// entry's name is used, and pak files are grouped.
	describe func(path string, isDir bool) (entryInfo, bool)
	// files are the extensions that count as mods ("" = any). Other
	// files (readme files and the like) are not listed.
	files []string
	// isMod recognises a mod folder. With it, mods are also found in
	// folders the player sorted them into.
	isMod func(path string) bool
}

type entryInfo struct {
	id, name, version string
	builtin           bool
}

const genericPrefix = "steam-"

// NewGeneric returns the game with the given Steam app id.
func NewGeneric(appID int) *Generic {
	return &Generic{appID: appID, prof: profileFor(appID)}
}

func (g *Generic) ID() string { return genericPrefix + strconv.Itoa(g.appID) }
func (g *Generic) AppID() int { return g.appID }

func (g *Generic) Name() string {
	if g.app.Name != "" {
		return g.app.Name
	}
	if g.prof != nil {
		return g.prof.name
	}
	return "Steam " + strconv.Itoa(g.appID)
}

func (g *Generic) Processes() []string { return g.lay.exes }

// specialAppIDs are the games with their own, more knowing handler.
var specialAppIDs = map[int]bool{251570: true, 1245620: true}

// Detect returns the games with their own handler followed by every
// installed Steam game where mods can be installed, and those Any Install
// knows it must not touch (Location.Refused).
func Detect(env *Env) []Game {
	out := All()
	if env.Steam == nil {
		return out
	}
	for _, app := range env.Steam.Apps() {
		if specialAppIDs[app.AppID] || steamTool(app.Name) {
			continue
		}
		g := NewGeneric(app.AppID)
		g.app = app
		if l := g.Locate(env); l.Found || l.Refused != "" {
			out = append(out, g)
		}
	}
	return out
}

// steamTool filters Proton, the Steam Linux Runtime and the like.
func steamTool(name string) bool {
	l := strings.ToLower(name)
	for _, p := range []string{"proton", "steam linux runtime", "steamworks", "steamvr"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

func (g *Generic) Locate(env *Env) Location {
	if g.app.Dir == "" {
		if env.Steam == nil {
			return Location{}
		}
		app, ok := env.Steam.App(g.appID)
		if !ok {
			return Location{}
		}
		g.app = app
	}
	g.lay = inspect(g.app.Dir)
	g.lists, g.before = nil, nil
	if g.prof != nil {
		if g.prof.refuse != "" {
			return Location{Refused: g.prof.refuse, Root: g.app.Dir}
		}
		g.loc = g.prof.locate(env, g)
		if g.loc.System == SysBepInEx {
			g.lists = bepinexLists(g.app.Dir)
			g.loc.Notes = append(g.loc.Notes, g.linuxStart(g.loc.Notes)...)
		}
		return g.loc
	}
	l := g.lay
	if l.system == "" || (l.system == SysUnreal && (l.antiCheat || l.signed)) {
		// No known mod system; or an Unreal game with anti-cheat, which
		// may ban players for modified files, or with signed paks, which
		// ignores mods.
		return Location{}
	}
	loc := g.baseLocation(l.system, l.modsDir)
	g.lists = []modList{{dir: l.modsDir, disabled: l.disabled, files: systemFiles[l.system]}}
	switch l.system {
	case SysBepInEx:
		g.lists = bepinexLists(g.app.Dir)
	case SysMelon:
		plugins := filepath.Join(g.app.Dir, existingCase(g.app.Dir, "plugins"))
		g.lists = append(g.lists, modList{dir: plugins, disabled: plugins + "_disabled", files: systemFiles[SysMelon]})
	}
	loc.Notes = append(loc.Notes, note("info", "hint_pick"))
	if l.antiCheat {
		loc.Notes = append(loc.Notes, note("warn", "anticheat"))
	}
	if l.loader && l.proton() {
		loc.Notes = append(loc.Notes, protonOverride(l.system))
	}
	if l.system == SysBepInEx {
		loc.Notes = append(loc.Notes, g.linuxStart(loc.Notes)...)
	}
	g.loc = loc
	return loc
}

// bepinexLists are the folders BepInEx loads mods from. A mod may have a
// folder or DLL with its name in each of them.
func bepinexLists(gameDir string) []modList {
	var out []modList
	for _, sub := range []string{"plugins", "patchers", "monomod"} {
		dir := filepath.Join(gameDir, "BepInEx", sub)
		out = append(out, modList{dir: dir, disabled: dir + "_disabled", files: systemFiles[SysBepInEx]})
	}
	return out
}

// emptyProgramName finds the setting of run_bepinex.sh that the player has
// to fill in.
var emptyProgramName = regexp.MustCompile(`(?m)^\s*executable_name=(""|'')?;?\s*$`)

// linuxStart tells how to start BepInEx in the Linux version of a game:
// Steam has to run a script instead of the game.
func (g *Generic) linuxStart(have []Note) []Note {
	if runtime.GOOS != "linux" || !g.lay.loader || g.lay.windows {
		return nil
	}
	for _, n := range have {
		if n.Code == "linux_bepinex" {
			return nil
		}
	}
	for _, script := range []string{"start_game_bepinex.sh", "run_bepinex.sh"} {
		b, err := os.ReadFile(filepath.Join(g.app.Dir, script))
		if err != nil {
			continue
		}
		notes := []Note{note("info", "linux_bepinex", "option", "./"+script+" %command%")}
		if program := g.unityProgram(); program != "" && emptyProgramName.Match(b) {
			notes = append(notes, note("info", "linux_bepinex_name", "script", script, "program", program))
		}
		return notes
	}
	return nil
}

// unityProgram returns the program of a Unity game, which has a folder
// "<name>_Data" next to it, or "".
func (g *Generic) unityProgram() string {
	for _, p := range g.lay.exes {
		if isDir(filepath.Join(g.app.Dir, strings.TrimSuffix(p, ".x86_64")+"_Data")) {
			return p
		}
	}
	return ""
}

// systemFiles are the files that are mods in the mods folder of each
// system. Folders always count.
var systemFiles = map[string][]string{
	SysBepInEx: {".dll"},
	SysMelon:   {".dll"},
	SysUnreal:  {".pak", ".utoc", ".ucas", ".sig"},
}

// baseLocation is a location whose mods live in the game folder.
func (g *Generic) baseLocation(system, modsDir string) Location {
	return Location{
		Found:   true,
		Root:    g.app.Dir,
		ModsDir: modsDir,
		Via:     "steam",
		Proton:  g.lay.proton(),
		System:  system,
		GameDir: g.app.Dir,
		Backup:  filepath.Join(g.app.Dir, "AnyInstall-Backup"),
		Allowed: []string{g.app.Dir},
	}
}

// protonOverride tells how to make Proton load the mod loader: Wine
// prefers its own copy of the DLL the loader hooks into.
func protonOverride(system string) Note {
	dll := "winhttp"
	switch system {
	case SysMelon:
		dll = "version"
	case "cyberpunk":
		dll = "winmm,version"
	}
	return note("info", "proton_override", "option", `WINEDLLOVERRIDES="`+dll+`=n,b" %command%`)
}

// ---------- installed mods ----------

func (g *Generic) Installed(loc Location, m *install.Manager) []Installed {
	if g.prof != nil && g.prof.installed != nil {
		return g.markFresh(g.prof.installed(g, loc, m))
	}
	var out, rest []Installed
	taken := map[string]bool{}
	if g.prof != nil && g.prof.tracked {
		for _, it := range trackedInstalled(loc, m) {
			for _, p := range it.Paths {
				taken[p] = true
			}
			out = append(out, it)
		}
	}
	var rec *records
	if g.recordsFiles() {
		rec = g.readRecords(m)
		out = rec.installed()
	}
	for i, l := range g.lists {
		for _, on := range []bool{true, false} {
			if !on && l.disabled == "" {
				continue
			}
			for _, it := range l.read(i, on, m) {
				if !taken[it.Paths[0]] && (rec == nil || !rec.covers(it.Paths[0])) {
					rest = append(rest, it)
				}
			}
		}
	}
	if g.loc.System == SysBepInEx {
		rest = joinParts(rest)
	}
	out = append(out, rest...)
	if rec != nil {
		distinctNames(out)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return g.markFresh(out)
}

// joinParts makes one mod of the entries with the same name in plugins,
// patchers and monomod, so that switching the mod off or removing it does
// not leave its patcher running.
func joinParts(items []Installed) []Installed {
	var out []Installed
	at := map[string][]int{} // entry name -> mods in out
	has := map[string]bool{} // "<mod in out>:<list>"
	for _, it := range items {
		list, _, _ := strings.Cut(it.ID, ":")
		name := strings.ToLower(filepath.Base(it.Paths[0]))
		joined := false
		for _, i := range at[name] {
			// Two entries of one list are two copies, not two parts.
			if part := strconv.Itoa(i) + ":" + list; !has[part] {
				out[i].Paths = append(out[i].Paths, it.Paths...)
				out[i].Enabled = out[i].Enabled || it.Enabled
				has[part], joined = true, true
				break
			}
		}
		if !joined {
			has[strconv.Itoa(len(out))+":"+list] = true
			at[name] = append(at[name], len(out))
			out = append(out, it)
		}
	}
	return out
}

// distinctNames shows the file name of mods that would otherwise look the
// same in the list, such as BetterUI (a folder) and BetterUI.dll.
func distinctNames(items []Installed) {
	key := func(it Installed) string { return strconv.FormatBool(it.Enabled) + strings.ToLower(it.Name) }
	count := map[string]int{}
	for _, it := range items {
		count[key(it)]++
	}
	var twins []int
	for i, it := range items {
		if count[key(it)] > 1 {
			twins = append(twins, i)
		}
	}
	for _, i := range twins {
		items[i].Name = filepath.Base(items[i].Paths[0])
	}
}

// read lists the mods in the folder or, with enabled false, the switched
// off ones. IDs are "<list>:on:<entry>" or "<list>:off:<entry>", with the
// file name of the entry as it is, so a folder and a DLL of the same name
// are told apart.
func (l modList) read(index int, enabled bool, m *install.Manager) []Installed {
	dir := l.dir
	state := "on"
	if !enabled {
		dir, state = l.disabled, "off"
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Installed
	group := map[string]int{} // files with the same name that are one mod
	for _, e := range l.unsorted(dir, ents) {
		name := e.Name()
		lower := strings.ToLower(name)
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		ext := strings.ToLower(filepath.Ext(name))
		if !e.IsDir() && (mediaExts[ext] || (len(l.files) > 0 && !hasExt(l.files, ext))) {
			continue
		}
		if e.IsDir() && l.describe == nil && !hasFiles(full) {
			continue // left over from a removed mod
		}
		it := Installed{
			ID: fmt.Sprintf("%d:%s:%s", index, state, name), Kind: "mod", Enabled: enabled, CanToggle: true,
			Name: name, ModID: lower, Paths: []string{full},
		}
		if l.describe != nil {
			info, ok := l.describe(full, e.IsDir())
			if !ok {
				continue
			}
			if info.name != "" {
				it.Name = info.name
			}
			if info.id != "" {
				it.ModID = strings.ToLower(info.id)
			}
			it.Version = info.version
			if info.builtin {
				it.Builtin, it.CanToggle = true, false
			}
		} else if !e.IsDir() {
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			if kind := partKind(ext); kind != "" {
				key := kind + strings.ToLower(stem)
				if i, ok := group[key]; ok {
					out[i].Paths = append(out[i].Paths, full)
					continue
				}
				group[key] = len(out)
			}
			it.Name, it.ModID = stem, strings.ToLower(stem)
		}
		if it.Version == "" {
			it.Version = m.Version(it.ModID)
		}
		out = append(out, it)
	}
	return out
}

func hasExt(list []string, ext string) bool {
	for _, x := range list {
		if x == ext {
			return true
		}
	}
	return false
}

// partKind names the kind of mod that may consist of several files with
// the same name and different endings, or "".
func partKind(ext string) string {
	switch ext {
	case ".pak", ".utoc", ".ucas", ".sig":
		return "pak:"
	case ".package", ".ts4script":
		return "sims:"
	}
	return ""
}

func hasFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// nestedMod is a mod in a folder the player sorted it into. Its name is the
// path below the mods folder.
type nestedMod struct {
	os.DirEntry
	rel string
}

func (n nestedMod) Name() string { return n.rel }

// unsorted replaces the folders that only sort mods ("Mods/Farming/Automate")
// with the mods in them. Folders that are left over empty are not listed.
func (l modList) unsorted(dir string, ents []os.DirEntry) []os.DirEntry {
	if l.isMod == nil {
		return ents
	}
	var out []os.DirEntry
	for _, e := range ents {
		if !e.IsDir() || l.isMod(filepath.Join(dir, e.Name())) {
			out = append(out, e)
			continue
		}
		mods, files := l.nested(dir, e.Name(), 1)
		if len(mods) == 0 && files {
			mods = []os.DirEntry{e} // no mod, but the player should see it
		}
		out = append(out, mods...)
	}
	return out
}

// nested finds the mods below dir/rel, and whether there are files at all.
func (l modList) nested(dir, rel string, depth int) (mods []os.DirEntry, files bool) {
	ents, err := os.ReadDir(filepath.Join(dir, rel))
	if err != nil || depth > 4 {
		return nil, true
	}
	for _, e := range ents {
		sub := join(rel, e.Name())
		switch {
		case !e.IsDir():
			files = true
		case strings.HasPrefix(e.Name(), "."):
		case l.isMod(filepath.Join(dir, sub)):
			mods = append(mods, nestedMod{e, sub})
		default:
			m, f := l.nested(dir, sub, depth+1)
			mods, files = append(mods, m...), files || f
		}
	}
	return mods, files
}

func (g *Generic) SetEnabled(loc Location, it Installed, on bool) error {
	if g.prof != nil && g.prof.moves != nil {
		return Manager(loc).MoveAll(g.prof.moves(loc, it, on))
	}
	id, recorded := strings.CutPrefix(it.ID, "t:")
	if recorded && g.prof != nil && g.prof.tracked {
		return setTracked(loc, id, on)
	}
	if !recorded {
		n, _, ok := strings.Cut(it.ID, ":")
		i, err := strconv.Atoi(n)
		if !ok || err != nil || i < 0 || i >= len(g.lists) || g.lists[i].disabled == "" {
			return errUnsupported
		}
	}
	var moves [][2]string
	for _, p := range it.Paths {
		active := g.active(p)
		switch {
		case on && active != p:
			moves = append(moves, [2]string{p, active})
		case !on && active == p:
			moves = append(moves, [2]string{p, g.parked(id, p)})
		}
	}
	return Manager(loc).MoveAll(moves)
}

// below returns the path of p inside dir ("." for dir itself).
func below(dir, p string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if dir == "" || err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// parked is where a file or folder of a mod is kept while the mod is
// switched off: next to the mods folder it is from, or in
// AnyInstall-Disabled if it lies somewhere else in the game.
func (g *Generic) parked(id, p string) string {
	for _, l := range g.lists {
		if rel, ok := below(l.dir, p); ok && l.disabled != "" {
			return filepath.Join(l.disabled, rel)
		}
	}
	return disabledPath(Location{GameDir: g.app.Dir}, id, p)
}

// active is the opposite of parked. Paths of mods that are switched on
// stay as they are.
func (g *Generic) active(p string) string {
	for _, l := range g.lists {
		if rel, ok := below(l.disabled, p); ok {
			return filepath.Join(l.dir, rel)
		}
	}
	if rel, ok := below(filepath.Join(g.app.Dir, "AnyInstall-Disabled"), p); ok {
		if _, rest, ok := strings.Cut(rel, string(filepath.Separator)); ok {
			return filepath.Join(g.app.Dir, rest)
		}
	}
	return p
}

func (g *Generic) CanLaunch(Location) bool { return true }

func (g *Generic) Launch(Location) error {
	return sys.Open("steam://rungameid/" + strconv.Itoa(g.appID))
}

func (g *Generic) Tips(loc Location, installed []Found) []Note {
	var tips []Note
	for _, f := range installed {
		if f.Kind == "loader" && loc.Proton {
			tips = append(tips, protonOverride(loc.System))
			break
		}
	}
	if g.prof != nil && g.prof.tip != "" {
		tips = append(tips, note("info", g.prof.tip))
	}
	return tips
}

// gameDirEntry returns the entry of dir with the given name in any
// spelling, or "".
func gameDirEntry(dir, name string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if strings.EqualFold(e.Name(), name) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// ---------- mods with files all over the game folder ----------

// disabledPath is where a file of a switched off tracked mod is kept: in
// AnyInstall-Disabled, with the same path below the game folder.
func disabledPath(loc Location, id, file string) string {
	rel, err := filepath.Rel(loc.GameDir, file)
	if err != nil {
		rel = filepath.Base(file)
	}
	return filepath.Join(loc.GameDir, "AnyInstall-Disabled", SafeFolderName(id), rel)
}

func trackedInstalled(loc Location, m *install.Manager) []Installed {
	var out []Installed
	for _, t := range m.Tracked() {
		var on, off []string
		for _, f := range t.Files {
			if exists(f) {
				on = append(on, f)
			} else if d := disabledPath(loc, t.ID, f); exists(d) {
				off = append(off, d)
			}
		}
		if len(on)+len(off) == 0 {
			continue // removed or undone
		}
		out = append(out, Installed{
			ID: "t:" + t.ID, ModID: strings.ToLower(t.ID), Name: t.Name, Version: t.Version, Kind: "mod",
			Enabled: len(on) > 0, CanToggle: true, Paths: append(on, off...),
		})
	}
	return out
}

func setTracked(loc Location, id string, on bool) error {
	for _, t := range Manager(loc).Tracked() {
		if !strings.EqualFold(t.ID, id) {
			continue
		}
		var moves [][2]string
		for _, f := range t.Files {
			d := disabledPath(loc, t.ID, f)
			from, to := f, d
			if on {
				from, to = d, f
			}
			if exists(from) {
				moves = append(moves, [2]string{from, to})
			}
		}
		return Manager(loc).MoveAll(moves)
	}
	return errUnsupported
}

// Track remembers which files an install put where, for games whose mods
// are spread over the game folder. It is part of the install transaction.
func (g *Generic) Track(tx *install.Tx, f Found, plan install.Plan) error {
	// A download without a version must not leave the old number behind.
	if err := tx.SetVersion(f.ModID, f.Version); err != nil {
		return err
	}
	if g.prof == nil || g.prof.tracks == nil {
		return g.record(tx, f, plan)
	}
	return tx.Track(install.TrackedMod{ID: f.ModID, Name: variantName(f.Name, f.Variant), Version: f.Version, Files: g.prof.tracks(g, f, plan)})
}

// ---------- mods of BepInEx, MelonLoader and games with a Mods folder ----------

// recordsFiles reports whether the files of installed mods are written
// down (install.TrackedMod). In these games one mod may have files in
// several folders, and DLLs right next to those of other mods. Mods that
// were installed by hand or by an old version of Any Install are listed by
// folder and file name instead.
func (g *Generic) recordsFiles() bool {
	switch g.loc.System {
	case SysBepInEx, SysMelon, SysModsDir:
		return true
	}
	return false
}

// shared reports whether a file is not only the business of one mod: the
// player's settings, and libraries other mods may need as well. They stay
// when the mod is updated, switched off or removed.
func (g *Generic) shared(p string) bool {
	rel, ok := below(g.app.Dir, p)
	if !ok {
		return false
	}
	rel = strings.ToLower(filepath.ToSlash(rel)) + "/"
	for _, dir := range []string{"bepinex/config/", "bepinex/core/", "userdata/", "userlibs/"} {
		if strings.HasPrefix(rel, dir) {
			return true
		}
	}
	return false
}

// record is Track for the games of recordsFiles. The paths are those of a
// mod that is switched on, whether it is or not.
func (g *Generic) record(tx *install.Tx, f Found, plan install.Plan) error {
	if g.prof != nil && g.prof.plan != nil || f.Kind == "loader" || !g.recordsFiles() {
		return nil
	}
	var own, all []string
	for _, op := range plan.Ops {
		for _, p := range opTargets(op, partFiles(f)) {
			p = g.active(p)
			all = append(all, p)
			if !g.shared(p) {
				own = append(own, p)
			}
		}
	}
	if len(own) == 0 {
		own = all // a mod that is nothing but settings or a library
	}
	if len(own) == 0 { // a mod folder, which needs no list
		known := false
		for _, t := range Manager(g.loc).Tracked() {
			known = known || strings.EqualFold(t.ID, f.ModID)
		}
		if !known {
			return nil
		}
	}
	return tx.TrackShared(install.TrackedMod{ID: f.ModID, Name: f.Name, Version: f.Version, Files: own})
}

// opTargets lists the files a step of a plan writes. files are the files
// of the download.
func opTargets(op install.Op, files []string) []string {
	switch op.Kind {
	case install.PutFile:
		return []string{op.Dst}
	case install.ReplaceDir, install.MergeDir:
		var out []string
		for _, f := range files {
			if op.Src == "" {
				out = append(out, filepath.Join(op.Dst, filepath.FromSlash(f)))
			} else if rel, ok := strings.CutPrefix(f, op.Src+"/"); ok {
				out = append(out, filepath.Join(op.Dst, filepath.FromSlash(rel)))
			}
		}
		return out
	}
	return nil
}

// pathKey makes paths comparable: Windows does not tell "Plugins" and
// "plugins" apart.
func pathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// records are the written down files of the installed mods.
type records struct {
	g     *Generic
	mods  []install.TrackedMod
	owner map[string][]string // pathKey of a file -> lower-case ids of its mods
	dirs  map[string]folderInfo
}

// folderInfo tells whose files are in a folder.
type folderInfo struct {
	ids     map[string]bool // mods with files in it
	unknown bool            // it holds a DLL that no mod is known to own
	extra   bool            // it holds any file that no mod is known to own
	dll     bool            // it holds a DLL of a known mod
}

func (g *Generic) readRecords(m *install.Manager) *records {
	r := &records{g: g, mods: m.Tracked(), owner: map[string][]string{}, dirs: map[string]folderInfo{}}
	for _, t := range r.mods {
		for _, f := range t.Files {
			r.owner[pathKey(f)] = append(r.owner[pathKey(f)], strings.ToLower(t.ID))
		}
	}
	return r
}

func (r *records) look(p string) folderInfo {
	if info, ok := r.dirs[p]; ok {
		return info
	}
	info := folderInfo{ids: map[string]bool{}}
	_ = filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if ids := r.owner[pathKey(r.g.active(f))]; len(ids) > 0 {
			for _, id := range ids {
				info.ids[id] = true
			}
			info.dll = info.dll || strings.EqualFold(filepath.Ext(f), ".dll")
		} else {
			info.extra = true
			info.unknown = info.unknown || strings.EqualFold(filepath.Ext(f), ".dll")
		}
		return nil
	})
	r.dirs[p] = info
	return info
}

// covers reports whether an entry of a mods folder belongs to mods whose
// files are known, so it is not listed a second time.
func (r *records) covers(p string) bool {
	info := r.look(p)
	return len(info.ids) > 0 && (!info.unknown || info.ids[strings.ToLower(filepath.Base(p))])
}

// unit returns what to move or remove for a file of a mod: the folder below
// plugins or Mods if it holds nothing but this mod, so that what the mod
// itself has written there goes along, or else just the file.
func (r *records) unit(p, id string) string {
	for _, l := range r.g.lists {
		for _, root := range []string{l.dir, l.disabled} {
			rel, ok := below(root, p)
			if !ok {
				continue
			}
			first, _, nested := strings.Cut(rel, string(filepath.Separator))
			if !nested {
				return p
			}
			dir := filepath.Join(root, first)
			info := r.look(dir)
			if len(info.ids) == 1 && info.ids[id] && (!info.unknown && (info.dll || !info.extra) || strings.EqualFold(first, id)) {
				return dir
			}
			return p
		}
	}
	return p
}

// neededBy reports whether another mod that is switched on came with the
// same file. It stays then when this mod is switched off or removed.
func (r *records) neededBy(f, id string) bool {
	for _, t := range r.mods {
		if strings.EqualFold(t.ID, id) || !slices.ContainsFunc(t.Files, func(p string) bool { return pathKey(p) == pathKey(f) }) {
			continue
		}
		for _, p := range t.Files {
			if pathKey(p) != pathKey(f) && exists(p) {
				return true
			}
		}
	}
	return false
}

// installed lists the recorded mods that are still there.
func (r *records) installed() []Installed {
	var out []Installed
	for _, t := range r.mods {
		id := strings.ToLower(t.ID)
		var on, off []string
		seen := map[string]bool{}
		add := func(list *[]string, p string) {
			if exists(p) {
				if u := r.unit(p, id); !seen[u] {
					seen[u] = true
					*list = append(*list, u)
				}
			}
		}
		for _, f := range t.Files {
			if r.neededBy(f, id) {
				continue // goes with the last mod that has it
			}
			add(&on, f)
			add(&off, r.g.parked(t.ID, f))
		}
		if len(on)+len(off) == 0 {
			continue // removed or undone
		}
		out = append(out, Installed{
			ID: "t:" + t.ID, ModID: id, Name: t.Name, Version: t.Version, Kind: "mod",
			Enabled: len(on) > 0, CanToggle: true, Paths: append(on, off...),
		})
	}
	return out
}
