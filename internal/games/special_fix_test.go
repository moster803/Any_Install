package games

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/moster803/Any_Install/internal/archive"
)

// ---------- helpers ----------

func sfWrite(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sfRead(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "missing"
	}
	return string(b)
}

func sfInfo(id, name, version string) string {
	return `<xml><Name value="` + id + `"/><DisplayName value="` + name + `"/><Version value="` + version + `"/></xml>`
}

func sfSevenDays(t *testing.T) (*SevenDays, Location) {
	root := t.TempDir()
	ud, gd := filepath.Join(root, "ud"), filepath.Join(root, "game")
	for _, d := range []string{ud, gd} {
		if err := os.MkdirAll(filepath.Join(d, "Mods"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &SevenDays{}, Location{Found: true, Root: ud, ModsDir: filepath.Join(ud, "Mods"), GameDir: gd, Backup: filepath.Join(ud, "AnyInstall-Backup"), Allowed: []string{ud, gd}}
}

func sfEldenRing(t *testing.T) (*EldenRing, Location) {
	root := t.TempDir()
	game := filepath.Join(root, "Game")
	sfWrite(t, filepath.Join(game, "eldenring.exe"), "")
	return &EldenRing{}, Location{Found: true, Root: root, ModsDir: game, GameDir: game, Backup: filepath.Join(root, "AnyInstall-Backup"), Allowed: []string{root}}
}

type sfOffer struct {
	Found
	status, have string
	notes        []Note
}

func (o sfOffer) has(code string) bool {
	for _, n := range o.notes {
		if n.Code == code {
			return true
		}
	}
	return false
}

// ticked is the rule of the program for the tick in front of a mod.
func (o sfOffer) ticked() bool {
	for _, n := range o.notes {
		if n.Untick || n.Level == "error" {
			return false
		}
	}
	return !o.Unsure && (o.status == StatusNew || o.status == StatusUpdate)
}

// sfOffers returns what the list of new mods shows for a download.
func sfOffers(t *testing.T, g Game, loc Location, name string, files map[string]string) []sfOffer {
	t.Helper()
	m := Manager(loc)
	var out []sfOffer
	for _, f := range analyze(t, g, name, files) {
		o := sfOffer{Found: f}
		o.status, o.have, o.notes = g.Status(loc, g.Installed(loc, m), f, m)
		o.notes = append(append([]Note{}, f.Notes...), o.notes...)
		out = append(out, o)
	}
	return out
}

// sfInstall installs the mods with the given keys (all without keys) the
// way the server does, as one change.
func sfInstall(t *testing.T, g Game, loc Location, name string, files map[string]string, keys ...string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, zipBytes(files), 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := archive.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	entries, err := src.Entries()
	if err != nil {
		t.Fatal(err)
	}
	m := Manager(loc)
	tx, err := m.Begin(g.ID(), "install")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range g.Analyze(src, entries) {
		if len(keys) > 0 && !strings.Contains("\n"+strings.Join(keys, "\n")+"\n", "\n"+f.Key+"\n") {
			continue
		}
		plan, err := g.Plan(loc, g.Installed(loc, m), f)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Apply(src, plan); err != nil {
			t.Fatal(err)
		}
		if err := tx.SetVersion(f.ModID, f.Version); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit([]string{name}); err != nil {
		t.Fatal(err)
	}
}

// sfList describes the installed mods: "name version on|off", and checks
// that every id is there only once.
func sfList(t *testing.T, g Game, loc Location) string {
	t.Helper()
	ids := map[string]bool{}
	var out []string
	for _, it := range g.Installed(loc, Manager(loc)) {
		if ids[it.ID] {
			t.Errorf("id %q is used twice", it.ID)
		}
		ids[it.ID] = true
		state := " off"
		if it.Enabled {
			state = " on"
		}
		out = append(out, strings.TrimSpace(it.Name+" "+it.Version)+state)
	}
	return strings.Join(out, ", ")
}

func sfFind(t *testing.T, g Game, loc Location, name string, enabled bool) Installed {
	t.Helper()
	for _, it := range g.Installed(loc, Manager(loc)) {
		if it.Name == name && it.Enabled == enabled {
			return it
		}
	}
	t.Fatalf("%s (enabled=%v) is not installed: %s", name, enabled, sfList(t, g, loc))
	return Installed{}
}

func sfSwitch(t *testing.T, g Game, loc Location, name string, on bool) {
	t.Helper()
	if err := g.SetEnabled(loc, sfFind(t, g, loc, name, !on), on); err != nil {
		t.Fatal(err)
	}
}

func sfRepair(t *testing.T, g *SevenDays, loc Location) {
	t.Helper()
	for _, it := range g.Installed(loc, nil) {
		if it.Kind != "broken" {
			continue
		}
		src, _, plan, err := g.RepairPlan(loc, it)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := Manager(loc).Begin(g.ID(), "repair")
		if err == nil {
			err = tx.Apply(src, plan)
		}
		if err == nil {
			err = tx.Commit([]string{it.Name})
		}
		src.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func sfWant(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

// ---------- 7 Days to Die ----------

func TestSevenDaysSwitchTwice(t *testing.T) {
	g, loc := sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "HUD", "ModInfo.xml"), sfInfo("HUD", "HUD", "1.0"))
	sfSwitch(t, g, loc, "HUD", false)
	off := sfFind(t, g, loc, "HUD", false)
	// The second click of a double click.
	if err := g.SetEnabled(loc, off, false); err != nil {
		t.Fatal(err)
	}
	sfWant(t, "after switching off twice", sfList(t, g, loc), "HUD 1.0 off")
	sfSwitch(t, g, loc, "HUD", true)
	sfWant(t, "after switching on", sfList(t, g, loc), "HUD 1.0 on")
}

func TestSevenDaysTwoCopiesHaveTheirOwnID(t *testing.T) {
	g, loc := sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "HUD", "ModInfo.xml"), sfInfo("HUD", "HUD", "1.0"))
	sfWrite(t, filepath.Join(loc.ModsDir+disabledSuffix, "HUD", "ModInfo.xml"), sfInfo("HUD", "A HUD", "2.0"))
	sfWant(t, "installed", sfList(t, g, loc), "A HUD 2.0 off, HUD 1.0 on")
	// An update goes to the copy the game loads.
	sfInstall(t, g, loc, "HUD.zip", map[string]string{"HUD/ModInfo.xml": sfInfo("HUD", "HUD", "3.0")})
	sfWant(t, "after the update", sfList(t, g, loc), "A HUD 2.0 off, HUD 3.0 on")
}

func TestSevenDaysFolderOfAnotherMod(t *testing.T) {
	g, loc := sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "HUD", "ModInfo.xml"), sfInfo("OldGuysHUD", "Old Guy's HUD", "1.0"))
	compass := map[string]string{"HUD/ModInfo.xml": sfInfo("Compass", "Compass", "1.0")}
	o := sfOffers(t, g, loc, "Compass.zip", compass)
	if len(o) != 1 || o[0].status != StatusNew || o[0].ticked() || !o[0].has("replaces") {
		t.Fatalf("offer = %+v, want an unticked mod with the hint what it replaces", o)
	}
	for _, n := range o[0].notes {
		if n.Code == "replaces" {
			sfWant(t, "replaced mod", n.Params["mod"], "Old Guy's HUD")
		}
	}
	// Ticked all the same: it may be the same mod with a new id.
	sfInstall(t, g, loc, "Compass.zip", compass)
	sfWant(t, "installed", sfList(t, g, loc), "Compass 1.0 on")

	// The folder name of a switched off mod stays free for it.
	sfSwitch(t, g, loc, "Compass", false)
	third := map[string]string{"HUD/ModInfo.xml": sfInfo("Third", "Third", "1.0")}
	if o := sfOffers(t, g, loc, "Third.zip", third); !o[0].ticked() || o[0].has("replaces") {
		t.Errorf("nothing is replaced, but: %+v", o[0])
	}
	sfInstall(t, g, loc, "Third.zip", third)
	sfSwitch(t, g, loc, "Third", false)
	sfSwitch(t, g, loc, "Compass", true)
	sfWant(t, "both can be switched", sfList(t, g, loc), "Compass 1.0 on, Third 1.0 off")

	// A badly unpacked copy of the same mod is no other mod.
	sfWrite(t, filepath.Join(loc.ModsDir, "Lamp", "Lamp", "ModInfo.xml"), sfInfo("Lamp", "Lamp", "1.0"))
	if o := sfOffers(t, g, loc, "Lamp.zip", map[string]string{"Lamp/ModInfo.xml": sfInfo("Lamp", "Lamp", "1.0")}); !o[0].ticked() {
		t.Errorf("Lamp = %+v, want ticked", o[0])
	}
	if o := sfOffers(t, g, loc, "Torch.zip", map[string]string{"Lamp/ModInfo.xml": sfInfo("Torch", "Torch", "1.0")}); o[0].ticked() || !o[0].has("replaces") {
		t.Errorf("Torch = %+v, want unticked", o[0])
	}
}

func TestSevenDaysSameFolderNameInOneDownload(t *testing.T) {
	g, loc := sfSevenDays(t)
	pack := map[string]string{
		"1 Main/Mods/Core/ModInfo.xml":  sfInfo("PackCore", "Pack Core", "1.0"),
		"2 Addon/Mods/Core/ModInfo.xml": sfInfo("PackAddon", "Pack Addon", "1.0"),
	}
	for _, o := range sfOffers(t, g, loc, "Pack.zip", pack) {
		if !o.ticked() || o.Variant != "" {
			t.Errorf("%+v, want two ordinary mods", o)
		}
	}
	sfInstall(t, g, loc, "Pack.zip", pack)
	sfWant(t, "installed", sfList(t, g, loc), "Pack Addon 1.0 on, Pack Core 1.0 on")
	// The next version finds both again.
	for k, v := range pack {
		pack[k] = strings.ReplaceAll(v, "1.0", "1.1")
	}
	sfInstall(t, g, loc, "Pack 1.1.zip", pack)
	sfWant(t, "updated", sfList(t, g, loc), "Pack Addon 1.1 on, Pack Core 1.1 on")
}

func TestSevenDaysVariantsInOneDownload(t *testing.T) {
	g, loc := sfSevenDays(t)
	files := func(v string) map[string]string {
		return map[string]string{
			"MyHud/Option A - Large/Mods/MyHud/ModInfo.xml": sfInfo("MyHud", "My HUD", v), "MyHud/Option A - Large/Mods/MyHud/x.xml": "LARGE",
			"MyHud/Option B - Small/Mods/MyHud/ModInfo.xml": sfInfo("MyHud", "My HUD", v), "MyHud/Option B - Small/Mods/MyHud/x.xml": "SMALL",
		}
	}
	o := sfOffers(t, g, loc, "MyHud.zip", files("1.0"))
	if len(o) != 2 || o[0].Variant != "Option A - Large" || o[1].Variant != "Option B - Small" || o[0].ModID != o[1].ModID || o[0].Key == o[1].Key {
		t.Fatalf("offers = %+v, want two variants of one mod", o)
	}
	if !o[0].ticked() || o[1].ticked() {
		t.Error("only the first variant may be ticked")
	}
	sfInstall(t, g, loc, "MyHud.zip", files("1.0"), o[1].Key)
	x := filepath.Join(loc.ModsDir, "MyHud", "x.xml")
	sfWant(t, "chosen variant", sfRead(x), "SMALL")
	// Nobody knows which variant was installed, so no update is ticked.
	for _, o := range sfOffers(t, g, loc, "MyHud.zip", files("1.1")) {
		if o.status != StatusUpdate || o.ticked() || !o.has("pick_variant") {
			t.Errorf("%s: %s, notes %+v, want an unticked update", o.Variant, o.status, o.notes)
		}
	}

	// The same mod for server and players is no choice.
	o = sfOffers(t, g, loc, "Copies.zip", map[string]string{
		"Server/Mods/Loot/ModInfo.xml": sfInfo("Loot", "Loot", "1.0"), "Client/Mods/Loot/ModInfo.xml": sfInfo("Loot", "Loot", "1.0"),
	})
	if len(o) != 1 || o[0].Variant != "" || !o[0].ticked() {
		t.Errorf("two equal copies = %+v, want one ordinary mod", o)
	}
}

func TestVariantFolders(t *testing.T) {
	for _, c := range []struct{ keys, want string }{
		{"Large/MyHud|Small/MyHudSmall", "Large|Small"},
		{"MyHud|MyHud-NoZoom", "MyHud|MyHud-NoZoom"},
		{"P/A/x/M|P/A/y/M|P/B/M", "A / x / M|A / y / M|B / M"},
	} {
		sfWant(t, c.keys, strings.Join(variantFolders(strings.Split(c.keys, "|")), "|"), c.want)
	}
}

func TestSevenDaysUpdateKeepsSettings(t *testing.T) {
	g, loc := sfSevenDays(t)
	zip := func(v string) map[string]string {
		return map[string]string{"Gears/ModInfo.xml": sfInfo("Gears", "Gears", v), "Gears/default.cfg": "new " + v}
	}
	sfInstall(t, g, loc, "Gears.zip", zip("1.0"))
	dir := filepath.Join(loc.ModsDir, "Gears")
	for name, content := range map[string]string{
		"UserSettings.xml": "mine", "config.json": "mine", "Data/players.dat": "mine",
		"Config/items.xml": "old", "Config/Localization.txt": "old", "items.xml": "old", "Old.dll": "old",
	} {
		sfWrite(t, filepath.Join(dir, filepath.FromSlash(name)), content)
	}
	check := func(dir string) {
		t.Helper()
		for name, want := range map[string]string{
			"UserSettings.xml": "mine", "config.json": "mine", "Data/players.dat": "mine", "default.cfg": "new 1.1",
			// Leftovers the game would load, and a name that is also in Config.
			"Config/items.xml": "missing", "Config/Localization.txt": "missing", "items.xml": "missing", "Old.dll": "missing",
		} {
			sfWant(t, name, sfRead(filepath.Join(dir, filepath.FromSlash(name))), want)
		}
	}
	sfSwitch(t, g, loc, "Gears", false)
	if o := sfOffers(t, g, loc, "Gears 1.1.zip", zip("1.1")); !o[0].has("installed_disabled") || !o[0].ticked() {
		t.Errorf("update of a switched off mod = %+v", o[0])
	}
	sfInstall(t, g, loc, "Gears 1.1.zip", zip("1.1"))
	sfWant(t, "installed", sfList(t, g, loc), "Gears 1.1 off")
	check(filepath.Join(loc.ModsDir+disabledSuffix, "Gears"))
}

func TestSevenDaysVersionlessDownload(t *testing.T) {
	g, loc := sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "HUD", "ModInfo.xml"), sfInfo("HUD", "HUD", "1.0"))
	o := sfOffers(t, g, loc, "HUD.zip", map[string]string{"HUD/ModInfo.xml": sfInfo("HUD", "HUD", "")})
	sfWant(t, "status", o[0].status, StatusInstalled)
}

func TestSevenDaysRepair(t *testing.T) {
	// The outer and inner folder differ only in upper and lower case. On
	// Windows that is one folder.
	g, loc := sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "hud", "HUD", "ModInfo.xml"), sfInfo("HUD", "HUD", "1.0"))
	sfRepair(t, g, loc)
	sfWant(t, "hud/HUD", sfList(t, g, loc), "HUD 1.0 on")

	// The same as Windows sees it: "HUD" and "hud" lead to one folder.
	if runtime.GOOS != "windows" {
		g, loc = sfSevenDays(t)
		sfWrite(t, filepath.Join(loc.ModsDir, "hud", "HUD", "ModInfo.xml"), sfInfo("HUD", "HUD", "1.0"))
		if err := os.Symlink("hud", filepath.Join(loc.ModsDir, "HUD")); err != nil {
			t.Fatal(err)
		}
		sfRepair(t, g, loc)
		sfWant(t, "one folder with two names", sfList(t, g, loc), "HUD 1.0 on")
		if exists(filepath.Join(loc.ModsDir, "HUD-2")) {
			t.Error("the repaired mod got a new folder name")
		}
	}

	// A newer version that is in place stays, with its settings.
	g, loc = sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "Foo", "ModInfo.xml"), sfInfo("Foo", "Foo", "2.0"))
	sfWrite(t, filepath.Join(loc.ModsDir, "Foo-1-0", "Foo", "ModInfo.xml"), sfInfo("Foo", "Foo", "1.0"))
	sfRepair(t, g, loc)
	sfWant(t, "newer version", sfList(t, g, loc), "Foo 2.0 on")
	if _, err := Manager(loc).UndoLast(); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(loc.ModsDir, "Foo-1-0", "Foo", "ModInfo.xml")) {
		t.Error("undo did not bring the badly unpacked mod back")
	}

	// An older one is replaced where it is, also under another folder name.
	g, loc = sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "MyFoo", "ModInfo.xml"), sfInfo("Foo", "Foo", "1.0"))
	sfWrite(t, filepath.Join(loc.ModsDir, "Foo-2-0", "Foo", "ModInfo.xml"), sfInfo("Foo", "Foo", "2.0"))
	sfRepair(t, g, loc)
	sfWant(t, "older version", sfList(t, g, loc), "Foo 2.0 on")

	// The folder of another mod is not touched.
	g, loc = sfSevenDays(t)
	sfWrite(t, filepath.Join(loc.ModsDir, "Core", "ModInfo.xml"), sfInfo("Other", "Other", "1.0"))
	sfWrite(t, filepath.Join(loc.ModsDir, "Pack", "Core", "ModInfo.xml"), sfInfo("Mine", "Mine", "1.0"))
	sfRepair(t, g, loc)
	sfWant(t, "folder in use", sfList(t, g, loc), "Mine 1.0 on, Other 1.0 on")
}

func TestSevenDaysModsTheGameRefuses(t *testing.T) {
	g, loc := sfSevenDays(t)
	legacy := map[string]string{"Old/ModInfo.xml": `<?xml version="1.0"?><xml><ModInfo><Name value="Old"/><Version value="1.0"/></ModInfo></xml>`}
	if o := sfOffers(t, g, loc, "Old.zip", legacy); len(o) != 1 || !o[0].has("mod_legacy") || o[0].ticked() {
		t.Errorf("old layout = %+v, want an unticked mod with a hint", o)
	}
	bad := map[string]string{"Bad/ModInfo.xml": sfInfo("Bad Mod!", "Bad Mod", "1.0")}
	if o := sfOffers(t, g, loc, "Bad.zip", bad); !o[0].has("modinfo_invalid") || !o[0].ticked() {
		t.Errorf("bad name = %+v, want a hint, but ticked", o)
	}
	good := map[string]string{"Good/ModInfo.xml": sfInfo("Good_Mod-1", "Good Mod", "1.0")}
	if o := sfOffers(t, g, loc, "Good.zip", good); len(o[0].notes) != 0 {
		t.Errorf("good mod has hints: %+v", o[0].notes)
	}
	sfInstall(t, g, loc, "Old.zip", legacy)
	sfWrite(t, filepath.Join(loc.GameDir, "Mods", "0_TFP_Harmony", "ModInfo.xml"), "<xml/>")
	for _, it := range g.Installed(loc, nil) {
		if it.Builtin != (len(it.Notes) == 0) {
			t.Errorf("%s: notes = %+v", it.Name, it.Notes)
		}
	}
}

func TestParseModInfoEncodings(t *testing.T) {
	want := ModInfo{Name: "Rucksack", DisplayName: "Größerer Rucksack – neu", Version: "1.5"}
	body := `<xml><Name value="Rucksack"/><DisplayName value="Größerer Rucksack – neu"/><Version value="1.5"/></xml>`
	var ansi []byte
	for _, r := range `<?xml version="1.0" encoding="windows-1252"?>` + body {
		if r == '–' {
			r = 0x96
		}
		ansi = append(ansi, byte(r))
	}
	le, be := []byte{0xff, 0xfe}, []byte{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(`<?xml version="1.0" encoding="utf-16"?>` + body)) {
		le = append(le, byte(u), byte(u>>8))
		be = append(be, byte(u>>8), byte(u))
	}
	for name, b := range map[string][]byte{"UTF-8": []byte(body), "Windows-1252": ansi, "UTF-16 LE": le, "UTF-16 BE": be, "UTF-16 without mark": le[2:]} {
		if got := ParseModInfo(b); got != want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// ---------- Elden Ring ----------

func sfCoop(ini string) map[string]string {
	return map[string]string{"SeamlessCoop/ersc.dll": "dll", "SeamlessCoop/ersc_settings.ini": ini, "ersc_launcher.exe": "exe"}
}

func TestEldenRingCoopSettingsSurviveUpdates(t *testing.T) {
	g, loc := sfEldenRing(t)
	sfInstall(t, g, loc, "Seamless Co-op v2.0.2.zip", sfCoop("[GAMEPLAY]\r\nallow_invaders = 1\r\n[PASSWORD]\r\ncooppassword = \r\n"))
	if err := g.SetCoopPassword(loc, "Kumpel abend"); err != nil {
		t.Fatal(err)
	}
	ini := g.coopIni(loc)
	sfWrite(t, ini, strings.Replace(sfRead(ini), "allow_invaders = 1", "allow_invaders = 0", 1))
	check := func(when string) {
		t.Helper()
		if pw, installed := g.CoopPassword(loc); pw != "Kumpel abend" || !installed {
			t.Errorf("%s: password = %q", when, pw)
		}
		if s := sfRead(ini); !strings.Contains(s, "allow_invaders = 0") {
			t.Errorf("%s: settings = %q", when, s)
		}
		ents, _ := os.ReadDir(filepath.Dir(ini))
		if len(ents) != 2 {
			t.Errorf("%s: files left behind: %v", when, ents)
		}
	}
	check("first install")
	sfInstall(t, g, loc, "Seamless Co-op v2.0.3.zip", sfCoop("[GAMEPLAY]\r\nallow_invaders = 1\r\nnew_key = 7\r\n[PASSWORD]\r\ncooppassword = \r\n"))
	check("update")
	if !strings.Contains(sfRead(ini), "new_key = 7") {
		t.Error("the new setting is missing")
	}
	// A download without the settings file.
	files := sfCoop("")
	delete(files, "SeamlessCoop/ersc_settings.ini")
	sfInstall(t, g, loc, "SeamlessCoop.zip", files)
	check("update without settings")
}

func TestEldenRingCoopVersion(t *testing.T) {
	g, loc := sfEldenRing(t)
	status := func(name string) string { return sfOffers(t, g, loc, name, sfCoop(""))[0].status }
	sfInstall(t, g, loc, "Seamless Co-op v2.0.2-510-2-0-2-1761575400.zip", sfCoop(""))
	sfWant(t, "newer", status("Seamless Co-op v2.0.3-510-2-0-3-1762887600.zip"), StatusUpdate)
	sfWant(t, "older", status("Seamless Co-op v2.0.1.zip"), StatusOlder)
	sfWant(t, "same", status("Seamless Co-op v2.0.2.zip"), StatusInstalled)
	sfWant(t, "without a version", status("SeamlessCoop.zip"), StatusInstalled)
	sfInstall(t, g, loc, "SeamlessCoop.zip", sfCoop(""))
	sfWant(t, "installed", sfList(t, g, loc), "Seamless Co-op on")
	sfWant(t, "without a version again", status("SeamlessCoop.zip"), StatusInstalled)

	for in, want := range map[string]string{
		"UnlockTheFps-216-4-0-1652290000": "4.0", "Elden Mod Loader-117-3-2-1662565440": "3.2", "Mod-1-2-3": "", "Fov-2020": "",
	} {
		sfWant(t, in, erVersion(in), want)
	}
}

// loader and DLL mods with their config.
func sfLoader(ini string) map[string]string {
	return map[string]string{"dinput8.dll": "L " + ini, "mod_loader_config.ini": "load_delay = " + ini}
}

func sfFov(dll, ini, toml string) map[string]string {
	return map[string]string{
		"mods/AdjustTheFov.dll": dll, "mods/AdjustTheFov.ini": ini,
		"mods/AdjustTheFov/keys.ini": ini, "mods/AdjustTheFov/config.toml": toml,
	}
}

func TestEldenRingUpdateKeepsSettings(t *testing.T) {
	for _, off := range []bool{false, true} {
		g, loc := sfEldenRing(t)
		game := loc.GameDir
		sfInstall(t, g, loc, "EldenModLoader 1.zip", sfLoader("5000"))
		sfInstall(t, g, loc, "AdjustTheFov-121-1-0-1650000000.zip", sfFov("v1", "fov = 48", "fov = 48"))
		sfWrite(t, filepath.Join(game, "mod_loader_config.ini"), "load_delay = 15000")
		dir := filepath.Join(game, "mods")
		for _, n := range []string{"AdjustTheFov.ini", "AdjustTheFov/keys.ini", "AdjustTheFov/config.toml"} {
			sfWrite(t, filepath.Join(dir, filepath.FromSlash(n)), "fov = 90")
		}
		state, dll := "on", "dinput8.dll"
		if off {
			sfSwitch(t, g, loc, "AdjustTheFov", false)
			sfSwitch(t, g, loc, "Elden Mod Loader", false)
			state, dll, dir = "off", "dinput8.dll.disabled", dir+disabledSuffix
		}
		update := sfFov("v2 longer", "fov = 48\nnew = 1", "fov = 48")
		o := sfOffers(t, g, loc, "AdjustTheFov-121-1-1-1660000000.zip", update)[0]
		if o.status != StatusUpdate || o.have != "1.0" || o.has("installed_disabled") != off || !o.ticked() {
			t.Errorf("off=%v: offer = %+v", off, o)
		}
		loader := sfOffers(t, g, loc, "EldenModLoader 1.1.zip", sfLoader("6000"))[0]
		if loader.status != StatusUpdate || loader.has("installed_disabled") != off {
			t.Errorf("off=%v: loader = %+v", off, loader)
		}
		sfInstall(t, g, loc, "AdjustTheFov-121-1-1-1660000000.zip", update)
		sfInstall(t, g, loc, "EldenModLoader 1.1.zip", sfLoader("6000"))
		// Never two copies, and still in the same state.
		sfWant(t, "installed", sfList(t, g, loc), "Elden Mod Loader 1.1 "+state+", AdjustTheFov "+state)
		sfWant(t, "loader", sfRead(filepath.Join(game, dll)), "L 6000")
		sfWant(t, "loader config", sfRead(filepath.Join(game, "mod_loader_config.ini")), "load_delay = 15000")
		for name, want := range map[string]string{
			"AdjustTheFov.dll": "v2 longer", "AdjustTheFov.ini": "fov = 90\nnew = 1",
			"AdjustTheFov/keys.ini": "fov = 90\nnew = 1", "AdjustTheFov/config.toml": "fov = 90",
		} {
			sfWant(t, name, sfRead(filepath.Join(dir, filepath.FromSlash(name))), want)
		}
		sfWant(t, "installed again", sfOffers(t, g, loc, "AdjustTheFov-121-1-1-1660000000.zip", update)[0].status, StatusInstalled)
		sfWant(t, "older", sfOffers(t, g, loc, "AdjustTheFov-121-1-0-1650000000.zip", sfFov("v1", "", ""))[0].status, StatusOlder)
		if off {
			sfSwitch(t, g, loc, "AdjustTheFov", true)
			sfSwitch(t, g, loc, "Elden Mod Loader", true)
			sfWant(t, "switched on", sfList(t, g, loc), "Elden Mod Loader 1.1 on, AdjustTheFov on")
		}
	}
}

func TestEldenRingTwoCopiesHaveTheirOwnID(t *testing.T) {
	g, loc := sfEldenRing(t)
	for _, p := range []string{"mods/Fov.dll", "mods_disabled/Fov.dll", "dinput8.dll", "dinput8.dll.disabled", "mod_loader_config.ini"} {
		sfWrite(t, filepath.Join(loc.GameDir, filepath.FromSlash(p)), "x")
	}
	sfWant(t, "installed", sfList(t, g, loc), "Elden Mod Loader on, Elden Mod Loader off, Fov on, Fov off")
	if p := sfFind(t, g, loc, "Elden Mod Loader", false).Paths; len(p) != 1 {
		t.Errorf("the switched off copy also claims the settings: %v", p)
	}
	// A failed switch leaves both copies as they are.
	if err := g.SetEnabled(loc, sfFind(t, g, loc, "Fov", true), false); err == nil {
		t.Error("switched off onto another copy")
	}
	sfWant(t, "installed", sfList(t, g, loc), "Elden Mod Loader on, Elden Mod Loader off, Fov on, Fov off")
}

func sfCodes(notes []Note) string {
	var out []string
	for _, n := range notes {
		out = append(out, n.Code)
	}
	return strings.Join(out, ",")
}

func TestEldenRingLoaderSwitch(t *testing.T) {
	g, loc := sfEldenRing(t)
	fov := sfFov("v1", "", "")
	sfInstall(t, g, loc, "AdjustTheFov.zip", fov)
	sfWant(t, "without loader", sfCodes(sfFind(t, g, loc, "AdjustTheFov", true).Notes), "needs_er_loader")
	sfWant(t, "tips", sfCodes(g.tips(loc, []Found{{Kind: "dllmod"}}, "windows")), "needs_er_loader")
	sfInstall(t, g, loc, "EldenModLoader 1.4.zip", sfLoader("1"))
	sfWant(t, "with loader", sfCodes(sfFind(t, g, loc, "AdjustTheFov", true).Notes), "")
	sfWant(t, "tips", sfCodes(g.tips(loc, []Found{{Kind: "loader"}}, "windows")), "er_loader_eac")
	sfWant(t, "banner", sfCodes(g.startNotes(loc, "windows")), "er_loader_eac")

	if !sfFind(t, g, loc, "Elden Mod Loader", true).CanToggle {
		t.Fatal("the loader cannot be switched off")
	}
	sfSwitch(t, g, loc, "Elden Mod Loader", false)
	if exists(filepath.Join(loc.GameDir, "dinput8.dll")) {
		t.Error("the game still loads the loader")
	}
	// Switched off counts as off everywhere.
	if err := g.SetEnabled(loc, sfFind(t, g, loc, "Elden Mod Loader", false), false); err != nil {
		t.Error(err)
	}
	sfWant(t, "list", sfList(t, g, loc), "Elden Mod Loader 1.4 off, AdjustTheFov on")
	sfWant(t, "loader off", sfCodes(sfFind(t, g, loc, "AdjustTheFov", true).Notes), "er_loader_off")
	if o := sfOffers(t, g, loc, "PauseTheGame.zip", map[string]string{"PauseTheGame.dll": "x"}); !o[0].has("er_loader_off") {
		t.Errorf("offer = %+v", o)
	}
	sfWant(t, "banner", sfCodes(g.startNotes(loc, "windows"))+sfCodes(g.startNotes(loc, "linux")), "")
}

func TestEldenRingStartButton(t *testing.T) {
	g, loc := sfEldenRing(t)
	launcher := filepath.Join(loc.GameDir, "ersc_launcher.exe")
	start := func(goos string) string {
		t.Helper()
		exe, err := g.startProgram(loc, goos)
		if err != nil {
			return err.Error()
		}
		return exe
	}
	sfWant(t, "nothing installed", start("windows"), "")
	sfInstall(t, g, loc, "EldenModLoader.zip", sfLoader("1"))
	sfWant(t, "loader only", start("windows"), "")
	sfInstall(t, g, loc, "Seamless Co-op v2.0.3.zip", sfCoop(""))
	sfWant(t, "co-op and loader", start("windows"), launcher)
	sfWant(t, "banner", sfCodes(g.startNotes(loc, "windows")), "")
	sfWant(t, "tips", sfCodes(g.tips(loc, []Found{{Kind: "coop"}}, "windows")), "tip_er_coop")
	sfWant(t, "tips for a DLL mod", sfCodes(g.tips(loc, []Found{{Kind: "dllmod"}}, "windows")), "")

	// Linux: the button starts Steam, so the text says what to do there.
	sfWant(t, "Linux", start("linux"), "")
	tips := g.tips(loc, []Found{{Kind: "coop"}}, "linux")
	sfWant(t, "Linux tips", sfCodes(tips), "er_linux_coop,tip_er_coop_linux")
	sfWant(t, "option", tips[0].Params["option"], `WINEDLLOVERRIDES="dinput8=n,b" bash -c 'exec "${@/start_protected_game.exe/ersc_launcher.exe}"' -- %command%`)
	sfSwitch(t, g, loc, "Elden Mod Loader", false)
	sfWant(t, "option without loader", g.startNotes(loc, "linux")[0].Params["option"], `bash -c 'exec "${@/start_protected_game.exe/ersc_launcher.exe}"' -- %command%`)

	// A virus scanner took the launcher away: do not start the normal game.
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	sfWant(t, "launcher missing", start("windows"), ErrNoCoopLauncher.Error())
	if c := sfCodes(sfFind(t, g, loc, "Seamless Co-op", true).Notes); !strings.Contains(c, "coop_no_launcher") {
		t.Errorf("notes = %s", c)
	}
	// The launcher of an old version put there by hand.
	sfWrite(t, filepath.Join(loc.GameDir, erOldLauncher), "")
	sfWant(t, "old launcher", start("windows"), filepath.Join(loc.GameDir, erOldLauncher))
}

func TestEldenRingRecognition(t *testing.T) {
	g, loc := sfEldenRing(t)
	for _, c := range []struct {
		name  string
		files string
		want  string // kind of each offer, with "?" if not ticked
	}{
		// Known mods in the layouts they come in.
		{"UnlockTheFps-216-4-0-1652290000.zip", "UnlockTheFps.dll UnlockTheFps/config.ini", "dllmod"},
		{"AdjustTheFov-121-1-3-1650000000.zip", "mods/AdjustTheFov.dll mods/AdjustTheFov/config.ini", "dllmod"},
		{"DisableRuneLoss-376-2-0-1652290000.zip", "DisableRuneLoss.dll", "dllmod"},
		{"Roll.zip", "mods/Roll.dll mods/Roll/config.ini", "dllmod"},
		{"Elden Ring NoHUD.zip", "NoHUD.dll", "dllmod"},
		// Probably, but nothing names the game.
		{"Roll.zip", "mods/Roll.dll", "dllmod?"},
		{"Roll.zip", "Roll.dll Roll/config.ini", "dllmod?"},
		{"dxwrapper.zip", "dxwrapper.dll dxwrapper.ini", "dllmod?"},
		{"Elden Ring and Nightreign Fps.zip", "Fps.dll", "dllmod?"},
		// Other games.
		{"HollowMod.zip", "Mods/HollowMod.dll", ""},
		{"DS3 dxwrapper.zip", "dxwrapper.dll dxwrapper.ini", ""},
		{"Elden Ring Nightreign FPS Unlock.zip", "NrFps.dll", ""},
		{"Elden Ring Nightreign Armor.zip", "parts/am_m_1000.partsbnd.dcx", ""},
		{"AC6 Mod Loader.zip", "dinput8.dll mod_loader_config.ini mods/x.txt", ""},
		{"Sekiro Mod Engine-6-0-1-16-1554000000.zip", "dinput8.dll modengine.ini mods/readme.txt", ""},
		{"ModEngine.zip", "dinput8.dll modengine.ini mods/readme.txt", ""},
		// The loader.
		{"loader.zip", "dinput8.dll mod_loader_config.ini", "loader"},
		{"EldenModLoader-117-3-2-1662565440.zip", "dinput8.dll mods/x.txt", "loader"},
		{"Ultrawide fix.zip", "dinput8.dll mods/x.txt", "loader?"},
		// Overhauls, also with their own copy of Seamless Co-op.
		{"Reforged 2.1.0.zip", "ERR/config_eldenring.toml ERR/mod/SeamlessCoop/ersc.dll ERR/mod/regulation.bin", "me2?"},
		{"Elden Ring Reforged.zip", "reforged.me3 mod/x.txt", "me2?"},
		{"ersc.zip", "SeamlessCoop/ersc.dll ersc_launcher.exe", "coop"},
	} {
		files := map[string]string{}
		for _, n := range strings.Fields(c.files) {
			files[n] = "x"
		}
		var got []string
		for _, o := range sfOffers(t, g, loc, c.name, files) {
			k := o.Kind
			if !o.ticked() {
				k += "?"
			}
			if o.Unsure != o.has("er_unsure") {
				t.Errorf("%s: unticked without a word why", c.name)
			}
			got = append(got, k)
		}
		sfWant(t, c.name+" ("+c.files+")", strings.Join(got, ","), c.want)
	}
}

func TestEldenRingDLLsInSeparateFolders(t *testing.T) {
	g, loc := sfEldenRing(t)
	sfInstall(t, g, loc, "EldenModLoader.zip", sfLoader("1"))
	files := map[string]string{"Fast/Roll.dll": "fast", "Fast/Roll.ini": "", "Slow/Roll.dll": "slow", "Slow/Roll.ini": ""}
	o := sfOffers(t, g, loc, "Elden Ring Roll.zip", files)
	if len(o) != 2 || o[0].Variant != "Fast" || o[1].Variant != "Slow" || !o[0].ticked() || o[1].ticked() {
		t.Fatalf("offers = %+v, want two variants", o)
	}
	sfInstall(t, g, loc, "Elden Ring Roll.zip", files, "Slow")
	// Directly in the mods folder, or the loader does not load it.
	sfWant(t, "variant", sfRead(filepath.Join(loc.GameDir, "mods", "Roll.dll")), "slow")
}

func TestEldenRingPasswordKeepsUnreadableFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file that can be written but not read")
	}
	g, loc := sfEldenRing(t)
	p := g.coopIni(loc)
	sfWrite(t, p, "[GAMEPLAY]\nallow_invaders = 0\n")
	if err := os.Chmod(p, 0o200); err != nil {
		t.Fatal(err)
	}
	if err := g.SetCoopPassword(loc, "abc"); err == nil {
		t.Error("the settings could not be read, but the password was saved")
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if b := sfRead(p); !strings.Contains(b, "allow_invaders = 0") {
		t.Errorf("the other settings are lost: %q", b)
	}
}
