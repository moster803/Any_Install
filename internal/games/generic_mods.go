package games

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
)

// What a download for a generic game is. The type is Found.Parts[0], the
// files of the mod follow at the end (see partFiles).
const (
	typeLoader  = "loader"       // BepInEx or MelonLoader itself; Parts[1] = system
	typeThunder = "thunderstore" // Thunderstore package; Parts[1] = system
	typeTree    = "tree"         // mirrors the game folder or the loader's; Parts[1] = system, "" if unclear
	typeDLL     = "dll"          // plugin DLLs; Parts[1] = loader the DLLs reference
	typePak     = "pak"          // Unreal Engine paks
	typeFolder  = "folder"       // a mod folder for a game with a Mods folder; without the files
)

// partFiles returns the files of a mod, named as in the download.
func partFiles(f Found) []string {
	switch {
	case len(f.Parts) > 1 && f.Parts[0] == typePak:
		return f.Parts[1:]
	case len(f.Parts) > 2:
		return f.Parts[2:]
	}
	return nil
}

// StatusHidden marks a download that does not fit the game at all. It is
// listed with the other files that are not mods.
const StatusHidden = "hidden"

// Files that are never part of a mod a generic game can load, so a
// download made only of them is not offered.
var mediaExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".bmp": true, ".webp": true,
	".pdf": true, ".doc": true, ".docx": true, ".odt": true, ".xls": true, ".xlsx": true,
	".ppt": true, ".pptx": true, ".mp3": true, ".mp4": true, ".mkv": true, ".avi": true,
	".mov": true, ".wav": true, ".flac": true, ".txt": true, ".md": true, ".rtf": true,
	".html": true, ".htm": true, ".url": true, ".iso": true, ".apk": true, ".deb": true,
	".rpm": true, ".dmg": true, ".pkg": true, ".appimage": true, ".torrent": true,
}

// windowsPrograms are files Windows runs when they are opened. Downloads
// with them are installers or tools, not mods.
var windowsPrograms = map[string]bool{
	".exe": true, ".msi": true, ".bat": true, ".cmd": true, ".ps1": true, ".vbs": true, ".scr": true, ".com": true,
}

// nexusFile matches the names Nexus Mods gives its downloads:
// "<name>-<mod id>-<version>-<upload time>", e.g. "SkipIntro-123-1-2-1700000000".
var nexusFile = regexp.MustCompile(`^(.+?)-\d+-(\d+(?:-\d+)*[a-z]?)-\d{9,11}$`)

// downloadName returns a readable name and the version of a download.
// A version at the end of the name is shown separately, so it is cut off.
func downloadName(p string) (name, version string) {
	base := fileBase(p)
	if m := nexusFile.FindStringSubmatch(base); m != nil {
		return cutVersion(strings.TrimSpace(m[1])), strings.ReplaceAll(m[2], "-", ".")
	}
	version = VersionFromName(base)
	if version != "" && strings.HasSuffix(base, version) {
		name = strings.TrimRight(strings.TrimSuffix(base, version), " _-.")
		name = strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(name, "v"), "V"), " _-.")
	}
	if name == "" {
		name = base
	}
	return name, version
}

var nameVersion = regexp.MustCompile(`(?i)[\s_\-.]+(?:v?\d+(?:[._]\d+)+[a-z]?|v\d+)$`)

// cutVersion cuts a version off the end of a name, so that the next version
// of a mod gets the same name and id.
func cutVersion(s string) string {
	if m := nameVersion.FindStringIndex(s); m != nil && m[0] > 0 {
		return s[:m[0]]
	}
	return s
}

// Folders that stand for a place in the game folder. They are never taken
// for a wrapper around a mod.
var anchors = map[string]bool{
	"bepinex": true, "melonloader": true, "mods": true, "plugins": true, "userlibs": true,
	"userdata": true, "patchers": true, "config": true, "content": true, "paks": true,
	"~mods": true, "logicmods": true, "binaries": true,
}

func (g *Generic) Analyze(src archive.Source, entries []archive.Entry) []Found {
	if g.prof != nil && g.prof.analyze != nil {
		return g.prof.analyze(src, entries)
	}
	return g.analyzeGeneric(src, entries)
}

// analyzeGeneric describes a download without knowing the game.
func (g *Generic) analyzeGeneric(src archive.Source, entries []archive.Entry) []Found {
	var files []string
	for _, e := range entries {
		if !e.Dir && !archive.Ignored(e.Name) {
			files = append(files, e.Name)
		}
	}
	if len(files) == 0 || claimed(src, entries, g.appID) || refusedFormat(files) {
		return nil
	}
	modish := false
	for _, f := range files {
		ext := strings.ToLower(path.Ext(f))
		if windowsPrograms[ext] {
			// Programs and installers are never copied into a game.
			return nil
		}
		modish = modish || !mediaExts[ext]
	}
	if !modish {
		return nil
	}
	base, version := downloadName(src.Path())
	unsure := func(f Found) Found {
		f.Unsure = true
		if f.ModID == "" {
			f.ModID = strings.ToLower(f.Folder)
		}
		return f
	}

	// Mod loaders.
	for _, f := range files {
		l := strings.ToLower(f)
		for _, marker := range []string{"bepinex/core/bepinex.preloader.dll", "bepinex/core/bepinex.dll", "bepinex/core/bepinex.core.dll"} {
			if l == marker || strings.HasSuffix(l, "/"+marker) {
				root := strings.TrimSuffix(f[:len(f)-len(marker)], "/")
				return []Found{unsure(Found{Key: root, Kind: "loader", Name: "BepInEx", ModID: "bepinex", Version: version,
					Folder: "BepInEx", Parts: loaderParts(SysBepInEx, files, root)})}
			}
		}
		for _, marker := range []string{"melonloader/melonloader.dll", "melonloader/net6/melonloader.dll", "melonloader/net35/melonloader.dll"} {
			if l == marker || strings.HasSuffix(l, "/"+marker) {
				root := strings.TrimSuffix(f[:strings.LastIndex(l, "melonloader/")], "/")
				return []Found{unsure(Found{Key: root, Kind: "loader", Name: "MelonLoader", ModID: "melonloader", Version: version,
					Folder: "MelonLoader", Parts: loaderParts(SysMelon, files, root)})}
			}
		}
		if path.Base(l) == "ue4ss.dll" {
			return []Found{unsure(Found{Kind: "loader", Name: "UE4SS", Folder: "UE4SS", Unsupported: "needs_manual"})}
		}
	}

	// Thunderstore packages describe themselves in manifest.json.
	if mf := shallowest(files, "manifest.json", 1); mf != "" {
		data, _ := src.ReadFiles([]string{mf}, 1<<20)
		var man struct {
			Name    string   `json:"name"`
			Version string   `json:"version_number"`
			Deps    []string `json:"dependencies"`
		}
		if json.Unmarshal(bytes.TrimPrefix(data[mf], []byte("\xef\xbb\xbf")), &man) == nil && man.Name != "" && man.Version != "" {
			root := dirOf(mf)
			system := ""
			for _, d := range man.Deps {
				d = strings.ToLower(d)
				if strings.Contains(d, "melonloader") {
					system = SysMelon
				} else if system == "" && strings.Contains(d, "bepinex") {
					system = SysBepInEx
				}
			}
			if system == "" {
				system = dllFlavor(src, dllsIn(files, ""))
			}
			if system == "" {
				system = SysBepInEx
			}
			// Names on Thunderstore are only unique together with the
			// author, who is only named in the name of the file.
			folder := man.Name
			if author := thunderAuthor(fileBase(src.Path()), man.Name); author != "" {
				folder = author + "-" + man.Name
			}
			return []Found{unsure(Found{Key: root, Kind: "mod", Name: strings.ReplaceAll(man.Name, "_", " "),
				Version: man.Version, Folder: SafeFolderName(folder), Parts: append([]string{typeThunder, system}, files...)})}
		}
	}

	root, kids := contentRoot(files)
	named := func(root string) string {
		if root == "" || g.gameFolder(path.Base(root)) {
			return SafeFolderName(base)
		}
		return SafeFolderName(cutVersion(path.Base(root)))
	}
	folder := named(root)

	// Archives that mirror the game folder ("BepInEx/plugins/...") or the
	// folder of the loader ("plugins/...").
	if system, ok := treeSystem(src, files, root, kids); ok {
		return []Found{unsure(Found{Key: root, Kind: "mod", Name: folder, Version: version, Folder: folder,
			Parts: append([]string{typeTree, system}, files...)})}
	}

	if paks := g.analyzePaks(files, root, base, version); len(paks) > 0 {
		for i := range paks {
			paks[i] = unsure(paks[i])
		}
		return paks
	}

	// A Mods folder inside the download holds the mods themselves.
	if k := kids["mods"]; k.dir {
		modsRoot := join(root, k.name)
		var out []Found
		for _, k := range sortedKids(files, modsRoot) {
			name, key := k.name, join(modsRoot, k.name)
			if k.dir {
				out = append(out, unsure(Found{Key: key, Kind: "mod", Name: name, Version: version, Folder: SafeFolderName(name), Parts: []string{typeFolder}}))
			} else if strings.EqualFold(path.Ext(name), ".dll") {
				stem := strings.TrimSuffix(name, path.Ext(name))
				out = append(out, unsure(Found{Key: key, Kind: "mod", Name: stem, Version: version, Folder: SafeFolderName(stem),
					Parts: []string{typeDLL, dllFlavor(src, []string{key}), key}}))
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	// A mod may consist of nothing but a data folder ("CoolMod/data/...").
	// Its name is the folder around that one.
	for root != "" && contentDirs[strings.ToLower(path.Base(root))] {
		root = dirOf(root)
	}
	folder = named(root)

	// Plugin DLLs.
	if dlls := dllsIn(files, ""); len(dlls) > 0 {
		if dirs := sameDLLs(dlls, root); len(dirs) > 0 {
			// The same DLL several times, for example for Mono and Il2Cpp.
			var out []Found
			for _, d := range dirs {
				key := join(root, d)
				parts := append([]string{typeDLL, dllFlavor(src, dllsIn(files, key))}, filesBelow(files, key)...)
				out = append(out, unsure(Found{Key: key, Kind: "mod", Name: folder, Version: version, Folder: folder,
					Variant: d, HasCode: true, Parts: parts}))
			}
			return out
		}
		f := Found{Key: root, Kind: "mod", Name: folder, Version: version, Folder: folder, HasCode: true,
			Parts: append([]string{typeDLL, dllFlavor(src, dlls)}, files...)}
		if len(dlls) == 1 && len(files) == 1 {
			stem := strings.TrimSuffix(path.Base(dlls[0]), path.Ext(dlls[0]))
			f.Name, f.Folder = stem, SafeFolderName(stem)
		}
		return []Found{unsure(f)}
	}

	// Anything else is a mod folder.
	return []Found{unsure(Found{Key: root, Kind: "mod", Name: folder, Version: version, Folder: folder, Parts: []string{typeFolder}})}
}

// loaderParts lists what a loader download puts into the game folder.
// Thunderstore's own files stay out.
func loaderParts(system string, files []string, root string) []string {
	parts := []string{typeLoader, system}
	for _, f := range filesBelow(files, root) {
		if dirOf(f) != root || !thunderFile(path.Base(f)) {
			parts = append(parts, f)
		}
	}
	return parts
}

// thunderFile reports whether a file at the top of a Thunderstore package
// describes the package.
func thunderFile(name string) bool {
	switch strings.ToLower(name) {
	case "manifest.json", "icon.png", "readme.md", "changelog.md":
		return true
	}
	return false
}

// thunderAuthor takes the author from the name of a Thunderstore download,
// "<author>-<mod>-<version>", or returns "".
func thunderAuthor(file, mod string) string {
	i := strings.Index(file, "-")
	if i <= 0 {
		return ""
	}
	rest, ok := cutPrefixFold(file[i+1:], mod)
	if !ok || rest != "" && !thunderVersion.MatchString(rest) {
		return ""
	}
	return file[:i]
}

var thunderVersion = regexp.MustCompile(`^-\d+\.\d+\.\d+$`)

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// gameFolder reports whether a folder in a download only stands for the
// game's own folder ("Valheim/BepInEx/...").
func (g *Generic) gameFolder(name string) bool {
	return name != "" && (strings.EqualFold(name, g.app.Name) || g.app.Dir != "" && strings.EqualFold(name, filepath.Base(g.app.Dir)))
}

// treeSystem recognises downloads that are to be unpacked into the game
// folder or into BepInEx, and the mod loader they are for. It is "" if the
// download does not tell: then both loaders take it.
func treeSystem(src archive.Source, files []string, root string, kids map[string]kid) (system string, ok bool) {
	if kids["bepinex"].dir {
		return SysBepInEx, true
	}
	dir := func(name string) string { return join(root, kids[name].name) }
	direct := func(name string) bool { return kids[name].dir && hasDLLIn(files, dir(name)) }
	deep := func(name string) []string {
		if !kids[name].dir {
			return nil
		}
		return dllsIn(files, dir(name))
	}
	patchers := append(deep("patchers"), deep("monomod")...)
	plugins := deep("plugins")
	melon := direct("mods") || direct("userlibs")
	if len(patchers) > 0 {
		return SysBepInEx, true
	}
	if len(plugins) == 0 && !melon {
		return "", false
	}
	// What the DLLs say counts more than the names of the folders.
	flavor := dllFlavor(src, append(append(plugins, deep("mods")...), deep("userlibs")...))
	switch {
	case flavor == SysBepInEx:
		return flavor, len(plugins) > 0
	case melon || flavor == SysMelon || kids["userdata"].dir:
		// Older versions of MelonLoader only look for DLLs right in there.
		return SysMelon, melon || direct("plugins")
	case kids["config"].dir:
		return SysBepInEx, true
	}
	return "", direct("plugins")
}

// contentDirs are folders inside a mod. They never name it.
var contentDirs = map[string]bool{
	"data": true, "files": true, "assets": true, "asset": true, "resources": true, "res": true, "media": true, "bin": true,
	"lib": true, "release": true, "source": true, "src": true, "scripts": true, "script": true, "defs": true, "lua": true,
	"xml": true, "gui": true, "ui": true, "gfx": true, "interface": true, "textures": true, "texture": true, "images": true,
	"sounds": true, "sound": true, "audio": true, "music": true, "maps": true, "models": true, "meshes": true, "materials": true,
	"prefabs": true, "shaders": true, "localization": true, "localisation": true, "languages": true, "lang": true, "locale": true,
}

// sameDLLs returns the folders right below root if they all hold DLLs of
// the same names, so that only one of them can be the right one.
func sameDLLs(dlls []string, root string) []string {
	var dirs []string
	names := map[string][]string{} // folder -> its DLLs
	for _, d := range dlls {
		rel := d
		if root != "" {
			rel = strings.TrimPrefix(d, root+"/")
		}
		top, _, nested := strings.Cut(rel, "/")
		if !nested {
			return nil
		}
		if names[top] == nil {
			dirs = append(dirs, top)
		}
		if n := strings.ToLower(path.Base(d)); !slices.Contains(names[top], n) {
			names[top] = append(names[top], n)
		}
	}
	for _, d := range dirs {
		slices.Sort(names[d])
		if len(dirs) < 2 || !slices.Equal(names[d], names[dirs[0]]) {
			return nil
		}
	}
	return dirs
}

// ---------- Unreal Engine paks ----------

// pakDirs are folders of the game itself, and vagueDirs are names that say
// nothing about the mod. A mod is never named after them, or the next mod
// packed the same way would replace it.
var (
	pakDirs   = map[string]bool{"content": true, "paks": true, "~mods": true, "logicmods": true}
	vagueDirs = map[string]bool{"main": true, "main file": true, "main files": true, "mod": true, "mods": true, "pak": true, "file": true,
		"files": true, "data": true, "windows": true, "windowsnoeditor": true, "win64": true, "download": true, "release": true,
		"new folder": true, "neuer ordner": true}
	// addOn recognises folders with something to install in addition, not
	// instead.
	addOn = regexp.MustCompile(`(?i)\b(optional|add-?ons?|extras?|patch|patches|compat\w*|zusatz\w*)\b`)
)

// analyzePaks groups the paks of a download by folder. Several groups are
// alternatives to choose from, unless they come together in one ~mods
// folder or are called add-ons.
func (g *Generic) analyzePaks(files []string, root, base, version string) []Found {
	type group struct {
		dir   string
		files []string
		label string // the folders that tell it from the other groups
	}
	var groups []*group
	byDir := map[string]*group{}
	for _, f := range files {
		if partKind(strings.ToLower(path.Ext(f))) != "pak:" {
			continue
		}
		d := dirOf(f)
		if byDir[d] == nil {
			byDir[d] = &group{dir: d}
			groups = append(groups, byDir[d])
		}
		byDir[d].files = append(byDir[d].files, f)
	}
	groups = slices.DeleteFunc(groups, func(gr *group) bool { return !hasPakFile(gr.files) })
	if len(groups) == 0 {
		return nil
	}

	depth := 0
	if root != "" {
		depth = strings.Count(root, "/") + 1
	}
	name := base
	for _, c := range g.pakPlace(groups[0].dir, 0, depth) {
		if !vagueDirs[strings.ToLower(c)] {
			name = cutVersion(c)
		}
	}
	together := true // all below the same ~mods folder
	twice := false   // a pak is in several groups
	seen := map[string]bool{}
	for _, gr := range groups {
		gr.label = strings.Join(g.pakPlace(gr.dir, depth, -1), " - ")
		together = together && modsFolder(gr.dir) != "" && modsFolder(gr.dir) == modsFolder(groups[0].dir)
		for _, f := range gr.files {
			if k := strings.ToLower(path.Base(f)); strings.HasSuffix(k, ".pak") {
				twice = twice || seen[k]
				seen[k] = true
			}
		}
	}
	// Alternatives have a pak in common, or names that only differ in a
	// number or in the name of their folder ("Low/Sky_Low_P.pak").
	alike := map[string]int{}
	marks := func(gr *group) []string {
		label := plainName(gr.label)
		out := map[string]bool{"label " + label: label != ""}
		for _, f := range gr.files {
			if b := strings.ToLower(path.Base(f)); strings.HasSuffix(b, ".pak") {
				out["file "+b] = true
				b = strings.TrimSuffix(strings.TrimSuffix(b, ".pak"), "_p")
				rest := strings.Replace(plainName(b), label, "", 1)
				out["stem "+rest] = rest != ""
			}
		}
		var list []string
		for k, ok := range out {
			if ok {
				list = append(list, k)
			}
		}
		return list
	}
	for _, gr := range groups {
		for _, k := range marks(gr) {
			alike[k]++
		}
	}
	alternative := func(gr *group) bool {
		return slices.ContainsFunc(marks(gr), func(k string) bool { return alike[k] > 1 })
	}
	used := map[string]bool{}
	unique := func(name, file string) string {
		if name == "" {
			name = strings.TrimSuffix(path.Base(file), path.Ext(file))
		}
		plain := name
		for n := 2; used[strings.ToLower(name)]; n++ {
			name = plain + " " + strconv.Itoa(n)
		}
		used[strings.ToLower(name)] = true
		return name
	}
	var out []Found
	for _, gr := range groups {
		f := Found{Key: gr.dir, Kind: "mod", Name: name, Version: version, Parts: append([]string{typePak}, gr.files...)}
		logic := strings.Contains(strings.ToLower(gr.dir)+"/", "logicmods/")
		if logic {
			f.Unsupported = "needs_manual"
		}
		if len(groups) > 1 {
			switch place := g.pakPlace(gr.dir, depth, -1); {
			case logic:
				f.Variant = unique(gr.label, gr.files[0])
				f.ModID = strings.ToLower(name + " - logicmods - " + f.Variant)
			case together && !twice:
				// Several mods in one download.
				if len(place) > 0 {
					f.Name = place[len(place)-1]
					if vagueDirs[strings.ToLower(f.Name)] {
						f.Name = name + " - " + gr.label
					}
				}
				f.Name = unique(f.Name, "")
			case addOn.MatchString(gr.label):
				f.Name = unique(name+" - "+gr.label, "")
			case len(place) > 0 && !vagueDirs[strings.ToLower(place[len(place)-1])] && !alternative(gr):
				f.Name = unique(place[len(place)-1], "") // a mod of its own
			default:
				f.Variant = unique(gr.label, gr.files[0])
			}
		}
		f.Folder = SafeFolderName(f.Name)
		out = append(out, f)
	}
	return out
}

var notLetters = regexp.MustCompile(`[^\p{L}]+`)

// plainName is a name without numbers, spaces and signs.
func plainName(s string) string { return notLetters.ReplaceAllString(strings.ToLower(s), "") }

// pakPlace returns those folders of a path that are not the game's own, as
// "Phoenix/Content/Paks/~mods" is. from and to select a part of the path.
func (g *Generic) pakPlace(dir string, from, to int) []string {
	if dir == "" {
		return nil
	}
	var out []string
	comps := strings.Split(dir, "/")
	for i, c := range comps {
		if i < from || to >= 0 && i >= to || pakDirs[strings.ToLower(c)] || g.gameFolder(c) {
			continue
		}
		if i+1 < len(comps) && strings.EqualFold(comps[i+1], "content") {
			continue // the project folder
		}
		out = append(out, c)
	}
	return out
}

// modsFolder returns the path up to the ~mods folder, or "".
func modsFolder(dir string) string {
	if i := strings.Index(strings.ToLower(dir)+"/", "~mods/"); i >= 0 {
		return dir[:i+len("~mods")]
	}
	return ""
}

// claimed reports whether a download clearly belongs to one of the games
// with their own handler, so it is not offered for other games.
func claimed(src archive.Source, entries []archive.Entry, self int) bool {
	if k := src.Kind(); k == "jar" || k == "mrpack" {
		return true
	}
	bb := byBase(entries)
	for _, m := range []string{"modinfo.xml", "fabric.mod.json", "quilt.mod.json", "pack.mcmeta"} {
		if len(bb[m]) > 0 {
			return true
		}
	}
	if len((&EldenRing{}).Analyze(src, entries)) > 0 {
		return true
	}
	return profileClaim(src, entries, self) != 0
}

// refusedFormat recognises mods of games that need a real mod manager
// (Bethesda plugins and archives, FOMOD installers, Larian mods), so they
// are not offered for any other game.
func refusedFormat(files []string) bool {
	pak, info := false, false
	for _, f := range files {
		l := strings.ToLower(f)
		switch path.Ext(l) {
		case ".esp", ".esm", ".esl", ".bsa", ".ba2", ".lsx", ".lsf":
			return true
		case ".pak":
			pak = true
		}
		if strings.HasSuffix(l, "fomod/moduleconfig.xml") {
			return true
		}
		// Baldur's Gate 3 mods come as a .pak with an info.json.
		info = info || path.Base(l) == "info.json"
	}
	return pak && info
}

type kid struct {
	name string // as in the archive
	dir  bool
}

// contentRoot skips folders that only wrap the content ("MyMod-v2/...")
// and returns the folder with the content and its children by lower-case
// name. Folders that stand for a place in the game are never skipped.
func contentRoot(files []string) (string, map[string]kid) {
	root := ""
outer:
	for {
		ks := children(files, root)
		if len(ks) == 1 {
			for name, isDir := range ks {
				if isDir && !anchors[strings.ToLower(name)] {
					root = join(root, name)
					continue outer
				}
			}
		}
		out := map[string]kid{}
		for name, isDir := range ks {
			out[strings.ToLower(name)] = kid{name: name, dir: isDir}
		}
		return root, out
	}
}

// children lists the direct children of dir among files, and whether each
// is a folder.
func children(files []string, dir string) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		rel := f
		if dir != "" {
			var ok bool
			if rel, ok = strings.CutPrefix(f, dir+"/"); !ok {
				continue
			}
		}
		if i := strings.Index(rel, "/"); i >= 0 {
			out[rel[:i]] = true
		} else if _, seen := out[rel]; !seen {
			out[rel] = false
		}
	}
	return out
}

// sortedKids is children in a fixed order.
func sortedKids(files []string, dir string) []kid {
	var out []kid
	for name, isDir := range children(files, dir) {
		out = append(out, kid{name: name, dir: isDir})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// filesBelow returns the files inside dir ("" = all).
func filesBelow(files []string, dir string) []string {
	var out []string
	for _, f := range files {
		if under(f, dir) {
			out = append(out, f)
		}
	}
	return out
}

func dllsIn(files []string, dir string) []string {
	var out []string
	for _, f := range files {
		if under(f, dir) && strings.EqualFold(path.Ext(f), ".dll") {
			out = append(out, f)
		}
	}
	return out
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// shallowest returns the least nested file with the given base name, at
// most maxDepth folders deep.
func shallowest(files []string, base string, maxDepth int) string {
	best, depth := "", maxDepth+1
	for _, f := range files {
		if strings.EqualFold(path.Base(f), base) {
			if d := strings.Count(f, "/"); d < depth {
				best, depth = f, d
			}
		}
	}
	return best
}

func hasDLLIn(files []string, dir string) bool {
	for _, f := range files {
		if dirOf(f) == dir && strings.EqualFold(path.Ext(f), ".dll") {
			return true
		}
	}
	return false
}

func hasPakFile(files []string) bool {
	for _, f := range files {
		if strings.EqualFold(path.Ext(f), ".pak") {
			return true
		}
	}
	return false
}

// dllFlavor tells which mod loader the DLLs are made for: the name of the
// loader's assembly is stored in every DLL that uses it.
func dllFlavor(src archive.Source, dlls []string) string {
	if len(dlls) > 4 {
		dlls = dlls[:4]
	}
	data, _ := src.ReadFiles(dlls, 16<<20)
	for _, d := range dlls {
		switch b := data[d]; {
		case bytes.Contains(b, []byte("BepInEx")):
			return SysBepInEx
		case bytes.Contains(b, []byte("MelonLoader")):
			return SysMelon
		}
	}
	return ""
}

// ---------- status and plan ----------

// fits reports whether a download is the kind of mod the game loads.
func fits(system string, f Found) bool {
	if len(f.Parts) == 0 {
		return system == SysUnreal && f.Unsupported != "" // UE4SS
	}
	switch f.Parts[0] {
	case typeTree:
		if f.Parts[1] == "" {
			return system == SysBepInEx || system == SysMelon
		}
		// A Mods folder with DLLs also fits games with their own Mods folder.
		return f.Parts[1] == system || system == SysModsDir && f.Parts[1] == SysMelon && onlyMods(f)
	case typeLoader, typeThunder:
		return len(f.Parts) > 1 && f.Parts[1] == system
	case typeDLL:
		flavor := f.Parts[1]
		switch system {
		case SysBepInEx, SysMelon:
			return flavor == "" || flavor == system
		case SysModsDir:
			return true
		}
	case typePak:
		return system == SysUnreal
	case typeFolder:
		return system == SysModsDir
	}
	return false
}

func (g *Generic) Status(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
	if g.prof != nil && g.prof.status != nil {
		return g.prof.status(loc, inst, f, m)
	}
	return g.genericStatus(loc, inst, f, m)
}

func (g *Generic) genericStatus(loc Location, inst []Installed, f Found, m *install.Manager) (string, string, []Note) {
	if !fits(loc.System, f) {
		return StatusHidden, "", nil
	}
	if f.Unsupported != "" {
		return StatusUnsupported, "", []Note{note("warn", f.Unsupported)}
	}
	if f.Kind == "loader" {
		if loaderInstalled(loc) {
			have := m.Version(f.ModID)
			if have == "" {
				return StatusInstalled, "", nil
			}
			return installedStatus(have, f.Version), have, nil
		}
		return StatusNew, "", nil
	}
	var notes []Note
	if (loc.System == SysBepInEx || loc.System == SysMelon) && !loaderInstalled(loc) {
		notes = append(notes, note("error", "needs_loader", "loader", loaderTitle(loc.System)))
	}
	o := g.outcome(loc, inst, f)
	for _, it := range o.other {
		n := note("warn", "replaces", "mod", it.Name)
		n.Untick = true
		notes = append(notes, n)
	}
	if len(o.current) == 0 {
		return StatusNew, "", notes
	}
	if o.off {
		notes = append(notes, note("info", "installed_disabled"))
	}
	have := ""
	for _, it := range o.current {
		if have == "" {
			have = it.Version
		}
	}
	if have == "" {
		have = m.Version(f.ModID)
	}
	return installedStatus(have, f.Version), have, notes
}

// installedStatus is versionStatus for a mod that is there: a download that
// does not tell its version is not an update for ever.
func installedStatus(have, got string) string {
	if got == "" {
		return StatusInstalled
	}
	return versionStatus(have, got)
}

func loaderTitle(system string) string {
	if system == SysMelon {
		return "MelonLoader"
	}
	return "BepInEx"
}

func loaderInstalled(loc Location) bool {
	switch loc.System {
	case SysBepInEx:
		return isDir(filepath.Join(loc.GameDir, "BepInEx", "core"))
	case SysMelon:
		return isDir(filepath.Join(loc.GameDir, "MelonLoader"))
	}
	return true
}

func (g *Generic) Plan(loc Location, inst []Installed, f Found) (install.Plan, error) {
	if g.prof != nil && g.prof.plan != nil {
		return g.prof.plan(loc, inst, f)
	}
	return g.genericPlan(loc, inst, f)
}

func (g *Generic) genericPlan(loc Location, inst []Installed, f Found) (install.Plan, error) {
	if !fits(loc.System, f) || f.Unsupported != "" || len(f.Parts) == 0 {
		return install.Plan{}, errUnsupported
	}
	if f.Kind == "loader" {
		return install.Plan{Ops: g.loaderOps(loc, f)}, nil
	}
	o := g.outcome(loc, inst, f)
	if o.off {
		// An update of a switched off mod stays switched off.
		for i := range o.ops {
			if !g.shared(o.ops[i].Dst) || o.allShared {
				o.ops[i].Dst = g.parked(f.ModID, o.ops[i].Dst)
			}
		}
	}
	// What the old version had goes first, so no file of it is left behind.
	var ops []install.Op
	for _, p := range g.leftovers(o, f) {
		ops = append(ops, install.Op{Kind: install.Remove, Dst: p})
	}
	return install.Plan{Ops: append(ops, o.ops...)}, nil
}

// outcome is what installing a download would do.
type outcome struct {
	ops []install.Op // as if the mod was switched on
	// loose: the files get between those of other mods, not into a folder
	// of their own.
	loose     bool
	allShared bool            // only settings or libraries, see Generic.shared
	targets   map[string]bool // pathKey of every file that is written
	dlls      []string        // the DLLs among them that belong to the mod
	present   []string        // those of them that are already there, where they are
	folders   []string        // folders that are replaced as a whole
	current   []Installed     // installed copies of the mod
	other     []Installed     // different mods that would be gone
	off       bool            // the mod is installed, but switched off
	files     map[string][]string
}

func (g *Generic) outcome(loc Location, inst []Installed, f Found) outcome {
	o := outcome{ops: g.modOps(loc, f), loose: isLoose(loc.System, f), allShared: true,
		targets: map[string]bool{}, files: map[string][]string{}}
	if !o.loose {
		o.folders = append(o.folders, filepath.Join(loc.ModsDir, f.Folder))
	}
	for _, op := range o.ops {
		if op.Kind == install.ReplaceDir {
			o.folders = append(o.folders, op.Dst)
		}
		for _, p := range opTargets(op, partFiles(f)) {
			o.targets[pathKey(p)] = true
			if !g.shared(p) {
				o.allShared = false
				if strings.EqualFold(filepath.Ext(p), ".dll") {
					o.dlls = append(o.dlls, p)
				}
			}
		}
	}
	if len(o.targets) == 0 {
		o.allShared = false
	}
	if o.loose {
		for _, p := range o.dlls {
			if at := g.parked(f.ModID, p); exists(p) {
				o.present = append(o.present, p)
			} else if exists(at) {
				o.present = append(o.present, at)
			}
		}
	}
	if g.recordsFiles() {
		for _, t := range Manager(loc).Tracked() {
			o.files["t:"+t.ID] = t.Files
		}
	}
	for _, it := range inst {
		switch {
		case g.isCurrent(it, f, o):
			o.current = append(o.current, it)
		case o.replaces(it):
			o.other = append(o.other, it)
		}
	}
	o.off = len(o.current) > 0
	for _, it := range o.current {
		o.off = o.off && !it.Enabled
	}
	return o
}

// isLoose: see outcome.loose.
func isLoose(system string, f Found) bool {
	switch f.Parts[0] {
	case typeTree:
		return true
	case typeThunder:
		return system == SysMelon || kidNamed(partFiles(f), f.Key, "bepinex") != ""
	case typeDLL:
		// MelonLoader wants its DLLs right in the Mods folder. For other
		// games only DLLs without anything else are put there.
		return system == SysMelon || system == SysModsDir && (singleFile(f) || f.Key == "" && onlyDLLs(partFiles(f)))
	}
	return false
}

// isCurrent reports whether an installed mod is a copy of the download.
func (g *Generic) isCurrent(it Installed, f Found, o outcome) bool {
	if strings.EqualFold(it.ModID, f.ModID) {
		return true
	}
	id := strings.ToLower(it.ModID)
	if cutVersion(id) == f.ModID && sharesFile(it, f) {
		return true // installed when the version was still part of the name
	}
	switch f.Parts[0] {
	case typePak:
		// Version 0.2.0 named the mod after a folder in the download, even
		// after the project folder of the game.
		for _, c := range strings.Split(f.Key, "/") {
			if strings.EqualFold(SafeFolderName(c), id) && isDir(it.Paths[0]) && sharesFile(it, f) {
				return true
			}
		}
		return false
	case typeThunder:
		// Version 0.2.0 named the folder without the author, and a download
		// that was renamed does not name the author either.
		mod := func(id string) string { return id[strings.LastIndex(id, "-")+1:] }
		theirs, ours := strings.Contains(id, "-"), strings.Contains(f.ModID, "-")
		if theirs != ours && mod(id) == mod(f.ModID) && sharesFile(it, f) {
			return true
		}
	}
	if _, recorded := o.files[it.ID]; recorded || !o.loose {
		return false
	}
	// Loose files from an old version of Any Install or put there by hand:
	// it is this mod if most of its DLLs are there.
	mine := slices.ContainsFunc(o.present, func(p string) bool { return belowAny(it.Paths, p) })
	like := func(p string) bool {
		a, b := plainName(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))), plainName(f.ModID)
		return a != "" && b != "" && (strings.Contains(a, b) || strings.Contains(b, a))
	}
	return mine && (len(o.present)*2 > len(o.dlls) || len(o.present)*2 == len(o.dlls) && slices.ContainsFunc(o.present, like))
}

// replaces reports whether nothing would be left of an installed mod.
func (o outcome) replaces(it Installed) bool {
	var dlls, files []string
	for _, p := range o.files[it.ID] {
		files = append(files, p)
		if strings.EqualFold(filepath.Ext(p), ".dll") {
			dlls = append(dlls, p)
		}
	}
	if len(dlls) > 0 {
		files = dlls // without its DLLs, a mod is nothing
	}
	for _, p := range files {
		if !o.targets[pathKey(p)] && !belowAny(o.folders, p) {
			return false
		}
	}
	return len(files) > 0
}

// leftovers lists what is to be removed before the new files are put into
// place. The steps in o.ops have their final paths by now.
func (g *Generic) leftovers(o outcome, f Found) []string {
	written := map[string]bool{}
	var replaced []string // these are backed up as a whole anyway
	for _, op := range o.ops {
		if op.Kind == install.ReplaceDir {
			replaced = append(replaced, op.Dst)
			written[pathKey(op.Dst)] = true
		}
		for _, p := range opTargets(op, partFiles(f)) {
			written[pathKey(p)] = true
		}
	}
	var out []string
	remove := func(p string) {
		if exists(p) && !written[pathKey(p)] && !belowAny(replaced, p) {
			out = append(out, p)
		}
	}
	rec := g.readRecords(Manager(g.loc))
	for i, it := range append(slices.Clone(o.current), o.other...) {
		if i < len(o.current) && !o.loose {
			for _, p := range it.Paths {
				remove(p)
			}
			continue
		}
		if files, ok := o.files[it.ID]; ok {
			for _, p := range files {
				if rec.neededBy(p, strings.ToLower(it.ModID)) {
					continue // another mod came with the same library
				}
				remove(p)
				remove(g.parked(strings.TrimPrefix(it.ID, "t:"), p))
			}
			continue
		}
		for _, p := range it.Paths {
			updated := false // files of a folder are replaced one by one
			for w := range written {
				_, ok := below(pathKey(p), w)
				updated = updated || ok
			}
			if !updated {
				remove(p)
			}
		}
	}
	return out
}

func belowAny(dirs []string, p string) bool {
	for _, d := range dirs {
		if _, ok := below(d, p); ok {
			return true
		}
	}
	return false
}

// sharesFile reports whether a mod folder holds a file with the name of
// one of the download's files, not counting Thunderstore's own.
func sharesFile(it Installed, f Found) bool {
	names := map[string]bool{}
	for _, p := range partFiles(f) {
		if n := strings.ToLower(path.Base(p)); !thunderFile(n) && !isDoc(n) {
			names[n] = true
		}
	}
	found := false
	for _, dir := range it.Paths {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && names[strings.ToLower(d.Name())] {
				found = true
				return filepath.SkipAll
			}
			return nil
		})
	}
	return found
}

// ---------- where the files go ----------

func (g *Generic) modOps(loc Location, f Found) []install.Op {
	files := partFiles(f)
	own := filepath.Join(loc.ModsDir, f.Folder)
	switch f.Parts[0] {
	case typeTree:
		if loc.System != SysBepInEx {
			return g.melonOps(loc, files, f.Key)
		}
		if name := kidNamed(files, f.Key, "bepinex"); name != "" {
			return bepinexOps(loc, files, join(f.Key, name), true)
		}
		return bepinexOps(loc, files, f.Key, false)
	case typeThunder:
		if loc.System == SysMelon {
			return append(g.melonOps(loc, files, f.Key), flatOps(files, f.Key, loc.ModsDir)...)
		}
		return thunderOps(loc, f)
	case typeDLL:
		if singleFile(f) {
			dst := filepath.Join(own, path.Base(f.Key))
			if isLoose(loc.System, f) {
				dst = filepath.Join(loc.ModsDir, path.Base(f.Key))
			}
			return []install.Op{{Kind: install.PutFile, Src: f.Key, Dst: dst}}
		}
		if isLoose(loc.System, f) {
			return flatOps(files, f.Key, loc.ModsDir)
		}
	case typePak:
		// Every pak mod gets its own folder in ~mods, so its files stay
		// together and it can be switched off as one.
		var ops []install.Op
		for _, p := range files {
			ops = append(ops, install.Op{Kind: install.PutFile, Src: p, Dst: filepath.Join(own, path.Base(p))})
		}
		return ops
	}
	return []install.Op{{Kind: install.ReplaceDir, Src: f.Key, Dst: own, Keep: keepSettings}}
}

// keepAll leaves every file that is already there as it is. It is used for
// the settings of the player.
var keepAll = []string{"*"}

// keepSettings are files a mod writes next to its DLL. An update takes them
// over if the download does not bring them.
var keepSettings = []string{"*.json", "*.cfg", "*.ini", "*.dat", "settings.xml", "config.xml"}

// loaderOps unpacks a mod loader into the game folder. The player's
// settings survive, but start scripts and doorstop_config.ini have to fit
// the loader and are replaced.
func (g *Generic) loaderOps(loc Location, f Found) []install.Op {
	files := partFiles(f)
	var ops []install.Op
	for _, k := range sortedKids(files, f.Key) {
		src, dst := join(f.Key, k.name), filepath.Join(loc.GameDir, existingCase(loc.GameDir, k.name))
		switch lower := strings.ToLower(k.name); {
		case !k.dir:
			ops = append(ops, install.Op{Kind: install.PutFile, Src: src, Dst: filepath.Join(loc.GameDir, k.name)})
		case lower == "bepinex" && loc.System == SysBepInEx:
			ops = append(ops, bepinexOps(loc, files, src, true)...)
		case lower == "userdata":
			ops = append(ops, mergeOps(files, src, dst, keepAll)...)
		default:
			ops = append(ops, mergeOps(files, src, dst, nil)...)
		}
	}
	return ops
}

// bepinexOps merges the folder src of the download into BepInEx. With all
// false, only the folders BepInEx knows are taken.
func bepinexOps(loc Location, files []string, src string, all bool) []install.Op {
	base := filepath.Dir(loc.ModsDir)
	var ops []install.Op
	name := spelling(base)
	for _, k := range sortedKids(files, src) {
		from, to := join(src, k.name), filepath.Join(base, name(k.name))
		switch lower := strings.ToLower(k.name); lower {
		case "plugins", "patchers", "monomod", "core":
			// BepInEx itself only finds them in this spelling on Linux.
			if k.dir {
				ops = append(ops, mergeOps(files, from, filepath.Join(base, lower), nil)...)
			}
		case "config":
			if k.dir {
				ops = append(ops, mergeOps(files, from, filepath.Join(base, lower), keepAll)...)
			}
		default:
			switch {
			case !all:
			case k.dir:
				ops = append(ops, mergeOps(files, from, to, nil)...)
			default:
				ops = append(ops, install.Op{Kind: install.PutFile, Src: from, Dst: to})
			}
		}
	}
	return ops
}

// thunderOps follows the rules of Thunderstore for BepInEx: the mod gets a
// folder with its name in each of plugins, patchers and monomod.
func thunderOps(loc Location, f Found) []install.Op {
	files := partFiles(f)
	base, own := filepath.Dir(loc.ModsDir), filepath.Join(loc.ModsDir, f.Folder)
	var ops []install.Op
	var rest []kid
	for _, k := range sortedKids(files, f.Key) {
		src := join(f.Key, k.name)
		lower := strings.ToLower(k.name)
		switch {
		case k.dir && lower == "bepinex":
			ops = append(ops, bepinexOps(loc, files, src, true)...)
		case k.dir && lower == "config":
			ops = append(ops, mergeOps(files, src, filepath.Join(base, lower), keepAll)...)
		case k.dir && (lower == "plugins" || lower == "patchers" || lower == "monomod"):
			ops = append(ops, install.Op{Kind: install.ReplaceDir, Src: src, Dst: filepath.Join(base, lower, f.Folder)})
		case k.dir && lower == "core":
			// The loader's own files come from the loader download.
		case !k.dir && (thunderFile(lower) || strings.HasPrefix(lower, "license")):
			// Thunderstore's description of the package.
		default:
			rest = append(rest, k)
		}
	}
	if len(ops) == 0 {
		// A plain package: everything goes into its plugin folder.
		return []install.Op{{Kind: install.ReplaceDir, Src: f.Key, Dst: own, Keep: keepSettings}}
	}
	for _, k := range rest {
		kind := install.PutFile
		if k.dir {
			kind = install.MergeDir
		}
		ops = append(ops, install.Op{Kind: kind, Src: join(f.Key, k.name), Dst: filepath.Join(own, k.name)})
	}
	return ops
}

// melonDirs are the folders of MelonLoader in the game folder.
var melonDirs = []string{"mods", "plugins", "userlibs", "userdata"}

// melonOps merges the folders of MelonLoader. DLLs stay right in Mods and
// Plugins, because older versions do not look into sub-folders.
func (g *Generic) melonOps(loc Location, files []string, root string) []install.Op {
	var ops []install.Op
	for _, k := range sortedKids(files, root) {
		lower := strings.ToLower(k.name)
		if !k.dir || !slices.Contains(melonDirs, lower) || loc.System == SysModsDir && lower != "mods" {
			continue
		}
		dst, keep := filepath.Join(loc.GameDir, existingCase(loc.GameDir, k.name)), []string(nil)
		switch lower {
		case "mods":
			dst = loc.ModsDir
		case "userdata":
			keep = keepAll
		}
		ops = append(ops, mergeOps(files, join(root, k.name), dst, keep)...)
	}
	return ops
}

// flatOps puts DLLs right into the mods folder, wherever they are in the
// download, and everything they came with next to them.
func flatOps(files []string, src, dst string) []install.Op {
	var ops []install.Op
	name := spelling(dst)
	for _, k := range sortedKids(files, src) {
		from, to := join(src, k.name), filepath.Join(dst, name(k.name))
		lower := strings.ToLower(k.name)
		switch {
		case k.dir && (slices.Contains(melonDirs, lower) || lower == "melonloader"):
			// See melonOps. The loader comes from its own download.
		case k.dir && len(dllsIn(files, from)) > 0:
			ops = append(ops, flatOps(files, from, dst)...)
		case k.dir:
			ops = append(ops, mergeOps(files, from, to, nil)...)
		case thunderFile(lower) || isDoc(lower):
			// Of no use in a folder all mods share.
		default:
			ops = append(ops, install.Op{Kind: install.PutFile, Src: from, Dst: to})
		}
	}
	return ops
}

// mergeOps merges the folder src of the download into dst. Where a folder
// or file is already there in another spelling, that one is used:
// Linux would otherwise create a second one next to it.
func mergeOps(files []string, src, dst string, keep []string) []install.Op {
	if !respelled(files, src, dst) {
		return []install.Op{{Kind: install.MergeDir, Src: src, Dst: dst, Keep: keep}}
	}
	var ops []install.Op
	name := spelling(dst)
	for _, k := range sortedKids(files, src) {
		from, to := join(src, k.name), filepath.Join(dst, name(k.name))
		if k.dir {
			ops = append(ops, mergeOps(files, from, to, keep)...)
		} else {
			ops = append(ops, install.Op{Kind: install.PutFile, Src: from, Dst: to, Keep: keep})
		}
	}
	return ops
}

func respelled(files []string, src, dst string) bool {
	if !isDir(dst) {
		return false
	}
	name := spelling(dst)
	for _, k := range sortedKids(files, src) {
		if n := name(k.name); n != k.name || k.dir && respelled(files, join(src, k.name), filepath.Join(dst, n)) {
			return true
		}
	}
	return false
}

// spelling returns a function that spells a name like the file or folder
// that is already in dir, or leaves it as it is if there is none.
func spelling(dir string) func(name string) string {
	ents, _ := os.ReadDir(dir)
	exact, other := map[string]bool{}, map[string]string{}
	for _, e := range ents {
		exact[e.Name()] = true
		other[strings.ToLower(e.Name())] = e.Name()
	}
	return func(name string) string {
		if n, ok := other[strings.ToLower(name)]; ok && !exact[name] {
			return n
		}
		return name
	}
}

// kidNamed returns the folder in dir of the download with this name in any
// spelling, or "".
func kidNamed(files []string, dir, lower string) string {
	for _, k := range sortedKids(files, dir) {
		if k.dir && strings.EqualFold(k.name, lower) {
			return k.name
		}
	}
	return ""
}

// onlyMods reports whether a mirrored game folder has mods in its Mods
// folder and nothing for MelonLoader.
func onlyMods(f Found) bool {
	files := partFiles(f)
	for _, name := range melonDirs {
		k := kidNamed(files, f.Key, name)
		has := k != "" && (name == "userdata" || hasDLLIn(files, join(f.Key, k)))
		if has != (name == "mods") {
			return false
		}
	}
	return true
}

// singleFile reports whether the mod is one DLL among others in the
// download.
func singleFile(f Found) bool {
	files := partFiles(f)
	return len(files) == 1 && files[0] == f.Key
}

func onlyDLLs(files []string) bool {
	for _, f := range files {
		if !strings.EqualFold(path.Ext(f), ".dll") && !isDoc(path.Base(f)) {
			return false
		}
	}
	return true
}

// isDoc reports whether a file is only there to be read.
func isDoc(name string) bool {
	lower := strings.ToLower(name)
	switch path.Ext(lower) {
	case ".md", ".pdf", ".url", ".html", ".htm", ".rtf", ".doc", ".docx":
		return true
	}
	for _, p := range []string{"readme", "read me", "liesmich", "changelog", "license", "licence", "credits", "instruction", "anleitung"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// existingCase returns name as it is spelled in dir, so "bepinex/" from an
// archive does not create a second folder next to "BepInEx" on Linux. A
// folder that does not exist yet is spelled the way the mod loaders do.
func existingCase(dir, name string) string {
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if e.IsDir() && strings.EqualFold(e.Name(), name) {
				return e.Name()
			}
		}
	}
	for _, c := range []string{"BepInEx", "MelonLoader", "Mods", "Plugins", "UserLibs", "UserData"} {
		if strings.EqualFold(name, c) {
			return c
		}
	}
	return name
}
