package server

import (
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
)

// dedupe shows every mod once, even if the download folder holds it more
// than once: an archive and the folder unpacked from it, or "Mod.zip" and
// "Mod (1).zip". The downloaded file wins over an unpacked folder, then a
// dropped-in file, then the newest. Only mods with the same content are
// merged, and never two of the same download: variants of a mod often
// share its name and version, and the user has to see them all.
//
// An overhaul needs everything in its download, also what another download
// has as well. Such a download is only left out as a whole, when another
// one holds all of it.
func dedupe(items []itemView, same func(a, b itemView, i, j int) bool) []itemView {
	better := func(a, b itemView) bool {
		if (a.Kind == "dir") != (b.Kind == "dir") {
			return b.Kind == "dir"
		}
		if a.Imported != b.Imported {
			return a.Imported
		}
		return a.Modified.After(b.Modified)
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return better(items[order[i]], items[order[j]]) })

	type ref struct{ item, mod int }
	shown := map[string][]ref{}
	kept := make([][]modView, len(items))
	for _, i := range order {
		whole := isPack(items[i])
		var rest []modView
		var refs []ref
		copies := map[int]int{} // how many of the mods another download has
		for j, m := range items[i].Mods {
			twin := false
			for _, r := range shown[modKey(m)] {
				if r.item != i && isPack(items[r.item]) == whole && same(items[r.item], items[i], r.mod, j) {
					twin = true
					copies[r.item]++
				}
			}
			if !twin || whole {
				rest, refs = append(rest, m), append(refs, ref{i, j})
			}
		}
		if whole && slices.Contains(slices.Collect(maps.Values(copies)), len(items[i].Mods)) {
			continue
		}
		kept[i] = rest
		for _, r := range refs {
			key := modKey(items[i].Mods[r.mod])
			shown[key] = append(shown[key], r)
		}
	}
	out := []itemView{} // never nil: the interface expects a list
	for i, it := range items {
		if len(kept[i]) > 0 {
			it.Mods = kept[i]
			out = append(out, it)
		}
	}
	return out
}

func modKey(m modView) string { return m.Kind + "|" + strings.ToLower(m.ModID) }

// isPack reports whether a download brings an overhaul.
func isPack(it itemView) bool {
	return slices.ContainsFunc(it.Mods, func(m modView) bool { return m.Overhaul })
}

// sameContent reports whether mod i of download a and mod j of download b
// are the same files. Two variants of a mod can have files of the same
// size, so unless the downloads have the same name, the small files are
// compared as well.
func (s *Server) sameContent(g games.Game) func(a, b itemView, i, j int) bool {
	// For a folder this looks at all of its files, so only once per scan.
	stamps := map[string]string{}
	stamp := func(src source) string {
		if _, ok := stamps[src.path]; !ok {
			stamps[src.path] = stampOf(src.path, src.info)
		}
		return stamps[src.path]
	}
	return func(a, b itemView, i, j int) bool {
		x, y := a.Mods[i], b.Mods[j]
		if x.print != y.print || (x.Version != y.Version && x.Version != "" && y.Version != "") {
			return false
		}
		if plainName(a.src) == plainName(b.src) {
			return true
		}
		sx, sy := s.sum(g, a.src, stamp(a.src), x.Key), s.sum(g, b.src, stamp(b.src), y.Key)
		return sx == sy || sx == "" || sy == ""
	}
}

// groupOf joins the versions and variants of a mod, of which only one can
// be installed.
func groupOf(f games.Found, p string) string {
	switch {
	case f.Group != "":
		return strings.ToLower(f.Group)
	case f.ModID != "":
		return strings.ToLower(f.ModID)
	}
	return p + "|" + f.Key
}

// candidate is one of several mods of the same group.
type candidate struct {
	version string
	src     source
}

// newest picks the one to install: the highest version, no matter when it
// was downloaded. A download without a version number wins when it is
// younger than that. Of several equal ones the first is taken.
func newest(list []candidate) int {
	best, noVersion := -1, -1
	younger := func(a, b int) bool { return list[a].src.info.ModTime().After(list[b].src.info.ModTime()) }
	for i, c := range list {
		if c.version == "" {
			if noVersion < 0 || younger(i, noVersion) {
				noVersion = i
			}
			continue
		}
		d := 1
		if best >= 0 {
			d = games.CompareVersions(c.version, list[best].version)
		}
		if d > 0 || d == 0 && younger(i, best) {
			best = i
		}
	}
	if best < 0 || noVersion >= 0 && younger(noVersion, best) {
		return noVersion
	}
	return best
}

// newerSource reports whether a download is more likely what the user wants
// now than another one: dropped into the window, or downloaded later.
func newerSource(a, b source) bool {
	if a.imported != b.imported {
		return a.imported
	}
	return a.info.ModTime().After(b.info.ModTime())
}

// tickOverhaul leaves only one download with an overhaul ticked: of the
// same overhaul the newest version, of different ones the latest download.
// It returns the position of that download if the overhaul is new, or -1.
func tickOverhaul(items []itemView) int {
	type overhaul struct {
		item int
		mod  *modView
	}
	var all []overhaul
	byID := map[string][]overhaul{}
	for i := range items {
		for j := range items[i].Mods {
			if m := &items[i].Mods[j]; m.Overhaul {
				all = append(all, overhaul{i, m})
				if m.Checked {
					id := strings.ToLower(m.ModID)
					byID[id] = append(byID[id], overhaul{i, m})
				}
			}
		}
	}
	best := overhaul{item: -1}
	for _, o := range all {
		same := byID[strings.ToLower(o.mod.ModID)]
		if len(same) == 0 {
			continue
		}
		var cands []candidate
		for _, x := range same {
			cands = append(cands, candidate{x.mod.Version, items[x.item].src})
		}
		x := same[newest(cands)]
		if best.item < 0 || newerSource(items[x.item].src, items[best.item].src) {
			best = x
		}
	}
	if best.item < 0 {
		return -1
	}
	for _, o := range all {
		if o.item == best.item {
			continue
		}
		if o.mod.Checked {
			n := games.Note{Code: "one_overhaul", Level: "info", Params: map[string]string{"file": items[best.item].File}}
			if strings.EqualFold(o.mod.ModID, best.mod.ModID) && olderThan(o.mod.Version, best.mod.Version) {
				n = games.Note{Code: "newer_download", Level: "info", Params: map[string]string{"version": best.mod.Version}}
			}
			o.mod.Notes = append(o.mod.Notes, n)
		}
		for j := range items[o.item].Mods {
			items[o.item].Mods[j].Checked = false
		}
	}
	if best.mod.Status != games.StatusNew {
		return -1
	}
	return best.item
}

// tickNewest leaves only the newest mod of every group ticked. When the
// newest one is installed already, the others stay unticked too. A new
// overhaul keeps all the mods it brings, whatever their version is.
func tickNewest(items []itemView) {
	groups := map[string][]*modView{}
	src := map[*modView]source{}
	pack := tickOverhaul(items)
	brings := map[string]bool{}
	if pack >= 0 {
		for _, m := range items[pack].Mods {
			brings[m.Group] = brings[m.Group] || m.Checked
		}
		for i := range items {
			for j := range items[i].Mods {
				if m := &items[i].Mods[j]; i != pack && brings[m.Group] {
					m.Checked = false
				}
			}
		}
	}
	// Of equally new variants the installed one wins, so the order counts.
	for _, status := range []string{games.StatusInstalled, games.StatusUpdate, games.StatusNew} {
		for i := range items {
			for j := range items[i].Mods {
				m := &items[i].Mods[j]
				if brings[m.Group] {
					continue
				}
				if m.Status == status && (m.Checked || status == games.StatusInstalled && !m.blocked) {
					groups[m.Group] = append(groups[m.Group], m)
					src[m] = items[i].src
				}
			}
		}
	}
	for _, mods := range groups {
		var cands []candidate
		for _, m := range mods {
			cands = append(cands, candidate{m.Version, src[m]})
		}
		best := mods[newest(cands)]
		for _, m := range mods {
			if m == best || !m.Checked {
				continue
			}
			m.Checked = false
			if olderThan(m.Version, best.Version) {
				m.Notes = append(m.Notes, games.Note{Code: "newer_download", Level: "info", Params: map[string]string{"version": best.Version}})
			}
		}
	}
}

// olderThan compares two version numbers, if there are two.
func olderThan(a, b string) bool {
	return a != "" && b != "" && games.CompareVersions(a, b) < 0
}

// targets remembers what the mods of one install wrote, so that a later
// one does not replace an earlier one that has the same folder name.
type targets map[string]bool

func pathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// taken reports whether a plan would replace a mod of this install. Single
// files may be shared (a library that two mods bring), so for them it only
// counts when nothing else is left of the plan.
func (t targets) taken(plan install.Plan) bool {
	files, hit := 0, 0
	for _, op := range plan.Ops {
		dst := pathKey(op.Dst)
		switch op.Kind {
		case install.ReplaceDir, install.Remove:
			for p := range t {
				if p == dst || strings.HasPrefix(p, dst+string(filepath.Separator)) {
					return true
				}
			}
		case install.PutFile, install.PutSelf:
			files++
			if t[dst] {
				hit++
			}
		}
	}
	return files > 0 && hit == files
}

func (t targets) add(plan install.Plan) {
	for _, op := range plan.Ops {
		if op.Kind != install.Remove {
			t[pathKey(op.Dst)] = true
		}
	}
}
