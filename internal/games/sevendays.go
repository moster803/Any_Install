package games

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/install"
	"github.com/moster803/Any_Install/internal/sys"
)

// SevenDays is 7 Days to Die. A mod is a folder that contains a
// ModInfo.xml. Since version 1.0 the game prefers the Mods folder in its
// user data folder (%APPDATA%\7DaysToDie\Mods on Windows); the Mods folder
// inside the game folder still works and is read as well.
type SevenDays struct{}

func (*SevenDays) ID() string          { return "7dtd" }
func (*SevenDays) Name() string        { return "7 Days to Die" }
func (*SevenDays) AppID() int          { return 251570 }
func (*SevenDays) Processes() []string { return []string{"7DaysToDie.exe", "7DaysToDie.x86_64"} }

const disabledSuffix = "_disabled"

// ErrStartGameFirst means the game runs through Proton but has never been
// started, so its prefix with the user data folder does not exist yet.
var ErrStartGameFirst = errors.New("start the game once so that Proton creates its folder")

// sevenDaysUserData returns the game's user data folder, whose Mods folder
// the game loads. On Linux the game runs either natively or, when Proton
// is forced in its Steam properties, as the Windows version. Then its
// %APPDATA% is inside the Proton prefix in the game's Steam library.
func sevenDaysUserData(env *Env, gameDir string) (dir string, proton bool, notes []Note) {
	if d := os.Getenv("ANYINSTALL_7DTD_USERDATA"); d != "" {
		return d, false, nil
	}
	if runtime.GOOS == "windows" {
		if app := os.Getenv("APPDATA"); app != "" {
			return filepath.Join(app, "7DaysToDie"), false, nil
		}
	}
	native := nativeUserData(env, "7DaysToDie")
	pfx := protonPrefix(env, gameDir, 251570)
	inPfx := filepath.Join(prefixUser(pfx), "AppData", "Roaming", "7DaysToDie")
	var tool string
	if env.Steam != nil {
		// When Steam's settings can't be read, tool stays "" and the
		// folder used last decides below, which is the best guess left.
		tool, _ = env.Steam.CompatTool(251570)
	}
	switch {
	case tool != "" && !strings.HasPrefix(strings.ToLower(tool), "steamlinuxruntime"):
		if !protonReady(pfx) {
			notes = append(notes, note("warn", "proton_no_prefix"))
		}
		return inPfx, true, notes
	case tool != "":
		return native, false, nil
	}
	// Nothing forced by the user. Steam can still pick Proton by itself
	// (on the Steam Deck, for example), so the folder used last wins.
	if isDir(inPfx) && (!isDir(native) || lastUsed(inPfx).After(lastUsed(native))) {
		return inPfx, true, nil
	}
	return native, false, nil
}

// protonReady reports whether Proton has set up a prefix. Proton does that
// at the first start of the game. Folders alone don't count: opening the
// Mods folder creates them.
func protonReady(pfx string) bool {
	return exists(filepath.Join(pfx, "system.reg"))
}

// Ready returns ErrStartGameFirst when nothing may be written to the
// game's mods folder yet.
func Ready(loc Location) error {
	if loc.WaitStart || (loc.Prefix != "" && !protonReady(loc.Prefix)) {
		return ErrStartGameFirst
	}
	return nil
}

// prefixUser is the Windows user folder inside a Proton prefix.
func prefixUser(pfx string) string {
	return filepath.Join(pfx, "drive_c", "users", "steamuser")
}

// nativeUserData is the user data folder of a game's Linux version: the
// data folder of the Flatpak or Snap sandbox when Steam runs in one, else
// $XDG_DATA_HOME or ~/.local/share, each plus the game's own folder.
func nativeUserData(env *Env, name string) string {
	home, _ := os.UserHomeDir()
	def := filepath.Join(home, ".local", "share", name)
	if env.Steam != nil {
		root := filepath.Clean(env.Steam.Root)
		suffix := string(filepath.Separator) + filepath.Join(".local", "share", "Steam")
		if sandbox := strings.TrimSuffix(root, suffix); sandbox != root && sandbox != filepath.Clean(home) {
			return filepath.Join(sandbox, ".local", "share", name)
		}
	}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		// A game that ignores the setting has used the default folder.
		if d := filepath.Join(x, name); isDir(d) || !isDir(def) {
			return d
		}
	}
	return def
}

// protonPrefix is the Proton prefix of a game. Steam keeps it in the
// library that holds the game.
func protonPrefix(env *Env, gameDir string, appID int) string {
	lib := filepath.Dir(filepath.Dir(filepath.Dir(gameDir))) // <library>/steamapps/common/<game>
	if env.Steam != nil {
		if app, ok := env.Steam.App(appID); ok {
			lib = app.Library
		}
	}
	return filepath.Join(lib, "steamapps", "compatdata", strconv.Itoa(appID), "pfx")
}

// lastUsed is when the game last wrote to its user data folder (logs,
// saves, settings). The folders Any Install itself writes to don't count.
func lastUsed(dir string) time.Time {
	var t time.Time
	seen := 0
	base := strings.Count(filepath.Clean(dir), string(filepath.Separator))
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == dir {
			return nil
		}
		depth := strings.Count(p, string(filepath.Separator)) - base
		if depth == 1 && d.IsDir() {
			switch strings.ToLower(d.Name()) {
			case "mods", "mods" + disabledSuffix, "anyinstall-backup":
				return filepath.SkipDir
			}
		}
		if seen++; seen > 20000 {
			return filepath.SkipAll
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(t) {
			t = info.ModTime()
		}
		// Saves/<world>/<save>/<file> is deep enough.
		if d.IsDir() && depth >= 4 {
			return filepath.SkipDir
		}
		return nil
	})
	return t
}

func (g *SevenDays) Locate(env *Env) Location {
	dir, via := steamLocate(env, g.ID(), g.AppID())
	if dir == "" {
		return Location{}
	}
	if via == "custom" && !exists(filepath.Join(dir, "7DaysToDie.exe")) && !exists(filepath.Join(dir, "7DaysToDie.x86_64")) && !isDir(filepath.Join(dir, "7DaysToDie_Data")) {
		return Location{} // not the 7 Days to Die folder
	}
	ud, proton, notes := sevenDaysUserData(env, dir)
	var prefix string
	if proton {
		prefix = protonPrefix(env, dir, g.AppID())
	}
	return Location{
		Found:   true,
		Root:    ud,
		ModsDir: filepath.Join(ud, "Mods"),
		Via:     via,
		Proton:  proton,
		Prefix:  prefix,
		Notes:   notes,
		GameDir: dir,
		Backup:  filepath.Join(ud, "AnyInstall-Backup"),
		Allowed: []string{ud, dir},
	}
}

// ModInfo is the content of a ModInfo.xml that matters to us.
type ModInfo struct {
	Name, DisplayName, Version string
	// Legacy is the layout from before version 1.0 (<xml><ModInfo>...).
	// Today's game refuses it.
	Legacy bool
}

var modInfoName = regexp.MustCompile(`^[0-9A-Za-z_-]+$`)

// note tells why the game does not load a mod with this ModInfo.xml.
func (mi ModInfo) note() (Note, bool) {
	switch {
	case mi.Legacy:
		n := note("warn", "mod_legacy")
		n.Untick = true
		return n, true
	case mi.DisplayName == "" || !modInfoName.MatchString(mi.Name):
		return note("warn", "modinfo_invalid"), true
	}
	return Note{}, false
}

// Windows-1252 for the bytes 0x80 to 0x9f; all others are the same as in
// Unicode.
var modInfoCodePage = []rune("€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ")

// modInfoText converts a ModInfo.xml saved as UTF-16 or in the Windows code page.
func modInfoText(b []byte) []byte {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}), bytes.HasPrefix(b, []byte{'<', 0}):
		order = binary.LittleEndian
	case bytes.HasPrefix(b, []byte{0xfe, 0xff}), bytes.HasPrefix(b, []byte{0, '<'}):
		order = binary.BigEndian
	case utf8.Valid(b):
		return b
	default:
		out := make([]rune, len(b))
		for i, c := range b {
			if out[i] = rune(c); c >= 0x80 && c <= 0x9f {
				out[i] = modInfoCodePage[c-0x80]
			}
		}
		return []byte(string(out))
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = order.Uint16(b[2*i:])
	}
	return []byte(string(utf16.Decode(u)))
}

// ParseModInfo reads both the old (<ModInfo><ModInfo>...) and the new
// (<xml>...) ModInfo.xml layout.
func ParseModInfo(b []byte) ModInfo {
	b = bytes.TrimPrefix(modInfoText(b), []byte("\ufeff"))
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var mi ModInfo
	depth := 0
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		if _, ok := tok.(xml.EndElement); ok {
			depth--
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if depth++; depth == 2 && strings.EqualFold(se.Name.Local, "modinfo") {
			mi.Legacy = true
		}
		var val string
		for _, a := range se.Attr {
			if strings.EqualFold(a.Name.Local, "value") {
				val = strings.TrimSpace(a.Value)
			}
		}
		if val == "" {
			continue
		}
		switch strings.ToLower(se.Name.Local) {
		case "name":
			if mi.Name == "" {
				mi.Name = val
			}
		case "displayname":
			if mi.DisplayName == "" {
				mi.DisplayName = val
			}
		case "version":
			if mi.Version == "" {
				mi.Version = val
			}
		}
	}
	return mi
}

// modRoots returns the folders that contain a marker file, skipping roots
// nested inside another root.
func modRoots(markers []string) []string {
	roots := make([]string, 0, len(markers))
	for _, m := range markers {
		roots = append(roots, dirOf(m))
	}
	sort.Slice(roots, func(i, j int) bool {
		di, dj := strings.Count(roots[i], "/"), strings.Count(roots[j], "/")
		if roots[i] == "" {
			di = -1
		}
		if roots[j] == "" {
			dj = -1
		}
		if di != dj {
			return di < dj
		}
		return roots[i] < roots[j]
	})
	var out []string
	for _, r := range roots {
		nested := false
		for _, o := range out {
			if under(r, o) {
				nested = true
				break
			}
		}
		if !nested {
			out = append(out, r)
		}
	}
	return out
}

func (g *SevenDays) Analyze(src archive.Source, entries []archive.Entry) []Found {
	bases := byBase(entries)
	markers := bases["modinfo.xml"]
	if len(markers) == 0 {
		return nil
	}
	roots := modRoots(markers)
	data, _ := src.ReadFiles(markers, 1<<20)
	// Packs made for a mod launcher bring a whole game copy, including the
	// game's own mods (0_TFP_Harmony). Their mods are made for the game
	// version in the pack, which may not be the one Steam has installed.
	gameCopy := false
	for _, b := range []string{"7daystodie.exe", "7daystodie.x86_64", "assembly-csharp.dll"} {
		gameCopy = gameCopy || len(bases[b]) > 0
	}
	// The version of the game's own mod tells which game a pack is made for.
	harmony := ""
	var out []Found
	for _, root := range roots {
		// The game already has its own mods; a second copy would be
		// loaded twice.
		if name := path.Base(root); strings.HasPrefix(strings.ToLower(name), "0_tfp_") {
			if strings.EqualFold(name, harmonyMod) {
				for _, m := range markers {
					if dirOf(m) == root {
						harmony = ParseModInfo(data[m]).Version
					}
				}
			}
			continue
		}
		var mi ModInfo
		for _, m := range markers {
			if dirOf(m) == root {
				mi = ParseModInfo(data[m])
				break
			}
		}
		folder := path.Base(root)
		if root == "" {
			folder = mi.Name
			if folder == "" {
				folder = fileBase(src.Path())
			}
		}
		folder = SafeFolderName(folder)
		name := mi.DisplayName
		if name == "" {
			name = mi.Name
		}
		if name == "" {
			name = folder
		}
		modID := mi.Name
		if modID == "" {
			modID = folder
		}
		f := Found{Key: root, Kind: "mod", Name: name, ModID: modID, Version: mi.Version, Folder: folder,
			Overhaul: packedOverhaul(entries, root)}
		for _, e := range entries {
			if !e.Dir && under(e.Name, root) && strings.EqualFold(path.Ext(e.Name), ".dll") {
				f.HasCode = true
				break
			}
		}
		if n, bad := mi.note(); bad && mi.Legacy {
			f.Notes = append(f.Notes, n)
		} else if bad {
			f.Parts = append(f.Parts, n.Code) // a hint for Status
		}
		out = append(out, f)
	}
	out = g.separate(g.withoutCopies(src, entries, out))
	if gameCopy {
		for i := range out {
			// This hint says already that the mods may not fit the game.
			out[i].Notes = append([]Note{note("warn", "game_copy")}, out[i].Notes...)
			out[i].Parts = nil
		}
	}
	if harmony != "" {
		for i := range out {
			out[i].Parts = append(out[i].Parts, harmonyPart+harmony)
		}
	}
	return out
}

// harmonyMod is a mod the game brings itself. Every bigger game version has
// another version of it, and packs often contain the one they were made
// with. harmonyPart marks that version among the hints for Status.
const (
	harmonyMod  = "0_TFP_Harmony"
	harmonyPart = "harmony "
)

// otherGame reports whether a pack is made for another version of the game
// than the installed one, as far as that can be told.
func otherGame(loc Location, harmony string) bool {
	b, err := os.ReadFile(filepath.Join(loc.GameDir, "Mods", harmonyMod, "ModInfo.xml"))
	if loc.GameDir == "" || err != nil {
		return false
	}
	have := ParseModInfo(b).Version
	return have != "" && CompareVersions(have, harmony) != 0
}

// withoutCopies drops a mod that is in the download a second time with the
// same files, for example once for the server and once for the players.
func (g *SevenDays) withoutCopies(src archive.Source, entries []archive.Entry, found []Found) []Found {
	ids := map[string]int{}
	for _, f := range found {
		ids[strings.ToLower(f.ModID)]++
	}
	files := make([][]string, len(found)) // names and sizes
	texts := make([][]string, len(found)) // files whose content is compared
	seen := map[string]bool{}
	var read []string
	twice := false
	for i, f := range found {
		id := strings.ToLower(f.ModID)
		if ids[id] < 2 {
			continue
		}
		files[i] = []string{id}
		for _, e := range entries {
			if e.Dir || !under(e.Name, f.Key) {
				continue
			}
			files[i] = append(files[i], strings.TrimPrefix(e.Name, f.Key)+"|"+strconv.FormatInt(e.Size, 10))
			switch strings.ToLower(path.Ext(e.Name)) {
			case ".xml", ".txt", ".json", ".cfg":
				texts[i] = append(texts[i], e.Name)
			}
		}
		sort.Strings(files[i][1:])
		sort.Strings(texts[i])
		read = append(read, texts[i]...)
		list := strings.Join(files[i], "\n")
		twice = twice || seen[list]
		seen[list] = true
	}
	if !twice {
		return found
	}
	// The same names and sizes do not prove much: variants often differ
	// only in a few numbers.
	data, err := src.ReadFiles(read, 4<<20)
	if err != nil {
		return found
	}
	var out []Found
	have := map[string]bool{}
	for i, f := range found {
		if files[i] != nil {
			h := sha256.New()
			io.WriteString(h, strings.Join(files[i], "\n"))
			for _, n := range texts[i] {
				h.Write(data[n])
			}
			sum := string(h.Sum(nil))
			if have[sum] {
				continue
			}
			have[sum] = true
		}
		out = append(out, f)
	}
	return out
}

// optionName is how authors call the folders of a choice.
var optionName = regexp.MustCompile(`(?i)^(option|variant|version|choose|pick)`)

// separate tells the mods of one download apart: the same mod in several
// folders is a choice of variants. So are different mods whose folders have
// the same name below "Option 1" and "Option 2": unpacked by hand, one would
// replace the other. Other mods get different folder names.
func (g *SevenDays) separate(found []Found) []Found {
	byFolder := map[string][]int{}
	for i, f := range found {
		k := strings.ToLower(f.Folder)
		byFolder[k] = append(byFolder[k], i)
	}
	for _, list := range byFolder {
		var keys []string
		ids := map[string]bool{}
		for _, i := range list {
			keys = append(keys, found[i].Key)
			ids[strings.ToLower(found[i].ModID)] = true
		}
		if len(ids) < 2 {
			continue // copies of one mod belong together by its id
		}
		choice, labels := true, variantFolders(keys)
		for _, l := range labels {
			choice = choice && (optionName.MatchString(l) || plainName(l) != "" && plainName(l) == plainName(labels[0]))
		}
		for _, i := range list {
			if choice {
				found[i].Group = "folder/" + found[i].Folder
			}
		}
	}
	folders := map[string]string{} // folder -> mod id
	for i := range found {
		f := &found[i]
		id := strings.ToLower(f.ModID)
		folder := f.Folder
		for n := 2; f.Group == ""; n++ {
			owner, taken := folders[strings.ToLower(f.Folder)]
			if !taken || owner == id {
				break
			}
			// The game loads mods in the order of their folder names, so
			// the name keeps its beginning.
			f.Folder = folder + "-" + strconv.Itoa(n)
		}
		folders[strings.ToLower(f.Folder)] = id
	}
	markVariants(found, func(f Found) string { return f.ModID })
	markVariants(found, func(f Found) string { return f.Group })
	return found
}

// markVariants labels the mods of one download that have the same key.
// They are a choice, so only the first one is ticked.
func markVariants(found []Found, key func(Found) string) {
	same := map[string][]int{}
	for i, f := range found {
		if k := strings.ToLower(key(f)); k != "" {
			same[k] = append(same[k], i)
		}
	}
	for _, list := range same {
		if len(list) < 2 {
			continue
		}
		var keys []string
		for _, i := range list {
			keys = append(keys, found[i].Key)
		}
		for n, label := range variantFolders(keys) {
			f := &found[list[n]]
			f.Variant, f.Unsure = label, f.Unsure || n > 0
		}
	}
}

// variantFolders names variants after the folder that tells them apart:
// "Pack/Option A - Large/MyHud" and "Pack/Option B - Small/MyHud" are
// "Option A - Large" and "Option B - Small".
func variantFolders(keys []string) []string {
	parts := make([][]string, len(keys))
	for i, k := range keys {
		parts[i] = strings.Split(k, "/")
	}
	same := 0
	for {
		equal := true
		for _, p := range parts {
			equal = equal && same < len(p)-1 && p[same] == parts[0][same]
		}
		if !equal {
			break
		}
		same++
	}
	short := make([]string, len(keys))
	long := make([]string, len(keys))
	seen := map[string]bool{}
	for i, p := range parts {
		short[i], long[i] = p[same], strings.Join(p[same:], " / ")
		seen[short[i]] = true
	}
	if len(seen) == len(keys) {
		return short
	}
	return long
}

// modFolders lists the folders where mods may be, with their ID prefix.
func (g *SevenDays) modFolders(loc Location) []struct {
	tag, dir string
	enabled  bool
} {
	type f = struct {
		tag, dir string
		enabled  bool
	}
	out := []f{
		{"u", loc.ModsDir, true},
		{"u", loc.ModsDir + disabledSuffix, false},
	}
	if loc.GameDir != "" {
		gm := filepath.Join(loc.GameDir, "Mods")
		out = append(out, f{"g", gm, true}, f{"g", gm + disabledSuffix, false})
	}
	return out
}

func findModInfo(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if !e.IsDir() && strings.EqualFold(e.Name(), "ModInfo.xml") {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// nestedModInfo looks a few levels deeper for a ModInfo.xml, which is the
// typical "unpacked one folder too deep" mistake.
func nestedModInfo(dir string) bool {
	found := false
	base := strings.Count(dir, string(filepath.Separator))
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		if d.IsDir() && strings.Count(p, string(filepath.Separator))-base > 3 {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), "ModInfo.xml") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func (g *SevenDays) Installed(loc Location, _ *install.Manager) []Installed {
	var out []Installed
	for _, mf := range g.modFolders(loc) {
		ents, err := os.ReadDir(mf.dir)
		if err != nil {
			continue
		}
		// The same mod can be there twice, switched on and switched off.
		id := mf.tag
		if !mf.enabled {
			id += "-off"
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(mf.dir, e.Name())
			it := Installed{
				ID:      id + ":" + e.Name(),
				Kind:    "mod",
				Enabled: mf.enabled,
				Paths:   []string{dir},
				Name:    e.Name(),
				ModID:   e.Name(),
			}
			if mi := findModInfo(dir); mi != "" {
				b, _ := os.ReadFile(mi)
				info := ParseModInfo(b)
				if info.Name != "" {
					it.ModID = info.Name
				}
				if info.DisplayName != "" {
					it.Name = info.DisplayName
				} else if info.Name != "" {
					it.Name = info.Name
				}
				it.Version = info.Version
				it.CanToggle = true
				it.Overhaul = installedOverhaul(dir)
				if n, bad := info.note(); bad {
					it.Notes = append(it.Notes, n)
				}
				if hasDLL(dir) {
					it.Notes = append(it.Notes, note("warn", "needs_eac_off"))
				}
			} else if nestedModInfo(dir) {
				it.Notes = append(it.Notes, note("error", "nested_wrong"))
				it.Kind = "broken"
			} else {
				it.Notes = append(it.Notes, note("warn", "no_modinfo"))
				it.Kind = "broken"
			}
			if strings.HasPrefix(strings.ToLower(e.Name()), "0_tfp_") {
				it.Builtin = true
				it.CanToggle = false
				it.Overhaul = false
				it.Notes = nil
			}
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	// The game loads all of them, and then nothing fits together.
	var on []int
	for i, it := range out {
		if it.Overhaul && it.Enabled {
			on = append(on, i)
		}
	}
	for n, i := range on {
		if len(on) > 1 {
			other := out[on[(n+1)%len(on)]]
			out[i].Notes = append([]Note{note("warn", "two_overhauls", "mod", other.Name)}, out[i].Notes...)
		}
	}
	return out
}

func hasDLL(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(filepath.Ext(p), ".dll") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// match finds the installed mod a download belongs to. If there are two
// copies, the switched on one counts.
func (g *SevenDays) match(inst []Installed, f Found) *Installed {
	var off *Installed
	for i := range inst {
		if inst[i].Kind == "mod" && !inst[i].Builtin && strings.EqualFold(inst[i].ModID, f.ModID) {
			if inst[i].Enabled {
				return &inst[i]
			}
			if off == nil {
				off = &inst[i]
			}
		}
	}
	return off
}

// target returns the folder a download that is not installed yet goes to,
// and the different mod that would be replaced there, if any.
func (g *SevenDays) target(loc Location, inst []Installed, f Found) (string, *Installed) {
	dst := filepath.Join(loc.ModsDir, f.Folder)
	if !exists(dst) {
		return g.freeDir(dst, nil), nil
	}
	for i := range inst {
		if g.sameDir(inst[i].Paths[0], dst) && !g.onlyHolds(inst[i], f.ModID) {
			return dst, &inst[i]
		}
	}
	return dst, nil
}

// onlyHolds reports whether a folder without a ModInfo.xml of its own is
// just a badly unpacked copy of the given mod, or no mod at all.
func (g *SevenDays) onlyHolds(it Installed, modID string) bool {
	if it.Kind != "broken" {
		return false
	}
	src, err := archive.Open(it.Paths[0])
	if err != nil {
		return false
	}
	defer src.Close()
	entries, err := src.Entries()
	if err != nil {
		return false
	}
	for _, f := range g.Analyze(src, entries) {
		if !strings.EqualFold(f.ModID, modID) {
			return false
		}
	}
	return true
}

// sameDir reports whether two paths are the same folder. On Windows the
// names may differ in upper and lower case.
func (*SevenDays) sameDir(a, b string) bool {
	if a == b || !strings.EqualFold(a, b) {
		return a == b
	}
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// otherState is where a mod folder lies after switching the mod on or off.
func (*SevenDays) otherState(dir string) string {
	parent, base := filepath.Split(filepath.Clean(dir))
	parent = filepath.Clean(parent)
	if on, off := strings.CutSuffix(parent, disabledSuffix); off {
		return filepath.Join(on, base)
	}
	return filepath.Join(parent+disabledSuffix, base)
}

// freeDir returns dir or, if that name is in use, the first free name of
// "dir-2", "dir-3" and so on. The name is also free among the mods in the
// other state, or the mod could not be switched on or off later.
func (g *SevenDays) freeDir(dir string, taken map[string]bool) string {
	d := dir
	for n := 2; exists(d) || exists(g.otherState(d)) || taken[strings.ToLower(d)]; n++ {
		d = dir + "-" + strconv.Itoa(n)
	}
	return d
}

func (g *SevenDays) Status(loc Location, inst []Installed, f Found, _ *install.Manager) (string, string, []Note) {
	var notes []Note
	if f.HasCode {
		notes = append(notes, note("warn", "needs_eac_off"))
	}
	for _, code := range f.Parts {
		if v, ok := strings.CutPrefix(code, harmonyPart); !ok {
			notes = append(notes, note("warn", code))
		} else if otherGame(loc, v) {
			notes = append([]Note{note("warn", "pack_other_game")}, notes...)
		}
	}
	it := g.match(inst, f)
	if it == nil {
		if _, other := g.target(loc, inst, f); other != nil {
			n := note("warn", "replaces", "mod", other.Name)
			n.Untick = true
			notes = append(notes, n)
		}
		return StatusNew, "", notes
	}
	if !it.Enabled {
		notes = append(notes, note("info", "installed_disabled"))
	}
	status := versionStatus(it.Version, f.Version)
	if f.Version == "" {
		status = StatusInstalled
	}
	return status, it.Version, append(notes, variantHint(f, status)...)
}

// variantHint asks the user to pick a variant for an update, as nobody
// knows which one is installed.
func variantHint(f Found, status string) []Note {
	if f.Variant == "" || status == StatusInstalled {
		return nil
	}
	n := note("info", "pick_variant")
	n.Untick = true
	return []Note{n}
}

func (g *SevenDays) Plan(loc Location, inst []Installed, f Found) (install.Plan, error) {
	if err := Ready(loc); err != nil {
		return install.Plan{}, err
	}
	if it := g.match(inst, f); it != nil {
		op, inis := g.updateOp(f, it.Paths[0])
		return install.Plan{Ops: []install.Op{op}, KeepIni: inis}, nil
	}
	dst, _ := g.target(loc, inst, f)
	return install.Plan{Ops: []install.Op{{Kind: install.ReplaceDir, Src: f.Key, Dst: dst}}}, nil
}

// updateOp replaces the mod folder dir by a download. What the player has
// changed in the settings of the mod stays: ini files are merged, and a
// JSON file stays if it fits the new version.
func (g *SevenDays) updateOp(f Found, dir string) (op install.Op, inis []string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(filepath.Ext(p), ".ini") {
			inis = append(inis, p)
		}
		return nil
	})
	return install.Op{Kind: install.ReplaceDir, Src: f.Key, Dst: dir, Keep: g.settingsFiles(dir),
		Prefer: []string{"config.json", "settings.json"}}, inis
}

// settingsFiles lists what an update takes over from the installed mod
// folder if the download has no such file: settings and data the mod wrote
// itself. The game reads XML and Localization.txt below Config, where a
// leftover of the old version could break the new one. So XML is only
// taken over from the top of the folder, and text files not at all. The
// game ignores the other types.
func (*SevenDays) settingsFiles(dir string) []string {
	keep := []string{"*.json", "*.cfg", "*.ini", "*.dat"}
	deeper := map[string]bool{}
	var top []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if filepath.Dir(p) != dir {
			deeper[name] = true
		} else if path.Ext(name) == ".xml" && name != "modinfo.xml" {
			top = append(top, name)
		}
		return nil
	})
	for _, name := range top {
		// The pattern would also match a file of this name in Config.
		if !deeper[name] {
			keep = append(keep, strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[").Replace(name))
		}
	}
	return keep
}

// RepairPlan fixes a mod that was unpacked one folder too deep: the inner
// mod folders are moved up into the Mods folder and the wrapper is moved
// to the backup.
func (g *SevenDays) RepairPlan(loc Location, it Installed) (archive.Source, []Found, install.Plan, error) {
	src, err := archive.Open(it.Paths[0])
	if err != nil {
		return nil, nil, install.Plan{}, err
	}
	entries, err := src.Entries()
	if err != nil {
		src.Close()
		return nil, nil, install.Plan{}, err
	}
	found := g.Analyze(src, entries)
	inst := g.Installed(loc, nil)
	parent := filepath.Dir(it.Paths[0])
	// Everything is read from the wrapper folder, so the step that replaces
	// the wrapper itself (Mods/X/X -> Mods/X) has to come last.
	var plan install.Plan
	var last *install.Op
	done := map[string]bool{}  // mod ids
	taken := map[string]bool{} // folders
	for _, f := range found {
		// Only one of several variants can be active.
		id := strings.ToLower(f.ModID)
		if done[id] {
			continue
		}
		done[id] = true
		op := install.Op{Kind: install.ReplaceDir, Src: f.Key, Dst: filepath.Join(parent, f.Folder)}
		if have := g.match(inst, f); have != nil {
			// The mod is also there correctly. That copy stays, with its
			// settings, unless it is certainly older.
			if have.Version == "" || f.Version == "" || CompareVersions(f.Version, have.Version) <= 0 {
				continue
			}
			var inis []string
			op, inis = g.updateOp(f, have.Paths[0])
			plan.KeepIni = append(plan.KeepIni, inis...)
		} else if g.sameDir(op.Dst, it.Paths[0]) {
			op.Dst = it.Paths[0]
			last = &op
			continue
		} else {
			// Never replace another mod without asking.
			op.Dst = g.freeDir(op.Dst, taken)
			taken[strings.ToLower(op.Dst)] = true
		}
		plan.Ops = append(plan.Ops, op)
	}
	if last != nil {
		plan.Ops = append(plan.Ops, *last)
	} else {
		plan.Ops = append(plan.Ops, install.Op{Kind: install.Remove, Dst: it.Paths[0]})
	}
	return src, found, plan, nil
}

func (g *SevenDays) SetEnabled(loc Location, it Installed, on bool) error {
	if it.Enabled == on {
		return nil // a second click on the switch
	}
	return Manager(loc).MoveAll([][2]string{{it.Paths[0], g.otherState(it.Paths[0])}})
}

func (g *SevenDays) CanLaunch(Location) bool { return true }

func (g *SevenDays) Launch(Location) error { return sys.Open("steam://rungameid/251570") }

func (g *SevenDays) Tips(loc Location, installed []Found) []Note {
	var tips []Note
	var code []string
	for _, f := range installed {
		if f.HasCode {
			code = append(code, f.Name)
		}
	}
	switch len(code) {
	case 0:
	case 1:
		tips = append(tips, note("warn", "tip_7dtd_eac", "mod", code[0]))
	default: // an overhaul pack: say it once, not for each of its mods
		tips = append(tips, note("warn", "tip_7dtd_eac_n", "n", strconv.Itoa(len(code))))
	}
	// Mods with code are made and tested on the Windows version of the
	// game. Big ones often crash the native Linux version.
	if len(code) > 0 && runtime.GOOS == "linux" && !loc.Proton {
		tips = append(tips, note("warn", "tip_7dtd_linux_proton"))
	}
	return append(tips, note("info", "tip_7dtd_coop"))
}
