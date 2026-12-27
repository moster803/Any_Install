package games

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
)

// An overhaul makes a new game out of 7 Days to Die, and it brings a dozen
// other mods. The game loads two overhauls at once, but that never works,
// so installing one takes the other out.

// overhaulFiles are the files every overhaul has in its Config folder. Mods
// that add weapons, vehicles or characters have some of them, but not all.
var overhaulFiles = []string{
	"items.xml", "blocks.xml", "recipes.xml", "loot.xml", "progression.xml",
	"entityclasses.xml", "entitygroups.xml", "buffs.xml", "quests.xml",
}

// overhaulSize is how much XML an overhaul has at least. War3zuk AIO has
// 5.7 MB and The Wasteland 11.8 MB, while the biggest other mods in them
// have less than 3 MB and not all of the files.
const overhaulSize = 2 << 20

type configFile struct {
	name string // below Config
	size int64
}

func isOverhaul(config []configFile) bool {
	var xml int64
	have := map[string]bool{}
	for _, f := range config {
		name := strings.ToLower(f.name)
		if path.Ext(name) == ".xml" {
			xml += f.size
			have[name] = f.size > 0
		}
	}
	return xml >= overhaulSize && !slices.ContainsFunc(overhaulFiles, func(n string) bool { return !have[n] })
}

// packedOverhaul looks at a mod in a download.
func packedOverhaul(entries []archive.Entry, root string) bool {
	var config []configFile
	for _, e := range entries {
		if e.Dir || !under(e.Name, root) {
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(e.Name, root), "/")
		if dir, name, ok := strings.Cut(rel, "/"); ok && strings.EqualFold(dir, "Config") {
			config = append(config, configFile{name, e.Size})
		}
	}
	return isOverhaul(config)
}

// installedOverhaul looks at an installed mod.
func installedOverhaul(dir string) bool {
	ents, _ := os.ReadDir(dir)
	i := slices.IndexFunc(ents, func(e fs.DirEntry) bool { return e.IsDir() && strings.EqualFold(e.Name(), "Config") })
	if i < 0 {
		return false
	}
	root := filepath.Join(dir, ents[i].Name())
	var config []configFile
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			rel, _ := filepath.Rel(root, p)
			config = append(config, configFile{filepath.ToSlash(rel), info.Size()})
		}
		return nil
	})
	return isOverhaul(config)
}

// place names a mod folder no matter if the mod is switched on or off.
func (g *SevenDays) place(dir string) string {
	dir = filepath.Clean(dir)
	if on := g.otherState(dir); len(on) < len(dir) {
		dir = on
	}
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return dir
}

// OverhaulMods returns everything that came with an installed overhaul, the
// overhaul itself first. The history tells which mods came from the same
// download, or in records of old versions, which were installed together
// with it. When it does not know the overhaul (unpacked by hand,
// or too long ago), all mods in the same folder count, except those that
// were installed on their own.
func (g *SevenDays) OverhaulMods(inst []Installed, m *install.Manager, top Installed) []Installed {
	places := make([]string, len(inst))
	for i, it := range inst {
		places[i] = g.place(it.Paths[0])
	}
	home := g.place(top.Paths[0])
	const alone = "-"
	owner := map[string]string{} // place of a mod -> place of its overhaul
	known := false
	for _, r := range m.History() { // the newest first: it decides
		if r.Action != "install" && r.Action != "repair" {
			continue
		}
		downloads := map[string]map[string]bool{} // what each of them wrote
		for _, e := range r.Entries {
			if e.CreatedDir || e.Removed {
				continue
			}
			if downloads[e.From] == nil {
				downloads[e.From] = map[string]bool{}
			}
			downloads[e.From][g.place(e.Dst)] = true
		}
		for _, wrote := range downloads {
			by := alone
			for i, it := range inst {
				if it.Overhaul && wrote[places[i]] && (by == alone || places[i] == home) {
					by = places[i]
				}
			}
			known = known || by == home
			for p := range wrote {
				if o := owner[p]; o == "" || o == alone {
					owner[p] = by
				}
			}
		}
	}
	out := []Installed{top}
	for i, it := range inst {
		if it.Builtin || places[i] == home {
			continue
		}
		mine := owner[places[i]] == home
		if !known {
			mine = owner[places[i]] == "" && it.Kind == "mod" && !it.Overhaul &&
				filepath.Dir(it.Paths[0]) == filepath.Dir(top.Paths[0])
		}
		if mine {
			out = append(out, it)
		}
	}
	return out
}

// Room is what has to go before a new overhaul is installed.
type Room struct {
	Overhauls []Installed // the overhauls it replaces
	Mods      []Installed // everything that is removed, the overhauls included
	Since     time.Time   // when the newest of the overhauls was installed
	Stay      int         // how many other mods stay switched on
	On        bool        // the new overhaul is there already and switched on
}

// MakeRoom finds out what has to go before mods are installed. pack is
// everything in the download, want what is going to be installed from it.
// Only a pack with an overhaul replaces something.
//
// Mods of the pack that are there switched off go as well. Otherwise the
// new ones would take their places and be off from the start.
func (g *SevenDays) MakeRoom(inst []Installed, m *install.Manager, pack, want []Found) Room {
	var r Room
	inPack := func(it Installed) bool {
		return slices.ContainsFunc(pack, func(f Found) bool { return strings.EqualFold(f.ModID, it.ModID) })
	}
	comes, there := false, false
	for _, f := range want {
		if !f.Overhaul {
			continue
		}
		comes = true
		if it := g.match(inst, f); it != nil {
			there, r.On = true, r.On || it.Enabled
		}
	}
	if !comes {
		return r
	}
	gone := map[string]bool{}
	drop := func(it Installed) {
		if !gone[it.ID] {
			gone[it.ID] = true
			r.Mods = append(r.Mods, it)
		}
	}
	for _, it := range inst {
		if !it.Overhaul || !it.Enabled || it.Builtin || inPack(it) {
			continue
		}
		r.Overhauls = append(r.Overhauls, it)
		if t := g.installedAt(m, it); t.After(r.Since) {
			r.Since = t
		}
		for _, x := range g.OverhaulMods(inst, m, it) {
			drop(x)
		}
	}
	if !there || !r.On && len(r.Overhauls) > 0 {
		for _, f := range want {
			if it := g.match(inst, f); it != nil && !it.Enabled {
				drop(*it)
			}
		}
	}
	for _, it := range inst {
		if it.Enabled && !it.Builtin && it.Kind == "mod" && !gone[it.ID] && !inPack(it) {
			r.Stay++
		}
	}
	return r
}

// installedAt is when a mod was installed: by Any Install, or else when its
// folder or the Mods folder was changed last.
func (g *SevenDays) installedAt(m *install.Manager, it Installed) time.Time {
	home := g.place(it.Paths[0])
	for _, r := range m.History() {
		for _, e := range r.Entries {
			if !e.CreatedDir && !e.Removed && g.place(e.Dst) == home {
				return r.Time
			}
		}
	}
	// Unpacking can give a folder the date it had in the archive, so the
	// Mods folder counts as well.
	var t time.Time
	for _, dir := range []string{it.Paths[0], filepath.Dir(it.Paths[0])} {
		if st, err := os.Stat(dir); err == nil && st.ModTime().After(t) {
			t = st.ModTime()
		}
	}
	return t
}

// Without returns the installed mods that are left when others are gone.
func Without(inst, gone []Installed) []Installed {
	if len(gone) == 0 {
		return inst
	}
	return slices.DeleteFunc(slices.Clone(inst), func(it Installed) bool {
		return slices.ContainsFunc(gone, func(x Installed) bool { return x.ID == it.ID })
	})
}
