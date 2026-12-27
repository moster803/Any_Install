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

// Packs are the contents of the downloads that bring an overhaul. While the
// download of an overhaul is still there, it tells best what belongs to it.
type Packs [][]Found

// brings returns what the downloads of an overhaul contain, by the lower
// case names of the mods, or nil if none of them is there anymore.
func (p Packs) brings(top Installed) map[string]bool {
	var out map[string]bool
	for _, pack := range p {
		if !slices.ContainsFunc(pack, func(f Found) bool { return f.Overhaul && strings.EqualFold(f.ModID, top.ModID) }) {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		for _, f := range pack {
			out[strings.ToLower(f.ModID)] = true
		}
	}
	return out
}

// OverhaulMods returns everything that goes when an installed overhaul is
// removed, the overhaul itself first. What another overhaul needs that is
// switched on as well stays. guess tells that some of it may be mods the
// player installed on their own.
func (g *SevenDays) OverhaulMods(inst []Installed, m *install.Manager, top Installed, packs Packs) (mods []Installed, guess bool) {
	var stay []Installed
	for _, it := range inst {
		if it.Overhaul && it.Enabled && it.ID != top.ID {
			stay = append(stay, it)
		}
	}
	return g.cameWith(inst, m, top, packs, stay)
}

// cameWith finds out which mods came with an overhaul:
//
//   - The history knows the download of every mod. Those from the same one
//     as the overhaul belong to it, those from another one do not.
//   - Records of version 0.3.0 and older do not have that, and mods unpacked
//     by hand have no record. Then the download of the overhaul tells it.
//   - Is that gone too, it is a guess: what was installed together with the
//     overhaul, and if nobody saw it being installed, what lies in the same
//     folder and was not installed on its own.
func (g *SevenDays) cameWith(inst []Installed, m *install.Manager, top Installed, packs Packs, stay []Installed) (mods []Installed, guess bool) {
	// One download in one change.
	type write struct {
		record int
		from   string
	}
	last := map[string]write{}           // the newest change of every mod, by its place
	wrote := map[string]map[write]bool{} // all changes of every mod
	home := g.place(top.Paths[0])        // where the overhaul is
	downloads := map[string]bool{}       // the files it came from
	seen := false                        // the history has its first install
	for i, r := range m.History() {      // the newest first
		if r.Action != "install" && r.Action != "repair" {
			continue
		}
		for _, e := range r.Entries {
			if e.CreatedDir || e.Removed {
				continue
			}
			p, w := g.place(e.Dst), write{i, e.From}
			if _, ok := last[p]; !ok {
				last[p] = w
				wrote[p] = map[write]bool{}
			}
			wrote[p][w] = true
			if p == home {
				seen = seen || e.Backup == ""
				downloads[e.From] = e.From != ""
			}
		}
	}
	brings := packs.brings(top)
	mods = []Installed{top}
	for _, it := range inst {
		p, id := g.place(it.Paths[0]), strings.ToLower(it.ModID)
		if it.Builtin || it.Overhaul || p == home {
			continue
		}
		w, known := last[p]
		mine, sure := false, true
		switch {
		case w.from != "":
			mine = downloads[w.from]
		case brings != nil:
			mine = brings[id]
		case known:
			mine, sure = wrote[home][w], false
		case !seen:
			mine, sure = it.Kind == "mod" && filepath.Dir(it.Paths[0]) == filepath.Dir(top.Paths[0]), false
		}
		for _, o := range stay {
			if needs := packs.brings(o); needs != nil {
				mine = mine && !needs[id]
			} else {
				mine = mine && !(known && w.from == "" && wrote[g.place(o.Paths[0])][w])
			}
		}
		if mine {
			mods = append(mods, it)
			guess = guess || !sure
		}
	}
	return mods, guess
}

// Room is what has to go before a new overhaul is installed.
type Room struct {
	Overhauls []Installed // the overhauls it replaces
	Mods      []Installed // what goes with them, the overhauls included
	Guess     bool        // some of the mods may be the player's own
	Off       []Installed // copies of the new mods that are switched off and go as well
	Since     time.Time   // when the newest of the overhauls was installed
	Stay      int         // how many other mods stay switched on
	Before    bool        // the new overhaul is there already, but switched off
}

// Gone is everything that is removed.
func (r Room) Gone() []Installed { return append(slices.Clone(r.Mods), r.Off...) }

// MakeRoom finds out what has to go before mods are installed. pack is
// everything in the download, want what is going to be installed from it.
//
// Only a new overhaul replaces something. One that is switched on already is
// just updated: when a second one is on as well, the player is told to
// remove one of them, and nobody but the player knows which.
//
// Mods of the pack that are there switched off go too. Otherwise the new
// ones would take their places and be off from the start.
func (g *SevenDays) MakeRoom(inst []Installed, m *install.Manager, pack, want []Found, packs Packs) Room {
	var r Room
	inPack := func(it Installed) bool {
		return slices.ContainsFunc(pack, func(f Found) bool { return strings.EqualFold(f.ModID, it.ModID) })
	}
	comes := false
	for _, f := range want {
		if !f.Overhaul {
			continue
		}
		comes = true
		if it := g.match(inst, f); it != nil {
			if it.Enabled {
				return r
			}
			r.Before = true
		}
	}
	if !comes {
		return r
	}
	for _, it := range inst {
		if !it.Overhaul || !it.Enabled || it.Builtin || inPack(it) {
			continue
		}
		r.Overhauls = append(r.Overhauls, it)
		if t := g.installedAt(m, it); t.After(r.Since) {
			r.Since = t
		}
		mods, guess := g.cameWith(inst, m, it, packs, nil)
		r.Mods = append(r.Mods, Without(mods, r.Mods)...)
		r.Guess = r.Guess || guess
	}
	left := Without(inst, r.Mods)
	if !r.Before || len(r.Overhauls) > 0 {
		for _, f := range want {
			if it := g.match(left, f); it != nil && !it.Enabled {
				r.Off = append(r.Off, *it)
			}
		}
	}
	for _, it := range Without(left, r.Off) {
		if it.Enabled && !it.Builtin && it.Kind == "mod" && !inPack(it) {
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
