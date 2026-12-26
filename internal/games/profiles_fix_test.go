package games

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/steam"
)

// modZip is a download, pick the key of the mod in it ("*" = all).
type modZip struct {
	name, pick string
	files      map[string]string
}

// profWorld is one of the profile games on a made-up computer. Every call
// looks at the game anew, as every request of the server does.
type profWorld struct {
	t   *testing.T
	id  int
	env *Env
	dir string
}

func (w profWorld) open() (*Generic, Location, *install.Manager) {
	g := NewGeneric(w.id)
	loc := g.Locate(w.env)
	return g, loc, Manager(loc)
}

// put writes files into the game folder (or below an absolute path).
func (w profWorld) put(files map[string]string) {
	w.t.Helper()
	for n, c := range files {
		p := filepath.FromSlash(n)
		if !filepath.IsAbs(p) {
			p = filepath.Join(w.dir, p)
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w profWorld) source(z modZip) (archive.Source, []Found) {
	w.t.Helper()
	p := filepath.Join(w.t.TempDir(), z.name)
	b := zipBytes(z.files)
	if len(z.files) == 1 && z.files[""] != "" { // a plain file
		b = []byte(z.files[""])
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		w.t.Fatal(err)
	}
	src, err := archive.Open(p)
	if err != nil {
		w.t.Fatal(err)
	}
	entries, err := src.Entries()
	if err != nil {
		w.t.Fatal(err)
	}
	var out []Found
	for _, f := range NewGeneric(w.id).Analyze(src, entries) {
		if z.pick == "*" || f.Key == z.pick {
			out = append(out, f)
		}
	}
	return src, out
}

// install puts in the downloads in one go, the way the server does it.
func (w profWorld) install(zips ...modZip) {
	w.t.Helper()
	g, loc, m := w.open()
	inst := g.Installed(loc, m)
	tx, err := m.Begin(g.ID(), "install")
	if err != nil {
		w.t.Fatal(err)
	}
	for _, z := range zips {
		src, found := w.source(z)
		if len(found) == 0 {
			w.t.Fatalf("%s: nothing to install", z.name)
		}
		for _, f := range found {
			plan, err := g.Plan(loc, inst, f)
			if err != nil {
				w.t.Fatalf("%s: plan: %v", z.name, err)
			}
			if err := tx.Apply(src, plan); err != nil {
				w.t.Fatalf("%s: apply: %v", z.name, err)
			}
			if err := g.Track(tx, f, plan); err != nil {
				w.t.Fatal(err)
			}
			if err := tx.SetVersion(f.ModID, f.Version); err != nil {
				w.t.Fatal(err)
			}
			inst = g.Installed(loc, m)
		}
		src.Close()
	}
	if err := tx.Commit(nil); err != nil {
		w.t.Fatal(err)
	}
}

// status returns "<status> <codes of the notes>", with a "!" after the
// notes that take the tick away, and the mod named by "replaces".
func (w profWorld) status(z modZip) string {
	w.t.Helper()
	src, found := w.source(z)
	src.Close()
	if len(found) != 1 {
		w.t.Fatalf("%s: %d mods: %+v", z.name, len(found), found)
	}
	g, loc, m := w.open()
	st, _, notes := g.Status(loc, g.Installed(loc, m), found[0], m)
	for _, n := range notes {
		st += " " + n.Code
		if n.Code == "replaces" {
			st += "=" + n.Params["mod"]
		}
		if n.Untick {
			st += "!"
		}
	}
	return st
}

// list returns "name version on/off" of the installed mods, by name.
func (w profWorld) list() string {
	g, loc, m := w.open()
	var out []string
	for _, it := range g.Installed(loc, m) {
		s := it.Name
		if it.Version != "" {
			s += " " + it.Version
		}
		out = append(out, s+" "+onOff(it.Enabled))
	}
	return strings.Join(out, ", ")
}

func (w profWorld) mod(name string) (Installed, *Generic, Location) {
	w.t.Helper()
	g, loc, m := w.open()
	for _, it := range g.Installed(loc, m) {
		if it.Name == name {
			return it, g, loc
		}
	}
	w.t.Fatalf("%s is not installed: %s", name, w.list())
	return Installed{}, nil, Location{}
}

func (w profWorld) toggle(name string, on bool) {
	w.t.Helper()
	it, g, loc := w.mod(name)
	if !it.CanToggle {
		w.t.Fatalf("%s cannot be switched", name)
	}
	if err := g.SetEnabled(loc, it, on); err != nil {
		w.t.Fatalf("switch %s: %v", name, err)
	}
}

func (w profWorld) remove(name string) {
	w.t.Helper()
	it, g, loc := w.mod(name)
	tx, err := Manager(loc).Begin(g.ID(), "remove")
	if err != nil {
		w.t.Fatal(err)
	}
	var plan install.Plan
	for _, p := range it.Paths {
		plan.Ops = append(plan.Ops, install.Op{Kind: install.Remove, Dst: p})
	}
	if err := tx.Apply(nil, plan); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit([]string{name}); err != nil {
		w.t.Fatal(err)
	}
}

// undoable runs a change and returns a function that undoes it. The older
// records are deleted, as those of the same second have no fixed order.
func (w profWorld) undoable(change func()) (undo func()) {
	w.t.Helper()
	_, loc, m := w.open()
	for _, r := range m.History() {
		if err := os.RemoveAll(filepath.Join(loc.Backup, r.ID)); err != nil {
			w.t.Fatal(err)
		}
	}
	change()
	return func() {
		w.t.Helper()
		if _, err := m.UndoLast(); err != nil {
			w.t.Fatal(err)
		}
	}
}

// tree lists the files below a folder with their content, "a/b.txt=text".
func (w profWorld) tree(dir string) string {
	root := filepath.FromSlash(dir)
	if !filepath.IsAbs(root) {
		root = filepath.Join(w.dir, root)
	}
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel)+"="+string(b))
		}
		return nil
	})
	return strings.Join(out, " ")
}

func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got  %q\n want %q", what, got, want)
	}
}

// ---------- shared rules ----------

func TestVariantLabels(t *testing.T) {
	for _, c := range [][2]string{
		{"Skins/Red/Mod,Skins/Blue/Mod", "Red,Blue"},
		{"4K,2K", "4K,2K"},
		{"Main,Main/Optional", ",Optional"},
		{",Optional", ",Optional"},
		{"A/1/x,A/2/y", "1/x,2/y"},
	} {
		same(t, c[0], strings.Join(variantLabels(strings.Split(c[0], ",")), ","), c[1])
	}
}

func TestChoices(t *testing.T) {
	base := func(f string) string { return f[strings.LastIndex(f, "/")+1:] }
	show := func(files ...string) string {
		var out []string
		for _, c := range choices(files, dirOf, base) {
			slices.Sort(c.files)
			out = append(out, c.dir+"|"+c.label+"|"+strings.Join(c.files, "+"))
		}
		return strings.Join(out, "  ")
	}
	same(t, "no clash", show("A/x.p", "B/y.p", "z.p"), "||A/x.p+B/y.p+z.p")
	same(t, "variants", show("Pack/4K/x.p", "Pack/2K/x.p", "Pack/both.p"), "Pack||Pack/both.p  Pack/4K|4K|Pack/4K/x.p  Pack/2K|2K|Pack/2K/x.p")
	// An optional patch comes with the files it does not replace.
	same(t, "patch", show("Main/x.p", "Main/y.p", "Optional/x.p"), "Main|Main|Main/x.p+Main/y.p  Optional|Optional|Main/y.p+Optional/x.p")
	// Upper and lower case are the same file on Windows.
	same(t, "case", show("A/x.p", "B/X.P"), "A|A|A/x.p  B|B|B/X.P")
}

// ---------- Cyberpunk 2077 ----------

func cyberpunk(t *testing.T) profWorld {
	env, dir := steamWorld(t, 1091500, "Cyberpunk 2077", "bin/x64/Cyberpunk2077.exe", "archive/pc/content/basegame_1.archive")
	return profWorld{t, 1091500, env, dir}
}

func TestCyberpunkArchiveOnlyMods(t *testing.T) {
	w := cyberpunk(t)
	jacket := modZip{"Red Jacket-1234-1-0-1700000000.zip", "*", map[string]string{"archive/pc/mod/red_jacket.archive": "R"}}
	car := modZip{"Blue Car-77-1-2-1700000001.zip", "*", map[string]string{"archive/pc/mod/blue_car.archive": "B"}}
	w.install(jacket, car)
	same(t, "both", w.tree("archive/pc/mod"), "blue_car.archive=B red_jacket.archive=R")
	same(t, "list", w.list(), "Blue Car 1.2 on, Red Jacket 1.0 on")
	same(t, "third", w.status(modZip{"Green Hat-5-1-0-1700000002.zip", "*", map[string]string{"archive/pc/mod/hat.archive": "G"}}), "new")

	// A download that is only called like a folder is named by its file.
	src, f := w.source(modZip{"archive.zip", "*", map[string]string{"archive/pc/mod/neon_sign.archive": ""}})
	src.Close()
	if len(f) != 1 || f[0].Name != "neon_sign" {
		t.Errorf("name = %+v", f)
	}
}

// Version 0.2.0 called these mods "mod".
func TestCyberpunkTakesOverOldEntry(t *testing.T) {
	w := cyberpunk(t)
	w.put(map[string]string{"archive/pc/mod/red_jacket.archive": "old"})
	_, _, m := w.open()
	tx, _ := m.Begin("steam-1091500", "install")
	if err := tx.Track(install.TrackedMod{ID: "mod", Name: "mod", Version: "1.0", Files: []string{filepath.Join(w.dir, "archive", "pc", "mod", "red_jacket.archive")}}); err != nil {
		t.Fatal(err)
	}
	tx.SetVersion("mod", "1.0")
	tx.Commit(nil)

	other := modZip{"Blue Car-77-1-0-1700000001.zip", "*", map[string]string{"archive/pc/mod/blue_car.archive": "B"}}
	same(t, "other mod", w.status(other), "new")
	w.install(other)
	same(t, "nothing lost", w.tree("archive/pc/mod"), "blue_car.archive=B red_jacket.archive=old")

	update := modZip{"Red Jacket-1234-1-1-1700000000.zip", "*", map[string]string{"archive/pc/mod/red_jacket.archive": "new"}}
	same(t, "update", w.status(update), "update")
	undo := w.undoable(func() { w.install(update) })
	same(t, "after the update", w.list(), "Blue Car 1.0 on, Red Jacket 1.1 on")
	same(t, "files", w.tree("archive/pc/mod"), "blue_car.archive=B red_jacket.archive=new")
	undo()
	same(t, "after undo", w.list(), "Blue Car 1.0 on, mod 1.0 on")
}

func TestCyberpunkKnowsEveryGameFolder(t *testing.T) {
	w := cyberpunk(t)
	for name, files := range map[string]map[string]string{
		"CET mod":  {"bin/x64/plugins/cyber_engine_tweaks/mods/Fly/init.lua": ""},
		"Reds":     {"r6/scripts/Loot/a.reds": ""},
		"RedsFlat": {"r6/scripts/a.reds": ""},
		"Tweak":    {"r6/tweaks/a.yaml": ""},
		"Plugin":   {"red4ext/plugins/X/X.dll": "MZ"},
		"r6 two":   {"r6/scripts/a.reds": "", "r6/tweaks/a.yaml": ""},
		"Settings": {"engine/config/platform/pc/my.ini": ""},
		"redscript": {"engine/tools/scc.exe": "MZ", "engine/config/base/scripts.ini": "",
			"r6/config/cybercmd/scc.toml": ""},
	} {
		for _, wrap := range []string{"", "The Mod/"} {
			in := map[string]string{}
			var want []string
			for f, c := range files {
				in[wrap+f] = c
				want = append(want, f)
			}
			slices.Sort(want)
			src, f := w.source(modZip{name + ".zip", "*", in})
			src.Close()
			if len(f) != 1 || f[0].Unsupported != "" {
				t.Errorf("%s%s not recognised: %+v", wrap, name, f)
				continue
			}
			wantName := name
			if wrap != "" {
				wantName = "The Mod"
			}
			var got []string
			for _, p := range f[0].Parts[1:] {
				got = append(got, cpPlace(p))
			}
			slices.Sort(got)
			same(t, wrap+name, f[0].Name+": "+strings.Join(got, " "), wantName+": "+strings.Join(want, " "))
			if f[0].Unsure {
				t.Errorf("%s%s is not ticked", wrap, name)
			}
		}
	}
	// Cyber Engine Tweaks itself.
	src, f := w.source(modZip{"cet_1_35_0.zip", "*", map[string]string{"bin/x64/version.dll": "MZ", "bin/x64/global.ini": "",
		"bin/x64/plugins/cyber_engine_tweaks.asi": "MZ", "bin/x64/plugins/cyber_engine_tweaks/scripts/json/json.lua": ""}})
	src.Close()
	if len(f) != 1 || f[0].Unsure || len(f[0].Parts) != 5 {
		t.Errorf("Cyber Engine Tweaks: %+v", f)
	}
	// REDmod mods need the game's own tool.
	same(t, "REDmod", w.status(modZip{"Cars.zip", "*", map[string]string{"mods/Cars/info.json": "{}", "mods/Cars/archives/x.archive": ""}}), "unsupported needs_manual")
}

func TestCyberpunkLeavesOtherGamesAlone(t *testing.T) {
	w := cyberpunk(t)
	for name, files := range map[string]map[string]string{
		"Harmony-2006-2-3-3.zip": {"Modules/Bannerlord.Harmony/SubModule.xml": `<Module><Id value="Bannerlord.Harmony"/></Module>`,
			"Modules/Bannerlord.Harmony/bin/Win64_Shipping_Client/x.dll": "MZ"},
		"node-v22-linux-x64.zip": {"node-v22-linux-x64/bin/node": "", "node-v22-linux-x64/lib/a.js": ""},
		"Fahrzeug-Pack-v2.zip":   {"Pack/Mods/Car/ModInfo.xml": `<xml><Name value="Car"/></xml>`},
		"Fov.zip":                {"mods/Fov.dll": "MZ", "mods/Fov.ini": ""},
		"Backup.zip":             {"archive/2024/photo.txt": ""},
		"Tool.zip":               {"engine/tool.dll": "MZ"},
	} {
		src, f := w.source(modZip{name, "*", files})
		src.Close()
		if len(f) != 0 {
			t.Errorf("%s offered for Cyberpunk: %+v", name, f)
		}
	}
	// bin/x64 alone could be for another game.
	src, f := w.source(modZip{"Upscaler.zip", "*", map[string]string{"bin/x64/dxgi.dll": "MZ"}})
	src.Close()
	if len(f) != 1 || !f[0].Unsure {
		t.Errorf("bin/x64: %+v", f)
	}
}

// Without its own files the game does not work any more, whatever happens
// to the mod that has replaced them.
func TestCyberpunkGameFiles(t *testing.T) {
	w := cyberpunk(t)
	w.put(map[string]string{"r6/config/inputUserMappings.xml": "GAME"})
	mod := modZip{"New Keys 1.0.zip", "*", map[string]string{"r6/config/inputUserMappings.xml": "MOD", "archive/pc/mod/keys.archive": "K"}}
	same(t, "status", w.status(mod), "new replaces_game_files!")
	undo := w.undoable(func() { w.install(mod) })
	same(t, "installed", w.tree("r6"), "config/inputUserMappings.xml=MOD")
	undo()
	same(t, "undone", w.tree("r6")+"|"+w.list(), "config/inputUserMappings.xml=GAME|")
	w.install(mod)
	w.toggle("New Keys", false)
	same(t, "switched off", w.tree("r6")+"|"+w.tree("archive/pc/mod"), "config/inputUserMappings.xml=MOD|")
	w.toggle("New Keys", true)
	w.remove("New Keys")
	same(t, "removed", w.tree("r6")+"|"+w.tree("archive/pc/mod"), "config/inputUserMappings.xml=MOD|")

	// Nothing would be left to switch off or remove.
	same(t, "only game files", w.status(modZip{"Keys.zip", "*", map[string]string{"r6/config/inputUserMappings.xml": "MOD"}}), "unsupported needs_manual")
	// A new file in the same folder is an ordinary mod.
	same(t, "new file", w.status(modZip{"More Keys.zip", "*", map[string]string{"r6/config/inputUserMappings2.xml": ""}}), "new")
}

func TestCyberpunkVariants(t *testing.T) {
	w := cyberpunk(t)
	pack := func(name, pick, v string) modZip {
		return modZip{name, pick, map[string]string{"4K/jacket.archive": "4k " + v, "2K/jacket.archive": "2k " + v}}
	}
	src, f := w.source(pack("Jacket 1.0.zip", "*", ""))
	src.Close()
	if len(f) != 2 || f[0].Group == "" || f[0].Group != f[1].Group || f[0].ModID == f[1].ModID || f[0].Variant == f[1].Variant || f[0].Key == f[1].Key {
		t.Fatalf("variants = %+v", f)
	}
	w.install(pack("Jacket 1.0.zip", "4K", "v1"))
	same(t, "4K", w.list()+"|"+w.tree("archive/pc/mod"), "Jacket (4K) 1.0 on|jacket.archive=4k v1")
	same(t, "update", w.status(pack("Jacket 1.1.zip", "4K", "v2")), "update")
	same(t, "the other one", w.status(pack("Jacket 1.1.zip", "2K", "v2")), "new replaces=Jacket (4K)!")
	w.install(pack("Jacket 1.1.zip", "2K", "v2"))
	same(t, "2K", w.list()+"|"+w.tree("archive/pc/mod"), "Jacket (2K) 1.1 on|jacket.archive=2k v2")

	// The same with whole game folders, and a file for both.
	src, f = w.source(modZip{"Neon.zip", "*", map[string]string{"4K/archive/pc/mod/n.archive": "", "2K/archive/pc/mod/n.archive": "", "readme.txt": ""}})
	src.Close()
	if len(f) != 2 || f[0].Name != "Neon" || f[0].Group != f[1].Group {
		t.Errorf("neon = %+v", f)
	}
}

func TestCyberpunkSwitchedOffAndOtherMods(t *testing.T) {
	w := cyberpunk(t)
	mod := func(v string) modZip {
		return modZip{"Cars " + v + ".zip", "*", map[string]string{"r6/scripts/cars/a.reds": v, "archive/pc/mod/cars" + v + ".archive": v}}
	}
	w.install(mod("1.0"))
	w.toggle("Cars", false)
	same(t, "installed", w.status(mod("1.0")), "installed installed_disabled")
	same(t, "update", w.status(mod("1.1")), "update installed_disabled")
	w.install(mod("1.1"))
	same(t, "still off", w.list()+"|"+w.tree("r6")+w.tree("archive/pc/mod"), "Cars 1.1 off|")
	w.toggle("Cars", true)
	same(t, "on", w.list()+"|"+w.tree("r6")+" "+w.tree("archive/pc/mod"), "Cars 1.1 on|scripts/cars/a.reds=1.1 cars1.1.archive=1.1")
	same(t, "left over", w.tree("AnyInstall-Disabled"), "")

	// A download without a version is no update.
	plain := modZip{"Cars.zip", "*", map[string]string{"r6/scripts/cars/a.reds": "x"}}
	same(t, "no version", w.status(plain), "installed")
	w.install(plain)
	same(t, "version forgotten", w.list(), "Cars on")

	same(t, "different mod", w.status(modZip{"Trucks.zip", "*", map[string]string{"r6/scripts/cars/a.reds": "t"}}), "new replaces=Cars!")
	w.put(map[string]string{"archive/pc/mod/byhand.archive": "H"})
	same(t, "put in by hand", w.status(modZip{"Hands.zip", "*", map[string]string{"archive/pc/mod/byhand.archive": "h"}}), "new replaces=byhand!")
}

// ---------- Stardew Valley, RimWorld, Bannerlord ----------

func stardew(t *testing.T) profWorld {
	env, dir := steamWorld(t, 413150, "Stardew Valley", "Stardew Valley.exe", "StardewModdingAPI.dll", "Mods/")
	return profWorld{t, 413150, env, dir}
}

func smapi(id, name, version string) string {
	return `{"UniqueID":"` + id + `","Name":"` + name + `","Version":"` + version + `"}`
}

func TestStardewUpdateKeepsSettings(t *testing.T) {
	w := stardew(t)
	mod := func(v string) modZip {
		return modZip{"Tractor " + v + ".zip", "*", map[string]string{"Tractor/manifest.json": smapi("a.tractor", "Tractor", v), "Tractor/old" + v + ".dll": "MZ"}}
	}
	w.install(mod("1.0"))
	w.put(map[string]string{"Mods/Tractor/config.json": "MINE", "Mods/Tractor/data/farm.json": "SAVE"})
	w.install(mod("1.1"))
	same(t, "update", w.tree("Mods/Tractor"), `config.json=MINE data/farm.json=SAVE manifest.json=`+smapi("a.tractor", "Tractor", "1.1")+` old1.1.dll=MZ`)
	// Installed once more over itself.
	same(t, "again", w.status(mod("1.1")), "installed")
	w.install(mod("1.1"))
	same(t, "settings", w.tree("Mods/Tractor/data")+w.tree("Mods/Tractor/config.json"), "farm.json=SAVE.=MINE")
}

func TestStardewTolerantManifest(t *testing.T) {
	w := stardew(t)
	manifest := "\xef\xbb\xbf{\r\n  // made by me\n  \"Name\": \"Fishing /* fun */\", /* a\n comment */\n \"UniqueID\": \"a.fish\",\n" +
		"  \"Description\": \"see https://example.com/x, \\\"and\\\"\n more\",\n  \"Version\": \"1.2.0\",\n  \"UpdateKeys\": [ \"Nexus:1\", ],\n}"
	mod := modZip{"Fishing.zip", "*", map[string]string{"Fishing/manifest.json": manifest}}
	src, f := w.source(mod)
	defer src.Close()
	if len(f) != 1 || f[0].ModID != "a.fish" || f[0].Name != "Fishing /* fun */" || f[0].Version != "1.2.0" {
		t.Fatalf("found = %+v", f)
	}
	// Other games do not offer it.
	entries, _ := src.Entries()
	if got := NewGeneric(4000).Analyze(src, entries); len(got) != 0 {
		t.Errorf("offered for another game: %+v", got)
	}
	w.install(mod)
	same(t, "list", w.list(), "Fishing /* fun */ 1.2.0 on")
	for _, s := range []string{"", "{", `{"a`, `{"a": "\`, "{ /* x", "// x"} {
		relaxJSON([]byte(s)) // must not crash
	}
}

func TestStardewSortedIntoFolders(t *testing.T) {
	w := stardew(t)
	mod := func(v string) modZip {
		return modZip{"Automate " + v + ".zip", "*", map[string]string{"Automate/manifest.json": smapi("p.automate", "Automate", v)}}
	}
	w.put(map[string]string{
		"Mods/Automation/Machines/Automate/manifest.json": smapi("p.automate", "Automate", "2.0"),
		"Mods/Automation/Machines/Automate/config.json":   "MINE",
		"Mods/Automation/Chests/manifest.json":            smapi("p.chests", "Chests", "1.0"),
		"Mods/Notes/readme.txt":                           "no mod",
	})
	os.MkdirAll(filepath.Join(w.dir, "Mods", "Empty", "Folder"), 0o755)
	same(t, "list", w.list(), "Automate 2.0 on, Chests 1.0 on, Notes on")
	same(t, "status", w.status(mod("2.1")), "update")

	w.toggle("Automate", false)
	same(t, "switched off", w.list(), "Automate 2.0 off, Chests 1.0 on, Notes on")
	same(t, "status off", w.status(mod("2.1")), "update installed_disabled")
	w.install(mod("2.1"))
	same(t, "updated", w.list(), "Automate 2.1 off, Chests 1.0 on, Notes on")
	w.toggle("Automate", true)
	same(t, "back in its place", w.tree("Mods/Automation/Machines"),
		"Automate/config.json=MINE Automate/manifest.json="+smapi("p.automate", "Automate", "2.1"))
	if exists(filepath.Join(w.dir, "Mods", "Automate")) {
		t.Error("there is a second copy")
	}
	w.remove("Automate")
	same(t, "removed", w.list(), "Chests 1.0 on, Notes on")

	// Two copies, as version 0.2.0 made them: SMAPI loads neither. The one
	// with the settings stays.
	w.put(map[string]string{
		"Mods/Automate/manifest.json":            smapi("p.automate", "Automate", "2.1"),
		"Mods/Automation/Automate/manifest.json": smapi("p.automate", "Automate", "2.0"),
		"Mods/Automation/Automate/config.json":   "MINE",
	})
	w.install(mod("2.2"))
	same(t, "one copy", w.list(), "Automate 2.2 on, Chests 1.0 on, Notes on")
	exist(t, w.dir, "Mods/Automation/Automate/config.json")
}

func TestStardewSameFolderName(t *testing.T) {
	w := stardew(t)
	look := map[string]string{"Main/[CP] Look/manifest.json": smapi("a.main", "Look", "1.0"), "Optional/[CP] Look/manifest.json": smapi("a.extra", "Extra", "1.0")}
	w.install(modZip{"Look.zip", "*", look})
	same(t, "one download", w.list(), "Extra 1.0 on, Look 1.0 on")

	// Two downloads that are installed together do not get in each other's way.
	assets := func(id string) modZip {
		return modZip{id + ".zip", "*", map[string]string{"Assets/manifest.json": smapi("a."+id, id, "1.0")}}
	}
	w.install(assets("first"), assets("second"))
	same(t, "together", w.list(), "Extra 1.0 on, first 1.0 on, Look 1.0 on, second 1.0 on")

	// Later the player is asked.
	w.put(map[string]string{"Mods/Assets/config.json": "FIRST"})
	same(t, "different mod", w.status(assets("third")), "new replaces=first!")
	undo := w.undoable(func() { w.install(assets("third")) })
	same(t, "replaced", w.list(), "Extra 1.0 on, Look 1.0 on, second 1.0 on, third 1.0 on")
	if exists(filepath.Join(w.dir, "Mods", "Assets", "config.json")) {
		t.Error("the settings of another mod were taken over")
	}
	undo()
	same(t, "undone", w.list(), "Extra 1.0 on, first 1.0 on, Look 1.0 on, second 1.0 on")

	// A folder that only sorts mods is not replaced either.
	w.put(map[string]string{"Mods/Farm/Cows/manifest.json": smapi("a.cows", "Cows", "1.0")})
	farm := modZip{"Farm.zip", "*", map[string]string{"Farm/manifest.json": smapi("a.farm", "Farm", "1.0")}}
	same(t, "sorting folder", w.status(farm), "new")
	w.install(farm)
	same(t, "both there", w.list(), "Cows 1.0 on, Extra 1.0 on, Farm 1.0 on, first 1.0 on, Look 1.0 on, second 1.0 on")
}

func TestStardewVariants(t *testing.T) {
	w := stardew(t)
	pack := func(pick, v string) modZip {
		return modZip{"Portraits " + v + ".zip", pick, map[string]string{
			"Anime Style/[CP] Portraits/manifest.json":   smapi("a.port", "Portraits", v),
			"Anime Style/[CP] Portraits/look.txt":        "anime",
			"Vanilla Style/[CP] Portraits/manifest.json": smapi("a.port", "Portraits", v),
			"Vanilla Style/[CP] Portraits/look.txt":      "vanilla"}}
	}
	src, f := w.source(pack("*", "1.0"))
	src.Close()
	if len(f) != 2 || f[0].ModID != f[1].ModID || f[0].Key == f[1].Key || !slices.Contains([]string{"Anime Style", "Vanilla Style"}, f[0].Variant) || f[0].Variant == f[1].Variant {
		t.Fatalf("variants = %+v", f)
	}
	same(t, "new", w.status(pack("Anime Style/[CP] Portraits", "1.0")), "new")
	w.install(pack("Anime Style/[CP] Portraits", "1.0"))
	same(t, "same version", w.status(pack("Vanilla Style/[CP] Portraits", "1.0")), "installed")
	same(t, "update", w.status(pack("Vanilla Style/[CP] Portraits", "1.1")), "update pick_variant!")
	w.install(pack("Vanilla Style/[CP] Portraits", "1.1"))
	same(t, "one of them", w.list()+"|"+w.tree("Mods/[CP] Portraits/look.txt"), "Portraits 1.1 on|.=vanilla")
}

func TestStardewProtonHint(t *testing.T) {
	w := stardew(t)
	_, loc, _ := w.open()
	code := "smapi_proton"
	if runtime.GOOS == "windows" {
		code = "smapi_launch"
	}
	if !slices.ContainsFunc(loc.Notes, func(n Note) bool { return n.Code == code }) {
		t.Errorf("notes = %+v", loc.Notes)
	}
}

func TestRimWorldSwitchedOff(t *testing.T) {
	env, dir := steamWorld(t, 294100, "RimWorld", "RimWorldWin64.exe", "Mods/")
	w := profWorld{t, 294100, env, dir}
	mod := func(name, id, v string) modZip {
		return modZip{name + ".zip", "*", map[string]string{"Mod/About/About.xml": `<ModMetaData><packageId>` + id + `</packageId><name>` + name + `</name><modVersion>` + v + `</modVersion></ModMetaData>`}}
	}
	w.install(mod("HugsLib", "a.hugs", "1.0"))
	w.toggle("HugsLib", false)
	same(t, "update", w.status(mod("HugsLib", "a.hugs", "1.1")), "update installed_disabled")
	w.install(mod("HugsLib", "a.hugs", "1.1"))
	same(t, "list", w.list(), "HugsLib 1.1 off")
	w.toggle("HugsLib", true)
	same(t, "other mod", w.status(mod("Other", "a.other", "1.0")), "new replaces=HugsLib!")
}

func TestBannerlordOfficialModules(t *testing.T) {
	env, dir := steamWorld(t, 261550, "Mount & Blade II Bannerlord", "bin/Win64_Shipping_Client/Bannerlord.exe")
	w := profWorld{t, 261550, env, dir}
	w.put(map[string]string{
		"Modules/Native/SubModule.xml":    `<Module><Id value="Native"/><Name value="Native"/></Module>`, // known by name
		"Modules/NavalDLC/SubModule.xml":  `<Module><Id value="NavalDLC"/><Name value="Naval"/><ModuleType value="OfficialOptional"/></Module>`,
		"Modules/SandBox/SubModule.xml":   `<Module><Id value="Sandbox"/><Name value="Sandbox"/><ModuleType value="Official"/></Module>`,
		"Modules/Harmony/SubModule.xml":   `<Module><Id value="Harmony"/><Name value="Harmony"/><ModuleType value="Community"/></Module>`,
		"Modules/StoryMode/SubModule.xml": `broken`,
	})
	g, loc, m := w.open()
	for _, it := range g.Installed(loc, m) {
		if want := it.Name != "Harmony"; it.Builtin != want || it.CanToggle == want {
			t.Errorf("%s: builtin %v, can be switched %v", it.Name, it.Builtin, it.CanToggle)
		}
	}
	same(t, "replacing one", w.status(modZip{"Naval.zip", "*", map[string]string{"NavalDLC/SubModule.xml": `<Module><Id value="NavalDLC"/></Module>`}}), "unsupported official_module")
}

// ---------- The Sims 4 ----------

func sims(t *testing.T) (profWorld, string) {
	docs := t.TempDir()
	t.Setenv("ANYINSTALL_DOCUMENTS", docs)
	env, _ := steamWorld(t, 1222670, "The Sims 4", "Game/Bin/TS4_x64.exe")
	root := filepath.Join(docs, "Electronic Arts", "Die Sims 4")
	touch(t, root, "Options.ini", "Mods/Resource.cfg", "Tray/")
	return profWorld{t, 1222670, env, root}, root
}

func TestSimsVersion(t *testing.T) {
	for in, want := range map[string]string{
		"McCmdCenter_AllModules_2025_8_0": "McCmdCenter_AllModules|2025.8.0",
		"Hair_01_02":                      "Hair_01_02|",
		"Cool Mod v2":                     "Cool Mod v2|",
		"Cool Mod_v2_1":                   "Cool Mod|2.1",
		"UI Cheats 1.45b":                 "UI Cheats|1.45b",
		"2025_8_0":                        "2025_8_0|",
		"Dress 12":                        "Dress 12|",
	} {
		n, v := simsVersion(in)
		same(t, in, n+"|"+v, want)
	}
}

func TestSimsUpdateRemovesOldFiles(t *testing.T) {
	w, _ := sims(t)
	mod := func(v, n string) modZip {
		return modZip{"Cool Mod " + v + ".zip", "*", map[string]string{"CoolMod_" + n + ".package": n, "CoolMod.ts4script": n}}
	}
	w.install(mod("1.0", "v1"))
	w.put(map[string]string{"Mods/Cool Mod/settings.cfg": "MINE", "Mods/Cool Mod/mine.package": "added"})
	same(t, "status", w.status(mod("2.0", "v2")), "update")
	undo := w.undoable(func() { w.install(mod("2.0", "v2")) })
	same(t, "updated", w.tree("Mods"), "Cool Mod/CoolMod.ts4script=v2 Cool Mod/CoolMod_v2.package=v2 Cool Mod/mine.package=added Cool Mod/settings.cfg=MINE Resource.cfg=")
	same(t, "list", w.list(), "Cool Mod 2.0 on")
	undo()
	same(t, "undone", w.tree("Mods/Cool Mod")+"|"+w.list(), "CoolMod.ts4script=v1 CoolMod_v1.package=v1 mine.package=added settings.cfg=MINE|Cool Mod 1.0 on")
}

// A folder of version 0.2.0 or one the player made is known by its name.
func TestSimsUpdateOfUnknownFolder(t *testing.T) {
	w, _ := sims(t)
	w.put(map[string]string{
		"Mods/McCmdCenter_AllModules_2025_8_0/mc_cmd_center.ts4script":  "8",
		"Mods/McCmdCenter_AllModules_2025_8_0/mc_cmd_center.package":    "8",
		"Mods/McCmdCenter_AllModules_2025_8_0/mc_settings.cfg":          "MINE",
		"Mods/McCmdCenter_AllModules_2025_8_0/mc_woohoo_v2_1.ts4script": "8",
	})
	next := modZip{"McCmdCenter_AllModules_2026_1_0.zip", "*", map[string]string{
		"mc_cmd_center.ts4script": "1", "mc_cmd_center.package": "1", "mc_woohoo_v2_2.ts4script": "1"}}
	same(t, "status", w.status(next), "update")
	w.install(next)
	same(t, "files", w.tree("Mods"), "McCmdCenter_AllModules_2025_8_0/mc_cmd_center.package=1 McCmdCenter_AllModules_2025_8_0/mc_cmd_center.ts4script=1 "+
		"McCmdCenter_AllModules_2025_8_0/mc_settings.cfg=MINE McCmdCenter_AllModules_2025_8_0/mc_woohoo_v2_2.ts4script=1 Resource.cfg=")
	same(t, "list", w.list(), "McCmdCenter_AllModules 2026.1.0 on")
	same(t, "same again", w.status(next), "installed")
	same(t, "newer", w.status(modZip{"McCmdCenter_AllModules_2026_2_0.zip", "*", next.files}), "update")
}

// The same script in a folder with another name: two copies break the game.
func TestSimsSameScript(t *testing.T) {
	w, _ := sims(t)
	w.put(map[string]string{
		"Mods/MCCC/mc_cmd_center.ts4script": "8", "Mods/MCCC/mc_settings.cfg": "MINE",
		"Mods/Mixed/mc_cmd_center.package": "8", "Mods/Mixed/hair.package": "H",
	})
	next := modZip{"McCmdCenter_AllModules_2026_1_0.zip", "*", map[string]string{"mc_cmd_center.ts4script": "1", "mc_cmd_center.package": "1"}}
	same(t, "status", w.status(next), "new replaces=MCCC!")
	w.install(next)
	same(t, "files", w.tree("Mods"), "MCCC/mc_cmd_center.package=1 MCCC/mc_cmd_center.ts4script=1 MCCC/mc_settings.cfg=MINE Mixed/hair.package=H Mixed/mc_cmd_center.package=8 Resource.cfg=")
	if got := w.list(); !strings.Contains(got, "McCmdCenter_AllModules 2026.1.0 on") || strings.Contains(got, "MCCC ") {
		t.Errorf("list = %s", got)
	}
	// Packages of the same name are often just that.
	same(t, "package", w.status(modZip{"Hair.zip", "*", map[string]string{"hair.package": ""}}), "new")
}

func TestSimsSwitchedOff(t *testing.T) {
	w, root := sims(t)
	mod := func(v string) modZip {
		return modZip{"Cool Mod " + v + ".zip", "*", map[string]string{"cool.package": v, "cool" + v + ".ts4script": v, "lot.trayitem": v}}
	}
	w.install(mod("1.0"))
	same(t, "installed", w.tree("Tray"), "lot.trayitem=1.0")
	w.toggle("Cool Mod", false)
	same(t, "off", w.tree("Mods")+w.tree("Tray"), "Resource.cfg=")
	same(t, "status", w.status(mod("1.1")), "update installed_disabled")
	w.install(mod("1.1"))
	same(t, "updated", w.list()+"|"+w.tree("Mods")+w.tree("Tray"), "Cool Mod 1.1 off|Resource.cfg=")
	w.toggle("Cool Mod", true)
	same(t, "on", w.list()+"|"+w.tree("Mods/Cool Mod")+"|"+w.tree("Tray"), "Cool Mod 1.1 on|cool.package=1.1 cool1.1.ts4script=1.1|lot.trayitem=1.1")
	w.remove("Cool Mod")
	same(t, "removed", w.list()+"|"+w.tree("Mods")+w.tree("Tray")+w.tree(filepath.Join(root, "Mods_disabled")), "|Resource.cfg=")
}

// The Tray folder is the player's library.
func TestSimsLibraryIsNoMod(t *testing.T) {
	w, _ := sims(t)
	mine := map[string]string{
		"Tray/0x00000001!0x0a1b2c3d4e5f6071.householdbinary": "1", "Tray/0x00000001!0x0a1b2c3d4e5f6071.trayitem": "1",
		"Tray/0x00000002!0x0a1b2c3d4e5f6071.hhi": "1"}
	w.put(mine)
	same(t, "list", w.list(), "")
	// A house from a download can still be switched and removed.
	w.install(modZip{"Beach House.zip", "*", map[string]string{"0x1!0x2.trayitem": "", "0x1!0x2.blueprint": ""}})
	same(t, "with a house", w.list(), "Beach House on")
	it, _, _ := w.mod("Beach House")
	if len(it.Paths) != 2 {
		t.Errorf("paths = %v", it.Paths)
	}
	w.toggle("Beach House", false)
	same(t, "house off", w.list(), "Beach House off")
	w.toggle("Beach House", true)
	w.remove("Beach House")
	same(t, "house gone", w.list()+"|"+w.tree("Tray"), "|0x00000001!0x0a1b2c3d4e5f6071.householdbinary=1 0x00000001!0x0a1b2c3d4e5f6071.trayitem=1 0x00000002!0x0a1b2c3d4e5f6071.hhi=1")
	// What version 0.2.0 has switched off can be brought back.
	w.put(map[string]string{"Tray_disabled/0x3!0x4.hhi": "1"})
	same(t, "old file", w.list(), "0x3!0x4 off")
	w.toggle("0x3!0x4", true)
	exist(t, w.dir, "Tray/0x3!0x4.hhi")
	same(t, "back in the library", w.list(), "")
}

func TestSimsVariantsAndLooseFiles(t *testing.T) {
	w, _ := sims(t)
	pack := func(pick, v string) modZip {
		return modZip{"Hair Pack.zip", pick, map[string]string{"Hair Pack/Blond/hair.package": "blond" + v, "Hair Pack/Black/hair.package": "black" + v}}
	}
	src, f := w.source(pack("*", ""))
	src.Close()
	if len(f) != 2 || f[0].Group == "" || f[0].Group != f[1].Group || f[0].ModID == f[1].ModID {
		t.Fatalf("variants = %+v", f)
	}
	w.install(pack("Hair Pack/Blond", ""))
	same(t, "blond", w.list()+"|"+w.tree("Mods"), "Hair Pack (Blond) on|Hair Pack (Blond)/hair.package=blond Resource.cfg=")
	same(t, "black", w.status(pack("Hair Pack/Black", "")), "new replaces=Hair Pack (Blond)!")
	w.install(pack("Hair Pack/Black", ""))
	same(t, "changed", w.list()+"|"+w.tree("Mods"), "Hair Pack (Black) on|Hair Pack (Black)/hair.package=black Resource.cfg=")

	// A single file, whose new version has another name.
	file := func(name, text string) modZip { return modZip{name, "*", map[string]string{"": text}} }
	w.install(file("Dress_v1.0.package", "1"))
	same(t, "file", w.status(file("Dress_v1.1.package", "2")), "update")
	w.install(file("Dress_v1.1.package", "2"))
	same(t, "one dress", w.list()+"|"+w.tree("Mods"), "Dress 1.1 on, Hair Pack (Black) on|Dress_v1.1.package=2 Hair Pack (Black)/hair.package=black Resource.cfg=")

	// x.package and x.ts4script are one mod.
	w.put(map[string]string{"Mods/Lamp.package": "", "Mods/Lamp.ts4script": ""})
	same(t, "pair", w.list(), "Dress 1.1 on, Hair Pack (Black) on, Lamp on")
	w.toggle("Lamp", false)
	exist(t, w.dir, "Mods_disabled/Lamp.package", "Mods_disabled/Lamp.ts4script")
}

// ---------- Euro Truck Simulator 2, American Truck Simulator ----------

func trucks(t *testing.T) (profWorld, string) {
	docs := t.TempDir()
	t.Setenv("ANYINSTALL_DOCUMENTS", docs)
	env, _ := steamWorld(t, 227300, "Euro Truck Simulator 2", "bin/win_x64/eurotrucks2.exe")
	root := filepath.Join(docs, "Euro Truck Simulator 2")
	touch(t, root, "mod/", "config.cfg")
	return profWorld{t, 227300, env, root}, root
}

func TestTruckModPerGameVersion(t *testing.T) {
	w, _ := trucks(t)
	pack := func(pick, v string) modZip {
		return modZip{"Truck " + v + ".zip", pick, map[string]string{"1.50/truck.scs": "50 " + v, "1.51/truck.scs": "51 " + v}}
	}
	src, f := w.source(pack("*", "5.0"))
	src.Close()
	if len(f) != 2 || f[0].ModID != f[1].ModID || f[0].Variant == f[1].Variant || f[0].Key == f[1].Key {
		t.Fatalf("variants = %+v", f)
	}
	w.install(pack("1.50", "5.0"))
	same(t, "1.50", w.tree("mod"), "truck.scs=50 5.0")
	same(t, "same version", w.status(pack("1.51", "5.0")), "installed")
	w.toggle("truck", false)
	same(t, "update", w.status(pack("1.51", "5.1")), "update installed_disabled")
	w.install(pack("1.51", "5.1"))
	same(t, "stays off", w.list()+"|"+w.tree("mod")+"|"+w.tree("mod_disabled"), "truck 5.1 off||truck.scs=51 5.1")
	w.toggle("truck", true)
	same(t, "on", w.tree("mod"), "truck.scs=51 5.1")
	same(t, "no version", w.status(modZip{"Truck.zip", "*", map[string]string{"truck.scs": "x"}}), "installed")
	w.install(modZip{"Truck.zip", "*", map[string]string{"truck.scs": "x"}})
	same(t, "version forgotten", w.list(), "truck on")

	// A mod that is the download itself.
	self := modZip{"Rain 4.2.scs", "*", map[string]string{"": "rain"}}
	same(t, "rain", w.status(self), "new")
	w.install(self)
	same(t, "rain installed", w.status(self), "installed")
}

func TestTruckModsInTheSandbox(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Flatpak is for Linux")
	}
	t.Setenv("ANYINSTALL_DOCUMENTS", "")
	t.Setenv("XDG_DATA_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, sandbox := range []string{".var/app/com.valvesoftware.Steam", "snap/steam/common", ""} {
		base := filepath.Join(home, filepath.FromSlash(sandbox), ".local", "share")
		st := filepath.Join(base, "Steam")
		touch(t, st, "steamapps/common/Euro Truck Simulator 2/bin/linux_x64/eurotrucks2")
		w := profWorld{t: t, id: 227300, env: &Env{Steam: &steam.Steam{Root: st, Libraries: []string{st}}}}
		w.put(map[string]string{filepath.Join(st, "steamapps", "appmanifest_227300.acf"): `"AppState" { "appid" "227300" "name" "Euro Truck Simulator 2" "installdir" "Euro Truck Simulator 2" }`})
		_, loc, _ := w.open()
		same(t, "sandbox "+sandbox, loc.ModsDir, filepath.Join(base, "Euro Truck Simulator 2", "mod"))
	}
}

// ---------- Kenshi ----------

func TestKenshiFolderName(t *testing.T) {
	env, dir := steamWorld(t, 233860, "Kenshi", "kenshi_x64.exe", "mods/")
	w := profWorld{t, 233860, env, dir}
	w.install(modZip{"Better UI-12-1-0-1700000000.zip", "*", map[string]string{"BetterUI.mod": "1", "gui/a.png": ""}})
	same(t, "flat", w.tree("mods"), "BetterUI/BetterUI.mod=1 BetterUI/gui/a.png=")
	w.install(modZip{"Roads.zip", "*", map[string]string{"Roads v1.2/roads.mod": "1", "Roads v1.2/readme.txt": ""}})
	exist(t, dir, "mods/roads/roads.mod")

	// Installed by version 0.2.0 where the game does not find it.
	w.put(map[string]string{"mods/Big City/BigCity.mod": "old"})
	city := modZip{"Big City-9-1-1-1700000000.zip", "*", map[string]string{"BigCity.mod": "new"}}
	if st := w.status(city); strings.HasPrefix(st, "new") {
		t.Errorf("old folder not recognised: %s", st)
	}
	w.install(city)
	same(t, "moved", w.tree("mods/BigCity")+"|"+w.tree("mods/Big City"), "BigCity.mod=new|")

	// Several .mod files: nothing to go by. Other games keep the name.
	src, f := w.source(modZip{"Pack.zip", "*", map[string]string{"Pack/a.mod": "", "Pack/b.mod": ""}})
	src.Close()
	if len(f) != 1 || f[0].Folder != "Pack" {
		t.Errorf("two .mod files: %+v", f)
	}
	if f := analyze(t, NewGeneric(4000), "Better UI.zip", map[string]string{"BetterUI.mod": ""}); len(f) != 1 || f[0].Folder != "Better UI" {
		t.Errorf("another game: %+v", f)
	}
}
