package games

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A DLL mod whose download names no version (or always the same one, like
// the game version) is an update when its DLL is a different file.
func TestEldenRingDLLUpdateSeenByItsFiles(t *testing.T) {
	mod := func(dll string) map[string]string {
		return map[string]string{"mods/AutoLoot.dll": dll, "mods/AutoLoot.ini": "a = 1"}
	}
	for _, c := range []struct{ old, new string }{
		{"Elden Ring Auto Loot 1.0.zip", "Elden Ring Auto Loot 1.0.zip"},
		{"Auto Loot for Elden Ring 1.16.1-4000-2-0-1750000000.zip", "Auto Loot for Elden Ring 1.16.1-4000-2-1-1760000000.zip"},
	} {
		g, loc := sfEldenRing(t)
		sfInstall(t, g, loc, c.old, mod("v1"))
		sfWant(t, c.new+" same file", sfOffers(t, g, loc, c.new, mod("v1"))[0].status, StatusInstalled)
		o := sfOffers(t, g, loc, c.new, mod("v2 is longer"))[0]
		sfWant(t, c.new+" new file", o.status, StatusUpdate)
		if !o.ticked() {
			t.Errorf("%s: update is not ticked", c.new)
		}
	}
}

// v0.2.0 did not take back the version number with an undo.
func TestEldenRingDLLWrongVersionFromV020(t *testing.T) {
	g, loc := sfEldenRing(t)
	sfWrite(t, filepath.Join(loc.GameDir, "mods", "AutoLoot.dll"), "v1")
	if err := Manager(loc).SetVersion("autoloot", "1.1"); err != nil {
		t.Fatal(err)
	}
	sfWant(t, "status", sfOffers(t, g, loc, "Elden Auto Loot 1.1.zip", map[string]string{"mods/AutoLoot.dll": "v1.1 longer"})[0].status, StatusUpdate)
}

// Mods for 1.21.x do not run on 26.1 and newer, also if they write only
// ">=1.21.5". v0.2.0 set up the version the mod names.
func TestPickMCOpenRequirement(t *testing.T) {
	versions := []gameVersion{{"26.4.1", true}, {"26.1", true}, {"1.21.11", true}, {"1.21.5", true}, {"1.21.1", true}}
	for _, have := range []map[string]bool{nil, {"26.4.1": true}} {
		if got := pickMC([]string{">=1.21.5", ">=1.21.5-"}, nil, have, versions); got != "1.21.5" {
			t.Errorf("have %v: %q, want 1.21.5", have, got)
		}
	}
}

// ReShade and the like are no mods for the Elden Mod Loader: their DLL has
// to lie next to eldenring.exe.
func TestEldenRingProxyDLLIsNoMod(t *testing.T) {
	g, loc := sfEldenRing(t)
	for _, o := range sfOffers(t, g, loc, "Elden Ring Realistic ReShade-2222-1-0-1720000000.zip", map[string]string{
		"dxgi.dll": "MZ", "ReShade.ini": "x", "reshade-shaders/Shaders/a.fx": "x",
	}) {
		if o.ticked() {
			t.Errorf("%s is ticked and would go to the mods folder", o.Name)
		}
	}
}

// Fabric's own JSON reader accepts \' in a text.
func TestFabricModWithEscapedApostrophe(t *testing.T) {
	m, ok := ParseJarFiles(map[string][]byte{
		"fabric.mod.json":             []byte(`{"schemaVersion":1,"id":"a","version":"1.0","description":"Don\'t panic","depends":{"minecraft":"1.21.1"}}`),
		"META-INF/neoforge.mods.toml": []byte("[[mods]]\nmodId=\"a\"\nversion=\"1.0\"\n"),
	})
	if !ok || m.Loader != "fabric" {
		t.Errorf("%+v, %v, want the Fabric mod", m, ok)
	}
}

// The player's settings survive an update that ships the same files.
func TestSevenDaysUpdateKeepsChangedSettings(t *testing.T) {
	g, loc := sfSevenDays(t)
	zip := func(v string) map[string]string {
		return map[string]string{"CFC/ModInfo.xml": sfInfo("CFC", "CFC", v), "CFC/config.json": `{"range":10}`, "CFC/settings.ini": "range = 10\nkey = F\n"}
	}
	sfInstall(t, g, loc, "CFC 1.0.zip", zip("1.0"))
	dir := filepath.Join(loc.ModsDir, "CFC")
	sfWrite(t, filepath.Join(dir, "config.json"), `{"range":50}`)
	sfWrite(t, filepath.Join(dir, "settings.ini"), "range = 50\nkey = F\n")
	sfInstall(t, g, loc, "CFC 1.1.zip", zip("1.1"))
	sfWant(t, "config.json", sfRead(filepath.Join(dir, "config.json")), `{"range":50}`)
	sfWant(t, "settings.ini", sfRead(filepath.Join(dir, "settings.ini")), "range = 50\nkey = F\n")
}

// A settings file that lacks something the new version knows would break it.
func TestSevenDaysUpdateTakesNewSettingsFile(t *testing.T) {
	g, loc := sfSevenDays(t)
	zip := func(v, config string) map[string]string {
		return map[string]string{"CFC/ModInfo.xml": sfInfo("CFC", "CFC", v), "CFC/config.json": config}
	}
	sfInstall(t, g, loc, "CFC 1.0.zip", zip("1.0", `{"range":10}`))
	file := filepath.Join(loc.ModsDir, "CFC", "config.json")
	for _, c := range []struct{ mine, fresh, want string }{
		{`{"range":50}`, `{"range":10,"speed":{"walk":1}}`, "fresh"},
		{`{"range":50,"speed":{"walk":2,"old":1}}`, `{"range":10,"speed":{"walk":1}}`, "mine"},
		{`{"range":50,"speed":2}`, `{"range":10,"speed":{"walk":1}}`, "fresh"},
		{"\xef\xbb\xbf" + `{"range":50}`, `{"range":10}`, "mine"},
		{`{"range":50,}`, `{"range":10}`, "fresh"},
	} {
		sfWrite(t, file, c.mine)
		sfInstall(t, g, loc, "CFC 1.1.zip", zip("1.1", c.fresh))
		sfWant(t, c.mine, sfRead(file), map[string]string{"mine": c.mine, "fresh": c.fresh}[c.want])
	}
}

// Two mods whose folders have the same name are a choice if the folders
// around them say so.
func TestSevenDaysOptionsWithOwnNames(t *testing.T) {
	g, loc := sfSevenDays(t)
	files := map[string]string{
		"Option 1 - 60 slots/MyHud/ModInfo.xml": sfInfo("MyHud60", "My HUD 60", "1.0"),
		"Option 2 - 96 slots/MyHud/ModInfo.xml": sfInfo("MyHud96", "My HUD 96", "1.0"),
	}
	o := sfOffers(t, g, loc, "MyHud.zip", files)
	if len(o) != 2 || !o[0].ticked() || o[1].ticked() || o[0].Group == "" || o[0].Group != o[1].Group || o[1].Variant != "Option 2 - 96 slots" {
		t.Fatalf("offers = %+v", o)
	}
	sfInstall(t, g, loc, "MyHud.zip", files, o[0].Key)
	sfWant(t, "first", sfList(t, g, loc), "My HUD 60 1.0 on")
	if o := sfOffers(t, g, loc, "MyHud.zip", files); o[1].ticked() || !o[1].has("replaces") {
		t.Errorf("the other option = %+v", o[1])
	}
	sfInstall(t, g, loc, "MyHud.zip", files, o[1].Key)
	sfWant(t, "second", sfList(t, g, loc), "My HUD 96 1.0 on")
}

// A pack with many code mods says only once how to start the game.
func TestSevenDaysOneHintForAllCodeMods(t *testing.T) {
	mods := []Found{{Name: "A", HasCode: true}, {Name: "B"}, {Name: "C", HasCode: true}}
	tips := (&SevenDays{}).Tips(Location{Proton: true}, mods)
	if codes(tips) != "tip_7dtd_eac_n,tip_7dtd_coop" || tips[0].Params["n"] != "2" {
		t.Errorf("tips = %+v", tips)
	}
}

// The player deleted the Fabric profile in the Minecraft Launcher.
func TestMinecraftTipWithoutProfile(t *testing.T) {
	g, loc := mcWorld(t, map[string]string{"fabric-loader-0.16.5-1.21.1": "1.21.1"})
	mods := []Found{{Kind: "jar", Loader: "fabric", MCVersion: "1.21.1"}}
	for _, c := range []struct{ profiles, want string }{
		{"", "tip_mc_profile fabric-loader-0.16.5-1.21.1"},
		{`{"profiles":{"x":{"name":"Vanilla","lastVersionId":"latest-release"}}}`, "tip_mc_no_profile fabric-loader-0.16.5-1.21.1"},
		{`{"profiles":{"x":{"name":"Fabric","lastVersionId":"fabric-loader-0.16.5-1.21.1"}}}`, "tip_mc_profile Fabric"},
	} {
		if c.profiles != "" {
			writeTest(t, filepath.Join(loc.Root, "launcher_profiles.json"), c.profiles)
		}
		if tips := g.Tips(loc, mods); tips[0].Code+" "+tips[0].Params["profile"] != c.want {
			t.Errorf("%s: %+v, want %s", c.profiles, tips[0], c.want)
		}
	}
}

// Two mods bring the same library. It stays as long as one of them is on.
func TestSharedLibrary(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	a := map[string]string{"BepInEx/plugins/ModA.dll": "a", "BepInEx/plugins/YamlDotNet.dll": "y"}
	b := map[string]string{"BepInEx/plugins/ModB.dll": "b", "BepInEx/plugins/YamlDotNet.dll": "y"}
	installGeneric(t, g, loc, "ModA.zip", a)
	installGeneric(t, g, loc, "ModB.zip", b)
	if got := list(g, loc); got != "ModA +, ModB +" {
		t.Fatalf("installed: %s", got)
	}
	setEnabled(t, g, loc, "ModB", false)
	exist(t, dir, "BepInEx/plugins/ModA.dll", "BepInEx/plugins/YamlDotNet.dll")
	if got := list(g, loc); got != "ModA +, ModB -" {
		t.Errorf("one off: %s", got)
	}
	// Both off and one on again: the library comes along.
	setEnabled(t, g, loc, "ModA", false)
	if got := list(g, loc); got != "ModA -, ModB -" {
		t.Errorf("both off: %s", got)
	}
	setEnabled(t, g, loc, "ModB", true)
	exist(t, dir, "BepInEx/plugins/ModB.dll", "BepInEx/plugins/YamlDotNet.dll")
	setEnabled(t, g, loc, "ModA", true)
	removeMod(t, g, loc, "ModB")
	wantTree(t, "one removed", filepath.Join(dir, "BepInEx", "plugins"), "ModA.dll=a", "YamlDotNet.dll=y")
	removeMod(t, g, loc, "ModA")
	wantTree(t, "both removed", filepath.Join(dir, "BepInEx", "plugins"))
}

// One library that is there already does not make a mod "installed".
func TestLibraryIsNotTheMod(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	touch(t, dir, "BepInEx/plugins/ModA.dll", "BepInEx/plugins/YamlDotNet.dll")
	wantStatus(t, g, loc, "ModC.zip", map[string]string{"ModC.dll": "c", "YamlDotNet.dll": "y"}, "new ")
}

// The player's own files in a folder that a mod adds something to.
func TestRemoveLeavesForeignFiles(t *testing.T) {
	g, loc, dir := bepinexGame(t)
	audio := filepath.Join(dir, "BepInEx", "plugins", "CustomAudio")
	write(t, filepath.Join(audio, "mine.ogg"), "mine")
	installGeneric(t, g, loc, "Boss Music.zip", map[string]string{"BepInEx/plugins/CustomAudio/boss.ogg": "boss"})
	removeMod(t, g, loc, "Boss Music")
	wantTree(t, "removed", audio, "mine.ogg=mine")
}

// The version in the name of a download or its folder is not part of the
// mod's name, or the next version would be another mod.
func TestVersionInTheName(t *testing.T) {
	g, loc, dir := located(t, 4002, "Pak Game", "P.exe", "P/Content/Paks/P.pak")
	one, two := "Better Map v1.2-55-1-2-1700000003.zip", "Better Map v1.3-55-1-3-1700009999.zip"
	installGeneric(t, g, loc, one, map[string]string{"BetterMap_P.pak": "1"})
	wantStatus(t, g, loc, two, map[string]string{"BetterMap_P.pak": "2"}, "update 1.2")
	installGeneric(t, g, loc, two, map[string]string{"BetterMap_P.pak": "2"})
	wantTree(t, "one copy", filepath.Join(dir, "P", "Content", "Paks", "~mods"), "Better Map/BetterMap_P.pak=2")

	g, loc, dir = bepinexGame(t)
	installGeneric(t, g, loc, "CoolMod.zip", map[string]string{"CoolMod-1.0.0/Cool.dll": "1", "CoolMod-1.0.0/data.txt": "1"})
	write(t, filepath.Join(dir, "BepInEx", "plugins", "CoolMod", "Settings.json"), "mine")
	installGeneric(t, g, loc, "CoolMod (1).zip", map[string]string{"CoolMod-1.1.0/Cool.dll": "2", "CoolMod-1.1.0/data.txt": "2"})
	wantTree(t, "folder with a version", filepath.Join(dir, "BepInEx", "plugins"), "CoolMod/Cool.dll=2", "CoolMod/data.txt=2", "CoolMod/Settings.json=mine")
	for in, want := range map[string]string{"Mod v2": "Mod", "Mod 12": "Mod 12", "1.2": "1.2", "CET 1.32.2": "CET", "Half-Life 2": "Half-Life 2"} {
		if got := cutVersion(in); got != want {
			t.Errorf("cutVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// A pack of different pak mods is no choice of variants.
func TestUnrealPackOfMods(t *testing.T) {
	g, loc, dir := located(t, 4002, "Pak Game", "P.exe", "P/Content/Paks/P.pak")
	pack := map[string]string{"BetterMap/BetterMap_P.pak": "1", "FasterMounts/FasterMounts_P.pak": "2", "NoFog/NoFog_P.pak": "3"}
	for _, f := range installGeneric(t, g, loc, "My Pack.zip", pack) {
		if f.Variant != "" {
			t.Errorf("%s is a variant", f.Name)
		}
	}
	wantTree(t, "all three", filepath.Join(dir, "P", "Content", "Paks", "~mods"),
		"BetterMap/BetterMap_P.pak=1", "FasterMounts/FasterMounts_P.pak=2", "NoFog/NoFog_P.pak=3")
}

// Files with nothing but a number as their name are not alternatives.
func TestSimsNumberedFiles(t *testing.T) {
	w, root := sims(t)
	g := NewGeneric(1222670)
	loc := g.Locate(w.env)
	groups := func(files ...string) string {
		content := map[string]string{}
		for _, f := range files {
			content[f] = f
		}
		var out []string
		for _, f := range analyze(t, g, "CC Pack.zip", content) {
			out = append(out, f.Variant+"|"+f.Group)
		}
		return strings.Join(out, ", ")
	}
	if got := groups("Hair/01.package", "Hair/02.package", "Dress/01.package"); strings.Contains(got, "/") {
		t.Errorf("numbered files: %s", got)
	}
	for _, files := range [][]string{{"v1/01.package", "v2/01.package"}, {"Low/Skin.package", "High/Skin.package"}} {
		if got := groups(files...); strings.Count(got, "/") != 2 {
			t.Errorf("%v: %s, want a choice", files, got)
		}
	}
	installGeneric(t, g, loc, "CC Pack.zip", map[string]string{"Hair/01.package": "h", "Dress/01.package": "d"})
	n := 0
	_ = filepath.WalkDir(filepath.Join(root, "Mods"), func(p string, d os.DirEntry, _ error) error {
		if d.Name() == "01.package" {
			n++
		}
		return nil
	})
	if n != 2 {
		t.Errorf("%d of 2 files installed", n)
	}
}

// The War3zuk pack brings the game's own Harmony, whose version tells for
// which version of the game the pack was made.
func TestSevenDaysPackForOtherGame(t *testing.T) {
	g := &SevenDays{}
	mi := func(name, version string) string {
		return `<xml><Name value="` + name + `"/><DisplayName value="` + name + `"/><Version value="` + version + `"/></xml>`
	}
	f := analyze(t, g, "Overhaul.zip", map[string]string{
		"Mods/0_TFP_Harmony/ModInfo.xml":                        mi("TFP_Harmony", "1.1.1.1"),
		"Mods/0-XNPCCore/ModInfo.xml":                           mi("0-XNPCCore", "3.5.00"),
		"Mods/0-XNPCCore/Config/Options/1-NoHumans/ModInfo.xml": mi("1-NoHumans", "3.1"),
		"Mods/War3zuk AIO Overhaul/ModInfo.xml":                 mi("War3zuk_AIO_Overhaul", "3.5"),
		"War3zuk Automated Installer.bat":                       "RMDIR /S",
		"ChangeLog.rtf":                                         "x",
	})
	if len(f) != 2 || f[0].Folder != "0-XNPCCore" || f[1].Folder != "War3zuk AIO Overhaul" {
		t.Fatalf("found %+v", f)
	}
	loc := Location{GameDir: t.TempDir()}
	warned := func() bool {
		_, _, notes := g.Status(loc, nil, f[1], nil)
		return len(notes) > 0 && notes[0].Code == "pack_other_game"
	}
	if warned() {
		t.Error("warned although the version of the game is not known")
	}
	for version, want := range map[string]bool{"1.1.1.1": false, "1.1.0.4": true} {
		p := filepath.Join(loc.GameDir, "Mods", "0_TFP_Harmony", "ModInfo.xml")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(mi("TFP_Harmony", version)), 0o644)
		if got := warned(); got != want {
			t.Errorf("game with Harmony %s: warned = %v", version, got)
		}
	}
}
