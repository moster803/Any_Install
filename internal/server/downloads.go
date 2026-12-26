package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/moster803/Any_Install/internal/archive"
	"github.com/moster803/Any_Install/internal/games"
)

// Looking into a download can take minutes: to read a small file at the end
// of a solid 7z, everything before it has to be unpacked. So what was found
// is remembered, for all games together and, for slow downloads, also in a
// file for the next start.

// analysis is what one game makes of a download.
type analysis struct {
	found []games.Found
	// prints holds, for every mod, the names and sizes of its files in a
	// short form. Mods with the same print have the same content, see
	// sameContent.
	prints []string
	err    string // error code for the interface
	cause  error  // set when not everything could be read
}

// download is what is remembered about one download. mu is held while the
// download is read, so two scans never unpack the same archive at once.
type download struct {
	mu      sync.Mutex
	stamp   string // changes with the content, see stampOf
	games   map[string]analysis
	sums    map[string]string // game id + key of the mod -> checksum of its small files
	entries []archive.Entry
	small   map[string][]byte // small files of an archive that is slow to read
	smallN  int
	slow    bool // worth writing to the cache file
}

type downloadCache struct {
	mu    sync.Mutex
	m     map[string]*download // by path
	dirty bool                 // a slow download was read since the last save
}

// get returns what is known about a download with this stamp.
func (c *downloadCache) get(p, stamp string) *download {
	fresh := &download{stamp: stamp, games: map[string]analysis{}, sums: map[string]string{}, small: map[string][]byte{}}
	if stamp == "" {
		return fresh // cannot be recognised again
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.m[p]; d != nil && d.stamp == stamp {
		return d
	}
	if c.m == nil {
		c.m = map[string]*download{}
	}
	c.m[p] = fresh
	return fresh
}

// keep forgets all downloads that are gone.
func (c *downloadCache) keep(sources []source) {
	there := map[string]bool{}
	for _, src := range sources {
		there[src.path] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for p := range c.m {
		if !there[p] {
			delete(c.m, p)
		}
	}
}

// maxStampFiles limits how many files of an unpacked folder are looked at.
// Mods are far smaller; bigger folders are games or photo collections.
const maxStampFiles = 20000

// stampOf returns a text that changes whenever a download changes. The date
// of a folder says nothing about the files deeper inside (a pack that is
// still being unpacked), so all of them count. "" means too many files.
func stampOf(p string, info os.FileInfo) string {
	if !info.IsDir() {
		return fmt.Sprintf("%d|%d", info.Size(), info.ModTime().UnixNano())
	}
	h := sha256.New()
	n := 0
	err := filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if n++; n > maxStampFiles {
			return fs.SkipAll
		}
		var size, changed int64
		if info, err := d.Info(); err == nil && !d.IsDir() {
			size, changed = info.Size(), info.ModTime().UnixNano()
		}
		fmt.Fprintf(h, "%s|%d|%d\n", q, size, changed)
		return nil
	})
	if err != nil || n > maxStampFiles {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// slowRead is how long reading a download must take to be worth writing
// to the cache file.
var slowRead = 300 * time.Millisecond

// analyze looks for mods of game g in a download.
func (s *Server) analyze(g games.Game, src source) analysis {
	if src.imported {
		s.importsMu.RLock()
		defer s.importsMu.RUnlock()
	}
	d := s.cache.get(src.path, stampOf(src.path, src.info))
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.games[g.ID()]; ok {
		return a
	}
	start := time.Now()
	a := d.read(g, src)
	// Errors are not remembered: a file may be locked for a moment, or the
	// second part of an archive may still be missing.
	if a.cause == nil {
		d.games[g.ID()] = a
		// Once a download was slow, the results of all games are stored: the
		// next game is only quick because the files are still in memory.
		d.slow = d.slow || time.Since(start) >= slowRead
		if d.slow {
			s.cache.mu.Lock()
			s.cache.dirty = true
			s.cache.mu.Unlock()
		}
	}
	return a
}

// read opens the download and lets the game look at it. A broken archive
// can make the unpacking library panic. That must not end the program.
func (d *download) read(g games.Game, src source) (a analysis) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("analyse %s: %v", src.path, r)
			a = analysis{err: "broken", cause: fmt.Errorf("%w: %v", archive.ErrDamaged, r)}
		}
	}()
	c, err := d.open(src.path)
	if err == nil {
		defer c.Close()
		var entries []archive.Entry
		if entries, err = c.Entries(); err == nil {
			a.found = g.Analyze(c, entries)
			// The games ignore files they cannot read. When an archive is
			// damaged or has a password, the user should know.
			err = c.readErr
			a.prints = prints(c, a.found, entries)
		}
	}
	if err != nil {
		if src.info.IsDir() {
			a.cause = err
			return a // big or unreadable folders are simply not mods
		}
		a = analysis{err: errorCode(err), cause: err}
		if a.err == "failed" {
			a.err = "broken"
		}
	}
	return a
}

// cachedSource reads through what is already known about a download.
type cachedSource struct {
	archive.Source
	d       *download
	readErr error
}

func (d *download) open(p string) (*cachedSource, error) {
	src, err := archive.Open(p)
	if err != nil {
		return nil, err
	}
	return &cachedSource{Source: src, d: d}, nil
}

func (c *cachedSource) Entries() ([]archive.Entry, error) {
	if c.d.entries == nil {
		e, err := c.Source.Entries()
		if err != nil {
			return nil, err
		}
		c.d.entries = e
	}
	return slices.Clone(c.d.entries), nil
}

// Limits for the small files kept in memory, per file and per download.
const (
	maxSmallFile = 1 << 20
	maxSmallAll  = 8 << 20
)

func (c *cachedSource) ReadFiles(names []string, maxSize int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	var missing []string
	for _, n := range names {
		if b, ok := c.d.small[n]; !ok {
			missing = append(missing, n)
		} else if int64(len(b)) <= maxSize {
			out[n] = b
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	got, err := c.Source.ReadFiles(missing, maxSize)
	if err != nil {
		c.readErr = err
		return got, err
	}
	for n, b := range got {
		out[n] = b
		// Other formats can read a single file quickly.
		if k := c.Kind(); (k == "7z" || k == "rar") && len(b) <= maxSmallFile && c.d.smallN+len(b) <= maxSmallAll {
			c.d.small[n] = b
			c.d.smallN += len(b)
		}
	}
	return out, nil
}

// ---------- comparing downloads ----------

// modFile is a file of a mod: its name in the download, its name relative
// to the mod, and its size.
type modFile struct {
	name, rel string
	size      int64
}

// filesBelow returns the files of the mod with the given key. files must
// be sorted by name.
func filesBelow(src archive.Source, files []archive.Entry, key string) []modFile {
	prefix := key + "/"
	if key == "" {
		if prefix = ""; src.Kind() == "dir" {
			// The entries of a folder start with its own name.
			prefix = filepath.Base(src.Path()) + "/"
		}
	}
	first := func(name string) int {
		return sort.Search(len(files), func(i int) bool { return files[i].Name >= name })
	}
	var out []modFile
	for _, f := range files[first(prefix):] {
		rel, ok := strings.CutPrefix(f.Name, prefix)
		if !ok {
			break
		}
		out = append(out, modFile{f.Name, rel, f.Size})
	}
	if i := first(key); len(out) == 0 && i < len(files) && files[i].Name == key {
		out = append(out, modFile{key, "", files[i].Size})
	}
	return out
}

func sortedFiles(entries []archive.Entry) []archive.Entry {
	var files []archive.Entry
	for _, e := range entries {
		if !e.Dir {
			files = append(files, e)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files
}

// prints returns the print of every mod found in a download.
func prints(src archive.Source, found []games.Found, entries []archive.Entry) []string {
	files := sortedFiles(entries)
	out := make([]string, len(found))
	for i, f := range found {
		h := sha256.New()
		below := filesBelow(src, files, f.Key)
		for _, x := range below {
			fmt.Fprintf(h, "%s|%d\n", x.rel, x.size)
		}
		if len(below) == 0 { // the key is no place in the archive
			fmt.Fprintf(h, "%s\n%s\n", src.Path(), f.Key)
		}
		out[i] = hex.EncodeToString(h.Sum(nil))
	}
	return out
}

// Limits for comparing contents.
const (
	maxSumFile  = 1 << 20  // bigger files are compared by size only
	maxSumTotal = 16 << 20 // per mod
	maxSumSolid = 64 << 20 // 7z and rar archives bigger than this (unpacked) are not read once more
)

// sum returns a checksum of a mod's small files, or "" when reading them
// would take too long or fails.
func (s *Server) sum(g games.Game, src source, key string) (sum string) {
	if src.imported {
		s.importsMu.RLock()
		defer s.importsMu.RUnlock()
	}
	d := s.cache.get(src.path, stampOf(src.path, src.info))
	d.mu.Lock()
	defer d.mu.Unlock()
	id := g.ID() + "|" + key
	if v, ok := d.sums[id]; ok {
		return v
	}
	defer func() {
		if r := recover(); r != nil { // see download.read
			sum = ""
		}
	}()
	c, err := d.open(src.path)
	if err != nil {
		return ""
	}
	defer c.Close()
	entries, err := c.Entries()
	if err != nil {
		return ""
	}
	if k := c.Kind(); k == "7z" || k == "rar" {
		var total int64
		for _, e := range entries {
			total += e.Size
		}
		if total > maxSumSolid {
			return ""
		}
	}
	var want []string
	var total int64
	for _, x := range filesBelow(c, sortedFiles(entries), key) {
		if x.size <= maxSumFile && total+x.size <= maxSumTotal {
			want = append(want, x.name)
			total += x.size
		}
	}
	data, err := c.ReadFiles(want, maxSumFile)
	if err != nil {
		return ""
	}
	h := sha256.New()
	for _, n := range want {
		fmt.Fprintf(h, "%d|", len(data[n]))
		h.Write(data[n])
	}
	sum = hex.EncodeToString(h.Sum(nil))
	d.sums[id] = sum
	return sum
}

var copySuffix = regexp.MustCompile(`\s*\(\d+\)$`)

// plainName is the name of a download without extension and without the
// " (1)" browsers add when a file is downloaded again.
func plainName(src source) string {
	b := filepath.Base(src.path)
	if !src.info.IsDir() {
		b = archive.TrimExt(b)
	}
	return strings.ToLower(copySuffix.ReplaceAllString(b, ""))
}

// ---------- the cache file ----------

// storedCache is the content of the cache file. It only holds slow
// downloads, so it stays small, and only counts for the version of the
// program that wrote it, because a new one may recognise more.
type storedCache struct {
	Format    int
	Version   string
	Downloads []storedDownload
}

type storedDownload struct {
	Path, Stamp string
	Games       map[string]storedAnalysis
}

type storedAnalysis struct {
	Found  []games.Found
	Prints []string
}

const (
	storedFormat    = 1
	maxStoredCount  = 500
	maxStoredBytes  = 8 << 20
	storedCacheName = "downloads.cache"
)

func (s *Server) loadCache() {
	p := filepath.Join(s.DataDir, storedCacheName)
	if st, err := os.Stat(p); err != nil || st.Size() > maxStoredBytes || s.Version == "dev" {
		return // "dev" is every build a developer makes
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var c storedCache
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&c); err != nil || c.Format != storedFormat || c.Version != s.Version {
		return
	}
	for _, x := range c.Downloads {
		d := s.cache.get(x.Path, x.Stamp)
		d.slow = true
		for id, a := range x.Games {
			if len(a.Found) == len(a.Prints) {
				d.games[id] = analysis{found: a.Found, prints: a.Prints}
			}
		}
	}
}

// saveCache writes the slow downloads to the cache file. Without the file
// everything works, it only takes longer, so errors are just logged.
func (s *Server) saveCache() {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if !s.cache.dirty || s.Version == "dev" {
		return
	}
	s.cache.dirty = false
	c := storedCache{Format: storedFormat, Version: s.Version}
	for p, d := range s.cache.m {
		if len(c.Downloads) == maxStoredCount {
			break
		}
		// A download another scan is reading right now is saved when that
		// scan is done.
		if !d.mu.TryLock() {
			s.cache.dirty = true
			continue
		}
		if d.slow {
			x := storedDownload{Path: p, Stamp: d.stamp, Games: map[string]storedAnalysis{}}
			for id, a := range d.games {
				x.Games[id] = storedAnalysis{Found: a.found, Prints: a.prints}
			}
			c.Downloads = append(c.Downloads, x)
		}
		d.mu.Unlock()
	}
	var b bytes.Buffer
	err := gob.NewEncoder(&b).Encode(c)
	if err == nil && b.Len() > maxStoredBytes {
		err = errors.New("too big")
	}
	if err == nil {
		err = os.MkdirAll(s.DataDir, 0o755)
	}
	if err == nil {
		p := filepath.Join(s.DataDir, storedCacheName)
		if err = os.WriteFile(p+".new", b.Bytes(), 0o600); err == nil {
			err = os.Rename(p+".new", p)
		}
	}
	if err != nil {
		log.Printf("cache: %v", err)
	}
}
