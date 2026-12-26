package games

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/moster803/Any_Install/internal/archive"
)

func writeTest(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mcWorld is a .minecraft folder with the given versions ("fabric-loader-x"
// -> Minecraft version, "" for plain Minecraft).
func mcWorld(t *testing.T, versions map[string]string) (*Minecraft, Location) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".minecraft")
	for id, mc := range versions {
		writeTest(t, filepath.Join(root, "versions", id, id+".json"), `{"id":"`+id+`","inheritsFrom":"`+mc+`"}`)
	}
	if err := os.MkdirAll(filepath.Join(root, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Minecraft{}, Location{Found: true, Root: root, ModsDir: filepath.Join(root, "mods"), Via: "default", GameDir: root,
		Backup: filepath.Join(root, "AnyInstall-Backup"), Allowed: []string{root}}
}

func fabricJar(id, version, mc string, deps ...string) string {
	d := `"minecraft":"` + mc + `"`
	for _, x := range deps {
		d += `,"` + x + `":"*"`
	}
	return string(zipBytes(map[string]string{"fabric.mod.json": `{"id":"` + id + `","name":"` + id + `","version":"` + version + `","depends":{` + d + `}}`}))
}

// installAll installs everything a download offers, like the server does.
func installAll(t *testing.T, g Game, loc Location, file, content string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), file)
	writeTest(t, p, content)
	src, err := archive.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	ents, err := src.Entries()
	if err != nil {
		t.Fatal(err)
	}
	m := Manager(loc)
	tx, err := m.Begin(g.ID(), "install")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range g.Analyze(src, ents) {
		plan, err := g.Plan(loc, g.Installed(loc, m), f)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Apply(src, plan); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit([]string{file}); err != nil {
		t.Fatal(err)
	}
}

func modFiles(t *testing.T, loc Location) []string {
	t.Helper()
	ents, err := os.ReadDir(loc.ModsDir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func codes(notes []Note) string {
	var out []string
	for _, n := range notes {
		out = append(out, n.Code)
	}
	return strings.Join(out, ",")
}

func TestMinecraftUpdateOfSwitchedOffMod(t *testing.T) {
	g, loc := mcWorld(t, map[string]string{"fabric-loader-0.19.3-26.4.1": "26.4.1"})
	m := Manager(loc)
	installAll(t, g, loc, "sodium-1.0.jar", fabricJar("sodium", "1.0", "~26.4"))
	if err := g.SetEnabled(loc, g.Installed(loc, m)[0], false); err != nil {
		t.Fatal(err)
	}
	update := Found{Kind: "jar", ModID: "sodium", Version: "1.1", Loader: "fabric", MCVersion: "~26.4", Folder: "sodium-1.1.jar"}
	st, have, notes := g.Status(loc, g.Installed(loc, m), update, m)
	if st != StatusUpdate || have != "1.0" || codes(notes) != "installed_disabled" {
		t.Errorf("status = %s, %s, %s", st, have, codes(notes))
	}
	installAll(t, g, loc, "sodium-1.1.jar", fabricJar("sodium", "1.1", "~26.4"))
	if got := modFiles(t, loc); !reflect.DeepEqual(got, []string{"sodium-1.1.jar.disabled"}) {
		t.Fatalf("after the update: %v", got)
	}
	it := g.Installed(loc, m)[0]
	if it.Enabled || it.Version != "1.1" {
		t.Errorf("installed = %+v", it)
	}
	if err := g.SetEnabled(loc, it, true); err != nil {
		t.Fatal(err)
	}
	// Switched on again, an update replaces it as usual.
	installAll(t, g, loc, "sodium-1.2.jar", fabricJar("sodium", "1.2", "~26.4"))
	if got := modFiles(t, loc); !reflect.DeepEqual(got, []string{"sodium-1.2.jar"}) {
		t.Errorf("after the second update: %v", got)
	}
}

func TestMinecraftSwitchedOnCopyWins(t *testing.T) {
	g, loc := mcWorld(t, nil)
	writeTest(t, filepath.Join(loc.ModsDir, "a.jar.disabled"), fabricJar("a", "3.0", "*"))
	writeTest(t, filepath.Join(loc.ModsDir, "a.jar"), fabricJar("a", "1.0", "*"))
	inst := g.Installed(loc, nil)
	if len(inst) != 2 || inst[0].ID == inst[1].ID {
		t.Fatalf("two files with one id: %+v", inst)
	}
	st, have, _ := g.Status(loc, inst, Found{Kind: "jar", ModID: "a", Version: "2.0", Folder: "a-2.jar"}, nil)
	if st != StatusUpdate || have != "1.0" {
		t.Errorf("compared with the switched off copy: %s %s", st, have)
	}
	installAll(t, g, loc, "a-2.jar", fabricJar("a", "2.0", "*"))
	if got := modFiles(t, loc); !reflect.DeepEqual(got, []string{"a-2.jar"}) {
		t.Errorf("after the update: %v", got)
	}
}

func TestMinecraftFabricAPIHint(t *testing.T) {
	g, loc := mcWorld(t, map[string]string{"fabric-loader-0.16.5-1.21.1": "1.21.1", "neoforge-21.1.200": "1.21.1"})
	f := Found{Kind: "jar", ModID: "x", Version: "1", Loader: "fabric", MCVersion: "1.21.1", Deps: []string{"fabric-api"}, Folder: "x.jar"}
	status := func() string {
		_, _, notes := g.Status(loc, g.Installed(loc, nil), f, nil)
		return codes(notes)
	}
	writeTest(t, filepath.Join(loc.ModsDir, "fabric-api.jar.disabled"), fabricJar("fabric-api", "1", "1.21.1"))
	if got := status(); got != "mc_needs_fabric_api" {
		t.Errorf("Fabric API switched off: %q", got)
	}
	// Installed anyway: the page after installing and the list say so.
	writeTest(t, filepath.Join(loc.ModsDir, "x.jar"), fabricJar("x", "1", "1.21.1", "fabric-api"))
	defer func() {
		for _, it := range g.Installed(loc, nil) {
			if codes(it.Notes) != "" {
				t.Errorf("%s with Fabric API: %q", it.Name, codes(it.Notes))
			}
		}
		if got := codes(g.Tips(loc, []Found{f})); strings.Contains(got, "tip_mc_fabric_api") {
			t.Errorf("tips with Fabric API: %q", got)
		}
	}()
	if got := codes(g.Tips(loc, []Found{f})); !strings.HasPrefix(got, "tip_mc_fabric_api") {
		t.Errorf("tips: %q", got)
	}
	for _, it := range g.Installed(loc, nil) {
		if want := map[bool]string{true: "mc_no_fabric_api"}[it.ModID == "x"]; codes(it.Notes) != want {
			t.Errorf("%s without Fabric API: %q", it.Name, codes(it.Notes))
		}
	}
	if err := g.SetEnabled(loc, g.Installed(loc, nil)[0], true); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "" {
		t.Errorf("Fabric API switched on: %q", got)
	}
}

func TestMinecraftInstallAgain(t *testing.T) {
	g, loc := mcWorld(t, nil)
	writeTest(t, filepath.Join(loc.ModsDir, "a.jar"), fabricJar("a", "1.0", "*"))
	writeTest(t, filepath.Join(loc.ModsDir, "other.jar"), fabricJar("b", "1.0", "*"))
	inst := g.Installed(loc, nil)
	// Without a version it is not an update again and again.
	if st, _, _ := g.Status(loc, inst, Found{Kind: "jar", ModID: "a", Folder: "a.jar"}, nil); st != StatusInstalled {
		t.Errorf("download without a version: %s", st)
	}
	// The file belongs to another mod.
	_, _, notes := g.Status(loc, inst, Found{Kind: "jar", ModID: "c", Version: "1", Folder: "Other.jar"}, nil)
	if len(notes) != 1 || notes[0].Code != "replaces" || !notes[0].Untick || notes[0].Params["mod"] != "b" {
		t.Errorf("another mod's file: %+v", notes)
	}
}

func TestMinecraftMultiLoaderJar(t *testing.T) {
	jar := map[string]string{
		"fabric.mod.json":             `{"id":"distanthorizons","name":"Distant Horizons","version":"2.4.0","depends":{"minecraft":["1.21.1","1.21"],"fabric-api":"*"}}`,
		"quilt.mod.json":              `{"quilt_loader":{"id":"distanthorizons","version":"2.4.0","depends":[{"id":"minecraft","versions":"1.21.1"}]}}`,
		"META-INF/neoforge.mods.toml": "[[mods]]\nmodId=\"distanthorizons\"\nversion=\"2.4.0\"\n[[dependencies.distanthorizons]]\nmodId=\"minecraft\"\nversionRange=\"[1.21.4]\"\n",
		"META-INF/mods.toml":          "[[mods]]\nmodId=\"distanthorizons\"\nversion=\"2.4.0\"\n[[dependencies.distanthorizons]]\nmodId=\"minecraft\"\nversionRange=\"[1.20.1]\"\n",
	}
	f := analyze(t, &Minecraft{}, "DistantHorizons.jar", jar)
	if len(f) != 1 || f[0].Loader != "fabric" || len(f[0].Also) != 3 {
		t.Fatalf("found = %+v", f)
	}
	for _, c := range []struct {
		profile, mc, want string
	}{
		{"fabric-loader-0.16.5-1.21.1", "1.21.1", "mc_needs_fabric_api"},
		{"neoforge-21.4.1", "1.21.4", ""},
		{"1.20.1-forge-47.2.0", "1.20.1", ""},
		// Every loader has its own Minecraft versions.
		{"neoforge-21.1.200", "1.21.1", "mc_wrong_version"},
		{"1.21.4-forge-54.0", "1.21.4", "mc_wrong_version"},
		{"1.21.1", "1.21.1", "mc_needs_loader,mc_needs_fabric_api"},
	} {
		g, loc := mcWorld(t, map[string]string{c.profile: c.mc})
		st, _, notes := g.Status(loc, nil, f[0], nil)
		if st != StatusNew || codes(notes) != c.want {
			t.Errorf("%s: %s %q, want %q", c.profile, st, codes(notes), c.want)
		}
		writeTest(t, filepath.Join(loc.ModsDir, "dh.jar"), string(zipBytes(jar)))
		// Installed without Fabric API it keeps Minecraft from starting.
		want := strings.Replace(c.want, "mc_needs_fabric_api", "mc_no_fabric_api", 1)
		if got := codes(g.Installed(loc, nil)[0].Notes); got != want {
			t.Errorf("%s installed: %q, want %q", c.profile, got, want)
		}
	}
	// Notes name the loader that is there and the version it needs.
	g, loc := mcWorld(t, map[string]string{"neoforge-21.1.200": "1.21.1"})
	_, _, notes := g.Status(loc, nil, f[0], nil)
	if p := notes[0].Params; p["loader"] != "neoforge" || p["need"] != "1.21.4" || p["have"] != "1.21.1" {
		t.Errorf("params = %v", p)
	}
}

// Only Fabric can be set up here, so other loaders must not point to the
// button for it.
func TestMinecraftNeedsLoaderNotes(t *testing.T) {
	g, loc := mcWorld(t, map[string]string{"fabric-loader-0.16.5-1.21.1": "1.21.1"})
	for _, c := range []struct{ loader, mc, want string }{
		{"quilt", "1.21.1", "mc_needs_loader_manual"},
		{"neoforge", "[1.21.1]", "mc_needs_loader_manual"},
		{"forge", "", "mc_needs_loader_manual_any"},
	} {
		_, _, notes := g.Status(loc, nil, Found{Kind: "jar", ModID: "x", Version: "1", Loader: c.loader, MCVersion: c.mc}, nil)
		if codes(notes) != c.want {
			t.Errorf("%s: %q, want %q", c.loader, codes(notes), c.want)
		}
	}
	g, loc = mcWorld(t, map[string]string{"1.21.1-forge-52": "1.21.1"})
	_, _, notes := g.Status(loc, nil, Found{Kind: "jar", ModID: "x", Version: "1", Loader: "fabric", MCVersion: "1.21.1"}, nil)
	if codes(notes) != "mc_needs_loader" {
		t.Errorf("fabric: %q", codes(notes))
	}
}

func TestMinecraftMixedVersions(t *testing.T) {
	g, loc := mcWorld(t, map[string]string{
		"fabric-loader-0.16.5-1.21.1": "1.21.1", "fabric-loader-0.17.0-1.21.1": "1.21.1", "fabric-loader-0.19.3-26.4.1": "26.4.1",
	})
	writeTest(t, filepath.Join(loc.ModsDir, "a.jar"), fabricJar("a", "1", "1.21.1"))
	writeTest(t, filepath.Join(loc.ModsDir, "b.jar"), fabricJar("b", "1", ">=1.21"))
	newer := Found{Kind: "jar", ModID: "c", Version: "1", Loader: "fabric", MCVersion: "~26.4", Folder: "c.jar"}
	_, _, notes := g.Status(loc, g.Installed(loc, nil), newer, nil)
	if codes(notes) != "mc_mixed_versions" || notes[0].Params["mc"] != "1.21.1" || notes[0].Untick {
		t.Errorf("mod for the other version: %+v", notes)
	}
	both := Found{Kind: "jar", ModID: "d", Version: "1", Loader: "fabric", MCVersion: ">=1.20", Folder: "d.jar"}
	if _, _, notes := g.Status(loc, g.Installed(loc, nil), both, nil); len(notes) != 0 {
		t.Errorf("mod for both versions: %+v", notes)
	}
	for _, it := range g.Installed(loc, nil) {
		if len(it.Notes) != 0 {
			t.Errorf("%s fits: %+v", it.Name, it.Notes)
		}
	}
	writeTest(t, filepath.Join(loc.ModsDir, "c.jar"), fabricJar("c", "1", "~26.4"))
	got := map[string]string{}
	for _, it := range g.Installed(loc, nil) {
		got[it.Name] = codes(it.Notes)
	}
	// The newer Minecraft runs b and c, the older one a and b: the newer
	// one counts.
	if want := map[string]string{"a": "mc_mixed_versions", "b": "", "c": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("mixed = %v, want %v", got, want)
	}
	// Two loader versions for one Minecraft are one line.
	root := loc.Root
	loc = g.Locate(&Env{Custom: map[string]string{"minecraft": root}})
	if codes(loc.Notes) != "mc_loader_found,mc_loader_found" {
		t.Errorf("location notes = %+v", loc.Notes)
	}
}

func TestMinecraftChosenFolder(t *testing.T) {
	g := &Minecraft{}
	root := t.TempDir()
	locate := func(p string) Location { return g.Locate(&Env{Custom: map[string]string{"minecraft": p}}) }

	// Folders without any sign of Minecraft are refused, even with "mods".
	dl := filepath.Join(root, "Downloads")
	writeTest(t, filepath.Join(dl, "mods", "a.jar"), "")
	for _, p := range []string{dl, filepath.Join(dl, "mods")} {
		if loc := locate(p); loc.Found {
			t.Errorf("%s accepted: %+v", p, loc)
		}
	}

	// A fresh .minecraft is fine, also when "mods" in it or the folder
	// around it was picked.
	mc := filepath.Join(root, "Roaming", ".minecraft")
	if err := os.MkdirAll(filepath.Join(mc, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{mc, filepath.Join(mc, "mods"), filepath.Dir(mc)} {
		if loc := locate(p); !loc.Found || loc.Root != mc || codes(loc.Notes) != "mc_no_loader" {
			t.Errorf("%s: %+v", p, loc)
		}
	}

	// Prism Launcher
	inst := filepath.Join(root, "PrismLauncher", "instances", "My Pack")
	prism := filepath.Join(inst, "minecraft")
	writeTest(t, filepath.Join(inst, "mmc-pack.json"), `{"components":[{"uid":"net.minecraft","version":"1.21.1"},{"uid":"net.fabricmc.fabric-loader","version":"0.16.5"}]}`)
	if err := os.MkdirAll(filepath.Join(prism, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{inst, prism, filepath.Join(prism, "mods")} {
		loc := locate(p)
		if !loc.Found || loc.ModsDir != filepath.Join(prism, "mods") || codes(loc.Notes) != "mc_loader_found,mc_other_launcher" {
			t.Errorf("%s: %+v", p, loc)
		}
	}
	loc := locate(inst)
	if _, _, notes := g.Status(loc, nil, Found{Kind: "jar", ModID: "x", Version: "1", Loader: "fabric", MCVersion: "~1.21.1"}, nil); len(notes) != 0 {
		t.Errorf("fitting mod: %+v", notes)
	}
	_, _, notes := g.Status(loc, nil, Found{Kind: "jar", ModID: "x", Version: "1", Loader: "neoforge", MCVersion: "[1.21.1]"}, nil)
	if codes(notes) != "mc_needs_loader_launcher" {
		t.Errorf("other loader: %+v", notes)
	}
	if _, err := g.SetupFabric(loc, nil, "", "1.21.1"); !errors.Is(err, ErrOtherLauncher) {
		t.Errorf("Fabric setup in Prism Launcher: %v", err)
	}
	if tips := g.Tips(loc, []Found{{Kind: "jar", Loader: "fabric", MCVersion: "1.21.1"}}); codes(tips) != "tip_mc_coop" {
		t.Errorf("tips name the official launcher: %+v", tips)
	}

	// CurseForge
	cf := filepath.Join(root, "curseforge", "minecraft", "Instances", "Pack")
	writeTest(t, filepath.Join(cf, "minecraftinstance.json"), `{"gameVersion":"1.20.1","baseModLoader":{"name":"forge-47.2.0"}}`)
	loc = locate(cf)
	if !loc.Found || !reflect.DeepEqual(Profiles(loc.Root), []Profile{{ID: "Pack", Loader: "forge", MC: "1.20.1"}}) {
		t.Errorf("curseforge: %+v %+v", loc, Profiles(loc.Root))
	}

	// Any other launcher: nothing is known about the loader, so nothing is
	// said about it.
	other := filepath.Join(root, "ModrinthApp", "profiles", "Pack")
	writeTest(t, filepath.Join(other, "options.txt"), "")
	loc = locate(other)
	_, _, notes = g.Status(loc, nil, Found{Kind: "jar", ModID: "x", Version: "1", Loader: "neoforge"}, nil)
	if codes(loc.Notes) != "mc_other_launcher" || len(notes) != 0 {
		t.Errorf("other launcher: %+v, mod: %+v", loc.Notes, notes)
	}
}

func TestPickMC(t *testing.T) {
	versions := []gameVersion{{"26.5-rc-1", false}, {"26.4.1", true}, {"26.4", true}, {"26.1", true}, {"1.21.11", true}, {"1.21.4", true}, {"1.21.1", true}, {"1.21", true}, {"1.20.1", true}}
	for _, c := range []struct {
		name            string
		reqs, installed []string
		have            []string
		want            string
	}{
		{name: "nothing known", want: "26.4.1"},
		{name: "newest that fits", reqs: []string{">=26.1"}, want: "26.4.1"},
		{name: "list", reqs: []string{"1.21 || 1.21.1"}, want: "1.21.1"},
		{name: "caret", reqs: []string{"^1.21"}, want: "1.21.11"},
		{name: "named by the mod", reqs: []string{"~1.21.1"}, want: "1.21.1"},
		{name: "third number is a bug fix", reqs: []string{"~26.4"}, want: "26.4.1"},
		{name: "all mods", reqs: []string{">=1.21", "~26.1", ">=1.20.1"}, want: "26.1"},
		{name: "most mods", reqs: []string{"1.21.1", "~1.21.1", "26.4"}, want: "1.21.1"},
		{name: "installed mods", reqs: []string{">=1.21"}, installed: []string{"1.21.4"}, want: "1.21.4"},
		{name: "downloads before installed mods", reqs: []string{"~26.4"}, installed: []string{"1.21.4", "1.21.4"}, want: "26.4.1"},
		{name: "the player has it", reqs: []string{">=1.21"}, have: []string{"1.20.1", "1.21", "1.21.1"}, want: "1.21.1"},
		{name: "named before the one the player has", reqs: []string{"~1.21.1"}, have: []string{"1.21.4"}, want: "1.21.1"},
		{name: "none fits", reqs: []string{"1.19"}, want: ""},
	} {
		have := map[string]bool{}
		for _, v := range c.have {
			have[v] = true
		}
		if got := pickMC(c.reqs, c.installed, have, versions); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// fakeFabric serves Fabric's version lists for a test.
func fakeFabric(t *testing.T) *http.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/versions/game":
			w.Write([]byte(`[{"version":"26.4.1","stable":true},{"version":"26.4","stable":true},{"version":"1.21.5","stable":true},{"version":"1.21.1","stable":true}]`))
		case strings.HasSuffix(r.URL.Path, "/profile/json"):
			p := strings.Split(r.URL.Path, "/")
			w.Write([]byte(`{"id":"fabric-loader-` + p[5] + `-` + p[4] + `","inheritsFrom":"` + p[4] + `"}`))
		default:
			w.Write([]byte(`[{"loader":{"version":"0.19.3","stable":true}}]`))
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ANYINSTALL_FABRIC_META", srv.URL)
	was := launcherRunning
	launcherRunning = func() bool { return false }
	t.Cleanup(func() { launcherRunning = was })
	return srv.Client()
}

func TestSetupFabricForAnotherVersion(t *testing.T) {
	client := fakeFabric(t)
	g, loc := mcWorld(t, map[string]string{"fabric-loader-0.16.5-1.21.1": "1.21.1"})
	writeTest(t, filepath.Join(loc.Root, "launcher_profiles.json"), `{"profiles":{}}`)
	writeTest(t, filepath.Join(loc.ModsDir, "old.jar"), fabricJar("old", "1", "1.21.1"))
	// The mods to install decide, not the ones for the old version.
	res, err := g.SetupFabric(loc, client, ">=1.21.5\n~26.4", "")
	if err != nil || res.MC != "26.4.1" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	// Any version can be asked for.
	if res, err = g.SetupFabric(loc, client, "", "1.21.5"); err != nil || res.MC != "1.21.5" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	var have []string
	for _, p := range Profiles(loc.Root) {
		have = append(have, p.Loader+" "+p.MC)
	}
	if want := []string{"fabric 26.4.1", "fabric 1.21.5", "fabric 1.21.1"}; !reflect.DeepEqual(have, want) {
		t.Errorf("profiles = %v, want %v", have, want)
	}
	launcherRunning = func() bool { return true }
	if _, err := g.SetupFabric(loc, client, "", "1.21.5"); !errors.Is(err, ErrLauncherRunning) {
		t.Errorf("launcher open: %v", err)
	}
}

func TestSetupFabricKeepsLauncherProfiles(t *testing.T) {
	client := fakeFabric(t)
	g, loc := mcWorld(t, nil)
	file := filepath.Join(loc.Root, "launcher_profiles.json")
	old := `{"profiles":{"x":{"name":"Latest","javaArgs":"-Xmx4G -Dx=<a>&b","lastVersionId":"latest-release"},` +
		`"fabric-loader-26.4":{"name":"My Fabric","icon":"Grass","lastVersionId":"old"}},"settings":{"n":12345678901234567},"version":3}`
	writeTest(t, file, old)
	copies := func() (out []string) {
		ents, _ := os.ReadDir(loc.Root)
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "launcher_profiles.json.anyinstall-") {
				out = append(out, filepath.Join(loc.Root, e.Name()))
			} else if strings.HasSuffix(e.Name(), ".tmp") {
				t.Errorf("left behind: %s", e.Name())
			}
		}
		return out
	}
	if _, err := g.SetupFabric(loc, client, "", "26.4"); err != nil {
		t.Fatal(err)
	}
	if c := copies(); len(c) != 1 {
		t.Fatalf("copies = %v", c)
	} else if b, _ := os.ReadFile(c[0]); string(b) != old {
		t.Errorf("copy = %s", b)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"12345678901234567", "-Xmx4G -Dx=<a>&b", `"latest-release"`, `"My Fabric"`, `"Grass"`, `"fabric-loader-0.19.3-26.4"`} {
		if !strings.Contains(string(b), keep) {
			t.Errorf("%s is missing in %s", keep, b)
		}
	}
	if !json.Valid(b) || strings.Contains(string(b), `"old"`) {
		t.Errorf("profiles = %s", b)
	}

	// A limited number of copies stays, the oldest go first.
	for _, day := range []string{"01", "02", "03", "04", "05"} {
		writeTest(t, file+".anyinstall-202001"+day+"-000000", "{}")
	}
	if _, err := g.SetupFabric(loc, client, "", "26.4.1"); err != nil {
		t.Fatal(err)
	}
	if c := copies(); len(c) != copiesKept || filepath.Base(c[0]) == "launcher_profiles.json.anyinstall-20200101-000000" {
		t.Errorf("copies = %v", c)
	}

	// A broken file is left alone.
	writeTest(t, file, `{"profiles":`)
	if _, err := g.SetupFabric(loc, client, "", "26.4"); err == nil {
		t.Error("broken profile file: no error")
	}
	if b, _ := os.ReadFile(file); string(b) != `{"profiles":` {
		t.Errorf("broken file was changed: %s", b)
	}
}

func TestCompareVersionsSuffix(t *testing.T) {
	for _, c := range []struct {
		older, newer string
	}{
		{"1.0", "1.0b"}, {"2.1", "2.1a"}, {"2.1a", "2.1b"}, {"1.2", "1.2-hotfix1"}, {"1.2.0", "1.2-fix"},
		{"1.0b", "1.0.1"}, {"1.0b", "1.1"}, {"1.4.9 A", "1.4.9 B"},
		{"1.0-beta", "1.0"}, {"1.0-beta", "1.0b"}, {"1.0.0-beta.2", "1.0-beta.10"}, {"1.0-alpha", "1.0-beta"},
		{"1.0-pre1", "1.0.0"}, {"1.0rc1", "1.0"}, {"1.0-SNAPSHOT", "1.0"}, {"1.0-dev", "1.0"},
		{"26.4-rc-1", "26.4"}, {"26.4-snapshot-3", "26.4"}, {"26.3.1", "26.4-pre-1"}, {"1.21.11", "26.1"},
		{"1.0.0", "1.0.0+build.2"}, {"1.0.0+build.2", "1.0.0+build.10"}, {"0.6.13", "0.6.13+mc1.21.1"},
		{"0.6.13+mc1.21.4", "0.6.14+mc1.21.1"}, {"0.6.13+mc1.21.1", "0.6.13+mc1.21.4"}, {"1.0-beta+build.5", "1.0"},
	} {
		if got := CompareVersions(c.older, c.newer); got != -1 {
			t.Errorf("CompareVersions(%q, %q) = %d, want -1", c.older, c.newer, got)
		}
		if got := CompareVersions(c.newer, c.older); got != 1 {
			t.Errorf("CompareVersions(%q, %q) = %d, want 1", c.newer, c.older, got)
		}
	}
	for _, c := range [][2]string{{"1.01", "1.1"}, {"1.0.0-beta", "1.0-beta"}, {" v1.3", "V1.3.0"}, {"", ""}} {
		if got := CompareVersions(c[0], c[1]); got != 0 {
			t.Errorf("CompareVersions(%q, %q) = %d, want 0", c[0], c[1], got)
		}
	}
}

func TestDescribeMC(t *testing.T) {
	for req, want := range map[string]string{
		"": "", "*": "", "1.21.1": "1.21.1", "=1.21.1": "1.21.1", "[1.21.1]": "1.21.1", "[1.21.1,1.21.1]": "1.21.1",
		"~1.21.1": "1.21.1 – 1.21.x", "~1.21": "1.21.x", "~26.4-": "26.4.x", "^1.21": "1.21 – 1.x",
		">=26.4-": "26.4+", "[1.21.1,)": "1.21.1+", ">1.20.1": "> 1.20.1", "<=1.21.1": "≤ 1.21.1", "<1.21": "≤ 1.20.x", "<26.1": "< 26.1",
		"1.21.1 || 1.21": "1.21.1, 1.21", "1.21.x": "1.21.x", "26.*": "26.x",
		">=1.21 <1.21.5": "1.21 – 1.21.4", ">=1.21.11- <1.21.12-": "1.21.11", ">=1.21 <26.1": "1.21+ (< 26.1)", "(,)": "",
		"[1.20.1,1.21)": "1.20.1 – 1.20.x", "[1.21,1.21.1]": "1.21 – 1.21.1", "[26.4,26.5)": "26.4.x",
		"[1.19,1.20),[1.20.1,)": "1.19.x, 1.20.1+", "[broken": "[broken",
	} {
		if got := DescribeMC(req); got != want {
			t.Errorf("DescribeMC(%q) = %q, want %q", req, got, want)
		}
	}
}

func TestMinecraftOldForgeMods(t *testing.T) {
	manifest := "Manifest-Version: 1.0\r\nImplementation-Version: 4.16\r\n"
	for _, c := range []struct {
		name, info string
		want       JarMeta
	}{
		{"list", `[{"modid":"jei","name":"JEI","version":"4.15","mcversion":"1.12.2"}]`, JarMeta{Loader: "forge", ID: "jei", Name: "JEI", Version: "4.15", MC: "1.12.2"}},
		{"object", `{"modListVersion":2,"modList":[{"modid":"jei","name":"JEI","version":"${version}","mcversion":"${mcversion}"}]}`, JarMeta{Loader: "forge", ID: "jei", Name: "JEI", Version: "4.16"}},
		{"broken", "[{\"modid\": \"jei\",\n \"name\": \"JEI\", \"version\": \"4.15\", \"mcversion\": \"1.12\",, }\n{\"modid\":\"x\"}]", JarMeta{Loader: "forge", ID: "jei", Name: "JEI", Version: "4.15", MC: "1.12.x"}},
	} {
		m, ok := ParseJarBytes(zipBytes(map[string]string{"mcmod.info": c.info, "META-INF/MANIFEST.MF": manifest}))
		if !ok || !reflect.DeepEqual(m, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, m, c.want)
		}
	}
	// The id of the template says nothing about the mod.
	if m, ok := ParseJarBytes(zipBytes(map[string]string{"mcmod.info": `[{"modid":"examplemod","name":"Example Mod"}]`})); ok {
		t.Errorf("template: %+v", m)
	}
	// Newer Forge does not read the file.
	m, _ := ParseJarBytes(zipBytes(map[string]string{"mcmod.info": `[{"modid":"old","mcversion":"1.12.2"}]`, "META-INF/mods.toml": "[[mods]]\nmodId=\"new\"\nversion=\"1\"\n"}))
	if m.ID != "new" || len(m.Also) != 0 {
		t.Errorf("mods.toml and mcmod.info: %+v", m)
	}
}

func TestMinecraftPacksAndShaders(t *testing.T) {
	g := &Minecraft{}
	summary := func(name string, files map[string]string) string {
		var out []string
		for _, f := range analyze(t, g, name, files) {
			out = append(out, f.Kind+":"+f.Key+":"+f.Folder)
		}
		return strings.Join(out, " ")
	}
	for name, files := range map[string]map[string]string{
		"reshade-shaders-slim.zip": {"reshade-shaders-slim/Shaders/ReShade.fxh": "", "reshade-shaders-slim/Textures/x.png": ""},
		"Skyrim Rudy ENB.zip":      {"Data/Shaders/x.fxp": ""},
		"game-main.zip":            {"game-main/shaders/a.frag": "", "game-main/main.py": ""},
	} {
		if got := summary(name, files); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := summary("BSL.zip", map[string]string{"shaders/world0/final.fsh": "", "shaders/lib/a.glsl": ""}); got != "shaderpack::BSL.zip" {
		t.Errorf("shaders in a sub-folder: %s", got)
	}
	if got := summary("Two.zip", map[string]string{"A/shaders/final.fsh": "", "B/shaders/composite.fsh": ""}); got != "shaderpack:A:A shaderpack:B:B" {
		t.Errorf("two shader packs: %s", got)
	}
	if got := summary("Packs.zip", map[string]string{
		"A/pack.mcmeta": "{}", "A/assets/x.png": "", "B/pack.mcmeta": "{}", "B/assets/x.png": "", "D/pack.mcmeta": "{}", "D/data/x.json": "",
	}); got != "resourcepack:A:A resourcepack:B:B datapack:D:" {
		t.Errorf("several packs: %s", got)
	}
	if got := summary("One.zip", map[string]string{"pack.mcmeta": "{}", "assets/x.png": "", "extra/pack.mcmeta": "{}", "extra/assets/x.png": ""}); got != "resourcepack::One.zip" {
		t.Errorf("pack in a pack: %s", got)
	}
}

func TestMinecraftSeveralJarsInOneDownload(t *testing.T) {
	g := &Minecraft{}
	f := analyze(t, g, "mods.zip", map[string]string{
		"1.21.1/sodium.jar": fabricJar("sodium", "1", "1.21.1"), "26.4/sodium.jar": fabricJar("sodium", "1", "26.4"),
		"a/mod.jar": fabricJar("a", "1", "*"), "b/mod.jar": fabricJar("b", "1", "*"),
	})
	if len(f) != 4 || f[0].Variant != "1.21.1/sodium.jar" || f[1].Variant != "26.4/sodium.jar" || f[0].Folder != f[1].Folder {
		t.Fatalf("versions of one mod: %+v", f)
	}
	if f[2].Variant != "" || f[2].Folder == f[3].Folder {
		t.Errorf("two mods share a file name: %+v", f[2:])
	}
}

func TestMinecraftTipNamesTheProfileForAllMods(t *testing.T) {
	g, loc := mcWorld(t, map[string]string{"fabric-loader-0.16.5-1.21.1": "1.21.1", "fabric-loader-0.19.3-26.4.1": "26.4.1"})
	tips := g.Tips(loc, []Found{{Kind: "jar", Loader: "fabric", MCVersion: ">=1.21"}, {Kind: "jar", Loader: "fabric", MCVersion: "1.21.1"}})
	if len(tips) != 2 || tips[0].Params["profile"] != "fabric-loader-0.16.5-1.21.1" {
		t.Errorf("tips = %+v", tips)
	}
}

func TestMinecraftProcessQuery(t *testing.T) {
	g := &Minecraft{}
	root := filepath.Join(t.TempDir(), "Roaming", ".minecraft")
	q := g.ProcessQuery(Location{Root: root})
	if len(q.Names) != 0 || len(q.Dirs) != 0 {
		// The official launcher lies in .minecraft on Linux.
		t.Errorf("query = %+v", q)
	}
	matches := func(cmdline string) bool {
		for _, a := range q.Args {
			if strings.Contains(strings.ToLower(cmdline), strings.ToLower(a)) {
				return true
			}
		}
		return false
	}
	for _, c := range []string{
		"javaw.exe -cp x.jar SomeNewLauncherClass --gameDir " + strings.ToUpper(root) + " --version 26.4.1",
		"java -cp libs net.minecraft.client.main.Main --username x",
		"java -cp libs net.fabricmc.loader.impl.launch.knot.KnotClient",
		"java -cp libs org.quiltmc.loader.impl.launch.knot.KnotClient",
		"java -p mods cpw.mods.bootstraplauncher.BootstrapLauncher --launchTarget forgeclient",
		"java net.minecraft.launchwrapper.Launch --tweakClass net.minecraftforge.fml.common.launcher.FMLTweaker",
		"java -Xmx4G -cp NewLaunch.jar org.prismlauncher.EntryPoint",
	} {
		if !matches(c) {
			t.Errorf("not found: %s", c)
		}
	}
	for _, c := range []string{
		"java -jar HMCL-3.6.jar", "java -jar ATLauncher.jar", "java -jar server.jar nogui",
		"java -jar forge-1.20.1-47.2.0-installer.jar", "javaw.exe -jar C:/Users/Max/Downloads/fabric-installer-1.0.1.jar",
		"java -cp /opt/idea/lib/idea.jar com.intellij.idea.Main",
	} {
		if matches(c) {
			t.Errorf("taken for the game: %s", c)
		}
	}
}

// Undo after an update of a switched off mod brings back the old file.
func TestMinecraftUndoOfSwitchedOffUpdate(t *testing.T) {
	g, loc := mcWorld(t, nil)
	writeTest(t, filepath.Join(loc.ModsDir, "a-1.jar.disabled"), fabricJar("a", "1", "*"))
	installAll(t, g, loc, "a-2.jar", fabricJar("a", "2", "*"))
	if _, err := Manager(loc).UndoLast(); err != nil {
		t.Fatal(err)
	}
	if got := modFiles(t, loc); !reflect.DeepEqual(got, []string{"a-1.jar.disabled"}) {
		t.Errorf("after undo: %v", got)
	}
}
