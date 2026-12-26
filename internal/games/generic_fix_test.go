package games

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
)

// tree lists the files below root with their content, without the backups.
func tree(root string) string {
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Name() == "AnyInstall-Backup" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			b, _ := os.ReadFile(p)
			out = append(out, filepath.ToSlash(rel)+"="+string(b))
		}
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func wantTree(t *testing.T, what, root string, want ...string) {
	t.Helper()
	sort.Strings(want)
	if got := tree(root); got != strings.Join(want, "\n") {
		t.Errorf("%s:\n%s\nwant\n%s", what, got, strings.Join(want, "\n"))
	}
}

// located creates a game with the files and returns it, ready to use.
func located(t *testing.T, appID int, name string, files ...string) (*Generic, Location, string) {
	t.Helper()
	env, dir := steamWorld(t, appID, name, files...)
	g := NewGeneric(appID)
	loc := g.Locate(env)
	if !loc.Found {
		t.Fatalf("%s not found", name)
	}
	return g, loc, dir
}

func bepinexGame(t *testing.T) (*Generic, Location, string) {
	t.Helper()
	g, loc, dir := located(t, 4001, "Unity Game", "Game.exe", "BepInEx/core/BepInEx.dll")
	os.Remove(filepath.Join(dir, "Game.exe"))
	os.Remove(filepath.Join(dir, "BepInEx", "core", "BepInEx.dll")) // keeps the trees short
	return g, loc, dir
}

func scanOne(t *testing.T, g *Generic, loc Location, name string, files map[string]string) (string, string, []Note) {
	t.Helper()
	found := analyze(t, g, name, files)
	if len(found) != 1 {
		t.Fatalf("%s: found %+v", name, found)
	}
	m := Manager(loc)
	return g.Status(loc, g.Installed(loc, m), found[0], m)
}

// wantStatus checks status, installed version and the codes of the notes.
// needs_loader is left out, as the tests remove the loader.
func wantStatus(t *testing.T, g *Generic, loc Location, name string, files map[string]string, want string) {
	t.Helper()
	st, have, notes := scanOne(t, g, loc, name, files)
	got := st + " " + have
	for _, n := range notes {
		if n.Code != "needs_loader" {
			got += " " + n.Code + n.Params["mod"]
			if (n.Code == "replaces") != n.Untick {
				t.Errorf("%s: Untick of %s is %v", name, n.Code, n.Untick)
			}
		}
	}
	if got != want {
		t.Errorf("%s: %q, want %q", name, got, want)
	}
}

func named(t *testing.T, g *Generic, loc Location, name string) Installed {
	t.Helper()
	var all []string
	for _, it := range g.Installed(loc, Manager(loc)) {
		if it.Name == name {
			return it
		}
		all = append(all, it.Name)
	}
	t.Fatalf("%q is not in the list %q", name, all)
	return Installed{}
}

// list is "name version +" for mods that are on and "name version -" for
// those that are off.
func list(g *Generic, loc Location) string {
	var out []string
	for _, it := range g.Installed(loc, Manager(loc)) {
		state := "-"
		if it.Enabled {
			state = "+"
		}
		out = append(out, it.Name+" "+it.Version+state)
	}
	return strings.Join(out, ", ")
}

func setEnabled(t *testing.T, g *Generic, loc Location, name string, on bool) {
	t.Helper()
	if err := g.SetEnabled(loc, named(t, g, loc, name), on); err != nil {
		t.Fatal(err)
	}
}

// removeMod does what the server does with "remove".
func removeMod(t *testing.T, g *Generic, loc Location, name string) {
	t.Helper()
	for _, p := range named(t, g, loc, name).Paths {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
}

// nextSecond waits, because installs of the same second have no order.
func nextSecond() { time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second))) }

func thunder(name, version string, deps ...string) string {
	d := `"BepInEx-BepInExPack-5.4.2100"`
	if len(deps) > 0 {
		d = `"` + strings.Join(deps, `","`) + `"`
	}
	return `{"name":"` + name + `","version_number":"` + version + `","dependencies":[` + d + `]}`
}

// ---------- Unreal ----------

func TestUnrealModsAreNotNamedAfterTheGame(t *testing.T) {
	g, loc, dir := located(t, 990080, "Hogwarts Legacy", "HogwartsLegacy.exe", "Phoenix/Content/Paks/pakchunk0-WindowsNoEditor.pak")
	mods := filepath.Join(dir, "Phoenix", "Content", "Paks", "~mods")
	broom := map[string]string{"Phoenix/Content/Paks/~mods/Broom_P.pak": "broom"}
	sky := map[string]string{"Phoenix/Content/Paks/~mods/Sky_P.pak": "sky"}
	installGeneric(t, g, loc, "Better Broom-10-1-0-1700000000.zip", broom)
	wantStatus(t, g, loc, "Better Sky-11-1-0-1700000000.zip", sky, "new ")
	installGeneric(t, g, loc, "Better Sky-11-1-0-1700000000.zip", sky)
	installGeneric(t, g, loc, "Wind.zip", map[string]string{"~mods/Wind_P.pak": "wind"})
	installGeneric(t, g, loc, "Rain.zip", map[string]string{"Hogwarts Legacy/Phoenix/Content/Paks/Rain_P.pak": "rain"})
	installGeneric(t, g, loc, "Snow.zip", map[string]string{"Main/Snow_P.pak": "snow"})
	installGeneric(t, g, loc, "Fog v2.zip", map[string]string{"Dense Fog/Paks/~mods/Fog_P.pak": "fog"})
	wantTree(t, "all mods", mods, "Better Broom/Broom_P.pak=broom", "Better Sky/Sky_P.pak=sky", "Wind/Wind_P.pak=wind",
		"Rain/Rain_P.pak=rain", "Snow/Snow_P.pak=snow", "Dense Fog/Fog_P.pak=fog")
	wantStatus(t, g, loc, "Better Sky-11-1-1-1700000000.zip", sky, "update 1.0")
}

func TestUnrealModInstalledAsPhoenix(t *testing.T) {
	g, loc, dir := located(t, 990080, "Hogwarts Legacy", "HogwartsLegacy.exe", "Phoenix/Content/Paks/pakchunk0-WindowsNoEditor.pak")
	paks := filepath.Join(dir, "Phoenix", "Content", "Paks")
	// What 0.2.0 made of "Better Sky 1.0".
	write(t, filepath.Join(paks, "~mods", "Phoenix", "Sky_P.pak"), "sky1")
	Manager(loc).SetVersion("phoenix", "1.0")

	broom := map[string]string{"Phoenix/Content/Paks/~mods/Broom_P.pak": "broom"}
	wantStatus(t, g, loc, "Better Broom 3.0.zip", broom, "new ")
	installGeneric(t, g, loc, "Better Broom 3.0.zip", broom)
	exist(t, paks, "~mods/Phoenix/Sky_P.pak")

	// The next version of the same mod takes its place, also when it is off.
	setEnabled(t, g, loc, "Phoenix", false)
	sky := map[string]string{"Phoenix/Content/Paks/~mods/Sky_P.pak": "sky2"}
	wantStatus(t, g, loc, "Better Sky 2.0.zip", sky, "update 1.0 installed_disabled")
	installGeneric(t, g, loc, "Better Sky 2.0.zip", sky)
	wantTree(t, "updated", paks, "pakchunk0-WindowsNoEditor.pak=", "~mods/Better Broom/Broom_P.pak=broom")
	wantTree(t, "still off", paks+"_disabled", "Better Sky/Sky_P.pak=sky2")
}

func TestUnrealVariants(t *testing.T) {
	g, loc, dir := located(t, 4002, "Pak Game", "P.exe", "P/Content/Paks/P.pak")
	describe := func(files ...string) string {
		content := map[string]string{}
		for _, f := range files {
			content[f] = "x"
		}
		var out []string
		keys := map[string]bool{}
		for _, f := range analyze(t, g, "Sky.zip", content) {
			out = append(out, f.ModID+"|"+f.Name+"|"+f.Variant)
			keys[f.Key] = true
		}
		if len(keys) != len(out) {
			t.Errorf("%v: keys are not unique", files)
		}
		sort.Strings(out)
		return strings.Join(out, ", ")
	}
	for _, c := range []struct {
		files []string
		want  string
	}{
		{[]string{"Variant 1/~mods/A_P.pak", "Variant 2/~mods/B_P.pak"}, "sky|Sky|Variant 1, sky|Sky|Variant 2"},
		{[]string{"Dark/Large/A_P.pak", "Dark/Small/A_P.pak", "Light/A_P.pak"}, "sky|Sky|Dark - Large, sky|Sky|Dark - Small, sky|Sky|Light"},
		{[]string{"~mods/Dark/A_P.pak", "~mods/Light/A_P.pak"}, "sky|Sky|Dark, sky|Sky|Light"},
		{[]string{"P/Content/Paks/~mods/A_P.pak", "Other/A_P.pak"}, "sky|Sky|A_P, sky|Sky|Other"},
		// Not alternatives.
		{[]string{"~mods/Sun/Sun_P.pak", "~mods/Moon/Moon_P.pak", "~mods/A_P.pak"}, "moon|Moon|, sky|Sky|, sun|Sun|"},
		{[]string{"Main/A_P.pak", "Optional Stars/B_P.pak"}, "sky - optional stars|Sky - Optional Stars|, sky|Sky|Main"},
	} {
		if got := describe(c.files...); got != c.want {
			t.Errorf("%v:\n%s\nwant\n%s", c.files, got, c.want)
		}
	}
	// Another variant takes the place of the one before.
	files := map[string]string{"Dark/A_P.pak": "dark", "Light/A_P.pak": "light"}
	installOnly(t, g, loc, "Sky.zip", files, "Dark")
	installOnly(t, g, loc, "Sky.zip", files, "Light")
	wantTree(t, "variant", filepath.Join(dir, "P", "Content", "Paks", "~mods"), "Sky/A_P.pak=light")
}

// installOnly installs one of the mods in a download.
func installOnly(t *testing.T, g *Generic, loc Location, name string, files map[string]string, key string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	os.WriteFile(p, zipBytes(files), 0o644)
	src, err := archive.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	ents, _ := src.Entries()
	m := Manager(loc)
	for _, f := range g.Analyze(src, ents) {
		if f.Key != key {
			continue
		}
		plan, err := g.Plan(loc, g.Installed(loc, m), f)
		if err != nil {
			t.Fatal(err)
		}
		tx, _ := m.Begin(g.ID(), "install")
		if err := tx.Apply(src, plan); err != nil {
			t.Fatal(err)
		}
		if err := g.Track(tx, f, plan); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit([]string{name}); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("%s has no %q", name, key)
}

func write(t *testing.T, p, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ---------- BepInEx ----------

func lootPack(version string) map[string]string {
	return map[string]string{"manifest.json": thunder("Loot", version), "plugins/Loot.dll": version, "patchers/LootPatcher.dll": version,
		"assets/x.bundle": version, "config/loot.cfg": "amount=1"}
}

func TestBepInExPatcherBelongsToTheMod(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	installGeneric(t, g, loc, "A-Loot-1.0.0.zip", lootPack("1.0.0"))
	write(t, filepath.Join(dir, "BepInEx", "config", "loot.cfg"), "amount=99")
	write(t, filepath.Join(dir, "BepInEx", "plugins", "A-Loot", "state.json"), "by the mod")
	if got := list(g, loc); got != "Loot 1.0.0+" {
		t.Errorf("list: %s", got)
	}
	setEnabled(t, g, loc, "Loot", false)
	wantTree(t, "off", dir, "BepInEx/config/loot.cfg=amount=99", "BepInEx/patchers_disabled/A-Loot/LootPatcher.dll=1.0.0",
		"BepInEx/plugins_disabled/A-Loot/Loot.dll=1.0.0", "BepInEx/plugins_disabled/A-Loot/assets/x.bundle=1.0.0",
		"BepInEx/plugins_disabled/A-Loot/state.json=by the mod")

	// The update stays off, in one piece, and keeps the player's settings.
	wantStatus(t, g, loc, "A-Loot-1.1.0.zip", lootPack("1.1.0"), "update 1.0.0 installed_disabled")
	installGeneric(t, g, loc, "A-Loot-1.1.0.zip", lootPack("1.1.0"))
	off := []string{"BepInEx/config/loot.cfg=amount=99", "BepInEx/patchers_disabled/A-Loot/LootPatcher.dll=1.1.0",
		"BepInEx/plugins_disabled/A-Loot/Loot.dll=1.1.0", "BepInEx/plugins_disabled/A-Loot/assets/x.bundle=1.1.0"}
	wantTree(t, "updated", dir, off...)
	if got := list(g, loc); got != "Loot 1.1.0-" {
		t.Errorf("list: %s", got)
	}
	setEnabled(t, g, loc, "Loot", true)
	setEnabled(t, g, loc, "Loot", false)
	setEnabled(t, g, loc, "Loot", true)
	wantTree(t, "on", dir, strings.Split(strings.ReplaceAll(strings.Join(off, "\n"), "_disabled", ""), "\n")...)
	removeMod(t, g, loc, "Loot")
	wantTree(t, "removed", dir, "BepInEx/config/loot.cfg=amount=99")
	if got := list(g, loc); got != "" {
		t.Errorf("list after removing: %s", got)
	}

}

func TestBepInExModWithOnlyAPatcher(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	pack := map[string]string{"manifest.json": thunder("Fix", "1.0.0"), "patchers/Fix.dll": "x"}
	installGeneric(t, g, loc, "A-Fix-1.0.0.zip", pack)
	wantStatus(t, g, loc, "A-Fix-1.0.0.zip", pack, "installed 1.0.0")
	wrapped := map[string]string{"manifest.json": thunder("Wrapped", "2.0.0"), "BepInEx/patchers/W/W.dll": "x"}
	installGeneric(t, g, loc, "A-Wrapped-2.0.0.zip", wrapped)
	wantStatus(t, g, loc, "A-Wrapped-2.0.0.zip", wrapped, "installed 2.0.0")
	if got := list(g, loc); got != "Fix 1.0.0+, Wrapped 2.0.0+" {
		t.Errorf("list: %s", got)
	}
	setEnabled(t, g, loc, "Fix", false)
	setEnabled(t, g, loc, "Wrapped", false)
	wantTree(t, "off", dir, "BepInEx/patchers_disabled/A-Fix/Fix.dll=x", "BepInEx/patchers_disabled/W/W.dll=x")
}

// Mods from 0.2.0 or put there by hand are only known by their files.
func TestBepInExModsWithoutRecords(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	bep := filepath.Join(dir, "BepInEx")
	write(t, filepath.Join(bep, "plugins", "Loot", "Loot.dll"), "1.0.0")
	write(t, filepath.Join(bep, "patchers", "Loot", "LootPatcher.dll"), "1.0.0")
	write(t, filepath.Join(bep, "patchers", "Alone.dll"), "x")
	Manager(loc).SetVersion("Loot", "1.0.0")
	if got := list(g, loc); got != "Alone +, Loot 1.0.0+" {
		t.Fatalf("list: %s", got)
	}
	setEnabled(t, g, loc, "Loot", false)
	exist(t, bep, "plugins_disabled/Loot/Loot.dll", "patchers_disabled/Loot/LootPatcher.dll")
	if got := list(g, loc); got != "Alone +, Loot 1.0.0-" {
		t.Errorf("list: %s", got)
	}

	// 0.2.0 left the patcher on. That still is one mod.
	os.Rename(filepath.Join(bep, "patchers_disabled", "Loot"), filepath.Join(bep, "patchers", "Loot"))
	if got := list(g, loc); got != "Alone +, Loot 1.0.0+" {
		t.Errorf("half switched off: %s", got)
	}
	setEnabled(t, g, loc, "Loot", false)

	// The author is new in the name of the folder. The old folder must go.
	wantStatus(t, g, loc, "A-Loot-1.1.0.zip", lootPack("1.1.0"), "update 1.0.0 installed_disabled")
	before := tree(bep)
	installGeneric(t, g, loc, "A-Loot-1.1.0.zip", lootPack("1.1.0"))
	if _, err := Manager(loc).UndoLast(); err != nil {
		t.Fatal(err)
	}
	wantTree(t, "undone", bep, strings.Split(before, "\n")...)
	wantStatus(t, g, loc, "A-Loot-1.1.0.zip", lootPack("1.1.0"), "update 1.0.0 installed_disabled")
	installGeneric(t, g, loc, "A-Loot-1.1.0.zip", lootPack("1.1.0"))
	if got := list(g, loc); got != "Alone +, Loot 1.1.0-" {
		t.Errorf("updated: %s", got)
	}
	wantTree(t, "updated", bep, "config/loot.cfg=amount=1", "patchers/Alone.dll=x", "patchers_disabled/A-Loot/LootPatcher.dll=1.1.0",
		"plugins_disabled/A-Loot/Loot.dll=1.1.0", "plugins_disabled/A-Loot/assets/x.bundle=1.1.0")

	// 0.2.0 could split a mod into an active and a switched off half.
	write(t, filepath.Join(bep, "plugins", "Split", "Split.dll"), "2")
	write(t, filepath.Join(bep, "plugins_disabled", "Split", "assets", "x"), "2")
	installGeneric(t, g, loc, "Split 3.0.zip", map[string]string{"Split/Split.dll": "3", "Split/assets/x": "3"})
	if got := list(g, loc); got != "Alone +, Loot 1.1.0-, Split 3.0+" {
		t.Errorf("list: %s", got)
	}
}

func TestThunderstoreAuthors(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	plugins := filepath.Join(dir, "BepInEx", "plugins")
	// Installed by 0.2.0.
	write(t, filepath.Join(plugins, "MoreItems", "Anna.dll"), "1")
	Manager(loc).SetVersion("moreitems", "1.0.0")
	pack := func(version, dll string) map[string]string {
		return map[string]string{"manifest.json": thunder("MoreItems", version), "README.md": "", dll: version}
	}
	wantStatus(t, g, loc, "Bert-MoreItems-2.0.0.zip", pack("2.0.0", "Bert.dll"), "new ")
	installGeneric(t, g, loc, "Bert-MoreItems-2.0.0 (1).zip", pack("2.0.0", "Bert.dll"))
	exist(t, plugins, "MoreItems/Anna.dll", "Bert-MoreItems/Bert.dll")
	wantStatus(t, g, loc, "Anna-MoreItems-1.1.0.zip", pack("1.1.0", "Anna.dll"), "update 1.0.0")
	installGeneric(t, g, loc, "Anna-MoreItems-1.1.0.zip", pack("1.1.0", "Anna.dll"))
	if _, err := os.Stat(filepath.Join(plugins, "MoreItems")); err == nil {
		t.Error("the folder without the author is still there")
	}
	// Both have the same name, so the list shows their folders.
	if got := list(g, loc); got != "Anna-MoreItems 1.1.0+, Bert-MoreItems 2.0.0+" {
		t.Errorf("list: %s", got)
	}
	// A renamed download does not tell the author.
	wantStatus(t, g, loc, "items.zip", pack("2.1.0", "Bert.dll"), "update 2.0.0")

	for file, want := range map[string]string{
		"Anna-MoreItems-1.0.0": "Anna", "Anna-MoreItems": "Anna", "anna_b-moreitems-1.0.0": "anna_b",
		"MoreItems-1.0.0": "", "MoreItems": "", "Anna-MoreItemsPlus-1.0.0": "", "x": "",
	} {
		if got := thunderAuthor(file, "MoreItems"); got != want {
			t.Errorf("author of %s: %q", file, got)
		}
	}
}

func TestBepInExTreeIsOneMod(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	plugins := filepath.Join(dir, "BepInEx", "plugins")
	v20 := map[string]string{"BepInEx/plugins/EquipmentAndQuickSlots.dll": "2.0", "BepInEx/plugins/OldLib.dll": "2.0",
		"BepInEx/plugins/Slots/icons.png": "2.0", "BepInEx/config/slots.cfg": "n=3"}
	v21 := map[string]string{"BepInEx/plugins/EquipmentAndQuickSlots.dll": "2.1", "BepInEx/config/slots.cfg": "n=3"}
	write(t, filepath.Join(plugins, "ByHand.dll"), "x")
	installGeneric(t, g, loc, "Equipment and Quick Slots-92-2-0-1700000000.zip", v20)
	write(t, filepath.Join(dir, "BepInEx", "config", "slots.cfg"), "n=9")
	wantStatus(t, g, loc, "Equipment and Quick Slots-92-2-0-1700000000.zip", v20, "installed 2.0")
	if got := list(g, loc); got != "ByHand +, Equipment and Quick Slots 2.0+" {
		t.Errorf("list: %s", got)
	}
	wantStatus(t, g, loc, "Equipment and Quick Slots-92-2-1-1700000000.zip", v21, "update 2.0")
	installGeneric(t, g, loc, "Equipment and Quick Slots-92-2-1-1700000000.zip", v21)
	wantTree(t, "updated", filepath.Join(dir, "BepInEx"), "config/slots.cfg=n=9", "plugins/ByHand.dll=x", "plugins/EquipmentAndQuickSlots.dll=2.1")
	setEnabled(t, g, loc, "Equipment and Quick Slots", false)
	installGeneric(t, g, loc, "Equipment and Quick Slots-92-2-2-1700000000.zip", v20)
	wantTree(t, "updated while off", filepath.Join(dir, "BepInEx"), "config/slots.cfg=n=9", "plugins/ByHand.dll=x",
		"plugins_disabled/EquipmentAndQuickSlots.dll=2.0", "plugins_disabled/OldLib.dll=2.0", "plugins_disabled/Slots/icons.png=2.0")
	removeMod(t, g, loc, "Equipment and Quick Slots")
	if got := list(g, loc); got != "ByHand +" {
		t.Errorf("list: %s", got)
	}

	// The same after an install by 0.2.0, which kept no list of the files.
	g, loc, dir = bepinexGame(t)
	plugins = filepath.Join(dir, "BepInEx", "plugins")
	write(t, filepath.Join(plugins, "EquipmentAndQuickSlots.dll"), "2.0")
	write(t, filepath.Join(plugins, "OldLib.dll"), "2.0")
	Manager(loc).SetVersion("equipment and quick slots", "2.0")
	wantStatus(t, g, loc, "Equipment and Quick Slots-92-2-0-1700000000.zip", v20, "installed 2.0")
	setEnabled(t, g, loc, "EquipmentAndQuickSlots", false)
	installGeneric(t, g, loc, "Equipment and Quick Slots-92-2-1-1700000000.zip", v21)
	if _, err := os.Stat(filepath.Join(plugins, "EquipmentAndQuickSlots.dll")); err == nil {
		t.Error("the update switched the mod on")
	}
	exist(t, dir, "BepInEx/plugins_disabled/EquipmentAndQuickSlots.dll")
}

func TestModsSharingAFolder(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	installGeneric(t, g, loc, "One 1.0.zip", map[string]string{"BepInEx/plugins/Team/One.dll": "1", "BepInEx/plugins/Team/one.txt": "1"})
	installGeneric(t, g, loc, "Two 1.0.zip", map[string]string{"BepInEx/plugins/Team/Two.dll": "2"})
	if got := list(g, loc); got != "One 1.0+, Two 1.0+" {
		t.Errorf("list: %s", got)
	}
	setEnabled(t, g, loc, "One", false)
	wantTree(t, "one off", dir, "BepInEx/plugins/Team/Two.dll=2", "BepInEx/plugins_disabled/Team/One.dll=1", "BepInEx/plugins_disabled/Team/one.txt=1")
	removeMod(t, g, loc, "Two")
	if got := list(g, loc); got != "One 1.0-" {
		t.Errorf("list: %s", got)
	}
}

func TestReplacingAnotherMod(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	installGeneric(t, g, loc, "Better Map 1.0.zip", map[string]string{"BepInEx/plugins/Map/Map.dll": "1", "BepInEx/plugins/Map/map.png": "1"})
	// The same files under another name.
	renamed := map[string]string{"BepInEx/plugins/Map/Map.dll": "2"}
	wantStatus(t, g, loc, "Map Reloaded 2.0.zip", renamed, "new  replacesBetter Map")
	installGeneric(t, g, loc, "Map Reloaded 2.0.zip", renamed)
	wantTree(t, "replaced", dir, "BepInEx/plugins/Map/Map.dll=2")
	if got := list(g, loc); got != "Map Reloaded 2.0+" {
		t.Errorf("list: %s", got)
	}
	// A mod that only brings the same library does not replace anything.
	both := map[string]string{"BepInEx/plugins/Sun.dll": "x", "BepInEx/plugins/Lib.dll": "x"}
	installGeneric(t, g, loc, "Sun.zip", both)
	wantStatus(t, g, loc, "Moon.zip", map[string]string{"BepInEx/plugins/Moon.dll": "x", "BepInEx/plugins/Lib.dll": "x"}, "new ")
}

func TestLoaderKeepsSettings(t *testing.T) {
	g, loc, dir := located(t, 892970, "Valheim", "valheim.exe", "valheim_Data/Managed/Assembly-CSharp.dll")
	pack := func(v string) map[string]string {
		return map[string]string{"manifest.json": thunder("BepInExPack_Valheim", v), "README.md": "",
			"BepInExPack_Valheim/BepInEx/core/BepInEx.dll": v, "BepInExPack_Valheim/BepInEx/config/BepInEx.cfg": "default",
			"BepInExPack_Valheim/winhttp.dll": v, "BepInExPack_Valheim/start_game_bepinex.sh": v}
	}
	installGeneric(t, g, loc, "denikson-BepInExPack_Valheim-5.4.2202.zip", pack("5.4.2202"))
	exist(t, dir, "BepInEx/config/BepInEx.cfg")
	write(t, filepath.Join(dir, "BepInEx", "config", "BepInEx.cfg"), "mine")
	installGeneric(t, g, loc, "denikson-BepInExPack_Valheim-5.4.2333.zip", pack("5.4.2333"))
	wantTree(t, "loader", dir, "BepInEx/core/BepInEx.dll=5.4.2333", "BepInEx/config/BepInEx.cfg=mine", "winhttp.dll=5.4.2333",
		// The script has to fit the loader.
		"start_game_bepinex.sh=5.4.2333", "valheim.exe=", "valheim_Data/Managed/Assembly-CSharp.dll=")
}

func TestPluginsFolderIsForTheLoaderOfTheDLL(t *testing.T) {
	g := NewGeneric(4001)
	const bep, melon = "MZ BepInEx.BaseUnityPlugin", "MZ MelonLoader"
	for _, c := range []struct {
		files map[string]string
		want  string // systems that take it
	}{
		{map[string]string{"plugins/Epic.dll": bep, "plugins/lang.json": ""}, "bepinex"},
		{map[string]string{"plugins/Epic/Epic.dll": bep, "config/x.cfg": ""}, "bepinex"},
		{map[string]string{"plugins/Epic.dll": "MZ", "patchers/P.dll": "MZ"}, "bepinex"},
		{map[string]string{"plugins/Epic.dll": "MZ", "config/x.cfg": ""}, "bepinex"},
		{map[string]string{"plugins/Epic.dll": melon}, "melonloader"},
		{map[string]string{"plugins/Epic.dll": "MZ"}, "bepinex melonloader"},
		{map[string]string{"plugins/Epic.dll": "MZ", "userdata/x.cfg": ""}, "melonloader"},
		{map[string]string{"Mods/Epic.dll": "MZ"}, "melonloader modsdir"},
		{map[string]string{"Mods/Epic.dll": bep}, "bepinex modsdir"},
	} {
		found := analyze(t, g, "Epic.zip", c.files)
		if len(found) != 1 {
			t.Errorf("%v: %+v", c.files, found)
			continue
		}
		var got []string
		for _, system := range []string{SysBepInEx, SysMelon, SysModsDir, SysUnreal} {
			if fits(system, found[0]) {
				got = append(got, system)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%v fits %v, want %s", c.files, got, c.want)
		}
	}
	g, loc, dir := bepinexGame(t)
	installGeneric(t, g, loc, "Epic.zip", map[string]string{"plugins/Epic.dll": bep, "Patchers/P.dll": bep, "config/e.cfg": "", "readme.txt": ""})
	wantTree(t, "installed", dir, "BepInEx/plugins/Epic.dll="+bep, "BepInEx/patchers/P.dll="+bep, "BepInEx/config/e.cfg=")
}

func TestFoldersKeepTheirSpelling(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	bep := filepath.Join(dir, "BepInEx")
	write(t, filepath.Join(bep, "plugins", "Shared", "a.txt"), "a")
	write(t, filepath.Join(bep, "config", "cap.cfg"), "mine")
	cap := map[string]string{"bepinex/Plugins/Cap.dll": "1", "bepinex/Plugins/shared/b.txt": "b", "bepinex/CONFIG/Cap.cfg": "default"}
	installGeneric(t, g, loc, "Cap 1.0.zip", cap)
	want := []string{"config/cap.cfg=mine", "plugins/Cap.dll=1", "plugins/Shared/a.txt=a", "plugins/Shared/b.txt=b"}
	wantTree(t, "installed", bep, want...)
	wantStatus(t, g, loc, "Cap 1.0.zip", cap, "installed 1.0")
	nextSecond()
	cap["bepinex/Plugins/cap.dll"] = "2"
	delete(cap, "bepinex/Plugins/Cap.dll")
	installGeneric(t, g, loc, "Cap 2.0.zip", cap)
	want[1] = "plugins/Cap.dll=2"
	wantTree(t, "updated", bep, want...)
	if _, err := Manager(loc).UndoLast(); err != nil {
		t.Fatal(err)
	}
	want[1] = "plugins/Cap.dll=1"
	wantTree(t, "undone", bep, want...)
}

func TestSameNameSameList(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	plugins := filepath.Join(dir, "BepInEx", "plugins")
	write(t, filepath.Join(plugins, "BetterUI", "BetterUI.dll"), "folder")
	write(t, filepath.Join(plugins, "BetterUI.dll"), "file")
	inst := g.Installed(loc, Manager(loc))
	if len(inst) != 2 || inst[0].ID == inst[1].ID || inst[0].ModID != "betterui" || inst[1].ModID != "betterui" {
		t.Fatalf("installed = %+v", inst)
	}
	setEnabled(t, g, loc, "BetterUI.dll", false)
	wantTree(t, "the file is off", filepath.Dir(plugins), "plugins/BetterUI/BetterUI.dll=folder", "plugins_disabled/BetterUI.dll=file")

	t.Setenv("ANYINSTALL_DOCUMENTS", t.TempDir())
	sims, loc, _ := located(t, 1222670, "The Sims 4", "Game/Bin/TS4_x64.exe")
	write(t, filepath.Join(loc.ModsDir, "woohoo.package"), "p")
	write(t, filepath.Join(loc.ModsDir, "woohoo.ts4script"), "s")
	inst = sims.Installed(loc, Manager(loc))
	if len(inst) != 1 || len(inst[0].Paths) != 2 || inst[0].Name != "woohoo" {
		t.Errorf("package and script of one mod: %+v", inst)
	}
}

// ---------- MelonLoader ----------

func melonGame(t *testing.T) (*Generic, Location, string) {
	t.Helper()
	g, loc, dir := located(t, 4005, "Melon Game", "Game.exe", "MelonLoader/net6/MelonLoader.dll", "Mods/")
	os.Remove(filepath.Join(dir, "Game.exe"))
	os.RemoveAll(filepath.Join(dir, "MelonLoader"))
	return g, loc, dir
}

func TestMelonLoaderFolders(t *testing.T) {
	g, loc, dir := melonGame(t)
	const ml = "LavaGang-MelonLoader-0.6.1"
	// 0.2.0 put this into a folder that not every MelonLoader reads.
	write(t, filepath.Join(dir, "Mods", "FastRun", "Mods", "FastRun.dll"), "0")
	Manager(loc).SetVersion("fastrun", "0.9.0")
	fast := map[string]string{"manifest.json": thunder("FastRun", "1.0.0", ml), "icon.png": "", "Mods/FastRun.dll": "1", "UserData/fast.cfg": "speed=1"}
	wantStatus(t, g, loc, "A-FastRun-1.0.0.zip", fast, "update 0.9.0")
	installGeneric(t, g, loc, "A-FastRun-1.0.0.zip", fast)
	plug := map[string]string{"manifest.json": thunder("Plug", "1.0.0", ml), "Plugins/Plug.dll": "p", "UserLibs/Lib.dll": "l"}
	installGeneric(t, g, loc, "A-Plug-1.0.0.zip", plug)
	flat := map[string]string{"manifest.json": thunder("Flat", "1.0.0", "x-Lib-1.0.0"), "README.md": "", "Flat.dll": "MelonLoader", "flat.bundle": "f"}
	installGeneric(t, g, loc, "A-Flat-1.0.0.zip", flat)
	hats := map[string]string{"Cool Hats/CoolHats.dll": "h1", "Cool Hats/hats.bundle": "h", "Cool Hats/icons/a.png": "i", "Cool Hats/readme.txt": ""}
	installGeneric(t, g, loc, "Cool Hats 1.0.zip", hats)
	wantTree(t, "installed", dir, "Mods/FastRun.dll=1", "UserData/fast.cfg=speed=1", "Plugins/Plug.dll=p", "UserLibs/Lib.dll=l",
		"Mods/Flat.dll=MelonLoader", "Mods/flat.bundle=f", "Mods/CoolHats.dll=h1", "Mods/hats.bundle=h", "Mods/icons/a.png=i")
	if got := list(g, loc); got != "Cool Hats 1.0+, FastRun 1.0.0+, Flat 1.0.0+, Plug 1.0.0+" {
		t.Errorf("list: %s", got)
	}
	wantStatus(t, g, loc, "Cool Hats 1.0.zip", hats, "installed 1.0")
	wantStatus(t, g, loc, "A-Plug-1.0.0.zip", plug, "installed 1.0.0")

	write(t, filepath.Join(dir, "UserData", "fast.cfg"), "speed=9")
	setEnabled(t, g, loc, "FastRun", false)
	setEnabled(t, g, loc, "Plug", false)
	fast["Mods/FastRun.dll"] = "2"
	fast["manifest.json"] = thunder("FastRun", "2.0.0", ml)
	wantStatus(t, g, loc, "A-FastRun-2.0.0.zip", fast, "update 1.0.0 installed_disabled")
	installGeneric(t, g, loc, "A-FastRun-2.0.0.zip", fast)
	removeMod(t, g, loc, "Cool Hats")
	removeMod(t, g, loc, "Flat")
	wantTree(t, "after all", dir, "Mods_disabled/FastRun.dll=2", "UserData/fast.cfg=speed=9", "Plugins_disabled/Plug.dll=p", "UserLibs/Lib.dll=l")
	if got := list(g, loc); got != "FastRun 2.0.0-, Plug 1.0.0-" {
		t.Errorf("list: %s", got)
	}
}

func TestMelonLoaderNames(t *testing.T) {
	g, loc, dir := melonGame(t)
	tree := map[string]string{"Mods/CoolTree.dll": "MelonLoader"}
	installGeneric(t, g, loc, "Cool Tree 1.0.zip", tree)
	wantStatus(t, g, loc, "Cool Tree 1.0.zip", tree, "installed 1.0")
	raw := map[string]string{"CoolHats2.dll": "MelonLoader", "readme.txt": ""}
	installGeneric(t, g, loc, "Raw Dll.zip", raw)
	wantStatus(t, g, loc, "Raw Dll.zip", raw, "installed ")
	// The same DLL from a download with another name.
	single := map[string]string{"CoolHats2.dll": "MelonLoader new"}
	wantStatus(t, g, loc, "Hats 2.0.zip", single, "new  replacesRaw Dll")
	installGeneric(t, g, loc, "Hats 2.0.zip", single)
	if got := list(g, loc); got != "Cool Tree 1.0+, CoolHats2 2.0+" {
		t.Errorf("list: %s", got)
	}
	// One DLL for each kind of the game: only one of them is right.
	both := analyze(t, g, "Speed.zip", map[string]string{"Il2Cpp/Speed.dll": "MelonLoader i", "Mono/Speed.dll": "MelonLoader m"})
	if len(both) != 2 || both[0].ModID != "speed" || both[1].ModID != "speed" || both[0].Variant == both[1].Variant {
		t.Fatalf("variants: %+v", both)
	}
	installOnly(t, g, loc, "Speed.zip", map[string]string{"Il2Cpp/Speed.dll": "MelonLoader i", "Mono/Speed.dll": "MelonLoader m"}, "Mono")
	if b, _ := os.ReadFile(filepath.Join(dir, "Mods", "Speed.dll")); string(b) != "MelonLoader m" {
		t.Errorf("Speed.dll = %q", b)
	}
}

// ---------- games with a Mods folder ----------

func TestModsFolderKeepsTheModWhole(t *testing.T) {
	g, loc, dir := located(t, 4003, "Folder Game", "game.exe", "Mods/")
	mods := filepath.Join(dir, "Mods")
	installGeneric(t, g, loc, "One.zip", map[string]string{"CoolMod/data/items.xml": "cool"})
	other := map[string]string{"OtherMod/data/items.xml": "other"}
	wantStatus(t, g, loc, "Two.zip", other, "new ")
	installGeneric(t, g, loc, "Two.zip", other)
	installGeneric(t, g, loc, "Three.zip", map[string]string{"Pack/ThirdMod/items.xml": "third"})
	installGeneric(t, g, loc, "Four.zip", map[string]string{"data/items.xml": "four"})
	umm := map[string]string{"Info.json": "{}", "UMM.dll": "u", "Localization/de.json": "de"}
	installGeneric(t, g, loc, "Fine Mod 1.0.zip", umm)
	installGeneric(t, g, loc, "Loose Mod.zip", map[string]string{"Loose.dll": "l", "readme.txt": ""})
	want := []string{"CoolMod/data/items.xml=cool", "OtherMod/data/items.xml=other", "ThirdMod/items.xml=third", "Four/data/items.xml=four",
		"Fine Mod/Info.json={}", "Fine Mod/UMM.dll=u", "Fine Mod/Localization/de.json=de", "Loose.dll=l"}
	wantTree(t, "installed", mods, want...)
	if got := list(g, loc); got != "CoolMod +, Fine Mod 1.0+, Four +, Loose Mod +, OtherMod +, ThirdMod +" {
		t.Errorf("list: %s", got)
	}
	// Switched off and updated as a whole.
	setEnabled(t, g, loc, "Fine Mod", false)
	umm["UMM.dll"] = "u2"
	installGeneric(t, g, loc, "Fine Mod 2.0.zip", umm)
	wantTree(t, "off", mods+"_disabled", "Fine Mod/Info.json={}", "Fine Mod/UMM.dll=u2", "Fine Mod/Localization/de.json=de")
	// The next version has no DLL any more.
	installGeneric(t, g, loc, "Fine Mod 3.0.zip", map[string]string{"Info.json": "{3}", "x.lua": ""})
	if got := named(t, g, loc, "Fine Mod"); got.Version != "3.0" || got.Enabled {
		t.Errorf("Fine Mod 3.0: %+v", got)
	}
}

// ---------- versions ----------

func TestDownloadWithoutVersionIsNoUpdateForEver(t *testing.T) {
	g, loc, _ := located(t, 4002, "Pak Game", "P.exe", "P/Content/Paks/P.pak")
	pak := map[string]string{"Sky/Sky_P.pak": "x"}
	installGeneric(t, g, loc, "Sky 1.0.zip", pak)
	wantStatus(t, g, loc, "Sky.zip", pak, "installed 1.0")
	nextSecond()
	installGeneric(t, g, loc, "Sky.zip", pak)
	wantStatus(t, g, loc, "Sky.zip", pak, "installed ")
	wantStatus(t, g, loc, "Sky 1.0.zip", pak, "update ")
	if _, err := Manager(loc).UndoLast(); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, g, loc, "Sky 1.0.zip", pak, "installed 1.0")

	b, loc, _ := bepinexGame(t)
	dll := map[string]string{"Sky/Sky.dll": "x"}
	installGeneric(t, b, loc, "Sky 1.0.zip", dll)
	installGeneric(t, b, loc, "Sky.zip", dll)
	if got := list(b, loc); got != "Sky +" {
		t.Errorf("list: %s", got)
	}

	docs := t.TempDir()
	t.Setenv("ANYINSTALL_DOCUMENTS", docs)
	write(t, filepath.Join(docs, "Electronic Arts", "Die Sims 4", "Options.ini"), "")
	sims, loc, _ := located(t, 1222670, "The Sims 4", "Game/Bin/TS4_x64.exe")
	hair := map[string]string{"hair.package": "x"}
	installGeneric(t, sims, loc, "Hair 1.0.zip", hair)
	installGeneric(t, sims, loc, "Hair.zip", hair)
	if got := list(sims, loc); got != "Hair +" {
		t.Errorf("list: %s", got)
	}
}

// ---------- programs ----------

func TestProgramsOfTheGame(t *testing.T) {
	for _, c := range []struct {
		name  string
		files []string
		want  string
		linux bool // needs Linux programs, which have no ending
	}{
		{"cyberpunk", []string{"REDprelauncher.exe", "bin/x64/Cyberpunk2077.exe", "bin/x64/REDEngineErrorReporter.exe", "tools/redmod/bin/redMod.exe"}, "Cyberpunk2077.exe", false},
		{"only a launcher", []string{"Launcher.exe"}, "Launcher.exe", false},
		{"sims", []string{"Game/Bin/TS4_x64.exe", "Game/Bin/TS4_Launcher_x64.exe", "__Installer/Touchup.exe"}, "TS4_x64.exe", false},
		{"unreal", []string{"Pal.exe", "Pal/Content/Paks/Pal.pak", "Pal/Binaries/Win64/Pal-Win64-Shipping.exe", "Engine/Binaries/Win64/CrashReportClient.exe"}, "Pal.exe,Pal-Win64-Shipping.exe", false},
		{"unity", []string{"Game.exe", "UnityCrashHandler64.exe", "Game_Data/x"}, "Game.exe", false},
		{"tools", []string{"Game.exe", "bin/java.exe", "bin/ffmpeg.exe", "bin/7z.exe"}, "Game.exe", false},
		{"valheim", []string{"valheim.x86_64", "valheim_Data/x"}, "valheim.x86_64", false},
		{"ets2", []string{"bin/linux_x64/eurotrucks2!", "bin/linux_x64/libfmod.so", "base.scs"}, "eurotrucks2", true},
		{"stardew", []string{"Stardew Valley!", "StardewModdingAPI!", "Stardew Valley.dll", "LICENSE"}, "Stardew Valley,StardewModdingAPI", true},
		{"rimworld", []string{"RimWorldLinux", "RimWorldLinux_Data/x"}, "RimWorldLinux", true},
	} {
		if c.linux && runtime.GOOS == "windows" {
			continue
		}
		dir := t.TempDir()
		for _, f := range c.files {
			name := strings.TrimSuffix(f, "!")
			touch(t, dir, name)
			if name != f {
				if err := os.Chmod(filepath.Join(dir, filepath.FromSlash(name)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		l := inspect(dir)
		if got := strings.Join(l.exes, ","); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if native := c.linux || c.name == "valheim"; l.windows == native {
			t.Errorf("%s: windows = %v", c.name, l.windows)
		}
	}
	// The program is found however many mods the game has.
	dir := t.TempDir()
	touch(t, dir, "bin/Win64_Shipping_Client/Bannerlord.exe")
	many := filepath.Join(dir, "Modules", "Big")
	os.MkdirAll(many, 0o755)
	for i := range 5100 {
		if err := os.WriteFile(filepath.Join(many, "f"+strconv.Itoa(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if l := inspect(dir); len(l.exes) != 1 {
		t.Errorf("many files: %v", l.exes)
	}
}

func TestLinuxStartOption(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only shown on Linux")
	}
	options := func(files ...string) string {
		t.Helper()
		env, dir := steamWorld(t, 1030300, "Silk Game", append(files, "BepInEx/core/BepInEx.dll")...)
		write(t, filepath.Join(dir, "run_bepinex.sh"), "#!/bin/sh\n# name of the program\nexecutable_name=\"\"\n")
		var out []string
		for i := range 2 {
			for _, n := range NewGeneric(1030300).Locate(env).Notes {
				if strings.HasPrefix(n.Code, "linux_") {
					out = append(out, n.Params["option"]+n.Params["program"])
				}
			}
			if i == 0 {
				write(t, filepath.Join(dir, "run_bepinex.sh"), "executable_name=\"Silk Game\"\n")
				out = append(out, "/")
			}
		}
		return strings.Join(out, " ")
	}
	const option = "./run_bepinex.sh %command%"
	if got := options("Silk Game", "Silk Game_Data/Managed/Assembly-CSharp.dll"); got != option+" Silk Game / "+option {
		t.Errorf("native: %s", got)
	}
	if got := options("Silk Game.exe", "Silk Game_Data/Managed/Assembly-CSharp.dll"); got != "/" {
		t.Errorf("Proton: %s", got)
	}
}
