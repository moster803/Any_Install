package games

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/sys"
)

// Minecraft is Minecraft: Java Edition with the official launcher. It is
// not a Steam game; its files live in .minecraft. Mods are jar files in
// .minecraft/mods and need a mod loader (Fabric, Quilt, Forge or
// NeoForge) that matches the Minecraft version.
//
// The user can also choose the game folder of another launcher (Prism
// Launcher, MultiMC, CurseForge ...). Mods go in the same way there, but
// that launcher takes care of the mod loader.
type Minecraft struct{}

func (*Minecraft) ID() string          { return "minecraft" }
func (*Minecraft) Name() string        { return "Minecraft Java" }
func (*Minecraft) AppID() int          { return 0 }
func (*Minecraft) Processes() []string { return nil }

// ProcessQuery describes a running Minecraft. The game is a Java process,
// so its program name says nothing; the command line has to tell it from
// other Java programs. The official launcher passes the game folder, all
// launchers name the class that starts the game. The launchers themselves
// are either no Java programs or show neither.
func (*Minecraft) ProcessQuery(loc Location) sys.Query {
	q := sys.Query{Args: []string{
		// plain Minecraft; Forge and OptiFine up to 1.12.2
		"net.minecraft.client.", "net.minecraft.launchwrapper.",
		// Fabric and Quilt
		".knot.knotclient",
		// Forge and NeoForge
		"cpw.mods.modlauncher.", "cpw.mods.bootstraplauncher.", "net.minecraftforge.bootstrap.", "net.neoforged.fml.startup.client",
		// Prism Launcher, MultiMC and PolyMC start the game through these
		"org.prismlauncher.entrypoint", "org.multimc.entrypoint", "org.polymc.entrypoint",
	}}
	if loc.Root != "" {
		q.Args = append(q.Args, loc.Root)
		if s := filepath.ToSlash(loc.Root); s != loc.Root {
			q.Args = append(q.Args, s)
		}
	}
	return q
}

// Profile is an installed Minecraft version in .minecraft/versions.
type Profile struct {
	ID     string `json:"id"`
	Loader string `json:"loader"` // "" for plain Minecraft
	MC     string `json:"mc"`
}

func minecraftDefault() []string {
	if d := os.Getenv("ANYINSTALL_MINECRAFT"); d != "" {
		return []string{d}
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(os.Getenv("APPDATA"), ".minecraft")}
	}
	return []string{
		filepath.Join(home, ".minecraft"),
		filepath.Join(home, ".var", "app", "com.mojang.Minecraft", ".minecraft"),
	}
}

func (g *Minecraft) Locate(env *Env) Location {
	dir, via := "", ""
	if p := env.Custom[g.ID()]; p != "" && isDir(p) {
		if dir = gameFolder(p); dir == "" {
			return Location{} // mods would end up where no Minecraft reads them
		}
		via = "custom"
	} else {
		for _, d := range minecraftDefault() {
			if isDir(d) {
				dir, via = d, "default"
				break
			}
		}
	}
	if dir == "" {
		return Location{}
	}
	loc := Location{
		Found:   true,
		Root:    dir,
		ModsDir: filepath.Join(dir, "mods"),
		Via:     via,
		GameDir: dir,
		Backup:  filepath.Join(dir, "AnyInstall-Backup"),
		Allowed: []string{dir},
	}
	loaders := map[string]bool{}
	for _, p := range Profiles(dir) {
		// The same Fabric in two versions is one line for the user.
		if key := p.Loader + "|" + p.MC; p.Loader != "" && !loaders[key] {
			loaders[key] = true
			loc.Notes = append(loc.Notes, note("info", "mc_loader_found", "loader", p.Loader, "mc", p.MC, "profile", p.ID))
		}
	}
	if otherLauncher(loc) {
		loc.Notes = append(loc.Notes, note("info", "mc_other_launcher"))
	} else if len(loaders) == 0 {
		loc.Notes = append(loc.Notes, note("warn", "mc_no_loader"))
	}
	return loc
}

// gameFolder finds the Minecraft game folder that belongs to a folder the
// user picked: the folder itself, the one around its "mods" folder, or the
// one inside a Prism Launcher or MultiMC instance. It is "" if there is no
// sign of Minecraft.
func gameFolder(p string) string {
	if strings.EqualFold(filepath.Base(p), "mods") {
		p = filepath.Dir(p)
	}
	for _, d := range []string{p, filepath.Join(p, ".minecraft"), filepath.Join(p, "minecraft")} {
		if isDir(d) && isGameFolder(d) {
			return d
		}
	}
	return ""
}

func isGameFolder(dir string) bool {
	// The name is enough for the official folder and an instance file for
	// other launchers: both may still be empty before the first start.
	if strings.EqualFold(filepath.Base(dir), ".minecraft") || instanceFile(dir) != "" {
		return true
	}
	return isLauncherFolder(dir) || exists(filepath.Join(dir, "options.txt"))
}

// isLauncherFolder reports whether the official launcher uses the folder.
func isLauncherFolder(dir string) bool {
	for _, n := range append([]string{"versions"}, launcherProfileFiles...) {
		if exists(filepath.Join(dir, n)) {
			return true
		}
	}
	return false
}

// instanceFile returns the file in which another launcher describes an
// instance: Prism Launcher and MultiMC keep it next to the game folder,
// the CurseForge app inside it.
func instanceFile(dir string) string {
	switch strings.ToLower(filepath.Base(dir)) {
	case ".minecraft", "minecraft":
		if p := filepath.Join(filepath.Dir(dir), "mmc-pack.json"); exists(p) {
			return p
		}
	}
	if p := filepath.Join(dir, "minecraftinstance.json"); exists(p) {
		return p
	}
	return ""
}

// otherLauncher reports whether the user chose a game folder that is not
// managed by the official launcher. Mod loaders are set up in the other
// launcher then.
func otherLauncher(loc Location) bool {
	if loc.Via != "custom" {
		return false
	}
	official := isLauncherFolder(loc.Root) || strings.EqualFold(filepath.Base(loc.Root), ".minecraft")
	return instanceFile(loc.Root) != "" || !official
}

// instanceProfile reads the Minecraft version and the mod loader of an
// instance of another launcher.
func instanceProfile(dir string) (Profile, bool) {
	b, err := os.ReadFile(instanceFile(dir))
	if err != nil {
		return Profile{}, false
	}
	var j struct {
		// Prism Launcher and MultiMC
		Components []struct {
			UID     string `json:"uid"`
			Version string `json:"version"`
		} `json:"components"`
		// CurseForge
		GameVersion   string `json:"gameVersion"`
		BaseModLoader struct {
			Name string `json:"name"` // for example "neoforge-21.1.200"
		} `json:"baseModLoader"`
	}
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &j) != nil {
		return Profile{}, false
	}
	p := Profile{ID: filepath.Base(dir), MC: j.GameVersion}
	p.Loader, _, _ = strings.Cut(strings.ToLower(j.BaseModLoader.Name), "-")
	for _, c := range j.Components {
		switch c.UID {
		case "net.minecraft":
			p.MC = c.Version
		case "net.fabricmc.fabric-loader":
			p.Loader = "fabric"
		case "org.quiltmc.quilt-loader":
			p.Loader = "quilt"
		case "net.neoforged":
			p.Loader = "neoforge"
		case "net.minecraftforge":
			p.Loader = "forge"
		}
	}
	return p, p.MC != ""
}

// Profiles lists the installed Minecraft versions and mod loaders.
func Profiles(mcDir string) []Profile {
	if p, ok := instanceProfile(mcDir); ok {
		return []Profile{p}
	}
	ents, err := os.ReadDir(filepath.Join(mcDir, "versions"))
	if err != nil {
		return nil
	}
	var out []Profile
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(mcDir, "versions", e.Name(), e.Name()+".json"))
		if err != nil {
			continue
		}
		var j struct {
			ID           string `json:"id"`
			InheritsFrom string `json:"inheritsFrom"`
		}
		if json.Unmarshal(b, &j) != nil {
			continue
		}
		if j.ID == "" {
			j.ID = e.Name()
		}
		p := Profile{ID: j.ID, MC: j.InheritsFrom}
		id := strings.ToLower(j.ID)
		switch {
		case strings.Contains(id, "neoforge"):
			p.Loader = "neoforge"
		case strings.Contains(id, "forge"):
			p.Loader = "forge"
		case strings.HasPrefix(id, "fabric-loader"):
			p.Loader = "fabric"
		case strings.HasPrefix(id, "quilt-loader"):
			p.Loader = "quilt"
		}
		if p.MC == "" {
			p.MC = j.ID
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return CompareVersions(out[i].MC, out[j].MC) > 0 })
	return out
}

// loaderFits reports whether mods for loader `need` run on a profile.
func loaderFits(need, have string) bool {
	return need == have || (need == "fabric" && have == "quilt")
}

// fitting looks for the way a mod runs on the installed profiles. ok tells
// whether one of its loaders is set up for a Minecraft version it supports.
// If not, req is the loader to talk about: one that is set up (have lists
// its Minecraft versions) or else the mod's first one.
func fitting(profiles []Profile, reqs []LoaderReq) (req LoaderReq, have []string, ok bool) {
	for i, r := range reqs {
		var mcs []string
		for _, p := range profiles {
			if !loaderFits(r.Loader, p.Loader) {
				continue
			}
			if ok, _ := MatchMC(r.MC, p.MC); ok {
				return r, nil, true
			}
			if !slices.Contains(mcs, p.MC) {
				mcs = append(mcs, p.MC)
			}
		}
		if i == 0 || (len(have) == 0 && len(mcs) > 0) {
			req, have = r, mcs
		}
	}
	return req, have, false
}

// compatNotes checks a mod against the installed profiles. other is set
// for game folders of other launchers.
func compatNotes(profiles []Profile, reqs []LoaderReq, other bool) []Note {
	if len(reqs) == 0 || (other && len(profiles) == 0) {
		return nil // nothing is known about the mod or the launcher
	}
	req, have, ok := fitting(profiles, reqs)
	if ok {
		return nil
	}
	need := DescribeMC(req.MC)
	if len(have) > 0 {
		return []Note{note("error", "mc_wrong_version", "loader", req.Loader, "need", need, "have", strings.Join(have, ", "))}
	}
	code := "mc_needs_loader"
	switch {
	case other:
		code = "mc_needs_loader_launcher"
	case req.Loader != "fabric" && need == "":
		code = "mc_needs_loader_manual_any"
	case req.Loader != "fabric":
		// Only Fabric can be set up here.
		code = "mc_needs_loader_manual"
	}
	return []Note{note("error", code, "loader", req.Loader, "mc", need)}
}

// commonVersion returns the Minecraft version (of an installed Fabric or
// Quilt) that most of the mods run on, the newest if there are several.
// all is false if it does not suit every mod: Fabric refuses to start then.
func commonVersion(profiles []Profile, mods [][]LoaderReq) (mc string, all bool) {
	most := 0
	for _, p := range profiles { // newest first
		if p.Loader != "fabric" && p.Loader != "quilt" {
			continue
		}
		n := 0
		for _, reqs := range mods {
			if _, _, ok := fitting([]Profile{p}, reqs); ok {
				n++
			}
		}
		if n > most {
			mc, most = p.MC, n
		}
	}
	return mc, most == len(mods)
}

// fabricMods returns the requirements of all switched on mods that run on
// an installed Fabric or Quilt, except for the mod with the id skip.
func fabricMods(profiles []Profile, inst []Installed, skip string) [][]LoaderReq {
	var out [][]LoaderReq
	for _, it := range inst {
		if it.Kind == "jar" && it.Enabled && !strings.EqualFold(it.ModID, skip) && onFabric(profiles, it.reqs()) {
			out = append(out, it.reqs())
		}
	}
	return out
}

func onFabric(profiles []Profile, reqs []LoaderReq) bool {
	r, _, ok := fitting(profiles, reqs)
	return ok && (r.Loader == "fabric" || r.Loader == "quilt")
}

func (g *Minecraft) Analyze(src archive.Source, entries []archive.Entry) []Found {
	base := filepath.Base(src.Path())
	switch src.Kind() {
	case "jar":
		files, _ := src.ReadFiles(jarMetaFiles, 4<<20)
		if m, ok := ParseJarFiles(files); ok {
			return []Found{jarFound("", base, m)}
		}
		return nil
	case "mrpack":
		return []Found{{Kind: "modpack", Name: fileBase(src.Path()), ModID: strings.ToLower(base), Unsupported: "mc_modpack"}}
	}

	bb := byBase(entries)
	if len(bb["modrinth.index.json"]) > 0 {
		return []Found{{Kind: "modpack", Name: fileBase(src.Path()), ModID: strings.ToLower(base), Unsupported: "mc_modpack"}}
	}
	for _, m := range bb["manifest.json"] {
		if strings.Count(m, "/") > 1 {
			continue
		}
		files, _ := src.ReadFiles([]string{m}, 1<<20)
		if strings.Contains(string(files[m]), "minecraftModpack") {
			return []Found{{Kind: "modpack", Name: fileBase(src.Path()), ModID: strings.ToLower(base), Unsupported: "mc_modpack"}}
		}
	}

	// Jars packed inside a zip/7z/rar.
	var jars []string
	for _, e := range entries {
		if !e.Dir && strings.EqualFold(path.Ext(e.Name), ".jar") && e.Size < 64<<20 {
			jars = append(jars, e.Name)
		}
	}
	if len(jars) > 0 {
		data, _ := src.ReadFiles(jars, 64<<20)
		var out []Found
		for _, j := range jars {
			if m, ok := ParseJarBytes(data[j]); ok {
				out = append(out, jarFound(j, path.Base(j), m))
			}
		}
		if len(out) > 0 {
			keepApart(out)
			return out
		}
	}

	return findPacks(src, entries, bb["pack.mcmeta"])
}

func jarFound(key, file string, m JarMeta) Found {
	return Found{
		Key: key, Kind: "jar", Name: m.Name, ModID: m.ID, Version: m.Version,
		Loader: m.Loader, MCVersion: m.MC, Deps: m.Deps, Also: m.Also, Folder: file,
	}
}

// keepApart tells the jars of one download apart. Several jars of the same
// mod (one for each Minecraft version or loader) are alternatives and get
// their path as the label; different mods never share a file name.
func keepApart(jars []Found) {
	count := map[string]int{}
	for _, f := range jars {
		count[strings.ToLower(f.ModID)]++
	}
	owner := map[string]string{} // file name -> mod id
	for i := range jars {
		f := &jars[i]
		id := strings.ToLower(f.ModID)
		if count[id] > 1 {
			f.Variant = f.Key
		}
		for o := owner[strings.ToLower(f.Folder)]; o != "" && o != id; o = owner[strings.ToLower(f.Folder)] {
			f.Folder = SafeFolderName(id) + "-" + f.Folder
		}
		owner[strings.ToLower(f.Folder)] = id
	}
}

// findPacks finds resource packs, data packs and shader packs. A download
// is one pack itself or holds one or more in its top folders.
func findPacks(src archive.Source, entries []archive.Entry, metas []string) []Found {
	whole := src.Kind() == "zip"
	base := filepath.Base(src.Path())
	folders := map[string]bool{} // lower-case paths of all folders
	for _, e := range entries {
		if e.Dir {
			folders[strings.ToLower(e.Name)] = true
		}
	}
	has := func(root, sub string) bool {
		return folders[strings.ToLower(path.Join(root, sub))]
	}

	var roots []string
	for _, m := range metas {
		if root := dirOf(m); root == "" {
			roots = []string{""} // everything below belongs to this pack
			break
		} else if !strings.Contains(root, "/") {
			roots = append(roots, root)
		}
	}
	var out []Found
	for _, root := range roots {
		if !has(root, "data") || has(root, "assets") {
			out = append(out, packFound("resourcepack", src, root, whole && root == ""))
			continue
		}
		f := Found{Key: root, Kind: "datapack", Name: fileBase(src.Path()), ModID: strings.ToLower(base), Unsupported: "mc_datapack"}
		if len(roots) > 1 {
			f.Name, f.ModID = root, strings.ToLower(root)
		}
		out = append(out, f)
	}
	if len(out) > 0 {
		return out
	}

	for _, e := range entries {
		if !e.Dir || !strings.EqualFold(path.Base(e.Name), "shaders") || strings.Count(e.Name, "/") > 1 || !hasShaders(entries, e.Name) {
			continue
		}
		root := dirOf(e.Name)
		if root == "" {
			return []Found{packFound("shaderpack", src, root, whole)}
		}
		out = append(out, packFound("shaderpack", src, root, false))
	}
	return out
}

// hasShaders reports whether a folder holds shaders for OptiFine or Iris.
// Many other downloads have a folder "shaders" too (ReShade presets, source
// code), but not with these files.
func hasShaders(entries []archive.Entry, dir string) bool {
	for _, e := range entries {
		if e.Dir || !under(e.Name, dir) {
			continue
		}
		switch strings.ToLower(path.Ext(e.Name)) {
		case ".vsh", ".fsh", ".gsh", ".csh":
			return true
		}
		if strings.EqualFold(e.Base(), "shaders.properties") {
			return true
		}
	}
	return false
}

func packFound(kind string, src archive.Source, root string, whole bool) Found {
	f := Found{Key: root, Kind: kind}
	if whole {
		f.Folder = filepath.Base(src.Path())
		f.Parts = []string{"self"}
		f.Name = fileBase(src.Path())
	} else {
		name := path.Base(root)
		if root == "" {
			name = fileBase(src.Path())
		}
		f.Folder = SafeFolderName(name)
		f.Name = name
	}
	f.ModID = strings.ToLower(f.Folder)
	return f
}

var jarCache sync.Map // path|size|mtime -> JarMeta

func readJarCached(p string) (JarMeta, bool) {
	st, err := os.Stat(p)
	if err != nil {
		return JarMeta{}, false
	}
	key := fmt.Sprintf("%s|%d|%d", p, st.Size(), st.ModTime().UnixNano())
	if v, ok := jarCache.Load(key); ok {
		m := v.(JarMeta)
		return m, m.ID != ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return JarMeta{}, false
	}
	m, _ := ParseJarBytes(b)
	jarCache.Store(key, m)
	return m, m.ID != ""
}

func (g *Minecraft) Installed(loc Location, _ *install.Manager) []Installed {
	var out []Installed
	profiles, other := Profiles(loc.Root), otherLauncher(loc)
	ids := map[string]bool{}
	if ents, err := os.ReadDir(loc.ModsDir); err == nil {
		for _, e := range ents {
			name := e.Name()
			lower := strings.ToLower(name)
			enabled := strings.HasSuffix(lower, ".jar")
			if e.IsDir() || (!enabled && !strings.HasSuffix(lower, ".jar.disabled")) {
				continue
			}
			full := filepath.Join(loc.ModsDir, name)
			file := trimDisabled(name)
			it := Installed{
				ID: "mod:" + strings.ToLower(file), Kind: "jar", Name: strings.TrimSuffix(file, ".jar"),
				ModID: strings.ToLower(file), Enabled: enabled, CanToggle: true, Paths: []string{full},
			}
			if ids[it.ID] {
				// The same file exists switched on as well.
				it.ID = "mod:" + lower
			}
			ids[it.ID] = true
			if m, ok := readJarCached(full); ok {
				it.Name, it.ModID, it.Version, it.Loader, it.MCVersion = m.Name, m.ID, m.Version, m.Loader, m.MC
				it.MCLabel, it.Also, it.deps = DescribeMC(m.MC), m.Also, m.Deps
				if enabled {
					it.Notes = compatNotes(profiles, it.reqs(), other)
					// Fabric refuses to start with a mod for another version.
					if len(it.Notes) > 0 && it.Notes[0].Code == "mc_wrong_version" &&
						(it.Notes[0].Params["loader"] == "fabric" || it.Notes[0].Params["loader"] == "quilt") {
						it.Notes = append(it.Notes, note("error", "mc_blocks_start"))
					}
				}
			}
			out = append(out, it)
		}
	}
	if !hasFabricAPI(out) {
		for i, it := range out {
			if it.Enabled && needsFabricAPI(profiles, it.reqs()) {
				out[i].Notes = append(it.Notes, note("warn", "mc_no_fabric_api"))
			}
		}
	}
	// Each mod fits an installed Fabric, but not all fit the same one.
	if mc, all := commonVersion(profiles, fabricMods(profiles, out, "")); !all {
		for i, it := range out {
			if it.Enabled && onFabric(profiles, it.reqs()) && !fitsFabric(profiles, it.reqs(), mc) {
				out[i].Notes = append(it.Notes, note("warn", "mc_mixed_versions", "mc", mc))
			}
		}
	}
	for _, d := range []struct{ kind, dir, prefix string }{
		{"resourcepack", "resourcepacks", "rp:"},
		{"shaderpack", "shaderpacks", "sp:"},
	} {
		ents, err := os.ReadDir(filepath.Join(loc.Root, d.dir))
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() && !strings.EqualFold(filepath.Ext(e.Name()), ".zip") {
				continue
			}
			out = append(out, Installed{
				ID: d.prefix + strings.ToLower(e.Name()), ModID: strings.ToLower(e.Name()), Kind: d.kind,
				Name: strings.TrimSuffix(e.Name(), ".zip"), Enabled: true,
				Paths: []string{filepath.Join(loc.Root, d.dir, e.Name())},
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func (g *Minecraft) Status(loc Location, inst []Installed, f Found, _ *install.Manager) (string, string, []Note) {
	switch f.Kind {
	case "modpack", "datapack":
		return StatusUnsupported, "", []Note{note("warn", f.Unsupported)}
	case "resourcepack", "shaderpack":
		for _, it := range inst {
			if it.Kind == f.Kind && strings.EqualFold(it.ModID, f.ModID) {
				return StatusInstalled, "", nil
			}
		}
		var notes []Note
		if f.Kind == "shaderpack" {
			notes = append(notes, note("info", "mc_needs_iris"))
		}
		return StatusNew, "", notes
	}
	profiles := Profiles(loc.Root)
	notes := compatNotes(profiles, f.reqs(), otherLauncher(loc))
	req, _, fits := fitting(profiles, f.reqs())
	old, dst := jarTarget(loc, inst, f)
	if req.Loader == "fabric" || req.Loader == "quilt" {
		if needsFabricAPI(profiles, f.reqs()) && !hasFabricAPI(inst) {
			notes = append(notes, note("info", "mc_needs_fabric_api"))
		}
		if fits && (old == nil || old.Enabled) {
			mods := fabricMods(profiles, inst, f.ModID)
			mc, _ := commonVersion(profiles, mods)
			_, all := commonVersion(profiles, append(mods, f.reqs()))
			if !all && !fitsFabric(profiles, f.reqs(), mc) {
				notes = append(notes, note("warn", "mc_mixed_versions", "mc", mc))
			}
		}
	}
	for _, it := range inst {
		if it.Kind == "jar" && !strings.EqualFold(it.ModID, f.ModID) && strings.EqualFold(it.Paths[0], dst) {
			n := note("warn", "replaces", "mod", it.Name)
			n.Untick = true
			notes = append(notes, n)
		}
	}
	if old == nil {
		return StatusNew, "", notes
	}
	if !old.Enabled {
		notes = append(notes, note("info", "installed_disabled"))
	}
	if f.Version == "" {
		return StatusInstalled, old.Version, notes // nothing to compare
	}
	return versionStatus(old.Version, f.Version), old.Version, notes
}

// fitsFabric reports whether a mod runs on the installed Fabric or Quilt
// for a Minecraft version.
func fitsFabric(profiles []Profile, reqs []LoaderReq, mc string) bool {
	for _, p := range profiles {
		if p.MC == mc && onFabric([]Profile{p}, reqs) {
			return true
		}
	}
	return false
}

// hasFabricAPI reports whether the Fabric API is there and switched on.
// needsFabricAPI reports whether a mod runs on Fabric or Quilt and asks for
// the mod Fabric API there.
func needsFabricAPI(profiles []Profile, reqs []LoaderReq) bool {
	r, _, _ := fitting(profiles, reqs)
	return (r.Loader == "fabric" || r.Loader == "quilt") &&
		(slices.Contains(r.Deps, "fabric-api") || slices.Contains(r.Deps, "fabric"))
}

func hasFabricAPI(inst []Installed) bool {
	for _, it := range inst {
		if !it.Enabled {
			continue
		}
		switch it.ModID {
		case "fabric-api", "fabric", "quilted_fabric_api":
			return true
		}
	}
	return false
}

// jarTarget returns the installed copy of a mod (the switched on one if
// there are two) and the file the download goes to. An update of a mod
// that is switched off stays switched off.
func jarTarget(loc Location, inst []Installed, f Found) (old *Installed, dst string) {
	for i, it := range inst {
		if it.Kind == "jar" && strings.EqualFold(it.ModID, f.ModID) && (old == nil || it.Enabled) {
			old = &inst[i]
		}
	}
	dst = filepath.Join(loc.ModsDir, f.Folder)
	if old != nil && !old.Enabled {
		dst += jarDisabled
	}
	return old, dst
}

func (g *Minecraft) Plan(loc Location, inst []Installed, f Found) (install.Plan, error) {
	var p install.Plan
	switch f.Kind {
	case "jar":
		_, dst := jarTarget(loc, inst, f)
		// Older versions of the same mod have to go, or Minecraft crashes
		// with "duplicate mod".
		for _, it := range inst {
			if it.Kind == "jar" && strings.EqualFold(it.ModID, f.ModID) && it.Paths[0] != dst {
				p.Ops = append(p.Ops, install.Op{Kind: install.Remove, Dst: it.Paths[0]})
			}
		}
		if f.Key == "" {
			p.Ops = append(p.Ops, install.Op{Kind: install.PutSelf, Dst: dst})
		} else {
			p.Ops = append(p.Ops, install.Op{Kind: install.PutFile, Src: f.Key, Dst: dst})
		}
	case "resourcepack", "shaderpack":
		dst := filepath.Join(loc.Root, f.Kind+"s", f.Folder)
		if len(f.Parts) > 0 && f.Parts[0] == "self" {
			p.Ops = append(p.Ops, install.Op{Kind: install.PutSelf, Dst: dst})
		} else {
			p.Ops = append(p.Ops, install.Op{Kind: install.ReplaceDir, Src: f.Key, Dst: dst})
		}
	default:
		return p, errUnsupported
	}
	return p, nil
}

// jarDisabled is added to the name of a jar that is switched off. Prism
// Launcher and CurseForge do the same.
const jarDisabled = ".disabled"

func trimDisabled(name string) string {
	if strings.HasSuffix(strings.ToLower(name), jarDisabled) {
		return name[:len(name)-len(jarDisabled)]
	}
	return name
}

func (g *Minecraft) SetEnabled(loc Location, it Installed, on bool) error {
	cur := it.Paths[0]
	target := trimDisabled(cur)
	if !on {
		target += jarDisabled
	}
	if on == it.Enabled {
		return nil
	}
	return Manager(loc).MoveAll([][2]string{{cur, target}})
}

// launcherExe finds the official Minecraft Launcher on Windows.
func (g *Minecraft) launcherExe() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	for _, p := range []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Minecraft Launcher", "MinecraftLauncher.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Minecraft Launcher", "MinecraftLauncher.exe"),
		`C:\XboxGames\Minecraft Launcher\Content\Minecraft.exe`,
	} {
		if exists(p) {
			return p
		}
	}
	return ""
}

func (g *Minecraft) CanLaunch(loc Location) bool { return !otherLauncher(loc) && g.launcherExe() != "" }

func (g *Minecraft) Launch(Location) error {
	exe := g.launcherExe()
	if exe == "" {
		return os.ErrNotExist
	}
	return sys.Start(exe)
}

func (g *Minecraft) Tips(loc Location, installed []Found) []Note {
	var tips []Note
	profiles := Profiles(loc.Root)
	for _, f := range installed {
		if needsFabricAPI(profiles, f.reqs()) && !hasFabricAPI(g.Installed(loc, nil)) {
			tips = append(tips, note("warn", "tip_mc_fabric_api"))
			break
		}
	}
	if id := fittingProfile(profiles, installed); id != "" && !otherLauncher(loc) {
		name, ok := launcherProfileName(loc.Root, id)
		code := "tip_mc_profile"
		if !ok {
			code = "tip_mc_no_profile"
		}
		tips = append(tips, note("info", code, "profile", name))
	}
	return append(tips, note("info", "tip_mc_coop"))
}

// fittingProfile returns the installed version that runs most of the mods,
// the newest if there are several.
func fittingProfile(profiles []Profile, mods []Found) string {
	id, most := "", 0
	for _, p := range profiles {
		n := 0
		for _, f := range mods {
			if _, _, ok := fitting([]Profile{p}, f.reqs()); ok && f.Kind == "jar" {
				n++
			}
		}
		if n > most {
			id, most = p.ID, n
		}
	}
	return id
}

// launcherProfileName returns the name the Minecraft Launcher shows for a
// version (for example "fabric-loader-1.21.1"). ok is false if no profile
// uses the version, for example because the player deleted it; the name is
// the version id then.
func launcherProfileName(mcDir, versionID string) (name string, ok bool) {
	ok = true // other launchers write no such file
	for _, f := range launcherProfileFiles {
		b, err := os.ReadFile(filepath.Join(mcDir, f))
		if err != nil {
			continue
		}
		var j struct {
			Profiles map[string]struct {
				Name          string `json:"name"`
				LastVersionID string `json:"lastVersionId"`
			} `json:"profiles"`
		}
		if json.Unmarshal(b, &j) != nil {
			continue
		}
		ok = false
		for _, p := range j.Profiles {
			if p.LastVersionID == versionID {
				if p.Name == "" {
					return versionID, true
				}
				return p.Name, true
			}
		}
	}
	return versionID, ok
}
