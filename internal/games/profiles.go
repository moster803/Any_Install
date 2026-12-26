package games

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/paths"
)

// profile holds what Any Install knows about one popular game whose mods
// do not follow one of the generic mod systems, or that needs a mod
// loader first, or whose mods it must not touch. Every hook is optional;
// without it the generic behaviour applies.
type profile struct {
	appID int
	name  string
	// family groups games that share mods (ETS2 and ATS), so they do not
	// take each other's downloads away.
	family string
	// refuse names why the game needs a real mod manager instead.
	refuse string
	tip    string // note code shown after an install
	// tracked games get mods whose files spread over the game folder.
	// Their file lists are remembered, see install.TrackedMod.
	tracked bool
	// claim reports whether a download clearly belongs to this game, so
	// other games do not offer it.
	claim   func(src archive.Source, entries []archive.Entry) bool
	locate  func(env *Env, g *Generic) Location
	analyze func(src archive.Source, entries []archive.Entry) []Found
	status  func(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note)
	plan    func(loc Location, inst []Installed, f Found) (install.Plan, error)
	// tracks picks the files of an install that are remembered as the
	// mod's own, by the place they have while the mod is switched on.
	tracks func(g *Generic, f Found, plan install.Plan) []string
	// installed and moves replace reading the mod folders and the list of
	// moves {from, to} that switches a mod on or off.
	installed func(g *Generic, loc Location, m *install.Manager) []Installed
	moves     func(loc Location, it Installed, on bool) [][2]string
}

var profiles []*profile

func profileFor(appID int) *profile {
	for _, p := range profiles {
		if p.appID == appID {
			return p
		}
	}
	return nil
}

// profileClaim returns the app id of the game a download clearly belongs
// to, not counting self and its family, or 0.
func profileClaim(src archive.Source, entries []archive.Entry, self int) int {
	mine := profileFor(self)
	for _, p := range profiles {
		if p.appID == self || p.claim == nil || (mine != nil && mine.family != "" && mine.family == p.family) {
			continue
		}
		if p.claim(src, entries) {
			return p.appID
		}
	}
	return 0
}

func init() {
	// Games whose mods need load orders, merging or a launcher of their
	// own. Copying files would not work or would break things.
	for _, r := range []struct {
		id        int
		name, why string
	}{
		{489830, "The Elder Scrolls V: Skyrim Special Edition", "loadorder"},
		{72850, "The Elder Scrolls V: Skyrim", "loadorder"},
		{22330, "The Elder Scrolls IV: Oblivion", "loadorder"},
		{377160, "Fallout 4", "loadorder"},
		{22380, "Fallout: New Vegas", "loadorder"},
		{22300, "Fallout 3", "loadorder"},
		{22370, "Fallout 3: Game of the Year Edition", "loadorder"},
		{1716740, "Starfield", "loadorder"},
		{1086940, "Baldur's Gate 3", "loadorder"},
		{435150, "Divinity: Original Sin 2", "loadorder"},
		{292030, "The Witcher 3: Wild Hunt", "special"},
		{271590, "Grand Theft Auto V", "special"},
		{3240220, "Grand Theft Auto V Enhanced", "special"},
		{526870, "Satisfactory", "special"},
		{1281930, "tModLoader", "special"},
		{646570, "Slay the Spire", "special"},
		{427520, "Factorio", "ingame"},
		{949230, "Cities: Skylines II", "ingame"},
		{281990, "Stellaris", "ingame"},
		{394360, "Hearts of Iron IV", "ingame"},
		{1158310, "Crusader Kings III", "ingame"},
		{236850, "Europa Universalis IV", "ingame"},
	} {
		profiles = append(profiles, &profile{appID: r.id, name: r.name, refuse: "refused_" + r.why})
	}

	// Games made for BepInEx. They are offered even before BepInEx is
	// there, with the right BepInEx pack to download.
	for _, b := range []struct {
		id         int
		name, pack string
	}{
		{892970, "Valheim", "https://thunderstore.io/c/valheim/p/denikson/BepInExPack_Valheim/"},
		{1966720, "Lethal Company", "https://thunderstore.io/c/lethal-company/p/BepInEx/BepInExPack/"},
		{632360, "Risk of Rain 2", "https://thunderstore.io/c/riskofrain2/p/bbepis/BepInExPack/"},
	} {
		profiles = append(profiles, &profile{appID: b.id, name: b.name, locate: bepinexLocate(b.pack)})
	}

	profiles = append(profiles,
		markerProfile(413150, "Stardew Valley", "smapi", "Mods", marker{
			file: "manifest.json", parse: parseSMAPI, nested: true,
			// SMAPI creates config.json; mods keep their own data in data/.
			keep:       []string{"config.json", "data/"},
			loader:     func(dir string) bool { return exists(filepath.Join(dir, "StardewModdingAPI.dll")) },
			loaderName: "SMAPI", loaderURL: "https://smapi.io/",
		}),
		markerProfile(294100, "RimWorld", "rimworld", "Mods", marker{
			file: "about.xml", about: true, parse: parseRimWorld, tip: "tip_rimworld",
		}),
		markerProfile(261550, "Mount & Blade II: Bannerlord", "bannerlord", "Modules", marker{
			file: "submodule.xml", parse: parseBannerlord, folderIsID: true, tip: "tip_bannerlord",
			official: map[string]bool{"native": true, "sandboxcore": true, "sandbox": true, "storymode": true,
				"custombattle": true, "multiplayer": true, "birthanddeath": true},
		}),
		scsProfile(227300, "Euro Truck Simulator 2"),
		scsProfile(270880, "American Truck Simulator"),
		simsProfile(),
		cyberpunkProfile(),
		kenshiProfile(),
	)
}

// ---------- shared by the games below ----------

// profileMod returns the installed mod with an id. When it is there twice,
// a copy that is switched on wins.
func profileMod(inst []Installed, id string) *Installed {
	var hit *Installed
	for i := range inst {
		if inst[i].ModID == id && (hit == nil || !hit.Enabled && inst[i].Enabled) {
			hit = &inst[i]
		}
	}
	return hit
}

// profileOwner returns the installed mod a file or folder belongs to.
func profileOwner(inst []Installed, p string) *Installed {
	for i := range inst {
		for _, x := range inst[i].Paths {
			if profKey(x) == profKey(p) {
				return &inst[i]
			}
		}
	}
	return nil
}

// profileStatus compares a download with the mod it is a version of. A
// download without a version number never counts as an update: nobody knows
// whether it is newer, and it would be offered again and again.
func profileStatus(it *Installed, f Found, notes []Note) (string, string, []Note) {
	if !it.Enabled {
		notes = append(notes, note("info", "installed_disabled"))
	}
	if f.Version == "" {
		return StatusInstalled, it.Version, notes
	}
	return versionStatus(it.Version, f.Version), it.Version, notes
}

// profileReplaces warns that a different mod has the place this one needs.
func profileReplaces(mod string) Note {
	n := note("warn", "replaces", "mod", mod)
	n.Untick = true
	return n
}

// markFresh marks the mods that came in since the first look at the game.
// Every request locates the game anew, so these are the ones the running
// install has put in. Another mod of the same install must not replace them:
// the player was never told that it would.
func (g *Generic) markFresh(inst []Installed) []Installed {
	first := g.before == nil
	if first {
		g.before = map[string]bool{}
	}
	for i := range inst {
		if len(inst[i].Paths) == 0 {
			continue
		}
		p := profKey(inst[i].Paths[0])
		if first {
			g.before[p] = true
		}
		inst[i].fresh = !g.before[p]
	}
	return inst
}

// profKey makes paths comparable: Windows ignores upper and lower case.
func profKey(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

// relBelow returns the path of p below dir. ok is false if p is not in dir.
func relBelow(dir, p string) (rel string, ok bool) {
	prefix := filepath.Clean(dir) + string(filepath.Separator)
	p = filepath.Clean(p)
	if len(p) <= len(prefix) || profKey(p[:len(prefix)]) != profKey(prefix) {
		return "", false
	}
	return p[len(prefix):], true
}

// variantName is the full name of an alternative, "Jacket (4K)".
func variantName(name, variant string) string {
	if variant == "" {
		return name
	}
	return name + " (" + variant + ")"
}

// variantLabels names alternatives by what makes their folders different:
// "Skins/Red/Mod" and "Skins/Blue/Mod" become "Red" and "Blue". A label is
// empty if nothing is left of it.
func variantLabels(dirs []string) []string {
	parts := make([][]string, len(dirs))
	for i, d := range dirs {
		if d != "" {
			parts[i] = strings.Split(d, "/")
		}
	}
	// same reports whether all have an equal part at the start or the end.
	same := func(end bool) bool {
		var want string
		for i, p := range parts {
			if len(p) == 0 {
				return false
			}
			x := p[0]
			if end {
				x = p[len(p)-1]
			}
			if i == 0 {
				want = x
			} else if !strings.EqualFold(x, want) {
				return false
			}
		}
		return len(parts) > 1
	}
	for same(false) {
		for i := range parts {
			parts[i] = parts[i][1:]
		}
	}
	for same(true) {
		for i := range parts {
			parts[i] = parts[i][:len(parts[i])-1]
		}
	}
	out := make([]string, len(dirs))
	for i, p := range parts {
		out[i] = strings.Join(p, "/")
	}
	return out
}

// choice is a set of files that can be installed together.
type choice struct {
	dir   string // the folder in the download that sets it apart
	files []string
	label string // name of the alternative, "" if there is nothing to choose
	// shared is the file all alternatives have. It tells several sets of
	// alternatives in one download apart.
	shared string
}

// choices splits the files of a download so that no two of a choice end up
// at the same place. A folder per game version, colour or resolution becomes
// a choice of its own; what fits together stays together. dir names the
// folder a file belongs to, target the place it is copied to.
func choices(files []string, dir, target func(string) string) []choice {
	at := func(f string) string { return strings.ToLower(target(f)) }
	var units []choice
	var split func(files []string, base string)
	split = func(files []string, base string) {
		seen, clash := map[string]bool{}, false
		for _, f := range files {
			clash = clash || seen[at(f)]
			seen[at(f)] = true
		}
		groups := map[string][]string{}
		var order []string
		for _, f := range files {
			key := base
			if d := dir(f); d != base && under(d, base) {
				rest := d
				if base != "" {
					rest = d[len(base)+1:]
				}
				key = join(base, strings.SplitN(rest, "/", 2)[0])
			}
			if groups[key] == nil {
				order = append(order, key)
			}
			groups[key] = append(groups[key], f)
		}
		if !clash || len(order) == 1 && order[0] == base {
			units = append(units, choice{dir: base, files: files})
			return
		}
		for _, key := range order {
			if key == base {
				units = append(units, choice{dir: base, files: groups[key]})
			} else {
				split(groups[key], key)
			}
		}
	}
	split(files, "")

	// Units that share a file are alternatives, also over a third one.
	users := map[string][]int{}
	for i, u := range units {
		seen := map[string]bool{}
		for _, f := range u.files {
			if t := at(f); !seen[t] {
				seen[t] = true
				users[t] = append(users[t], i)
			}
		}
	}
	set := make([]int, len(units))
	for i := range set {
		set[i] = i
	}
	for changed := true; changed; {
		changed = false
		for _, list := range users {
			for _, i := range list {
				for _, j := range list {
					if set[i] < set[j] {
						set[j], changed = set[i], true
					}
				}
			}
		}
	}
	var rest choice
	var out []choice
	for i := range units {
		var members []int
		for j := range units {
			if set[j] == set[i] {
				members = append(members, j)
			}
		}
		if len(members) == 1 {
			if rest.files == nil {
				rest.dir = units[i].dir
			}
			rest.files = append(rest.files, units[i].files...)
			continue
		}
		if members[0] != i {
			continue // done with the first one
		}
		var dirs []string
		var shared string
		for _, j := range members {
			dirs = append(dirs, units[j].dir)
		}
		for t, list := range users {
			if len(list) > 1 && set[list[0]] == set[i] && (shared == "" || t < shared) {
				shared = t
			}
		}
		labels := variantLabels(dirs)
		for k, j := range members {
			c := units[j]
			c.label, c.shared = labels[k], shared
			if c.label == "" {
				c.label = path.Base(c.files[0])
			}
			c.files = withBase(c.files, units, members, at)
			out = append(out, c)
		}
	}
	if rest.files != nil {
		out = append([]choice{rest}, out...)
	}
	return out
}

// withBase completes an alternative that only replaces some files of
// another one ("Optional/no glow") with the other files of it.
func withBase(files []string, units []choice, members []int, at func(string) string) []string {
	mine := map[string]bool{}
	for _, f := range files {
		mine[at(f)] = true
	}
	for _, j := range members {
		var more []string
		hits := map[string]bool{}
		for _, f := range units[j].files {
			if mine[at(f)] {
				hits[at(f)] = true
			} else {
				more = append(more, f)
			}
		}
		if len(more) > 0 && len(hits) == len(mine) {
			return append(append([]string{}, files...), more...)
		}
	}
	return files
}

// ---------- BepInEx games ----------

func bepinexLocate(pack string) func(env *Env, g *Generic) Location {
	return func(env *Env, g *Generic) Location {
		dir := g.app.Dir
		loc := g.baseLocation(SysBepInEx, filepath.Join(dir, "BepInEx", "plugins"))
		g.lists = []modList{{dir: loc.ModsDir, disabled: filepath.Join(dir, "BepInEx", "plugins_disabled"), files: systemFiles[SysBepInEx]}}
		loc.Notes = append(loc.Notes, note("info", "hint_pick"))
		switch {
		case !g.lay.loader:
			loc.Notes = append(loc.Notes, note("warn", "loader_missing", "loader", "BepInEx", "url", pack))
		case g.lay.proton():
			loc.Notes = append(loc.Notes, protonOverride(SysBepInEx))
		case runtime.GOOS == "linux" && exists(filepath.Join(dir, "start_game_bepinex.sh")):
			// The Linux version of Valheim starts BepInEx with a script.
			loc.Notes = append(loc.Notes, note("info", "linux_bepinex", "option", "./start_game_bepinex.sh %command%"))
		}
		return loc
	}
}

// ---------- games whose mods are folders with a marker file ----------

type marker struct {
	file  string // marker file name, lower case
	about bool   // the marker is in an About folder (RimWorld)
	parse func(b []byte) (id, name, version string, builtin bool)
	// folderIsID: the mod folder must be named like the mod's id.
	folderIsID bool
	// nested: the game also loads mods from sub-folders of its mods folder.
	nested bool
	// keep are the player's own files in a mod folder, see install.Op.Keep.
	keep []string
	// official are the ids of the game's own modules, in lower case.
	official   map[string]bool
	loader     func(gameDir string) bool
	loaderName string
	loaderURL  string
	tip        string
}

// rootOf returns the mod folder of a marker file inside a download.
func (mk marker) rootOf(name string) (string, bool) {
	d := dirOf(name)
	if mk.about {
		if !strings.EqualFold(path.Base(d), "about") {
			return "", false
		}
		return dirOf(d), true
	}
	return d, true
}

func (mk marker) analyze(src archive.Source, entries []archive.Entry) []Found {
	type cand struct{ root, file string }
	var cands []cand
	for _, e := range entries {
		if !e.Dir && windowsPrograms[strings.ToLower(path.Ext(e.Name))] {
			return nil // programs are never copied into a game
		}
		if e.Dir || !strings.EqualFold(e.Base(), mk.file) {
			continue
		}
		if root, ok := mk.rootOf(e.Name); ok {
			cands = append(cands, cand{root, e.Name})
		}
	}
	if len(cands) == 0 {
		return nil
	}
	// A mod folder inside another mod folder belongs to that mod.
	depth := func(root string) int {
		if root == "" {
			return 0
		}
		return strings.Count(root, "/") + 1
	}
	sort.SliceStable(cands, func(i, j int) bool { return depth(cands[i].root) < depth(cands[j].root) })
	var keep []cand
	for _, c := range cands {
		nested := false
		for _, k := range keep {
			if k.root == "" || under(c.root, k.root) {
				nested = true
			}
		}
		if !nested {
			keep = append(keep, c)
		}
	}
	names := make([]string, len(keep))
	for i, c := range keep {
		names[i] = c.file
	}
	data, _ := src.ReadFiles(names, 1<<20)
	var out []Found
	for _, c := range keep {
		id, name, version, _ := mk.parse(data[c.file])
		if id == "" {
			continue
		}
		folder := path.Base(c.root)
		if c.root == "" {
			folder = fileBase(src.Path())
		}
		if mk.folderIsID {
			folder = id
		}
		if name == "" {
			name = folder
		}
		out = append(out, Found{Key: c.root, Kind: "mod", Name: name, ModID: strings.ToLower(id), Version: version, Folder: SafeFolderName(folder)})
	}
	mk.tellApart(out)
	return out
}

// tellApart names the variants of one mod in a download, and gives
// different mods with the same folder name a folder each.
func (mk marker) tellApart(found []Found) {
	byID := map[string][]int{}
	owner := map[string]string{} // folder -> id
	for i := range found {
		f := &found[i]
		byID[f.ModID] = append(byID[f.ModID], i)
		key := strings.ToLower(f.Folder)
		if id, taken := owner[key]; taken && id != f.ModID && !mk.folderIsID {
			f.Folder = SafeFolderName(variantName(f.Folder, f.ModID))
			key = strings.ToLower(f.Folder)
		}
		owner[key] = f.ModID
	}
	for _, list := range byID {
		if len(list) < 2 {
			continue
		}
		var dirs []string
		for _, i := range list {
			dirs = append(dirs, found[i].Key)
		}
		for n, label := range variantLabels(dirs) {
			f := &found[list[n]]
			if f.Variant = label; label == "" {
				f.Variant = f.Folder
			}
		}
	}
}

// isMod reports whether a folder holds a mod.
func (mk marker) isMod(p string) bool { return gameDirEntry(p, mk.file) != "" }

// describe reads an installed mod folder.
func (mk marker) describe(p string, isDir bool) (entryInfo, bool) {
	if !isDir {
		return entryInfo{}, false
	}
	base := filepath.Base(p)
	official := mk.official[strings.ToLower(base)]
	file := p
	if mk.about {
		file = gameDirEntry(p, "about")
	}
	if file != "" {
		file = gameDirEntry(file, mk.file)
	}
	if file == "" {
		return entryInfo{name: base, builtin: official}, true
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return entryInfo{name: base, builtin: official}, true
	}
	id, name, version, builtin := mk.parse(b)
	builtin = builtin || official || mk.official[strings.ToLower(id)]
	return entryInfo{id: id, name: name, version: version, builtin: builtin}, true
}

func markerProfile(appID int, name, system, sub string, mk marker) *profile {
	p := &profile{appID: appID, name: name, tip: mk.tip}
	p.claim = func(src archive.Source, entries []archive.Entry) bool { return len(mk.analyze(src, entries)) > 0 }
	p.analyze = mk.analyze
	p.locate = func(env *Env, g *Generic) Location {
		dir := g.app.Dir
		mods := filepath.Join(dir, existingCase(dir, sub))
		loc := g.baseLocation(system, mods)
		g.lists = []modList{{dir: mods, disabled: mods + "_disabled", describe: mk.describe}}
		if mk.nested {
			g.lists[0].isMod = mk.isMod
		}
		if mk.loader != nil && !mk.loader(dir) {
			// SMAPI comes with an installer, which the user runs.
			loc.Notes = append(loc.Notes, note("warn", "loader_missing_installer", "loader", mk.loaderName, "url", mk.loaderURL))
		} else if system == "smapi" && runtime.GOOS == "windows" {
			// SMAPI is started instead of the game through this option.
			loc.Notes = append(loc.Notes, note("info", "smapi_launch", "option", `"`+filepath.Join(dir, "StardewModdingAPI.exe")+`" %command%`))
		} else if system == "smapi" && g.lay.proton() {
			// The Linux version needs no option: SMAPI's installer
			// replaces its start script.
			loc.Notes = append(loc.Notes, note("info", "smapi_proton"))
		}
		return loc
	}
	p.status = func(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
		var notes []Note
		if mk.loader != nil && !mk.loader(loc.GameDir) {
			notes = append(notes, note("error", "needs_loader", "loader", mk.loaderName))
		}
		if mk.isOfficial(loc, inst, f) {
			return StatusUnsupported, "", []Note{note("warn", "official_module")}
		}
		if it := profileMod(inst, f.ModID); it != nil {
			status, have, notes := profileStatus(it, f, notes)
			if f.Variant != "" && status != StatusInstalled {
				// Nothing in the installed folder says which variant it is.
				n := note("info", "pick_variant")
				n.Untick = true
				notes = append(notes, n)
			}
			return status, have, notes
		}
		if it := profileOwner(inst, filepath.Join(loc.ModsDir, f.Folder)); it != nil {
			notes = append(notes, profileReplaces(it.Name))
		}
		return StatusNew, "", notes
	}
	p.plan = func(loc Location, inst []Installed, f Found) (install.Plan, error) {
		if mk.isOfficial(loc, inst, f) {
			return install.Plan{}, errUnsupported // the game's own modules stay as they are
		}
		op := install.Op{Kind: install.ReplaceDir, Src: f.Key, Dst: filepath.Join(loc.ModsDir, f.Folder), Keep: mk.keep}
		var ops []install.Op
		if it := profileMod(inst, f.ModID); it != nil {
			// Updated where it is, also when switched off. The game loads
			// neither of two copies, so the others go. The one with the
			// player's settings stays.
			var copies []string
			for _, x := range inst {
				if x.ModID == f.ModID && x.Enabled && it.Enabled {
					copies = append(copies, x.Paths[0])
				}
			}
			op.Dst = it.Paths[0]
			for _, c := range copies {
				if len(mk.keep) > 0 && !exists(filepath.Join(op.Dst, mk.keep[0])) && exists(filepath.Join(c, mk.keep[0])) {
					op.Dst = c
				}
			}
			for _, c := range copies {
				if c != op.Dst {
					ops = append(ops, install.Op{Kind: install.Remove, Dst: c})
				}
			}
		} else if it := profileOwner(inst, op.Dst); it != nil && !it.fresh {
			// The player was told that this mod is replaced. With another
			// name as well it is a different mod, and its settings go too.
			if !strings.EqualFold(it.Name, f.Name) {
				op.Keep = nil
			}
		} else if ents, err := os.ReadDir(op.Dst); it != nil || err == nil && len(ents) > 0 {
			// Another mod of this install, or a folder the player sorts
			// mods into.
			op.Dst = freeFolder(op.Dst, f.ModID)
		}
		return install.Plan{Ops: append(ops, op)}, nil
	}
	return p
}

// isOfficial reports whether a download would replace one of the game's own
// modules.
func (mk marker) isOfficial(loc Location, inst []Installed, f Found) bool {
	dst := filepath.Join(loc.ModsDir, f.Folder)
	for _, it := range inst {
		if it.Builtin && (it.ModID == f.ModID || len(it.Paths) == 1 && strings.EqualFold(it.Paths[0], dst)) {
			return true
		}
	}
	return mk.official[f.ModID]
}

// freeFolder returns a folder name next to dir that is not taken yet.
func freeFolder(dir, hint string) string {
	parent, base := filepath.Split(dir)
	for n := 1; ; n++ {
		name := variantName(base, hint)
		if n > 1 {
			name = variantName(base, hint+" "+strconv.Itoa(n))
		}
		if p := filepath.Join(parent, SafeFolderName(name)); !exists(p) {
			return p
		}
	}
}

// relaxJSON turns what mod authors write into strict JSON. The game's own
// reader (Newtonsoft.Json) ignores comments and trailing commas and accepts
// line breaks inside strings, Go's does not.
func relaxJSON(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			out = append(out, c)
			for i++; i < len(b) && b[i] != '"'; i++ {
				switch {
				case b[i] == '\\' && i+1 < len(b):
					out = append(out, b[i], b[i+1])
					i++
				case b[i] == '\n':
					out = append(out, `\n`...)
				case b[i] < ' ':
					out = append(out, ' ')
				default:
					out = append(out, b[i])
				}
			}
			if i < len(b) {
				out = append(out, '"')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i+1 < len(b) && b[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			end := bytes.Index(b[i+2:], []byte("*/"))
			if end < 0 {
				return out
			}
			i += 2 + end + 1
		case c == '}' || c == ']':
			// Strings end with a quote, so this is always a real comma.
			out = append(bytes.TrimSuffix(bytes.TrimRight(out, " \t\r\n"), []byte(",")), c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// parseSMAPI reads a Stardew Valley manifest.json. Thunderstore packages
// also have one, but without UniqueID.
func parseSMAPI(b []byte) (id, name, version string, builtin bool) {
	var m struct {
		UniqueID string          `json:"UniqueID"`
		Name     string          `json:"Name"`
		Version  json.RawMessage `json:"Version"`
	}
	if json.Unmarshal(relaxJSON(b), &m) != nil {
		return
	}
	var v string
	if json.Unmarshal(m.Version, &v) != nil {
		var old struct{ MajorVersion, MinorVersion, PatchVersion int }
		if json.Unmarshal(m.Version, &old) == nil {
			v = strings.Join([]string{strconv.Itoa(old.MajorVersion), strconv.Itoa(old.MinorVersion), strconv.Itoa(old.PatchVersion)}, ".")
		}
	}
	return strings.TrimSpace(m.UniqueID), m.Name, v, false
}

// parseRimWorld reads About/About.xml.
func parseRimWorld(b []byte) (id, name, version string, builtin bool) {
	var m struct {
		PackageID  string `xml:"packageId"`
		Name       string `xml:"name"`
		ModVersion string `xml:"modVersion"`
	}
	if decodeXML(b, &m) != nil {
		return
	}
	return strings.TrimSpace(m.PackageID), strings.TrimSpace(m.Name), strings.TrimSpace(m.ModVersion), false
}

// parseBannerlord reads SubModule.xml. Official modules say so in one of
// two ways, depending on the game version they were made for.
func parseBannerlord(b []byte) (id, name, version string, builtin bool) {
	var m struct {
		ID       valueTag `xml:"Id"`
		Name     valueTag `xml:"Name"`
		Version  valueTag `xml:"Version"`
		Official valueTag `xml:"Official"`
		Type     valueTag `xml:"ModuleType"`
	}
	if decodeXML(b, &m) != nil {
		return
	}
	builtin = strings.EqualFold(m.Official.Value, "true") || strings.EqualFold(m.Type.Value, "Official") || strings.EqualFold(m.Type.Value, "OfficialOptional")
	return m.ID.Value, m.Name.Value, strings.TrimPrefix(strings.TrimPrefix(m.Version.Value, "v"), "e"), builtin
}

type valueTag struct {
	Value string `xml:"value,attr"`
}

func decodeXML(b []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))))
	d.Strict = false
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d.Decode(v)
}

// ---------- user folders outside the game ----------

// docsFolder returns the documents folder the game uses: the user's on
// Windows, the one inside the Proton prefix for the Windows version on
// Linux, or "" for a game without a Windows version installed.
func docsFolder(env *Env, g *Generic) (docs, prefix string) {
	if runtime.GOOS == "windows" || os.Getenv("ANYINSTALL_DOCUMENTS") != "" {
		return paths.DocumentsDir(), ""
	}
	if !g.lay.windows {
		return "", ""
	}
	pfx := protonPrefix(env, g.app.Dir, g.appID)
	return filepath.Join(prefixUser(pfx), "Documents"), pfx
}

// userLocation is a location whose mods live in a folder of the user, not
// of the game.
func (g *Generic) userLocation(system, root, mods, prefix string) Location {
	loc := Location{
		Found:   true,
		Root:    root,
		ModsDir: mods,
		Via:     "steam",
		Proton:  prefix != "",
		Prefix:  prefix,
		System:  system,
		GameDir: g.app.Dir,
		Backup:  filepath.Join(root, "AnyInstall-Backup"),
		Allowed: []string{root},
	}
	if Ready(loc) != nil {
		loc.Notes = append(loc.Notes, note("warn", "start_once", "game", g.Name()))
	}
	return loc
}

// ---------- Euro Truck Simulator 2 and American Truck Simulator ----------

// scsProfile: mods are .scs files (or zip files with a mod inside) in the
// game's mod folder, switched on per profile in the game.
func scsProfile(appID int, name string) *profile {
	p := &profile{appID: appID, name: name, family: "scs", tip: "tip_scs"}
	p.claim = func(src archive.Source, entries []archive.Entry) bool {
		bb := byBase(entries)
		if len(bb["manifest.sii"]) > 0 {
			return true
		}
		for _, e := range entries {
			if !e.Dir && strings.EqualFold(path.Ext(e.Name), ".scs") {
				return true
			}
		}
		return false
	}
	p.locate = func(env *Env, g *Generic) Location {
		docs, prefix := docsFolder(env, g)
		root := filepath.Join(docs, name)
		if docs == "" {
			// The Linux version keeps its files in ~/.local/share, or in
			// the sandbox Steam runs in.
			root = nativeUserData(env, name)
		}
		loc := g.userLocation("scs", root, filepath.Join(root, "mod"), prefix)
		g.lists = []modList{{dir: loc.ModsDir, disabled: filepath.Join(root, "mod_disabled"), files: []string{".scs", ".zip"}}}
		loc.Notes = append(loc.Notes, note("info", "hint_pick"))
		return loc
	}
	p.analyze = func(src archive.Source, entries []archive.Entry) []Found {
		base, version := downloadName(src.Path())
		self := Found{Key: "", Kind: "mod", Name: base, ModID: strings.ToLower(base), Version: version,
			Folder: filepath.Base(src.Path()), Parts: []string{"self"}, Unsure: true}
		if src.Kind() == "file" {
			if strings.EqualFold(filepath.Ext(src.Path()), ".scs") {
				return []Found{self}
			}
			return nil
		}
		var files, scs []string
		for _, e := range entries {
			if e.Dir || archive.Ignored(e.Name) {
				continue
			}
			files = append(files, e.Name)
			ext := strings.ToLower(path.Ext(e.Name))
			if programExts[ext] {
				return nil
			}
			if ext == ".scs" {
				scs = append(scs, e.Name)
			}
		}
		if len(scs) > 0 {
			var out []Found
			for _, c := range choices(scs, dirOf, path.Base) {
				// The installed file only shows its name, so all variants
				// ("1.50/truck.scs", "1.51/truck.scs") have the same id.
				file := path.Base(c.files[0])
				if c.shared != "" {
					file = c.shared
				}
				out = append(out, Found{Key: c.dir, Kind: "mod", Name: base, ModID: strings.ToLower(strings.TrimSuffix(file, path.Ext(file))),
					Version: version, Variant: c.label, Folder: SafeFolderName(base), Parts: append([]string{"scs"}, c.files...), Unsure: true})
			}
			return out
		}
		_, kids := contentRoot(files)
		if mf := shallowest(files, "manifest.sii", 0); mf != "" || kids["def"].dir {
			// A mod packed as a plain zip works as it is. Other archives
			// would have to be repacked.
			if src.Kind() == "zip" && (mf != "" || children(files, "")["def"]) {
				return []Found{self}
			}
			self.Unsupported = "needs_manual"
			return []Found{self}
		}
		return nil
	}
	p.status = func(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
		if f.Unsupported != "" {
			return StatusUnsupported, "", []Note{note("warn", f.Unsupported)}
		}
		if it := scsMod(inst, f); it != nil {
			if it.Version == "" && f.Parts[0] == "self" {
				// The same file name, so the same version.
				_, _, notes := profileStatus(it, f, nil)
				return StatusInstalled, f.Version, notes
			}
			return profileStatus(it, f, nil)
		}
		var notes []Note
		for _, name := range scsFiles(f) {
			for _, it := range inst {
				if strings.EqualFold(filepath.Base(it.Paths[0]), name) {
					notes = append(notes, profileReplaces(it.Name))
				}
			}
		}
		return StatusNew, "", notes
	}
	p.plan = func(loc Location, inst []Installed, f Found) (install.Plan, error) {
		if err := Ready(loc); err != nil {
			return install.Plan{}, err
		}
		if len(f.Parts) == 0 || f.Unsupported != "" {
			return install.Plan{}, errUnsupported
		}
		// The files of a switched off mod stay in the folder for those.
		dir := loc.ModsDir
		if it := scsMod(inst, f); it != nil {
			dir = filepath.Dir(it.Paths[0])
		}
		var ops []install.Op
		for i, name := range scsFiles(f) {
			op := install.Op{Kind: install.PutSelf, Dst: filepath.Join(dir, name)}
			if f.Parts[0] == "scs" {
				op.Kind, op.Src = install.PutFile, f.Parts[i+1]
			}
			for _, it := range inst {
				if p := it.Paths[0]; strings.EqualFold(filepath.Base(p), name) && profKey(p) != profKey(op.Dst) {
					ops = append(ops, install.Op{Kind: install.Remove, Dst: p}) // never both on and off
				}
			}
			ops = append(ops, op)
		}
		return install.Plan{Ops: ops}, nil
	}
	return p
}

// scsFiles are the names a truck simulator mod's files get in the mod folder.
func scsFiles(f Found) []string {
	if f.Parts[0] == "self" {
		return []string{f.Folder}
	}
	var out []string
	for _, s := range f.Parts[1:] {
		out = append(out, path.Base(s))
	}
	return out
}

// scsMod finds the installed version of a mod. A download that is the mod
// itself keeps its file name, with the version in it.
func scsMod(inst []Installed, f Found) *Installed {
	if f.Parts[0] == "self" {
		return profileMod(inst, strings.ToLower(strings.TrimSuffix(f.Folder, filepath.Ext(f.Folder))))
	}
	return profileMod(inst, f.ModID)
}

// ---------- The Sims 4 ----------

var (
	simsModExts  = map[string]bool{".package": true, ".ts4script": true}
	simsTrayExts = map[string]bool{".trayitem": true, ".blueprint": true, ".bpi": true, ".hhi": true, ".sgi": true,
		".householdbinary": true, ".room": true, ".rmi": true}
)

func simsProfile() *profile {
	p := &profile{appID: 1222670, name: "The Sims 4", tip: "tip_sims", installed: simsInstalled, moves: simsMoves, tracks: simsTracks}
	p.claim = func(src archive.Source, entries []archive.Entry) bool {
		for _, e := range entries {
			ext := strings.ToLower(path.Ext(e.Name))
			if !e.Dir && (simsModExts[ext] || simsTrayExts[ext]) {
				return true
			}
		}
		return false
	}
	p.locate = func(env *Env, g *Generic) Location {
		docs, prefix := docsFolder(env, g)
		if docs == "" {
			return Location{}
		}
		root := simsFolder(filepath.Join(docs, "Electronic Arts"))
		loc := g.userLocation("sims4", root, filepath.Join(root, "Mods"), prefix)
		if !isDir(root) && Ready(loc) == nil {
			// The game creates the folder in the language it runs in.
			loc.WaitStart = true
			loc.Notes = append(loc.Notes, note("warn", "start_once", "game", g.Name()))
		}
		var tray []string
		for ext := range simsTrayExts {
			tray = append(tray, ext)
		}
		g.lists = []modList{
			{dir: loc.ModsDir, disabled: filepath.Join(root, "Mods_disabled"), files: []string{".package", ".ts4script"}},
			{dir: filepath.Join(root, "Tray"), disabled: filepath.Join(root, "Tray_disabled"), files: tray},
		}
		return loc
	}
	p.analyze = func(src archive.Source, entries []archive.Entry) []Found {
		name, version := downloadName(src.Path())
		if n, v := simsVersion(name); version == "" {
			name, version = n, v
		}
		var files []string
		for _, e := range entries {
			if e.Dir || archive.Ignored(e.Name) {
				continue
			}
			ext := strings.ToLower(path.Ext(e.Name))
			if programExts[ext] {
				return nil
			}
			if simsModExts[ext] || simsTrayExts[ext] {
				files = append(files, e.Name)
			}
		}
		if len(files) == 0 {
			return nil
		}
		if src.Kind() == "file" {
			file := filepath.Base(src.Path())
			id, _ := simsVersion(strings.TrimSuffix(file, filepath.Ext(file)))
			return []Found{{Kind: "mod", Name: name, ModID: strings.ToLower(id), Version: version, Folder: file, Parts: []string{"self"}}}
		}
		var out []Found
		list := choices(files, dirOf, path.Base)
		labels := map[string]int{}
		for _, c := range list {
			labels[plainName(c.label)]++
		}
		for _, c := range list {
			folder := SafeFolderName(variantName(name, c.label))
			id, _ := simsVersion(folder) // as simsInstalled does it
			f := Found{Key: c.dir, Kind: "mod", Name: name, ModID: strings.ToLower(id), Version: version,
				Variant: c.label, Folder: folder, Parts: append([]string{"sims"}, c.files...)}
			// "Hair/01.package" and "Dress/01.package" have the same name by
			// chance. Each gets its own folder, so both can be installed.
			if c.shared != "" && (plainName(strings.TrimSuffix(c.shared, path.Ext(c.shared))) != "" || labels[plainName(c.label)] > 1) {
				f.Group = variantGroup(name, c.shared)
			}
			out = append(out, f)
		}
		return out
	}
	p.status = func(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
		main, others := simsMatch(inst, f)
		var notes []Note
		for _, it := range others {
			notes = append(notes, profileReplaces(it.Name))
		}
		if main != nil {
			return profileStatus(main, f, notes)
		}
		return StatusNew, "", notes
	}
	p.plan = simsPlan
	return p
}

// variantGroup joins the alternatives of a download with one another. The
// name before the "/" is the one they share.
func variantGroup(name, shared string) string {
	return strings.ToLower(SafeFolderName(name)) + "/" + shared
}

// isVariantOf reports whether an installed mod is another alternative from
// the download of f, or that download installed by version 0.2.0, which
// mixed the alternatives.
func isVariantOf(it *Installed, f Found) bool {
	name, _, ok := strings.Cut(f.Group, "/")
	return ok && it.ModID != f.ModID && (it.ModID == name || strings.HasPrefix(it.ModID, name+" ("))
}

// simsVersionEnd is a version at the end of a name. With underscores
// ("McCmdCenter_AllModules_2025_8_0") it needs three numbers or a "v", as
// "Hair_01_02" is no version.
var simsVersionEnd = regexp.MustCompile(`(?i)[\s_\-.]+(?:v?(\d+(?:\.\d+){1,3}[a-z]?)|v?(\d+(?:_\d+){2,3}[a-z]?)|v(\d+(?:_\d+){1,3}[a-z]?))$`)

// simsVersion cuts the version off a name.
func simsVersion(s string) (name, version string) {
	m := simsVersionEnd.FindStringSubmatchIndex(s)
	if m == nil || m[0] == 0 {
		return s, ""
	}
	for i := 2; i < len(m); i += 2 {
		if m[i] >= 0 {
			version = strings.ReplaceAll(s[m[i]:m[i+1]], "_", ".")
		}
	}
	return s[:m[0]], version
}

// simsInstalled lists the mods in the Mods folder, one per folder or file.
// Those Any Install has put there it knows by their files. The Tray folder
// is the player's own library of families and houses, so only files that
// came with a mod are taken from it.
func simsInstalled(g *Generic, loc Location, m *install.Manager) []Installed {
	var out []Installed
	for _, on := range []bool{true, false} {
		loose := map[string]int{} // x.package and x.ts4script are one mod
		for _, it := range g.lists[0].read(0, on, m) {
			p := it.Paths[0]
			name := filepath.Base(p)
			if isDir(p) {
				it.files = simsFiles(p)
			} else {
				name = strings.TrimSuffix(name, filepath.Ext(name))
				if i, ok := loose[strings.ToLower(name)]; ok {
					out[i].Paths = append(out[i].Paths, it.Paths...)
					out[i].files = append(out[i].files, it.Paths...)
					continue
				}
				loose[strings.ToLower(name)] = len(out)
				it.files = append(it.files, it.Paths...)
			}
			// Folders of version 0.2.0 have the version in their name.
			id, version := simsVersion(name)
			it.ID = "0:" + onOff(on) + ":" + filepath.Base(p)
			it.ModID = strings.ToLower(id)
			if v := m.Version(it.ModID); v != "" {
				it.Version = v
			} else if it.Version == "" {
				it.Version = version
			}
			out = append(out, it)
		}
	}
	for _, t := range m.Tracked() {
		it := Installed{ID: "t:" + t.ID, ModID: strings.ToLower(t.ID), Name: t.Name, Version: t.Version, Kind: "mod", CanToggle: true}
		mine := map[string]bool{}
		var tray []string
		for _, home := range t.Files {
			p := home
			if !exists(p) {
				p = simsMove(loc, it.ModID, home, false)
			}
			if !exists(p) {
				continue
			}
			it.Enabled = it.Enabled || p == home
			if simsTrayExts[strings.ToLower(filepath.Ext(p))] {
				tray = append(tray, p)
			} else {
				mine[profKey(p)] = true
				it.files = append(it.files, p)
			}
		}
		if len(it.files)+len(tray) == 0 {
			continue // removed or undone
		}
		// A folder with nothing but files of this mod is this mod.
		at := -1
		var rest []Installed
		covered := map[string]bool{}
		for _, x := range out {
			own, all := 0, len(x.files) > 0
			for _, p := range x.files {
				if mine[profKey(p)] {
					own++
				} else {
					all = false
				}
			}
			if own == 0 || !all && x.ModID != it.ModID {
				rest = append(rest, x)
				continue
			}
			for _, p := range x.files {
				covered[profKey(p)] = true
			}
			if at < 0 {
				at = len(rest)
				rest = append(rest, x)
			}
			it.Paths = append(it.Paths, x.Paths...)
		}
		out = rest
		// In a folder it shares with other mods, it has just its files.
		for _, p := range it.files {
			if !covered[profKey(p)] {
				it.Paths = append(it.Paths, p)
			}
		}
		it.Paths = append(it.Paths, tray...)
		it.files = append(it.files, tray...)
		if at < 0 {
			out = append(out, it)
		} else {
			out[at] = it
		}
	}
	// Version 0.2.0 could switch off files of the player's own library.
	// They can be brought back.
	for _, it := range g.lists[1].read(1, false, m) {
		it.ID = "1:off:" + filepath.Base(it.Paths[0])
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// simsFiles lists the mod files in a folder. The game looks five folders deep.
func simsFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if rel, ok := relBelow(dir, p); ok && strings.Count(rel, string(filepath.Separator)) >= 5 {
				return filepath.SkipDir
			}
		} else if simsModExts[strings.ToLower(filepath.Ext(p))] {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// simsMove is where a file of a mod goes when it is switched on or off.
// A file that is there already stays.
func simsMove(loc Location, id, p string, on bool) string {
	// Library files are parked per mod, so nobody takes them for one of
	// the player's.
	for _, pair := range [][2]string{
		{loc.ModsDir, filepath.Join(loc.Root, "Mods_disabled")},
		{filepath.Join(loc.Root, "Tray"), filepath.Join(loc.Root, "AnyInstall-Disabled", SafeFolderName(id), "Tray")},
		{filepath.Join(loc.Root, "Tray"), filepath.Join(loc.Root, "Tray_disabled")},
	} {
		from, to := pair[0], pair[1]
		if on {
			from, to = to, from
		}
		if rel, ok := relBelow(from, p); ok {
			return filepath.Join(to, rel)
		}
	}
	return p
}

func simsMoves(loc Location, it Installed, on bool) [][2]string {
	var moves [][2]string
	for _, p := range it.Paths {
		if to := simsMove(loc, it.ModID, p, on); to != p {
			moves = append(moves, [2]string{p, to})
		}
	}
	return moves
}

func simsTracks(g *Generic, f Found, plan install.Plan) []string {
	loc := Location{Root: filepath.Dir(g.lists[0].dir), ModsDir: g.lists[0].dir}
	var files []string
	for _, op := range plan.Ops {
		if op.Kind != install.Remove {
			files = append(files, simsMove(loc, f.ModID, op.Dst, true))
		}
	}
	return files
}

// simsMatch finds the installed version of a mod, and the mods it would
// replace: another alternative of the same download, or the folder that has
// the same script under another name. Two copies of a script break the game.
func simsMatch(inst []Installed, f Found) (main *Installed, others []*Installed) {
	for i := range inst {
		it := &inst[i]
		if it.ModID == f.ModID && len(it.files) > 0 && (main == nil || it.Enabled && !main.Enabled ||
			it.Enabled == main.Enabled && CompareVersions(it.Version, main.Version) > 0) {
			main = it
		}
	}
	files := map[string]bool{}
	for _, name := range simsNames(f) {
		files[strings.ToLower(name)] = true
	}
	for i := range inst {
		it := &inst[i]
		if it.ModID == f.ModID {
			continue
		}
		for _, p := range it.files {
			name := strings.ToLower(filepath.Base(p))
			if files[name] && (isVariantOf(it, f) || main == nil && f.Group == "" && path.Ext(name) == ".ts4script") {
				others = append(others, it)
				break
			}
		}
	}
	return main, others
}

// simsNames are the names the files of a download get in the game.
func simsNames(f Found) []string {
	if f.Parts[0] == "self" {
		return []string{f.Folder}
	}
	var out []string
	for _, s := range f.Parts[1:] {
		out = append(out, path.Base(s))
	}
	return out
}

func simsPlan(loc Location, inst []Installed, f Found) (install.Plan, error) {
	if err := Ready(loc); err != nil {
		return install.Plan{}, err
	}
	if len(f.Parts) == 0 {
		return install.Plan{}, errUnsupported
	}
	main, others := simsMatch(inst, f)
	// Script mods work at most one folder deep, so every download gets one
	// folder with its files side by side. A single file needs none.
	dir, on := filepath.Join(loc.ModsDir, f.Folder), true
	if f.Parts[0] == "self" {
		dir = loc.ModsDir
	}
	names := simsNames(f)
	switch {
	case main != nil:
		// Updated where it is: its settings (.cfg) lie next to it.
		on = main.Enabled
		if !on {
			dir = simsMove(loc, f.ModID, dir, false)
		}
		if p := main.files[0]; isDir(main.Paths[0]) {
			dir = main.Paths[0]
		} else if !simsTrayExts[strings.ToLower(filepath.Ext(p))] {
			dir = filepath.Dir(p)
		}
	case len(others) > 0 && f.Group == "":
		// Next to the old script, for the same reason.
		old := others[0]
		for _, it := range others {
			if it.Enabled {
				old = it
				break
			}
		}
		on = old.Enabled
		for _, p := range old.files {
			if strings.EqualFold(filepath.Ext(p), ".ts4script") && containsFold(names, filepath.Base(p)) {
				dir = filepath.Dir(p)
				break
			}
		}
	default:
		if it := profileOwner(inst, dir); it != nil && it.ModID != f.ModID {
			dir = freeFolder(dir, "2") // a mod with another name lives there
		}
	}
	var ops []install.Op
	put := map[string]bool{}
	for i, name := range names {
		op := install.Op{Kind: install.PutSelf, Dst: filepath.Join(dir, name)}
		if f.Parts[0] != "self" {
			op.Kind, op.Src = install.PutFile, f.Parts[i+1]
		}
		if simsTrayExts[strings.ToLower(path.Ext(name))] {
			op.Dst = filepath.Join(loc.Root, "Tray", name)
			if !on {
				op.Dst = simsMove(loc, f.ModID, op.Dst, false)
			}
		}
		put[profKey(op.Dst)] = true
		ops = append(ops, op)
	}

	// The old version's files go, or the game would load both. Files of
	// another kind are never touched, they hold the player's settings.
	known := map[string]bool{}
	for _, t := range Manager(loc).Tracked() {
		if main != nil && strings.EqualFold(t.ID, main.ModID) {
			for _, home := range t.Files {
				known[profKey(home)] = true
			}
		}
	}
	var old []install.Op
	for i := range inst {
		it := &inst[i]
		mine := main != nil && it.ModID == main.ModID
		other := false
		for _, o := range others {
			other = other || o == it
		}
		if !mine && !other {
			continue
		}
		gone := map[string]bool{}
		for _, p := range it.files {
			switch {
			case put[profKey(p)]:
			case known[profKey(simsMove(loc, it.ModID, p, true))] && mine, other && f.Group != "",
				containsFold(names, filepath.Base(p)), simsRenamed(it.files, names, filepath.Base(p)):
				gone[profKey(p)] = true
			}
		}
		// A folder that would be left empty goes as a whole.
		if d := it.Paths[0]; d != dir && isDir(d) && onlyFiles(d, gone) {
			old = append(old, install.Op{Kind: install.Remove, Dst: d})
			for _, p := range it.files {
				if _, ok := relBelow(d, p); ok {
					delete(gone, profKey(p))
				}
			}
		}
		for _, p := range it.files {
			if gone[profKey(p)] {
				old = append(old, install.Op{Kind: install.Remove, Dst: p})
			}
		}
	}
	return install.Plan{Ops: append(old, ops...)}, nil
}

// onlyFiles reports whether a folder holds nothing but the given files.
func onlyFiles(dir string, files map[string]bool) bool {
	only := len(files) > 0
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() && !files[profKey(p)] {
			only = false
			return filepath.SkipAll
		}
		return nil
	})
	return only
}

// simsRenamed reports whether old is the earlier version of a new file
// ("CoolMod_v1.package" and "CoolMod_v2.package"). It is only sure if there
// is exactly one of each.
func simsRenamed(have, names []string, old string) bool {
	plain := func(name string) string {
		ext := path.Ext(name)
		return strings.ToLower(simsFileVersion.ReplaceAllString(strings.TrimSuffix(name, ext), "") + ext)
	}
	n, o := 0, 0
	for _, name := range names {
		if plain(name) == plain(old) {
			n++
		}
	}
	for _, p := range have {
		if plain(filepath.Base(p)) == plain(old) {
			o++
		}
	}
	return n == 1 && o == 1
}

var simsFileVersion = regexp.MustCompile(`(?i)[\s_\-.]*(?:v\d+(?:[._]\d+)*|\d+(?:[._]\d+)+)[a-z]?$`)

// simsFolder finds the game's folder below "Documents/Electronic Arts".
// Its name depends on the game's language ("Die Sims 4"), so the one the
// game used last wins.
func simsFolder(ea string) string {
	best, newest := filepath.Join(ea, "The Sims 4"), int64(0)
	ents, _ := os.ReadDir(ea)
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(ea, e.Name())
		for _, f := range []string{"Options.ini", "Resource.cfg", filepath.Join("Mods", "Resource.cfg")} {
			if st, err := os.Stat(filepath.Join(dir, f)); err == nil && st.ModTime().UnixNano() > newest {
				best, newest = dir, st.ModTime().UnixNano()
			}
		}
	}
	return best
}

// ---------- Cyberpunk 2077 ----------

// cpTops are the game folders Cyberpunk 2077 mods put files into. REDmod
// mods (mods/) need the game's own deploy step and are not installed.
var cpTops = []string{"archive", "bin", "engine", "r6", "red4ext", "mods"}

// cpPlain are names that say nothing about a mod. Version 0.2.0 took "mod"
// from archive/pc/mod for the name, so all these mods replaced each other.
var cpPlain = map[string]bool{"mod": true, "mods": true, "archive": true, "archives": true, "pc": true, "bin": true, "x64": true,
	"engine": true, "r6": true, "red4ext": true, "scripts": true, "tweaks": true, "plugins": true, "main": true, "main file": true,
	"files": true, "data": true, "release": true, "install": true, "game": true, "optional": true,
	"cyberpunk": true, "cyberpunk2077": true, "cyberpunk 2077": true, "2k": true, "4k": true, "8k": true}

// cpPaths are spelled in lower case, as in the game, whatever the archive
// says, because Linux tells "R6" and "r6" apart.
var cpPaths = []string{"archive/pc/mod", "archive/pc", "bin/x64/plugins/cyber_engine_tweaks/mods", "bin/x64/plugins", "bin/x64",
	"r6/scripts", "r6/tweaks", "r6/config", "r6/input", "red4ext/plugins", "engine/config", "engine/tools", "r6", "red4ext"}

// cpSplit finds the part of a file's path in a download that is its place
// in the game: "Jacket/4K/archive/pc/mod/a.archive" has the root "Jacket/4K"
// and the place "archive/pc/mod/a.archive".
func cpSplit(file string) (root, place string, ok bool) {
	parts := strings.Split(file, "/")
	for i := 0; i+2 < len(parts); i++ {
		next := strings.ToLower(parts[i+1])
		switch strings.ToLower(parts[i]) {
		case "archive":
			ok = next == "pc"
		case "bin":
			ok = next == "x64"
		case "engine":
			ok = next == "config" || next == "tools"
		case "r6":
			ok = true
		case "red4ext":
			// A folder around the mod may have the same name.
			ok = !containsFold(cpTops, next)
		}
		if ok {
			return strings.Join(parts[:i], "/"), cpCase(strings.Join(parts[i:], "/")), true
		}
	}
	// Files right in red4ext, like RED4ext.dll.
	if n := len(parts); n > 1 && strings.EqualFold(parts[n-2], "red4ext") {
		return strings.Join(parts[:n-2], "/"), cpCase(strings.Join(parts[n-2:], "/")), true
	}
	return "", "", false
}

// cpPlace is where a file of a download goes, below the game folder.
func cpPlace(file string) string {
	if _, place, ok := cpSplit(file); ok {
		return place
	}
	return "archive/pc/mod/" + path.Base(file) // a loose .archive file
}

// cpOwnFiles reports whether the game has files of its own in this place.
// In all other places there are only mods.
func cpOwnFiles(place string) bool {
	l := strings.ToLower(place)
	for _, p := range []string{"archive/pc/mod/", "bin/x64/plugins/", "r6/scripts/", "r6/tweaks/", "r6/input/", "red4ext/"} {
		if strings.HasPrefix(l, p) {
			return false
		}
	}
	return true
}

// cpName finds a name for a mod: the folder around its files, else the name
// of the download, else its first file or folder in the game. It is also
// the mod's id.
func cpName(download string, all, files []string) string {
	wrap := ""
	for {
		ks := children(all, wrap)
		if len(ks) != 1 {
			break
		}
		next := ""
		for name, isDir := range ks {
			if isDir && !containsFold(cpTops, name) {
				next = join(wrap, name)
			}
		}
		if next == "" {
			break
		}
		wrap = next
	}
	if wrap != "" && !cpPlain[strings.ToLower(path.Base(wrap))] {
		return path.Base(wrap)
	}
	if !cpPlain[strings.ToLower(download)] {
		return download
	}
	place := cpPlace(files[0])
	for _, p := range cpPaths {
		if rest, ok := strings.CutPrefix(place, p+"/"); ok {
			first, _, _ := strings.Cut(rest, "/")
			return strings.TrimSuffix(first, path.Ext(first))
		}
	}
	return download
}

// cpREDmod reports whether a download is a REDmod mod.
func cpREDmod(files []string) bool {
	for _, f := range files {
		if !strings.EqualFold(path.Base(f), "info.json") {
			continue
		}
		dir := dirOf(f)
		inMods := strings.EqualFold(path.Base(dirOf(dir)), "mods")
		for name, isDir := range children(files, dir) {
			switch strings.ToLower(name) {
			case "archives", "customsounds":
				if isDir {
					return true
				}
			case "scripts", "tweaks":
				if isDir && inMods {
					return true
				}
			}
		}
	}
	return false
}

func cyberpunkProfile() *profile {
	p := &profile{appID: 1091500, name: "Cyberpunk 2077", tracked: true, tracks: cpTracks}
	p.analyze = func(src archive.Source, entries []archive.Entry) []Found {
		if claimed(src, entries, p.appID) {
			return nil // clearly for another game
		}
		var files, use []string
		script, scriptRoot := false, ""
		for _, e := range entries {
			if e.Dir || archive.Ignored(e.Name) {
				continue
			}
			files = append(files, e.Name)
			if strings.HasSuffix("/"+strings.ToLower(e.Name), "/fomod/moduleconfig.xml") {
				script, scriptRoot = true, dirOf(dirOf(e.Name))
			}
			if _, place, ok := cpSplit(e.Name); ok {
				if programExts[strings.ToLower(path.Ext(e.Name))] && !strings.HasPrefix(place, "engine/tools/") {
					return nil // programs only where redscript keeps its compiler
				}
				use = append(use, e.Name)
			}
		}
		download, version := downloadName(src.Path())
		folderOf := func(f string) string { root, _, _ := cpSplit(f); return root }
		manual := ""
		switch {
		case len(use) > 0:
			// With an installer script (FOMOD), only the script knows
			// which of several folders belong together.
			if script {
				manual = "needs_manual"
			}
			for _, f := range use {
				if folderOf(f) == scriptRoot {
					manual = ""
				}
			}
		case cpREDmod(files):
			manual, use = "needs_manual", files
		default:
			// Loose .archive files belong into archive/pc/mod.
			folderOf = dirOf
			for _, file := range files {
				switch strings.ToLower(path.Ext(file)) {
				case ".archive", ".xl":
					use = append(use, file)
				case ".txt", ".md", ".jpg", ".png", ".pdf":
				default:
					return nil
				}
			}
		}
		if len(use) == 0 {
			return nil
		}
		name := cpName(download, files, use)
		// Only paths no other game has make sure that it is for this one.
		unsure := !p.claim(src, entries)
		found := func(c choice) Found {
			folder := SafeFolderName(variantName(name, c.label))
			f := Found{Key: c.dir, Kind: "mod", Name: name, ModID: strings.ToLower(folder), Version: version,
				Variant: c.label, Folder: folder, Parts: append([]string{"files"}, c.files...), Unsure: unsure}
			if c.shared != "" {
				f.Group = variantGroup(name, c.shared)
			}
			return f
		}
		if manual != "" {
			f := found(choice{})
			f.Unsupported = manual
			return []Found{f}
		}
		var out []Found
		for _, c := range choices(use, folderOf, cpPlace) {
			out = append(out, found(c))
		}
		return out
	}
	p.claim = func(src archive.Source, entries []archive.Entry) bool {
		dirs := map[string]bool{}
		for _, e := range entries {
			if e.Dir {
				dirs[strings.ToLower(e.Name)] = true
			}
		}
		for _, e := range entries {
			l := "/" + strings.ToLower(e.Name)
			switch {
			case strings.Contains(l, "/archive/pc/mod/"), strings.Contains(l, "/r6/"), strings.Contains(l, "/red4ext/"),
				strings.Contains(l, "/bin/x64/plugins/cyber_engine_tweaks"), strings.Contains(l, "/engine/config/platform/pc/"),
				path.Ext(l) == ".archive":
				return true
			case path.Base(l) == "info.json" && dirs[strings.TrimPrefix(path.Join(path.Dir(l), "archives"), "/")]:
				return true // a REDmod mod
			}
		}
		return false
	}
	p.locate = func(env *Env, g *Generic) Location {
		dir := g.app.Dir
		loc := g.baseLocation("cyberpunk", filepath.Join(dir, "archive", "pc", "mod"))
		// Archives put there by hand are listed as well.
		g.lists = []modList{{dir: loc.ModsDir, disabled: filepath.Join(dir, "archive", "pc", "mod_disabled"), files: []string{".archive", ".xl"}}}
		cet := exists(filepath.Join(dir, "bin", "x64", "plugins", "cyber_engine_tweaks.asi"))
		red4 := exists(filepath.Join(dir, "red4ext", "RED4ext.dll"))
		if (cet || red4) && g.lay.proton() {
			loc.Notes = append(loc.Notes, protonOverride("cyberpunk"))
		}
		return loc
	}
	p.status = func(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
		if f.Unsupported != "" {
			return StatusUnsupported, "", []Note{note("warn", f.Unsupported)}
		}
		t := cpMatch(loc, inst, f)
		if len(t.game) == len(t.files) {
			return StatusUnsupported, "", []Note{note("warn", "needs_manual")}
		}
		var notes []Note
		for _, it := range t.others {
			notes = append(notes, profileReplaces(it.Name))
		}
		if len(t.game) > 0 {
			n := note("warn", "replaces_game_files")
			n.Untick = true
			notes = append(notes, n)
		}
		if t.main != nil {
			return profileStatus(t.main, f, notes)
		}
		return StatusNew, "", notes
	}
	p.plan = func(loc Location, inst []Installed, f Found) (install.Plan, error) {
		if len(f.Parts) < 2 || f.Unsupported != "" {
			return install.Plan{}, errUnsupported
		}
		t := cpMatch(loc, inst, f)
		if len(t.game) == len(t.files) {
			return install.Plan{}, errUnsupported
		}
		var ops []install.Op
		put := map[string]bool{}
		for i, home := range t.files {
			op := install.Op{Kind: install.PutFile, Src: f.Parts[i+1], Dst: home}
			if t.game[profKey(home)] {
				// cpTracks sees from the Remove that this is the game's.
				ops = append(ops, install.Op{Kind: install.Remove, Dst: home})
			} else if t.main != nil && !t.main.Enabled {
				op.Dst = disabledPath(loc, f.ModID, home) // it stays off
			}
			put[profKey(op.Dst)] = true
			ops = append(ops, op)
		}
		// An update removes what the old version had and the new one has
		// not, and the copies kept while it was switched off.
		var old []install.Op
		for _, it := range t.old {
			for _, p := range it.Paths {
				if !put[profKey(p)] {
					old = append(old, install.Op{Kind: install.Remove, Dst: p})
				}
			}
		}
		return install.Plan{Ops: append(old, ops...)}, nil
	}
	return p
}

// cpTarget is what a Cyberpunk 2077 download means for the installed mods.
type cpTarget struct {
	files []string        // the place of every file, in the order of the download
	game  map[string]bool // those of them that would replace a file of the game itself
	main  *Installed      // the installed version of the mod
	// old are the mods that go completely: main, and another alternative
	// of the same download.
	old []*Installed
	// others are different mods that would be replaced or lose files.
	others []*Installed
}

func cpMatch(loc Location, inst []Installed, f Found) cpTarget {
	t := cpTarget{game: map[string]bool{}}
	want := map[string]bool{}
	for _, file := range f.Parts[1:] {
		home := filepath.Join(loc.GameDir, filepath.FromSlash(cpPlace(file)))
		t.files = append(t.files, home)
		want[profKey(home)] = true
	}
	owned := map[string]bool{}
	for i := range inst {
		it := &inst[i]
		shares := false
		for _, p := range it.Paths {
			home := profKey(cpHome(loc.GameDir, it.ModID, p))
			owned[home] = true
			shares = shares || want[home]
		}
		tracked := strings.HasPrefix(it.ID, "t:")
		switch {
		case tracked && it.ModID == f.ModID:
			t.main = it
			t.old = append(t.old, it)
		case tracked && shares && cpPlain[it.ModID] && t.main == nil:
			// Installed by version 0.2.0 as "mod".
			t.main = it
			t.old = append(t.old, it)
		case tracked && shares && isVariantOf(it, f):
			t.old = append(t.old, it)
			t.others = append(t.others, it)
		case shares && it.Enabled:
			t.others = append(t.others, it)
		}
	}
	for i, home := range t.files {
		if !owned[profKey(home)] && cpOwnFiles(cpPlace(f.Parts[i+1])) && exists(home) {
			t.game[profKey(home)] = true
		}
	}
	return t
}

// cpHome is the place of a file while its mod is switched on, see
// disabledPath.
func cpHome(gameDir, id, p string) string {
	if rel, ok := relBelow(filepath.Join(gameDir, "AnyInstall-Disabled", SafeFolderName(id)), p); ok {
		return filepath.Join(gameDir, rel)
	}
	return p
}

// cpTracks leaves out the files that replaced one of the game's own. They
// stay when the mod is switched off or removed: without them the game would
// miss a file, and the original from the backup may be older than the game.
func cpTracks(g *Generic, f Found, plan install.Plan) []string {
	game := map[string]bool{}
	var files []string
	for _, op := range plan.Ops {
		if op.Kind == install.Remove {
			game[op.Dst] = true
		} else if !game[op.Dst] {
			files = append(files, cpHome(g.app.Dir, f.ModID, op.Dst))
		}
	}
	return files
}

// ---------- Kenshi ----------

// kenshiProfile corrects the folder name: the game finds a mod only if its
// folder is named like the .mod file in it.
func kenshiProfile() *profile {
	p := &profile{appID: 233860, name: "Kenshi"}
	p.locate = func(env *Env, g *Generic) Location {
		if g.lay.system != SysModsDir {
			return Location{}
		}
		loc := g.baseLocation(SysModsDir, g.lay.modsDir)
		g.lists = []modList{{dir: g.lay.modsDir, disabled: g.lay.disabled, describe: kenshiDescribe}}
		loc.Notes = append(loc.Notes, note("info", "hint_pick"))
		return loc
	}
	p.analyze = func(src archive.Source, entries []archive.Entry) []Found {
		// Any other game with a Mods folder would see the same.
		out := (&Generic{appID: p.appID}).Analyze(src, entries)
		var mods []string
		for _, e := range entries {
			if !e.Dir && !archive.Ignored(e.Name) && strings.EqualFold(path.Ext(e.Name), ".mod") {
				mods = append(mods, e.Name)
			}
		}
		out = slices.DeleteFunc(out, func(f Found) bool {
			// DLLs are for a plugin loader, which takes them from mod folders.
			return len(f.Parts) == 0 || f.Parts[0] != typeFolder && (f.Parts[0] != typeDLL || len(mods) != 1)
		})
		if len(mods) != 1 || len(out) != 1 {
			return out // nothing to go by
		}
		f := &out[0]
		f.Name = strings.TrimSuffix(path.Base(mods[0]), path.Ext(mods[0]))
		f.Key, f.Folder, f.ModID, f.Parts = dirOf(mods[0]), f.Name, strings.ToLower(f.Name), []string{typeFolder}
		return out
	}
	p.plan = func(loc Location, inst []Installed, f Found) (install.Plan, error) {
		if len(f.Parts) == 0 || f.Unsupported != "" {
			return install.Plan{}, errUnsupported
		}
		op := install.Op{Kind: install.ReplaceDir, Src: f.Key, Dst: filepath.Join(loc.ModsDir, f.Folder)}
		var ops []install.Op
		if it := profileMod(inst, f.ModID); it != nil {
			op.Dst = filepath.Join(filepath.Dir(it.Paths[0]), f.Folder)
			if it.Paths[0] != op.Dst {
				// Installed by version 0.2.0 under a name the game does not find.
				ops = append(ops, install.Op{Kind: install.Remove, Dst: it.Paths[0]})
			}
		}
		return install.Plan{Ops: append(ops, op)}, nil
	}
	return p
}

// kenshiDescribe identifies a mod folder by the .mod file in it.
func kenshiDescribe(p string, isDir bool) (entryInfo, bool) {
	info := entryInfo{name: filepath.Base(p)}
	if !isDir {
		return info, true
	}
	ents, _ := os.ReadDir(p)
	for _, e := range ents {
		if ext := filepath.Ext(e.Name()); strings.EqualFold(ext, ".mod") && !e.IsDir() {
			if info.id != "" {
				return entryInfo{name: info.name}, true
			}
			info.id = strings.TrimSuffix(e.Name(), ext)
		}
	}
	return info, true
}

// cpCase spells the known game folders of a path in lower case.
func cpCase(rel string) string {
	l := strings.ToLower(rel)
	for _, p := range cpPaths {
		if strings.HasPrefix(l, p+"/") {
			return p + rel[len(p):]
		}
	}
	return rel
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
