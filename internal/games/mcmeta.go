package games

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// JarMeta is what a Minecraft mod jar says about itself.
type JarMeta struct {
	Loader  string   // fabric, quilt, forge, neoforge
	ID      string   // mod id
	Name    string   // display name
	Version string   // mod version
	MC      string   // required Minecraft version(s), as written by the mod
	Deps    []string // other required mods
	// Also lists further mod loaders the same jar works with, each with its
	// own requirements. Loader, MC and Deps describe the first one.
	Also []LoaderReq
}

// LoaderReq is what a mod jar needs with one mod loader.
type LoaderReq struct {
	Loader string   `json:"loader"`
	MC     string   `json:"mcVersion,omitempty"`
	Deps   []string `json:"-"`
}

// loaderReqs joins the fields of a mod with its further loaders. It is
// empty for a jar whose loader is unknown.
func loaderReqs(loader, mc string, deps []string, also []LoaderReq) []LoaderReq {
	if loader == "" {
		return nil
	}
	return append([]LoaderReq{{Loader: loader, MC: mc, Deps: deps}}, also...)
}

func (f Found) reqs() []LoaderReq      { return loaderReqs(f.Loader, f.MCVersion, f.Deps, f.Also) }
func (it Installed) reqs() []LoaderReq { return loaderReqs(it.Loader, it.MCVersion, it.deps, it.Also) }

// jarMetaFiles are the files that identify a mod jar.
var jarMetaFiles = []string{
	"fabric.mod.json", "quilt.mod.json",
	"META-INF/neoforge.mods.toml", "META-INF/mods.toml",
	"META-INF/MANIFEST.MF", "mcmod.info",
}

// ParseJarFiles reads the metadata files of a jar. ok is false if the jar
// is not a mod.
func ParseJarFiles(files map[string][]byte) (JarMeta, bool) {
	manifest := string(files["META-INF/MANIFEST.MF"])
	var found []JarMeta
	// Fabric comes before Quilt: a jar with both is meant for Fabric users
	// as well, and Fabric is the loader this program can set up.
	for _, kind := range []struct {
		file  string
		parse func([]byte) (JarMeta, bool)
	}{
		{"fabric.mod.json", parseFabric},
		{"quilt.mod.json", parseQuilt},
		{"META-INF/neoforge.mods.toml", func(b []byte) (JarMeta, bool) { return parseModsToml(b, "neoforge", manifest) }},
		{"META-INF/mods.toml", func(b []byte) (JarMeta, bool) { return parseModsToml(b, "forge", manifest) }},
	} {
		if b, ok := files[kind.file]; ok {
			if m, ok := kind.parse(b); ok {
				found = append(found, m)
			}
		}
	}
	if len(found) == 0 {
		// Forge up to Minecraft 1.12.2. Newer jars may still contain this
		// file, but Forge does not read it there.
		if b, ok := files["mcmod.info"]; ok {
			return parseMcmodInfo(b, manifest)
		}
		return JarMeta{}, false
	}
	m := found[0]
	seen := map[string]bool{m.Loader: true}
	for _, o := range found[1:] {
		if !seen[o.Loader] {
			seen[o.Loader] = true
			m.Also = append(m.Also, LoaderReq{Loader: o.Loader, MC: o.MC, Deps: o.Deps})
		}
	}
	return m, true
}

// ParseJarBytes reads a jar that is stored inside another archive.
func ParseJarBytes(b []byte) (JarMeta, bool) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return JarMeta{}, false
	}
	files := map[string][]byte{}
	want := wanted(jarMetaFiles)
	for _, f := range zr.File {
		if !want[f.Name] || f.UncompressedSize64 > 4<<20 {
			continue
		}
		r, err := f.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(r, 4<<20))
		r.Close()
		files[f.Name] = data
	}
	return ParseJarFiles(files)
}

func wanted(names []string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// lenientJSON removes raw line breaks and tabs inside strings, which some
// fabric.mod.json files contain and which the Fabric loader accepts.
func lenientJSON(b []byte, v any) error {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if err := json.Unmarshal(b, v); err == nil {
		return nil
	}
	var out bytes.Buffer
	in := false
	esc := false
	for _, c := range b {
		switch {
		case esc:
			esc = false
			if c == '\'' { // \' is not JSON, but Fabric's reader accepts it
				out.Truncate(out.Len() - 1)
			}
		case c == '\\' && in:
			esc = true
		case c == '"':
			in = !in
		case in && (c == '\n' || c == '\r' || c == '\t'):
			c = ' '
		}
		out.WriteByte(c)
	}
	return json.Unmarshal(out.Bytes(), v)
}

// stringOrList accepts "x" or ["x", "y"] and joins lists with " || ".
func stringOrList(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return strings.Join(list, " || ")
	}
	return ""
}

func cleanVersion(v string) string {
	if strings.Contains(v, "${") {
		return ""
	}
	return strings.TrimSpace(v)
}

func parseFabric(b []byte) (JarMeta, bool) {
	var j struct {
		ID      string                     `json:"id"`
		Name    string                     `json:"name"`
		Version string                     `json:"version"`
		Depends map[string]json.RawMessage `json:"depends"`
	}
	if lenientJSON(b, &j) != nil || j.ID == "" {
		return JarMeta{}, false
	}
	m := JarMeta{Loader: "fabric", ID: j.ID, Name: j.Name, Version: cleanVersion(j.Version)}
	for k, v := range j.Depends {
		switch k {
		case "minecraft":
			m.MC = stringOrList(v)
		case "java", "fabricloader", "fabric-loader":
		default:
			m.Deps = append(m.Deps, k)
		}
	}
	sort.Strings(m.Deps)
	if m.Name == "" {
		m.Name = m.ID
	}
	return m, true
}

func parseQuilt(b []byte) (JarMeta, bool) {
	var j struct {
		Q struct {
			ID       string `json:"id"`
			Version  string `json:"version"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Depends []json.RawMessage `json:"depends"`
		} `json:"quilt_loader"`
	}
	if lenientJSON(b, &j) != nil || j.Q.ID == "" {
		return JarMeta{}, false
	}
	m := JarMeta{Loader: "quilt", ID: j.Q.ID, Name: j.Q.Metadata.Name, Version: cleanVersion(j.Q.Version)}
	for _, d := range j.Q.Depends {
		var id string
		var versions json.RawMessage
		if json.Unmarshal(d, &id) != nil {
			var obj struct {
				ID       string          `json:"id"`
				Versions json.RawMessage `json:"versions"`
			}
			if json.Unmarshal(d, &obj) != nil {
				continue
			}
			id, versions = obj.ID, obj.Versions
		}
		switch id {
		case "minecraft":
			if len(versions) > 0 {
				m.MC = stringOrList(versions)
			}
		case "java", "quilt_loader", "":
		default:
			m.Deps = append(m.Deps, id)
		}
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	return m, true
}

var tomlModID = regexp.MustCompile(`(?m)^\s*modId\s*=\s*"([^"]+)"`)
var tomlDisplay = regexp.MustCompile(`(?m)^\s*displayName\s*=\s*"([^"]+)"`)

func parseModsToml(b []byte, loader, manifest string) (JarMeta, bool) {
	var t struct {
		Mods []struct {
			ModID       string `toml:"modId"`
			Version     string `toml:"version"`
			DisplayName string `toml:"displayName"`
		} `toml:"mods"`
		Dependencies map[string][]struct {
			ModID        string `toml:"modId"`
			VersionRange string `toml:"versionRange"`
		} `toml:"dependencies"`
	}
	m := JarMeta{Loader: loader}
	if _, err := toml.Decode(string(b), &t); err == nil && len(t.Mods) > 0 {
		mod := t.Mods[0]
		m.ID, m.Name, m.Version = mod.ModID, mod.DisplayName, cleanVersion(mod.Version)
		for _, d := range t.Dependencies[mod.ModID] {
			switch d.ModID {
			case "minecraft":
				m.MC = d.VersionRange
			case "neoforge":
				m.Loader = "neoforge"
			case "forge", "java":
			default:
				m.Deps = append(m.Deps, d.ModID)
			}
		}
	} else {
		// Some files are not valid TOML; the id is still enough.
		if x := tomlModID.FindStringSubmatch(string(b)); x != nil {
			m.ID = x[1]
		}
		if x := tomlDisplay.FindStringSubmatch(string(b)); x != nil {
			m.Name = x[1]
		}
	}
	if m.ID == "" {
		return JarMeta{}, false
	}
	if m.Version == "" {
		m.Version = manifestVersion(manifest)
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	return m, true
}

func manifestVersion(manifest string) string {
	version := ""
	for _, line := range strings.Split(manifest, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Implementation-Version:"); ok {
			version = strings.TrimSpace(v)
		}
	}
	return version
}

type mcmodEntry struct {
	ModID     string `json:"modid"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	MCVersion string `json:"mcversion"`
}

var mcmodField = regexp.MustCompile(`"(modid|name|version|mcversion)"\s*:\s*"([^"]*)"`)

// parseMcmodInfo reads the mcmod.info of old Forge mods: a list of mods,
// or an object with the list in "modList". Forge never needed a correct
// file, so many are broken JSON or hold unfilled placeholders.
func parseMcmodInfo(b []byte, manifest string) (JarMeta, bool) {
	var list []mcmodEntry
	if lenientJSON(b, &list) != nil {
		var j struct {
			List []mcmodEntry `json:"modList"`
		}
		_ = lenientJSON(b, &j)
		list = j.List
	}
	var e mcmodEntry
	if len(list) > 0 {
		e = list[0]
	} else {
		// The first value of each field belongs to the first mod.
		for _, x := range mcmodField.FindAllSubmatch(b, -1) {
			for name, dst := range map[string]*string{"modid": &e.ModID, "name": &e.Name, "version": &e.Version, "mcversion": &e.MCVersion} {
				if string(x[1]) == name && *dst == "" {
					*dst = string(x[2])
				}
			}
		}
	}
	id := cleanVersion(e.ModID)
	// "examplemod" is left over from the template: different mods carry it,
	// so it must not decide which jar an update replaces.
	if id == "" || strings.EqualFold(id, "examplemod") {
		return JarMeta{}, false
	}
	m := JarMeta{Loader: "forge", ID: id, Name: cleanVersion(e.Name), Version: cleanVersion(e.Version)}
	// The Minecraft version is only a remark here. Mods for 1.12 run on
	// 1.12.2, so a version with two numbers means the whole series.
	switch v := cleanVersion(e.MCVersion); {
	case mcSeries.MatchString(v):
		m.MC = v + ".x"
	case mcRelease.MatchString(v):
		m.MC = v
	}
	if m.Version == "" {
		m.Version = manifestVersion(manifest)
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	return m, true
}

var (
	mcSeries  = regexp.MustCompile(`^1\.\d+$`)
	mcRelease = regexp.MustCompile(`^1\.\d+\.\d+$`)
)

// MatchMC reports whether a Minecraft version satisfies a requirement.
// known is false if the requirement could not be understood (then the mod
// is assumed to fit).
func MatchMC(req, version string) (ok, known bool) {
	req = strings.TrimSpace(req)
	if req == "" || req == "*" {
		return true, false
	}
	if strings.HasPrefix(req, "[") || strings.HasPrefix(req, "(") {
		return matchMaven(req, version)
	}
	for _, alt := range strings.Split(req, "||") {
		fields := strings.Fields(alt)
		if len(fields) == 0 {
			continue
		}
		all := true
		for _, f := range fields {
			if !matchPredicate(f, version) {
				all = false
				break
			}
		}
		if all {
			return true, true
		}
	}
	return false, true
}

func matchPredicate(p, v string) bool {
	switch {
	case p == "*":
		return true
	case strings.HasPrefix(p, ">="):
		return CompareVersions(v, p[2:]) >= 0
	case strings.HasPrefix(p, "<="):
		return CompareVersions(v, p[2:]) <= 0
	case strings.HasPrefix(p, ">"):
		return CompareVersions(v, p[1:]) > 0
	case strings.HasPrefix(p, "<"):
		return CompareVersions(v, p[1:]) < 0
	case strings.HasPrefix(p, "="):
		return CompareVersions(v, p[1:]) == 0
	case strings.HasPrefix(p, "~"):
		base := p[1:]
		return CompareVersions(v, base) >= 0 && CompareVersions(v, bump(base, 1)) < 0
	case strings.HasPrefix(p, "^"):
		base := p[1:]
		return CompareVersions(v, base) >= 0 && CompareVersions(v, bump(base, 0)) < 0
	case strings.HasSuffix(p, ".x") || strings.HasSuffix(p, ".*") || strings.HasSuffix(p, ".X"):
		prefix := p[:len(p)-2]
		return v == prefix || strings.HasPrefix(v, prefix+".")
	}
	return CompareVersions(v, p) == 0
}

// bump increases the version part at index i and drops the rest:
// bump("1.21.1", 1) = "1.22".
func bump(v string, i int) string {
	parts := strings.Split(v, ".")
	for len(parts) <= i {
		parts = append(parts, "0")
	}
	n := 0
	for _, c := range parts[i] {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	parts = parts[:i+1]
	parts[i] = itoa(n + 1)
	return strings.Join(parts, ".")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// matchMaven handles Forge style ranges like "[1.20.1,1.21)".
func matchMaven(req, v string) (bool, bool) {
	known := false
	rest := req
	for {
		start := strings.IndexAny(rest, "[(")
		if start < 0 {
			break
		}
		end := strings.IndexAny(rest[start:], "])")
		if end < 0 {
			break
		}
		end += start
		known = true
		lowIncl := rest[start] == '['
		highIncl := rest[end] == ']'
		body := rest[start+1 : end]
		rest = rest[end+1:]
		lo, hi, hasComma := strings.Cut(body, ",")
		lo, hi = strings.TrimSpace(lo), strings.TrimSpace(hi)
		if !hasComma {
			if CompareVersions(v, lo) == 0 {
				return true, true
			}
			continue
		}
		ok := true
		if lo != "" {
			c := CompareVersions(v, lo)
			ok = c > 0 || (c == 0 && lowIncl)
		}
		if ok && hi != "" {
			c := CompareVersions(v, hi)
			ok = c < 0 || (c == 0 && highIncl)
		}
		if ok {
			return true, true
		}
	}
	return false, known
}

// DescribeMC turns a requirement into a short text for the user, for
// example ">=26.4-" becomes "26.4+", "~1.21.1" "1.21.1 – 1.21.x" and
// "[1.20.1,1.21)" "1.20.1 – 1.20.x". Alternatives are joined with commas.
func DescribeMC(req string) string {
	req = strings.TrimSpace(req)
	var texts []string
	add := func(s string) {
		if s != "" && !slices.Contains(texts, s) {
			texts = append(texts, s)
		}
	}
	if strings.HasPrefix(req, "[") || strings.HasPrefix(req, "(") {
		ranges := mavenRange.FindAllStringSubmatch(req, -1)
		if len(ranges) == 0 {
			return req
		}
		for _, r := range ranges {
			lo, hi, comma := strings.Cut(r[2], ",")
			if !comma {
				hi = lo
			}
			add(describeRange(lo, r[1] == "[", hi, r[3] == "]"))
		}
	} else {
		for _, alt := range strings.Split(req, "||") {
			add(describeAlternative(strings.TrimSpace(alt)))
		}
	}
	return strings.Join(texts, ", ")
}

var mavenRange = regexp.MustCompile(`([\[(])([^\[\]()]*)([\])])`)

// describeAlternative describes predicates that all have to be true, like
// ">=1.21 <1.21.5".
func describeAlternative(alt string) string {
	fields := strings.Fields(alt)
	var lo, hi string
	loIncl, hiIncl := true, true
	for _, p := range fields {
		switch {
		case p == "*":
		case strings.HasPrefix(p, ">="):
			lo, loIncl = p[2:], true
		case strings.HasPrefix(p, "<="):
			hi, hiIncl = p[2:], true
		case strings.HasPrefix(p, ">"):
			lo, loIncl = p[1:], false
		case strings.HasPrefix(p, "<"):
			hi, hiIncl = p[1:], false
		case strings.HasPrefix(p, "~"):
			lo, hi, loIncl, hiIncl = p[1:], bump(p[1:], 1), true, false
		case strings.HasPrefix(p, "^"):
			lo, hi, loIncl, hiIncl = p[1:], bump(p[1:], 0), true, false
		case len(fields) > 1:
			return alt // an unusual mix, better shown as it is
		case strings.HasSuffix(p, ".*") || strings.HasSuffix(p, ".X"):
			return p[:len(p)-1] + "x"
		default:
			lo = strings.TrimPrefix(p, "=")
			hi = lo
		}
	}
	return describeRange(lo, loIncl, hi, hiIncl)
}

func describeRange(lo string, loIncl bool, hi string, hiIncl bool) string {
	// "1.21-" is Fabric's way to include the test versions of 1.21.
	lo = strings.TrimSuffix(strings.TrimSpace(lo), "-")
	hi = strings.TrimSuffix(strings.TrimSpace(hi), "-")
	last := hi // the last version that fits, if it is known
	if !hiIncl {
		last = versionBefore(hi)
	}
	from, open := lo, lo+"+"
	if !loIncl {
		from, open = "> "+lo, "> "+lo
	}
	switch {
	case lo == "" && hi == "":
		return ""
	case lo == "" && last == "":
		return "< " + hi
	case lo == "":
		return "≤ " + last
	case hi == "":
		return open
	case last == "":
		return open + " (< " + hi + ")"
	case last == lo || last == lo+".x":
		return last
	}
	return from + " – " + last
}

// versionBefore returns the last release before a version: "1.21.4" for
// "1.21.5" and "1.21.x" for "1.22". It is "" if that is not known.
func versionBefore(v string) string {
	parts := strings.Split(v, ".")
	if len(parts) == 3 && parts[2] == "0" {
		parts = parts[:2]
	}
	last := len(parts) - 1
	n, err := strconv.Atoi(parts[last])
	if err != nil || n < 1 || last > 2 {
		return ""
	}
	head := strings.Join(parts[:last], ".")
	switch {
	case last == 0:
		return strconv.Itoa(n-1) + ".x"
	case last == 1 && n == 1:
		return "" // before 26.1 came the last 1.21.x
	case last == 1:
		return head + "." + strconv.Itoa(n-1) + ".x"
	case n == 1:
		return head
	}
	return head + "." + strconv.Itoa(n-1)
}
