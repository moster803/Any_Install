package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// overhaul returns the files of a download with an overhaul and the mods it
// brings, given as "folder" or "folder version".
func overhaul(id, version string, brings ...string) map[string]string {
	files := map[string]string{"Mods/" + id + "/ModInfo.xml": info7d(id, version)}
	for _, f := range []string{"items", "blocks", "recipes", "loot", "progression", "entityclasses", "entitygroups", "buffs", "quests"} {
		files["Mods/"+id+"/Config/"+f+".xml"] = "<configs>" + strings.Repeat(" ", 300<<10) + "</configs>"
	}
	files["Mods/"+id+"/Resources/big.unity3d"] = id
	for _, x := range brings {
		name, v, _ := strings.Cut(x, " ")
		if v == "" {
			v = "1.0"
		}
		files["Mods/"+name+"/ModInfo.xml"] = info7d(name, v)
		files["Mods/"+name+"/from.txt"] = id
	}
	return files
}

type world struct {
	t    *testing.T
	s    *Server
	base string
	dl   string
	mods string // the Mods folder
}

// overhaulWorld is a computer with 7 Days to Die and no mods.
func overhaulWorld(t *testing.T) world {
	s, base, env := testServer(t)
	w := world{t, s, base, clearDownloads(t, env), filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods")}
	if err := os.RemoveAll(w.mods); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w world) zip(name string, age time.Duration, files map[string]string) {
	w.t.Helper()
	makeZip(w.t, filepath.Join(w.dl, name), age, files)
}

// there lists the mod folders with the overhaul they came from; "-" marks
// mods that are switched off.
func (w world) there() string {
	var out []string
	for _, off := range []string{"", "_disabled"} {
		ents, _ := os.ReadDir(w.mods + off)
		for _, e := range ents {
			x := e.Name()
			if b, err := os.ReadFile(filepath.Join(w.mods+off, x, "from.txt")); err == nil {
				x += ":" + string(b)
			}
			if off != "" {
				x = "-" + x
			}
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (w world) want(what, want string) {
	w.t.Helper()
	if got := w.there(); got != want {
		w.t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

func (w world) scan() []listed { w.t.Helper(); return scanMods(w.t, w.s, w.base, "7dtd") }

// tickedNames lists what is ticked as "file/mod".
func (w world) tickedNames() string {
	w.t.Helper()
	var out []string
	for _, x := range ticked(w.scan()) {
		out = append(out, x.File+"/"+x.Name)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (w world) install(mods ...listed) map[string]any {
	w.t.Helper()
	items := []m{}
	for _, x := range mods {
		items = append(items, m{"path": x.Path, "key": x.Key})
	}
	return w.post("install", m{"items": items})
}

func (w world) post(what string, body m) map[string]any {
	w.t.Helper()
	body["game"] = "7dtd"
	var r map[string]any
	if code := call(w.t, w.s, "POST", w.base+"/api/"+what, body, &r); code != http.StatusOK {
		w.t.Fatalf("%s: %d %v", what, code, r)
	}
	return r
}

func (w world) installed() map[string]any {
	w.t.Helper()
	var r map[string]any
	call(w.t, w.s, "GET", w.base+"/api/installed?game=7dtd", nil, &r)
	return r
}

func (w world) id(name string) string {
	w.t.Helper()
	for _, x := range w.installed()["items"].([]any) {
		if it := x.(map[string]any); it["name"] == name {
			return it["id"].(string)
		}
	}
	w.t.Fatalf("%s is not installed", name)
	return ""
}

func noteOf(x listed, code string) map[string]string {
	for _, n := range x.Notes {
		if n.Code == code {
			if n.Params == nil {
				return map[string]string{}
			}
			return n.Params
		}
	}
	return nil
}

func find(t *testing.T, list []listed, file, name string) listed {
	t.Helper()
	for _, x := range list {
		if x.File == file && x.Name == name {
			return x
		}
	}
	t.Fatalf("%s/%s is not in the list", file, name)
	return listed{}
}

const oldPack = "0-Guns:Old 0-SCore:Old Old"

// The way of the friend: an overhaul installed with Any Install, a small
// mod on its own, then another overhaul. The old one goes with everything
// it brought, and the mods both have come from the new one, also when its
// version of them is older.
func TestNewOverhaulReplacesTheOldOne(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old.zip", 50*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	w.zip("Hud.zip", 40*time.Hour, map[string]string{"Hud/ModInfo.xml": info7d("Hud", "1.0")})
	w.install(ticked(w.scan())...)
	w.want("the old overhaul and a mod of its own", "0-Guns:Old 0-SCore:Old Hud Old")

	// The change is dated now, so the new download must be later.
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 1.0", "0-Quests"))
	if got := w.tickedNames(); got != "New.zip/0-Quests New.zip/0-SCore New.zip/New" {
		t.Errorf("ticked: %s", got)
	}
	x := find(t, w.scan(), "New.zip", "New")
	if n := noteOf(x, "replaces_overhaul"); n["mod"] != "Old" || n["n"] != "3" || n["names"] != "Old\n0-Guns\n0-SCore" {
		t.Errorf("note: %v", x.Notes)
	}
	if x := find(t, w.scan(), "New.zip", "0-SCore"); x.Status != "new" {
		t.Errorf("a mod both bring: %+v", x)
	}
	r := w.install(ticked(w.scan())...)
	if got, _ := r["replaced"].(map[string]any); got["mod"] != "Old" || got["n"] != 3.0 || got["stay"] != 1.0 {
		t.Errorf("answer: %v", r["replaced"])
	}
	w.want("after the install", "0-Quests:New 0-SCore:New Hud New")

	// The old download is not offered as a present: it was just replaced.
	if got := w.tickedNames(); got != "" {
		t.Errorf("ticked after the install: %s", got)
	}
	if n := noteOf(find(t, w.scan(), "Old.zip", "Old"), "replaces_overhaul"); n["mod"] != "New" {
		t.Errorf("note of the old one: %v", n)
	}
	inst := w.installed()
	if k, _ := inst["kept"].(map[string]any); k["mod"] != "Old" || k["n"] != 3.0 || k["size"].(float64) < 2<<20 {
		t.Errorf("kept: %v", inst["kept"])
	}
	w.post("undo", m{})
	w.want("undone", "0-Guns:Old 0-SCore:Old Hud Old")
	if inst := w.installed(); inst["kept"] != nil {
		t.Errorf("kept after undo: %v", inst["kept"])
	}
	// And back once more, by hand.
	w.install(ticked(w.scan())...)
	w.want("again", "0-Quests:New 0-SCore:New Hud New")
}

// Deleting the old overhaul for good leaves undo working.
func TestPurge(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old.zip", 50*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 1.0"))
	w.install(ticked(w.scan())...)
	backup := filepath.Join(filepath.Dir(w.mods), "AnyInstall-Backup")
	k := w.installed()["kept"].(map[string]any)
	w.post("purge", m{"id": k["id"]})
	if inst := w.installed(); inst["kept"] != nil {
		t.Errorf("kept: %v", inst["kept"])
	}
	left := 0
	_ = filepath.WalkDir(backup, func(p string, _ os.DirEntry, _ error) error {
		if strings.HasSuffix(p, "items.xml") {
			left++
		}
		return nil
	})
	if left != 0 {
		t.Errorf("%d files of the old overhaul are still there", left)
	}
	w.want("purged", "0-SCore:New New")
	w.post("undo", m{})
	w.want("undone", "")

	// A removed overhaul: nothing is left to undo but the install before.
	w.zip("Old.zip", -2*time.Minute, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	w.want("installed again", oldPack)
	inst := w.installed()
	id := w.id("Old")
	if with := inst["overhauls"].(map[string]any)[id].([]any); len(with) != 3 {
		t.Errorf("removed together: %v", with)
	}
	w.post("remove", m{"id": id, "all": true})
	w.want("removed", "")
	w.post("undo", m{})
	w.want("back", oldPack)
	w.post("remove", m{"id": id, "all": true})
	w.post("purge", m{"id": w.installed()["kept"].(map[string]any)["id"]})
	if last := w.installed()["last"].(map[string]any); last["action"] != "install" {
		t.Errorf("last change: %v", last)
	}
	w.post("undo", m{})
	w.want("the install before undone", "")
}

// A small mod that was ticked together with the overhaul stays. In records
// of old versions nobody can tell it apart, then it goes as well.
func TestModInstalledTogetherWithAnOverhaul(t *testing.T) {
	for _, old := range []bool{false, true} {
		w := overhaulWorld(t)
		w.zip("Old.zip", 50*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
		w.zip("Hud.zip", 40*time.Hour, map[string]string{"Hud/ModInfo.xml": info7d("Hud", "1.0")})
		w.install(ticked(w.scan())...)
		w.want("the old overhaul and the small mod", "0-Guns:Old 0-SCore:Old Hud Old")
		want := "0-SCore:New Hud New"
		if old {
			forgetDownloads(t, filepath.Join(filepath.Dir(w.mods), "AnyInstall-Backup"))
			want = "0-SCore:New New"
		}
		w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 1.0"))
		w.install(ticked(w.scan())...)
		w.want("the new overhaul", want)
		w.post("undo", m{})
		w.want("undone", "0-Guns:Old 0-SCore:Old Hud Old")
	}
}

// forgetDownloads turns the records into those of version 0.3.0.
func forgetDownloads(t *testing.T, backup string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(backup, "*", "record.json"))
	if len(files) == 0 {
		t.Fatal("no records")
	}
	for _, p := range files {
		var r map[string]any
		if err := json.Unmarshal([]byte(readFile(p)), &r); err != nil {
			t.Fatal(err)
		}
		for _, e := range r["entries"].([]any) {
			for _, k := range []string{"from", "removed", "size"} {
				delete(e.(map[string]any), k)
			}
		}
		b, _ := json.Marshal(r)
		putFile(t, p, string(b))
	}
}

// Unpacked by hand, nobody knows what belongs together: everything in the
// folder goes, except what Any Install put there on its own.
func TestOverhaulUnpackedByHand(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Hud.zip", 40*time.Hour, map[string]string{"Hud/ModInfo.xml": info7d("Hud", "1.0")})
	w.install(ticked(w.scan())...)
	for name, content := range overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns") {
		putFile(t, filepath.Join(filepath.Dir(w.mods), filepath.FromSlash(name)), content)
	}
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 1.0"))
	w.install(ticked(w.scan())...)
	w.want("installed", "0-SCore:New Hud New")
	w.post("undo", m{})
	w.want("undone", "0-Guns:Old 0-SCore:Old Hud Old")
}

// Two new overhauls in the download folder: only the later one is ticked,
// with all of its mods, and nothing of the other one.
func TestTwoNewOverhauls(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old.zip", 3*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.zip("New.zip", 2*time.Hour, overhaul("New", "1.0", "0-SCore 1.0"))
	w.zip("SCore.zip", time.Hour, map[string]string{"0-SCore/ModInfo.xml": info7d("0-SCore", "3.0")})
	if got := w.tickedNames(); got != "New.zip/0-SCore New.zip/New" {
		t.Errorf("ticked: %s", got)
	}
	if n := noteOf(find(t, w.scan(), "Old.zip", "Old"), "one_overhaul"); n["file"] != "New.zip" {
		t.Errorf("note: %v", n)
	}
	// The page never asks for both, but the program must not install them.
	var both []listed
	for _, x := range w.scan() {
		if x.File != "SCore.zip" {
			both = append(both, x)
		}
	}
	r := w.install(both...)
	w.want("installed", "0-SCore:New New")
	if s := r["skipped"].([]any); len(s) != 3 || s[0].(map[string]any)["reason"] != "one_overhaul" {
		t.Errorf("skipped: %v", s)
	}
}

// A newer version of the same overhaul is an update like any other.
func TestOverhaulUpdate(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old 3.5.zip", 3*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	w.zip("Old 3.6.zip", -time.Minute, overhaul("Old", "3.6", "0-SCore 2.1"))
	if got := w.tickedNames(); got != "Old 3.6.zip/0-SCore Old 3.6.zip/Old" {
		t.Errorf("ticked: %s", got)
	}
	x := find(t, w.scan(), "Old 3.6.zip", "Old")
	if x.Status != "update" || noteOf(x, "replaces_overhaul") != nil {
		t.Errorf("%+v", x)
	}
	if r := w.install(ticked(w.scan())...); r["replaced"] != nil {
		t.Errorf("answer: %v", r["replaced"])
	}
	w.want("updated", "0-Guns:Old 0-SCore:Old Old")
	// Both installs belong to the overhaul.
	if with := w.installed()["overhauls"].(map[string]any)[w.id("Old")].([]any); len(with) != 3 {
		t.Errorf("removed together: %v", with)
	}
}

// An overhaul that is switched off does not disturb a new one and stays,
// but the mods both have must not stay switched off.
func TestOverhaulSwitchedOff(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old.zip", 3*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	for _, name := range []string{"Old", "0-SCore", "0-Guns"} {
		w.post("toggle", m{"id": w.id(name), "on": false})
	}
	w.want("off", "-0-Guns:Old -0-SCore:Old -Old")
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 1.0"))
	x := find(t, w.scan(), "New.zip", "New")
	if noteOf(x, "replaces_overhaul") != nil || !x.Checked {
		t.Errorf("%+v", x)
	}
	w.install(ticked(w.scan())...)
	w.want("installed", "-0-Guns:Old -Old 0-SCore:New New")
	w.post("undo", m{})
	w.want("undone", "-0-Guns:Old -0-SCore:Old -Old")
}

// Both are there and switched on, because an older Any Install put one on
// top of the other. The page says so, and either can be removed completely
// without breaking the other.
func TestTwoOverhaulsAtOnce(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old.zip", 3*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 3.0"))
	// What version 0.3.0 did: one mod after the other in one change.
	files := overhaul("New", "1.0", "0-SCore 3.0")
	delete(files, "Mods/New/Config/items.xml") // not an overhaul yet
	w.zip("New.zip", -time.Minute, files)
	w.install(ticked(w.scan())...)
	putFile(t, filepath.Join(w.mods, "New", "Config", "items.xml"), strings.Repeat(" ", 300<<10))
	w.want("both", "0-Guns:Old 0-SCore:New New Old")
	inst := w.installed()
	warned := 0
	for _, x := range inst["items"].([]any) {
		notes, _ := x.(map[string]any)["notes"].([]any)
		for _, n := range notes {
			if n.(map[string]any)["code"] == "two_overhauls" {
				warned++
			}
		}
	}
	if warned != 2 {
		t.Errorf("%d warnings", warned)
	}
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 3.0"))
	if got := w.tickedNames(); got != "" {
		t.Errorf("ticked: %s", got)
	}
	w.post("remove", m{"id": w.id("Old"), "all": true})
	w.want("the old one removed", "0-SCore:New New")
	w.post("undo", m{})
	// Installing the new one again also takes the old one out.
	var again []listed
	for _, x := range w.scan() {
		if x.File == "New.zip" {
			again = append(again, x)
		}
	}
	w.install(again...)
	w.want("the new one installed again", "0-SCore:New New")
}

// If the new overhaul cannot be unpacked, the old one is back afterwards.
func TestFailedOverhaulBringsTheOldOneBack(t *testing.T) {
	w := overhaulWorld(t)
	w.zip("Old.zip", 3*time.Hour, overhaul("Old", "3.5", "0-SCore 2.0", "0-Guns"))
	w.install(ticked(w.scan())...)
	w.zip("New.zip", -time.Minute, overhaul("New", "1.0", "0-SCore 1.0"))
	list := ticked(w.scan())
	p := filepath.Join(w.dl, "New.zip")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// Damages the content of a file, the list at the end stays readable.
	at := strings.Index(string(b), "Mods/0-SCore/from.txt") + len("Mods/0-SCore/from.txt")
	copy(b[at:], "\xff\xff\xff")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	code, r := installMods(t, w.s, w.base, "7dtd", list...)
	if code == http.StatusOK {
		t.Fatalf("installed a damaged download: %+v", r)
	}
	w.want("after the failure", oldPack)
}

// Two overhauls often bring the same version of a library. Each download
// has to be complete, no matter which one is chosen, and copies of a
// download are still shown only once.
func TestOverhaulsWithTheSameMod(t *testing.T) {
	w := overhaulWorld(t)
	same := func(id string, more ...string) map[string]string {
		files := overhaul(id, "1.0", more...)
		files["Mods/0-Lib/ModInfo.xml"] = info7d("0-Lib", "1.0")
		return files
	}
	w.zip("Old.zip", 5*time.Hour, same("Old", "0-Guns"))
	w.zip("New.zip", 3*time.Hour, same("New"))
	w.zip("New (1).zip", 2*time.Hour, same("New"))
	w.zip("Lib.zip", time.Hour, map[string]string{"0-Lib/ModInfo.xml": info7d("0-Lib", "1.0")})
	var got []string
	for _, x := range w.scan() {
		got = append(got, x.File+"/"+x.Name)
	}
	sort.Strings(got)
	want := "Lib.zip/0-Lib New (1).zip/0-Lib New (1).zip/New Old.zip/0-Guns Old.zip/0-Lib Old.zip/Old"
	if s := strings.Join(got, " "); s != want {
		t.Errorf("shown:\n got %s\nwant %s", s, want)
	}
	if got := w.tickedNames(); got != "New (1).zip/0-Lib New (1).zip/New" {
		t.Errorf("ticked: %s", got)
	}
	var old []listed
	for _, x := range w.scan() {
		if x.File == "Old.zip" {
			old = append(old, x)
		}
	}
	w.install(old...)
	w.want("the older download", "0-Guns:Old 0-Lib Old")
	if got := w.tickedNames(); got != "" {
		t.Errorf("ticked after the install: %s", got)
	}
	var neu []listed
	for _, x := range w.scan() {
		if x.File == "New (1).zip" {
			neu = append(neu, x)
		}
	}
	w.install(neu...)
	w.want("then the newer one", "0-Lib New")
}
