package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/paths"
	"github.com/moster803/Any_Install/internal/steam"
	"github.com/moster803/Any_Install/internal/sys"
)

// ---------- state and settings ----------

type gameView struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	AppID    int            `json:"appId"`
	Location games.Location `json:"location"`
	HasCover bool           `json:"hasCover"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	env := s.env()
	var list []gameView
	for _, g := range games.Detect(env) {
		v := gameView{ID: g.ID(), Name: g.Name(), AppID: g.AppID(), Location: g.Locate(env)}
		if env.Steam != nil && g.AppID() > 0 {
			v.HasCover = env.Steam.Cover(g.AppID()) != ""
		}
		list = append(list, v)
	}
	steamInfo := map[string]any{"found": env.Steam != nil}
	if env.Steam != nil {
		steamInfo["root"] = env.Steam.Root
		steamInfo["libraries"] = len(env.Steam.Libraries)
		steamInfo["games"] = len(env.Steam.Apps())
	}
	s.mu.Lock()
	st := s.settings
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"version":      s.Version,
		"lang":         st.Lang,
		"game":         st.Game,
		"steam":        steamInfo,
		"games":        list,
		"downloads":    s.Download,
		"extraFolders": st.ExtraFolders,
		"os":           runtime.GOOS,
		"demo":         os.Getenv("ANYINSTALL_DEMO"),
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lang *string `json:"lang"`
		Game *string `json:"game"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.mu.Lock()
	if req.Lang != nil && (*req.Lang == "de" || *req.Lang == "en") {
		s.settings.Lang = *req.Lang
	}
	if req.Game != nil && games.ByID(*req.Game) != nil {
		s.settings.Game = *req.Game
	}
	err := s.saveSettings()
	s.mu.Unlock()
	if err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// specialGame reports whether a game is one of those with their own
// handler. Only they can be pointed to a folder by hand; all others are
// found through Steam.
func specialGame(id string) bool {
	for _, g := range games.All() {
		if g.ID() == id {
			return true
		}
	}
	return false
}

func (s *Server) handleGamePath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Game  string `json:"game"`
		Path  string `json:"path"`
		Pick  bool   `json:"pick"`
		Reset bool   `json:"reset"`
		Title string `json:"title"`
	}
	if err := decode(r, &req); err != nil || !specialGame(req.Game) {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	p := typedPath(req.Path)
	if req.Pick {
		var err error
		if p, err = sys.PickFolder(req.Title); err != nil {
			code := "cancelled"
			if errors.Is(err, sys.ErrNoPicker) {
				code = "no_picker"
			}
			fail(w, http.StatusConflict, code, nil)
			return
		}
	}
	if !req.Reset {
		if st, err := os.Stat(p); err != nil || !st.IsDir() || !filepath.IsAbs(p) {
			fail(w, http.StatusBadRequest, "folder_missing", err)
			return
		}
		// Make sure the game is really there before remembering the folder.
		env := s.env()
		env.Custom[req.Game] = p
		if g := games.ByID(req.Game); !g.Locate(env).Found {
			fail(w, http.StatusBadRequest, "wrong_folder", nil, "game", g.Name())
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Reset {
		delete(s.settings.GamePaths, req.Game)
	} else {
		s.settings.GamePaths[req.Game] = p
	}
	if err := s.saveSettings(); err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": p})
}

func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Add    string `json:"add"`
		Pick   bool   `json:"pick"`
		Remove string `json:"remove"`
		Title  string `json:"title"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	add := typedPath(req.Add)
	if req.Pick {
		var err error
		if add, err = sys.PickFolder(req.Title); err != nil {
			code := "cancelled"
			if errors.Is(err, sys.ErrNoPicker) {
				code = "no_picker"
			}
			fail(w, http.StatusConflict, code, nil)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if add != "" {
		if st, err := os.Stat(add); err != nil || !st.IsDir() || !filepath.IsAbs(add) {
			fail(w, http.StatusBadRequest, "folder_missing", err)
			return
		}
		dup := false
		for _, f := range s.settings.ExtraFolders {
			dup = dup || samePath(f, add)
		}
		if !dup && !samePath(add, s.Download) {
			s.settings.ExtraFolders = append(s.settings.ExtraFolders, add)
		}
	}
	if req.Remove != "" {
		var keep []string
		for _, f := range s.settings.ExtraFolders {
			if !samePath(f, req.Remove) {
				keep = append(keep, f)
			}
		}
		s.settings.ExtraFolders = keep
	}
	if err := s.saveSettings(); err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "extraFolders": s.settings.ExtraFolders})
}

var envVariable = regexp.MustCompile(`%([^%/\\]+)%`)

// typedPath tidies up a folder path typed or pasted by the user. "Copy as
// path" in the Windows Explorer puts it in quotes, and people know paths
// like %APPDATA%\Game or ~/Games.
func typedPath(p string) string {
	p = strings.TrimSpace(strings.Trim(strings.TrimSpace(p), `"'`))
	if p == "" {
		return ""
	}
	p = envVariable.ReplaceAllStringFunc(p, func(v string) string {
		if x := os.Getenv(strings.Trim(v, "%")); x != "" {
			return x
		}
		return v
	})
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = paths.Home() + p[1:]
	}
	if len(p) == 2 && p[1] == ':' {
		p += string(filepath.Separator) // "D:" alone is not the drive's top folder
	}
	return filepath.Clean(p)
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ---------- scanning ----------

type modView struct {
	Key              string       `json:"key"`
	Name             string       `json:"name"`
	ModID            string       `json:"modId"`
	Version          string       `json:"version,omitempty"`
	Kind             string       `json:"kind"`
	Status           string       `json:"status"`
	InstalledVersion string       `json:"installedVersion,omitempty"`
	Notes            []games.Note `json:"notes,omitempty"`
	Selectable       bool         `json:"selectable"`
	Checked          bool         `json:"checked"`
	Loader           string       `json:"loader,omitempty"`
	MCVersion        string       `json:"mcVersion,omitempty"`
	MCLabel          string       `json:"mcLabel,omitempty"`
	HasCode          bool         `json:"hasCode,omitempty"`
	// Also lists further loaders the same file supports.
	Also []games.LoaderReq `json:"also,omitempty"`
	// Reinstall: the same version is installed already and can be
	// installed once more. Never ticked by itself.
	Reinstall bool `json:"reinstall,omitempty"`
	// Variant names an alternative inside the download. Of all mods with
	// the same Group only one can be ticked.
	Variant string `json:"variant,omitempty"`
	Group   string `json:"group,omitempty"`
	// Overhaul: only one download with an overhaul can be ticked.
	Overhaul bool `json:"overhaul,omitempty"`

	print   string // see analysis.prints
	blocked bool   // it would not work, see handleScan
}

type itemView struct {
	Path     string    `json:"path"`
	File     string    `json:"file"`
	Kind     string    `json:"kind"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Imported bool      `json:"imported,omitempty"`
	Mods     []modView `json:"mods,omitempty"`
	Error    string    `json:"error,omitempty"`

	src source
}

type source struct {
	path     string
	info     os.FileInfo
	imported bool
}

// folders returns every folder that is searched for downloads.
func (s *Server) folders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{s.Download}
	out = append(out, s.settings.ExtraFolders...)
	return append(out, s.importsDir())
}

func (s *Server) listSources() []source {
	var out []source
	for _, dir := range s.folders() {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		imported := samePath(dir, s.importsDir())
		for _, e := range ents {
			name := e.Name()
			if strings.HasPrefix(name, ".") || name == "AnyInstall-Daten" {
				continue
			}
			if !e.IsDir() && !archive.SupportedExt(name) {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, source{path: filepath.Join(dir, name), info: info, imported: imported})
		}
	}
	return out
}

// sourceAllowed makes sure an install request only touches downloads that
// the scan can list.
func (s *Server) sourceAllowed(p string) bool {
	parent := filepath.Dir(filepath.Clean(p))
	for _, f := range s.folders() {
		if samePath(parent, f) {
			return true
		}
	}
	return false
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	g, loc, ok := s.gameFor(r.URL.Query().Get("game"))
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	sources := s.listSources()
	s.cache.keep(sources)
	results := make([]analysis, len(sources))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, src := range sources {
		wg.Add(1)
		go func(i int, src source) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = s.analyze(g, src)
		}(i, src)
	}
	wg.Wait()
	items, others := s.compare(g, loc, sources, results)
	s.saveCache()
	sortItems(items)
	items = dedupe(items, s.sameContent(g))
	tickNewest(items)
	sortItems(others)
	writeJSON(w, map[string]any{"items": items, "others": others, "folders": s.folders()[:len(s.folders())-1]})
}

// compare checks the downloads against what is installed. No change may
// run meanwhile, or half of it would be taken for the truth.
func (s *Server) compare(g games.Game, loc games.Location, sources []source, results []analysis) (items, others []itemView) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	m := games.Manager(loc)
	s.recoverQuietly(g, loc)
	inst := g.Installed(loc, m)
	items, others = []itemView{}, []itemView{}
	sd, _ := g.(*games.SevenDays)
	packs := packsOf(results)
	for i, src := range sources {
		v := itemView{
			Path: src.path, File: filepath.Base(src.path), Size: src.info.Size(),
			Modified: src.info.ModTime(), Imported: src.imported, Kind: kindOf(src),
			Error: results[i].err, src: src,
		}
		if src.info.IsDir() {
			v.Size = 0
		}
		// A new overhaul takes out the old one, so its mods are compared
		// with what is there after that.
		have, stale := inst, false
		var room games.Room
		if sd != nil {
			room = sd.MakeRoom(inst, m, results[i].found, results[i].found, packs)
			have = games.Without(inst, room.Gone())
			// Not without being asked when the player has switched it off, or
			// when the download was there before: it is probably the one that
			// was replaced.
			stale = len(room.Overhauls) > 0 && !src.imported && (room.Before || !src.info.ModTime().After(room.Since))
		}
		for j, f := range results[i].found {
			status, iv, notes := g.Status(loc, have, f, m)
			if status == games.StatusHidden {
				continue // not a mod for this game
			}
			notes = append(append([]games.Note{}, f.Notes...), notes...)
			if f.Overhaul && len(room.Overhauls) > 0 {
				notes = append([]games.Note{replacesNote(room)}, notes...)
			}
			if f.Overhaul && len(room.Off) > 0 {
				notes = append(notes, games.Note{Code: "replaces_off", Level: "info", Params: map[string]string{
					"mod": joinNames(room.Off, ", "), "n": strconv.Itoa(len(room.Off)), "names": joinNames(room.Off, "\n"),
				}})
			}
			// Mods that would not work (wrong Minecraft version, missing
			// loader) are offered but not ticked, and neither are those the
			// user has to think about first.
			blocked, untick := false, f.Unsure || stale
			for _, n := range notes {
				blocked = blocked || n.Level == "error"
				untick = untick || n.Untick
			}
			fresh := status == games.StatusNew || status == games.StatusUpdate
			again := status == games.StatusInstalled
			v.Mods = append(v.Mods, modView{
				Key: f.Key, Name: f.Name, ModID: f.ModID, Version: f.Version, Kind: f.Kind, Status: status,
				InstalledVersion: iv, Notes: notes, Selectable: fresh || again || status == games.StatusOlder,
				Checked: fresh && !blocked && !untick, Reinstall: again,
				Loader: f.Loader, MCVersion: f.MCVersion, MCLabel: games.DescribeMC(f.MCVersion), HasCode: f.HasCode, Also: f.Also,
				Variant: f.Variant, Group: groupOf(f, src.path), Overhaul: f.Overhaul, print: results[i].prints[j], blocked: blocked,
			})
		}
		if len(v.Mods) > 0 {
			items = append(items, v)
		} else if !src.info.IsDir() || v.Error != "" {
			others = append(others, v)
		}
	}
	return items, others
}

// packsOf picks the downloads that bring an overhaul.
func packsOf(all []analysis) games.Packs {
	var out games.Packs
	for _, a := range all {
		if slices.ContainsFunc(a.found, func(f games.Found) bool { return f.Overhaul }) {
			out = append(out, a.found)
		}
	}
	return out
}

// packs looks for them in the download folder. That is only needed when an
// overhaul is installed.
func (s *Server) packs(g games.Game, inst []games.Installed) games.Packs {
	if !slices.ContainsFunc(inst, func(it games.Installed) bool { return it.Overhaul }) {
		return nil
	}
	var all []analysis
	for _, src := range s.listSources() {
		all = append(all, s.analyze(g, src))
	}
	return packsOf(all)
}

// replacesNote tells before an install which overhaul it takes out. names
// are all mods that go, one per line.
func replacesNote(room games.Room) games.Note {
	code := "replaces_overhaul"
	if room.Guess {
		code = "replaces_overhaul_guess"
	}
	return games.Note{Code: code, Level: "warn", Params: map[string]string{
		"mod": joinNames(room.Overhauls, ", "), "n": strconv.Itoa(len(room.Mods)), "names": joinNames(room.Mods, "\n"),
	}}
}

func joinNames(list []games.Installed, sep string) string {
	var names []string
	for _, it := range list {
		names = append(names, it.Name)
	}
	return strings.Join(names, sep)
}

func kindOf(src source) string {
	if src.info.IsDir() {
		return "dir"
	}
	name := strings.TrimSuffix(strings.ToLower(src.path), ".001") // the first part of "Mod.7z.001"
	return strings.TrimPrefix(filepath.Ext(name), ".")
}

func sortItems(items []itemView) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Imported != items[j].Imported {
			return items[i].Imported
		}
		return items[i].Modified.After(items[j].Modified)
	})
}

// ---------- installing ----------

type installResult struct {
	Source  string `json:"source"` // the download the mod came from (full path)
	File    string `json:"file"`   // its file name
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Variant string `json:"variant,omitempty"`
	Status  string `json:"status"` // status before the install: new, update, older, installed
	Kind    string `json:"kind"`
	// Replaced: the mod was there before. Previous is the version it had,
	// if that is known, and ReplacedMod the name when it was another mod.
	Replaced    bool   `json:"replaced,omitempty"`
	Previous    string `json:"previous,omitempty"`
	ReplacedMod string `json:"replacedMod,omitempty"`
}

// skippedMod is a mod that was requested but not installed.
type skippedMod struct {
	Source  string `json:"source"`
	File    string `json:"file"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Variant string `json:"variant,omitempty"`
	// Reason is "older_version" when a newer one was requested as well,
	// "same_target" when another mod of the request goes to the same place,
	// or "one_overhaul" when it belongs to a second overhaul.
	Reason string `json:"reason"`
}

func skip(x wantedMod, reason string) skippedMod {
	return skippedMod{Source: x.src.path, File: filepath.Base(x.src.path), Name: x.f.Name, Version: x.f.Version, Variant: x.f.Variant, Reason: reason}
}

// wantedMod is a mod the user ticked.
type wantedMod struct {
	src source
	f   games.Found
}

// onlyNewest drops all but the newest mod of every group: only one can be
// installed, and it must not depend on the order which one is left.
func onlyNewest(want []wantedMod) (keep []wantedMod, skipped []skippedMod) {
	groups := map[string][]int{}
	for i, x := range want {
		id := groupOf(x.f, x.src.path)
		groups[id] = append(groups[id], i)
	}
	for i, x := range want {
		same := groups[groupOf(x.f, x.src.path)]
		var cands []candidate
		for _, k := range same {
			cands = append(cands, candidate{want[k].f.Version, want[k].src})
		}
		best := same[newest(cands)]
		switch y := want[best]; {
		case i == best:
			keep = append(keep, x)
		case x.src.path == y.src.path && x.f.Key == y.f.Key:
			// the same mod sent twice
		case olderThan(x.f.Version, y.f.Version):
			skipped = append(skipped, skip(x, "older_version"))
		default:
			skipped = append(skipped, skip(x, "same_target"))
		}
	}
	return keep, skipped
}

// oneOverhaul keeps the mods of only one download with an overhaul. The
// page never asks for two.
func oneOverhaul(want []wantedMod) (keep []wantedMod, skipped []skippedMod) {
	best := -1
	for i, x := range want {
		if x.f.Overhaul && (best < 0 || newerSource(x.src, want[best].src)) {
			best = i
		}
	}
	other := map[string]bool{}
	for _, x := range want {
		if x.f.Overhaul && x.src.path != want[best].src.path {
			other[x.src.path] = true
		}
	}
	for _, x := range want {
		if other[x.src.path] {
			skipped = append(skipped, skip(x, "one_overhaul"))
		} else {
			keep = append(keep, x)
		}
	}
	return keep, skipped
}

func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Game  string `json:"game"`
		Items []struct {
			Path string `json:"path"`
			Key  string `json:"key"`
		} `json:"items"`
	}
	if err := decode(r, &req); err != nil || len(req.Items) == 0 {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	g, loc, ok := s.gameToChange(w, req.Game)
	if !ok {
		return
	}
	// Checked before the backup folder is created, which may lie in the
	// same not yet existing Proton prefix.
	if err := games.Ready(loc); err != nil {
		fail(w, http.StatusConflict, errorCode(err), err)
		return
	}
	var want []wantedMod
	read := map[string]analysis{} // by path; a pack is asked for each of its mods
	for _, it := range req.Items {
		if !s.sourceAllowed(it.Path) {
			fail(w, http.StatusBadRequest, "failed", fmt.Errorf("source not allowed: %s", it.Path))
			return
		}
		x, err := s.findMod(g, it.Path, it.Key, read)
		if err != nil {
			name := x.f.Name
			if name == "" {
				name = filepath.Base(it.Path)
			}
			fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", name)
			return
		}
		want = append(want, x)
	}
	want, others := oneOverhaul(want)
	want, skipped := onlyNewest(want)
	skipped = append(skipped, others...)

	m := games.Manager(loc)
	inst := g.Installed(loc, m)
	var room games.Room
	if sd, ok := g.(*games.SevenDays); ok {
		if i := slices.IndexFunc(want, func(x wantedMod) bool { return x.f.Overhaul }); i >= 0 {
			from := want[i].src.path
			var found []games.Found
			for _, x := range want {
				if x.src.path == from {
					found = append(found, x.f)
				}
			}
			room = sd.MakeRoom(inst, m, read[from].found, found, s.packs(g, inst))
		}
	}
	// Kept open for all mods of a pack: a solid 7z or rar would otherwise be
	// unpacked from the beginning again for each of them. markImports moves
	// downloads, and Windows does not move files that are open.
	opened := sources{}
	defer opened.close()
	if err := s.prepare(g, loc, inst, room.Gone(), m.Root, want, opened); err != nil {
		fail(w, http.StatusConflict, "no_space", err, "folder", err.dir,
			"need", strconv.FormatInt(err.need, 10), "free", strconv.FormatInt(err.free, 10))
		return
	}
	defer s.progress.set(0)
	gone := "" // the overhaul that was taken out
	tx, err := m.Begin(g.ID(), "install")
	if err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", want[0].f.Name)
		return
	}
	if old := room.Gone(); len(old) > 0 {
		if err := removeMods(tx, old); err != nil {
			s.abort(w, tx, m, err, old[0].Name)
			return
		}
		if len(room.Overhauls) > 0 {
			gone = joinNames(room.Overhauls, ", ")
			tx.Replaces(gone)
		}
		inst = g.Installed(loc, m)
	}
	var done []games.Found
	var names []string
	results := []installResult{}
	written := targets{}
	for _, x := range want {
		// Asked before the install, when it still tells what is replaced.
		status, before, notes := g.Status(loc, inst, x.f, m)
		plan, err := g.Plan(loc, inst, x.f)
		if err == nil {
			if written.taken(plan) {
				skipped = append(skipped, skip(x, "same_target"))
				continue
			}
			err = s.applyMod(tx, g, x, plan, opened)
		}
		if err != nil {
			s.abort(w, tx, m, err, x.f.Name)
			return
		}
		written.add(plan)
		res := installResult{
			Source: x.src.path, File: filepath.Base(x.src.path), Name: x.f.Name, Version: x.f.Version, Variant: x.f.Variant,
			Status: status, Kind: x.f.Kind, Replaced: status != games.StatusNew, Previous: before,
		}
		for _, n := range notes {
			if n.Code == "replaces" {
				res.Replaced, res.ReplacedMod = true, n.Params["mod"]
			}
		}
		results = append(results, res)
		done = append(done, x.f)
		names = append(names, x.f.Name)
		inst = g.Installed(loc, m)
	}
	if err := tx.Commit(names); err != nil {
		s.abort(w, tx, m, err, strings.Join(names, ", "))
		return
	}
	opened.close()
	s.markImports(g, loc, m, inst, want)
	resp := map[string]any{
		"installed": results,
		"skipped":   append([]skippedMod{}, skipped...),
		"tips":      g.Tips(loc, done),
		"canLaunch": g.CanLaunch(loc),
	}
	if gone != "" {
		resp["replaced"] = map[string]any{"mod": gone, "n": len(room.Mods), "stay": room.Stay}
	}
	writeJSON(w, resp)
}

// removeMods moves installed mods into the backup as part of tx.
func removeMods(tx *install.Tx, mods []games.Installed) error {
	for _, it := range mods {
		var plan install.Plan
		for _, p := range it.Paths {
			plan.Ops = append(plan.Ops, install.Op{Kind: install.Remove, Dst: p})
		}
		if err := tx.Apply(nil, plan); err != nil {
			return err
		}
		if err := tx.SetVersion(it.ModID, ""); err != nil {
			return err
		}
	}
	return nil
}

// findMod looks up a mod the user ticked in its download. read remembers
// the downloads that were looked at for the same request.
func (s *Server) findMod(g games.Game, p, key string, read map[string]analysis) (wantedMod, error) {
	x := wantedMod{src: source{path: p, imported: samePath(filepath.Dir(p), s.importsDir())}}
	var err error
	if x.src.info, err = os.Stat(p); err != nil {
		return x, err
	}
	a, ok := read[p]
	if !ok {
		a = s.analyze(g, x.src)
		read[p] = a
	}
	for _, f := range a.found {
		if f.Key != key {
			continue
		}
		x.f = f
		if f.Unsupported != "" {
			return x, fmt.Errorf("unsupported mod: %s", f.Unsupported)
		}
		return x, nil
	}
	if a.cause != nil {
		if a.err == "broken" {
			return x, fmt.Errorf("%w: %w", archive.ErrDamaged, a.cause)
		}
		return x, a.cause
	}
	return x, fmt.Errorf("mod %q not found in %s", key, p)
}

// applyMod installs one mod as part of tx. The version number goes into the
// same transaction, so that undo brings back the old one.
func (s *Server) applyMod(tx *install.Tx, g games.Game, x wantedMod, plan install.Plan, opened sources) (err error) {
	// See download.read: a broken archive can make the library panic.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", archive.ErrDamaged, r)
		}
	}()
	src, err := opened.open(x.src.path)
	if err != nil {
		return err
	}
	// The size tells two files with the same name apart, "Mods.zip" is common.
	tx.From(fmt.Sprintf("%s %d", filepath.Base(x.src.path), x.src.info.Size()))
	defer tx.From("")
	if err := tx.Apply(src, plan); err != nil {
		return err
	}
	if t, ok := g.(interface {
		Track(*install.Tx, games.Found, install.Plan) error
	}); ok {
		if err := t.Track(tx, x.f, plan); err != nil {
			return err
		}
	}
	return tx.SetVersion(x.f.ModID, x.f.Version)
}

// abort takes back what a failed operation has done so far and tells the
// user what went wrong. If taking it back fails as well, that is the more
// important news: the old files are still in the backup folder.
func (s *Server) abort(w http.ResponseWriter, tx *install.Tx, m *install.Manager, err error, mod string) {
	back := tx.Rollback()
	if back == nil && errors.Is(err, install.ErrIncomplete) {
		back = err // Commit tried to take it back itself
	}
	if back != nil {
		fail(w, http.StatusInternalServerError, "rollback_failed", fmt.Errorf("%w\nrollback: %w", err, back),
			"mod", mod, "folder", m.Root, "cause", errorCode(err))
		return
	}
	fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", mod)
}

// recoverAll finishes or takes back what a crash or a power cut has
// interrupted. The caller holds opMu.
func recoverAll(g games.Game, loc games.Location) error {
	m := games.Manager(loc)
	before := m.History()
	err := m.Recover()
	if len(before) > 0 && before[0].Unfinished {
		after := m.History()
		for i := range before {
			if !slices.ContainsFunc(after, func(r install.Record) bool { return r.ID == before[i].ID }) {
				forgetVersions(g, loc, &before[i])
			}
		}
	}
	return err
}

// recoverQuietly is for requests that only show something: they work
// without it. Files of a running game are left alone.
func (s *Server) recoverQuietly(g games.Game, loc games.Location) {
	if games.Running(g, loc) {
		return
	}
	if err := recoverAll(g, loc); err != nil {
		log.Printf("recover %s: %v", g.ID(), err)
	}
}

// gameToChange locates a game whose files are about to be changed. It
// answers the request itself when that is not possible now. The caller
// holds opMu.
func (s *Server) gameToChange(w http.ResponseWriter, id string) (games.Game, games.Location, bool) {
	g, loc, ok := s.gameFor(id)
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return nil, loc, false
	}
	if games.Running(g, loc) {
		fail(w, http.StatusConflict, "game_running", nil, "game", g.Name())
		return nil, loc, false
	}
	if err := recoverAll(g, loc); err != nil {
		fail(w, http.StatusInternalServerError, "recover_failed", err, "game", g.Name(), "folder", loc.Backup, "cause", errorCode(err))
		return nil, loc, false
	}
	return g, loc, true
}

// ---------- installed mods ----------

func (s *Server) findInstalled(g games.Game, loc games.Location, id string) (games.Installed, bool) {
	for _, it := range g.Installed(loc, games.Manager(loc)) {
		if it.ID == id {
			return it, true
		}
	}
	return games.Installed{}, false
}

func (s *Server) handleInstalled(w http.ResponseWriter, r *http.Request) {
	g, loc, ok := s.gameFor(r.URL.Query().Get("game"))
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	m := games.Manager(loc)
	s.recoverQuietly(g, loc)
	items := g.Installed(loc, m)
	if items == nil {
		items = []games.Installed{}
	}
	resp := map[string]any{
		"items":     items,
		"location":  loc,
		"canLaunch": g.CanLaunch(loc),
	}
	if h := m.History(); len(h) > 0 {
		resp["last"] = map[string]any{"id": h[0].ID, "time": h[0].Time, "action": h[0].Action, "mods": h[0].Mods, "old": h[0].Old, "unfinished": h[0].Unfinished}
		// An overhaul that was taken out still fills the drive.
		for _, r := range h {
			if folders, bytes := r.Removed(); r.Old != "" && len(folders) > 0 && !r.Unfinished {
				resp["kept"] = map[string]any{"id": r.ID, "mod": r.Old, "names": folders, "size": bytes}
				break
			}
		}
	}
	if sd, ok := g.(*games.SevenDays); ok {
		// What the interface offers to remove together.
		type together struct {
			Names []string `json:"names"`
			Guess bool     `json:"guess"`
		}
		with := map[string]together{}
		packs := s.packs(g, items)
		for _, it := range items {
			if !it.Overhaul {
				continue
			}
			if all, guess := sd.OverhaulMods(items, m, it, packs); len(all) > 1 {
				x := together{Guess: guess}
				for _, y := range all {
					x.Names = append(x.Names, y.Name)
				}
				with[it.ID] = x
			}
		}
		resp["overhauls"] = with
	}
	switch gg := g.(type) {
	case *games.EldenRing:
		pw, installed := gg.CoopPassword(loc)
		resp["coop"] = map[string]any{"installed": installed, "password": pw}
	case *games.Minecraft:
		resp["profiles"] = games.Profiles(loc.Root)
	}
	writeJSON(w, resp)
}

type idRequest struct {
	Game string `json:"game"`
	ID   string `json:"id"`
	On   bool   `json:"on"`
	All  bool   `json:"all"` // an overhaul with everything it brought
}

func (s *Server) handleToggle(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	g, loc, ok := s.gameToChange(w, req.Game)
	if !ok {
		return
	}
	// A double click asks for the same twice; the second time there is
	// nothing left to do.
	already := false
	for _, it := range g.Installed(loc, games.Manager(loc)) {
		if it.ID != req.ID || !it.CanToggle {
			continue
		}
		if it.Enabled == req.On {
			already = true
			continue
		}
		if err := g.SetEnabled(loc, it, req.On); err != nil {
			fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", it.Name)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
		return
	}
	if !already {
		fail(w, http.StatusNotFound, "failed", fmt.Errorf("mod %q not found", req.ID))
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	g, loc, ok := s.gameToChange(w, req.Game)
	if !ok {
		return
	}
	it, ok := s.findInstalled(g, loc, req.ID)
	if !ok || it.Builtin {
		fail(w, http.StatusNotFound, "failed", fmt.Errorf("mod %q not found", req.ID))
		return
	}
	mods := []games.Installed{it}
	if sd, ok := g.(*games.SevenDays); ok && req.All && it.Overhaul {
		m := games.Manager(loc)
		inst := g.Installed(loc, m)
		mods, _ = sd.OverhaulMods(inst, m, it, s.packs(g, inst))
	}
	if !s.change(w, g, loc, "remove", it.Name, func(tx *install.Tx) error {
		if it.Overhaul {
			tx.Replaces(it.Name)
		}
		return removeMods(tx, mods)
	}) {
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handlePurge deletes a removed overhaul from the backup for good.
func (s *Server) handlePurge(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if err := decode(r, &req); err != nil || req.ID == "" {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	_, loc, ok := s.gameFor(req.Game)
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	if err := games.Manager(loc).Purge(req.ID); err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// change runs one small change to an installed mod as a transaction. It
// answers the request itself when that fails.
func (s *Server) change(w http.ResponseWriter, g games.Game, loc games.Location, action, mod string, apply func(*install.Tx) error) bool {
	m := games.Manager(loc)
	tx, err := m.Begin(g.ID(), action)
	if err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", mod)
		return false
	}
	if err = apply(tx); err == nil {
		err = tx.Commit([]string{mod})
	}
	if err != nil {
		s.abort(w, tx, m, err, mod)
		return false
	}
	return true
}

func (s *Server) handleRepair(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	g, loc, ok := s.gameToChange(w, req.Game)
	if !ok {
		return
	}
	sd, ok := g.(*games.SevenDays)
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	it, ok := s.findInstalled(g, loc, req.ID)
	if !ok {
		fail(w, http.StatusNotFound, "failed", fmt.Errorf("mod %q not found", req.ID))
		return
	}
	src, found, plan, err := sd.RepairPlan(loc, it)
	if err == nil && len(found) == 0 {
		err = errors.New("nothing to repair")
	}
	if err != nil {
		if src != nil {
			src.Close()
		}
		fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", it.Name)
		return
	}
	defer src.Close()
	if !s.change(w, g, loc, "repair", it.Name, func(tx *install.Tx) error { return tx.Apply(src, plan) }) {
		return
	}
	var names []string
	for _, f := range found {
		names = append(names, f.Name)
	}
	writeJSON(w, map[string]any{"ok": true, "mods": names})
}

func (s *Server) handleUndo(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	// req.ID is what the user saw as the last change. Only that one is
	// undone: when somebody tries again after an error, it may be gone in
	// the meantime (see recoverAll), and the one before it has to stay.
	last := s.lastChange(req.Game)
	if req.ID == "" && last != nil {
		req.ID = last.ID
	}
	g, loc, ok := s.gameToChange(w, req.Game)
	if !ok {
		return
	}
	m := games.Manager(loc)
	h := m.History()
	at := slices.IndexFunc(h, func(r install.Record) bool { return r.ID == req.ID })
	rec := &install.Record{ID: req.ID, SavedTo: m.SavedTo(req.ID)}
	switch {
	case at > 0:
		fail(w, http.StatusConflict, "changed_since", nil)
		return
	case at == 0 || req.ID == "":
		var err error
		if rec, err = m.UndoLast(); err != nil {
			mods := ""
			if at == 0 {
				mods = strings.Join(h[0].Mods, ", ")
			}
			fail(w, http.StatusInternalServerError, errorCode(err), err, "mod", mods)
			return
		}
		forgetVersions(g, loc, rec)
	case last != nil && last.ID == req.ID:
		rec.Action, rec.Mods = last.Action, last.Mods
	}
	s.unmarkImports(g)
	resp := map[string]any{"ok": true, "action": rec.Action, "mods": rec.Mods}
	if rec.SavedTo != "" {
		resp["saved"] = rec.SavedTo
	}
	writeJSON(w, resp)
}

// forgetVersions is for undone installs of Any Install 0.2.0, which did not
// back up the version numbers it wrote down. An unknown version is better
// than a wrong one: friends compare them before they play together.
func forgetVersions(g games.Game, loc games.Location, rec *install.Record) {
	if rec.Seq != 0 || rec.Action != "install" {
		return
	}
	touched := map[string]bool{}
	for _, e := range rec.Entries {
		touched[pathKey(e.Dst)] = true
	}
	m := games.Manager(loc)
	for _, it := range g.Installed(loc, m) {
		for _, p := range it.Paths {
			if touched[pathKey(p)] && m.Version(it.ModID) != "" {
				_ = m.SetVersion(it.ModID, "")
			}
		}
	}
}

// lastChange returns the newest entry of a game's history, or nil.
func (s *Server) lastChange(game string) *install.Record {
	_, loc, ok := s.gameFor(game)
	if !ok {
		return nil
	}
	h := games.Manager(loc).History()
	if len(h) == 0 {
		return nil
	}
	return &h[0]
}

// ---------- actions ----------

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Game string `json:"game"`
		What string `json:"what"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	var target string
	if req.What == "downloads" {
		target = s.Download
	} else {
		_, loc, ok := s.gameFor(req.Game)
		if !ok {
			fail(w, http.StatusNotFound, "not_found", nil)
			return
		}
		switch req.What {
		case "mods":
			target = loc.ModsDir
			if err := games.Ready(loc); err != nil {
				fail(w, http.StatusConflict, errorCode(err), err)
				return
			}
			_ = os.MkdirAll(target, 0o755)
		case "game":
			target = loc.GameDir
		default:
			target = loc.Root
		}
	}
	if err := sys.Open(target); err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	g, loc, ok := s.gameFor(req.Game)
	if !ok || !g.CanLaunch(loc) {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	if err := g.Launch(loc); err != nil {
		code := "launch_failed"
		if errors.Is(err, games.ErrNoCoopLauncher) {
			code = errorCode(err)
		}
		fail(w, http.StatusInternalServerError, code, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleCoopPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	pw := strings.TrimSpace(req.Password)
	if len(pw) > 64 || strings.ContainsAny(pw, "\r\n;#=[]") {
		fail(w, http.StatusBadRequest, "bad_password", nil)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	g, loc, ok := s.gameToChange(w, "eldenring")
	if !ok {
		return
	}
	er, ok := g.(*games.EldenRing)
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	if _, installed := er.CoopPassword(loc); !installed {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	if err := er.SetCoopPassword(loc, pw); err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "password": pw})
}

func (s *Server) handleFabric(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Req string `json:"req"`
		MC  string `json:"mc"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "failed", err)
		return
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	g, loc, ok := s.gameToChange(w, "minecraft")
	if !ok {
		return
	}
	mc, ok := g.(*games.Minecraft)
	if !ok {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	res, err := mc.SetupFabric(loc, s.client, req.Req, req.MC)
	if err != nil {
		fail(w, http.StatusInternalServerError, errorCode(err), err)
		return
	}
	writeJSON(w, res)
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	g := games.ByID(r.PathValue("game"))
	st := steam.Find()
	if g == nil || g.AppID() == 0 || st == nil {
		http.NotFound(w, r)
		return
	}
	p := st.Cover(g.AppID())
	if p == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "max-age=3600")
	http.ServeFile(w, r, p)
}

// sources are the downloads that are open during an installation, by path.
type sources map[string]archive.Source

func (o sources) open(p string) (archive.Source, error) {
	if src := o[p]; src != nil {
		return src, nil
	}
	src, err := archive.Open(p)
	if err != nil {
		return nil, err
	}
	o[p] = src
	return src, nil
}

func (o sources) close() {
	for p, src := range o {
		src.Close()
		delete(o, p)
	}
}
