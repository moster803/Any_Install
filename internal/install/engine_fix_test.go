package install

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Errors as the system reports them.
var (
	errInUse      = errno(32, syscall.EBUSY)
	errCrossDrive = errno(17, syscall.EXDEV)
)

func errno(windows, other syscall.Errno) error {
	if runtime.GOOS == "windows" {
		return windows
	}
	return other
}

func gameManager(t *testing.T) (*Manager, string) {
	t.Helper()
	game := filepath.Join(t.TempDir(), "game")
	return &Manager{Root: filepath.Join(game, "AnyInstall-Backup"), Allowed: []string{game}, Keep: 10}, game
}

// change runs one transaction with the given files as the download.
func change(t *testing.T, m *Manager, name string, files map[string]string, ops ...Op) {
	t.Helper()
	tx, err := m.Begin("game", "install")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Apply(zipSource(t, files), Plan{Ops: ops}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit([]string{name}); err != nil {
		t.Fatal(err)
	}
}

func undo(t *testing.T, m *Manager) *Record {
	t.Helper()
	r, err := m.UndoLast()
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	return r
}

func want(t *testing.T, p, content string) {
	t.Helper()
	if got := read(p); got != content {
		t.Errorf("%s = %q, want %q", p, got, content)
	}
}

// leftovers returns everything in the backup folder except the history.
func leftovers(t *testing.T, m *Manager) []string {
	t.Helper()
	known := map[string]bool{}
	for _, r := range m.History() {
		known[r.ID] = true
	}
	var out []string
	ents, _ := os.ReadDir(m.Root)
	for _, e := range ents {
		if !known[e.Name()] {
			out = append(out, e.Name())
		}
	}
	return out
}

// failRename makes renaming fail for the paths that match, until the test
// calls the returned function.
func failRename(t *testing.T, err error, match func(src, dst string) bool) (unlock func()) {
	unlock = func() { osRename = os.Rename }
	osRename = func(src, dst string) error {
		if match(src, dst) {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
		}
		return os.Rename(src, dst)
	}
	t.Cleanup(unlock)
	return unlock
}

// Finding 1: the second "undo" after a partly failed one deleted what the
// first had already restored.
func TestUndoCanBeRepeated(t *testing.T) {
	m, game := gameManager(t)
	a, b := filepath.Join(game, "Mods", "A"), filepath.Join(game, "Mods", "B")
	write(filepath.Join(a, "f"), "A old")
	write(filepath.Join(b, "f"), "B old")
	change(t, m, "A+B", map[string]string{"A/f": "A new", "B/f": "B new"},
		Op{Kind: ReplaceDir, Src: "A", Dst: a}, Op{Kind: ReplaceDir, Src: "B", Dst: b})

	unlock := failRename(t, errors.New("locked"), func(src, _ string) bool { return src == a })
	if _, err := m.UndoLast(); err == nil {
		t.Fatal("undo should fail while A is in use")
	}
	want(t, filepath.Join(a, "f"), "A new")
	want(t, filepath.Join(b, "f"), "B old")
	if len(m.History()) != 1 {
		t.Fatal("the change must stay in the history")
	}
	// Still locked: nothing may get worse.
	if _, err := m.UndoLast(); err == nil {
		t.Fatal("undo should fail again")
	}
	want(t, filepath.Join(b, "f"), "B old")
	unlock()
	undo(t, m)
	want(t, filepath.Join(a, "f"), "A old")
	want(t, filepath.Join(b, "f"), "B old")
	if _, err := m.UndoLast(); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("history not empty: %v", err)
	}
}

// Records of old versions do not know which steps are already undone.
func TestUndoSkipsMissingBackup(t *testing.T) {
	m, game := gameManager(t)
	jar := filepath.Join(game, "mods", "sodium-0.5.jar")
	write(jar, "restored earlier")
	entry, _ := json.Marshal(jar)
	write(filepath.Join(m.Root, "20250101-120000-abcdef", "record.json"),
		`{"id":"20250101-120000-abcdef","game":"minecraft","action":"install","mods":["Sodium"],"entries":[{"dst":`+string(entry)+`,"backup":"files/1-sodium-0.5.jar"}]}`)
	if r := undo(t, m); r.Mods[0] != "Sodium" {
		t.Errorf("record = %+v", r)
	}
	want(t, jar, "restored earlier")
}

// Two steps at the same place have to be undone in the right order, also
// when the later one fails at first.
func TestUndoSamePlaceTwice(t *testing.T) {
	m, game := gameManager(t)
	f := filepath.Join(game, "list.json")
	write(f, "0")
	tx, _ := m.Begin("game", "install")
	for _, v := range []string{"1", "2"} {
		if err := tx.WriteFile(f, []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	unlock := failRename(t, errors.New("locked"), func(src, dst string) bool {
		return dst == f && strings.Contains(src, "files")
	})
	if _, err := m.UndoLast(); err == nil {
		t.Fatal("undo should fail")
	}
	want(t, f, "2")
	unlock()
	undo(t, m)
	want(t, f, "0")
}

// twoDrives lets everything below dir count as another drive.
func twoDrives(t *testing.T, dir string) {
	failRename(t, errCrossDrive, func(src, dst string) bool {
		_, a := inside(src, dir)
		_, b := inside(dst, dir)
		return a != b
	})
}

func TestMoveBetweenDrives(t *testing.T) {
	m, game := gameManager(t)
	other := filepath.Join(t.TempDir(), "D")
	m.Allowed = append(m.Allowed, other)
	hud := filepath.Join(other, "Mods", "HUD")
	write(filepath.Join(hud, "ModInfo.xml"), "old")
	write(filepath.Join(hud, "Config", "my.xml"), "settings")
	write(filepath.Join(hud, "desktop.ini"), "hidden")
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	os.Chtimes(filepath.Join(hud, "ModInfo.xml"), old, old)
	links := runtime.GOOS != "windows"
	if links {
		os.Symlink(filepath.Join(game, "shared"), filepath.Join(hud, "Resources"))
	}
	twoDrives(t, other)

	change(t, m, "HUD", map[string]string{"HUD/ModInfo.xml": "new"}, Op{Kind: ReplaceDir, Src: "HUD", Dst: hud})
	want(t, filepath.Join(hud, "ModInfo.xml"), "new")
	want(t, filepath.Join(hud, "Config", "my.xml"), "<missing>")
	if r := undo(t, m); r.SavedTo != "" {
		t.Errorf("nothing was changed, but saved to %s", r.SavedTo)
	}
	want(t, filepath.Join(hud, "ModInfo.xml"), "old")
	want(t, filepath.Join(hud, "Config", "my.xml"), "settings")
	want(t, filepath.Join(hud, "desktop.ini"), "hidden")
	if st, err := os.Stat(filepath.Join(hud, "ModInfo.xml")); err != nil || !st.ModTime().Equal(old) {
		t.Errorf("time of the file changed: %v %v", st.ModTime(), err)
	}
	if _, err := os.Readlink(filepath.Join(hud, "Resources")); links && err != nil {
		t.Errorf("link lost: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(hud)); len(ents) != 1 {
		t.Errorf("left over in Mods: %v", ents)
	}
}

// Finding 2: a file that is in use left half of the old mod, and the
// rollback deleted the only complete copy.
func TestLockedModStaysComplete(t *testing.T) {
	for _, kind := range []string{"rename", "delete"} {
		t.Run(kind, func(t *testing.T) {
			m, game := gameManager(t)
			other := filepath.Join(t.TempDir(), "D")
			m.Allowed = append(m.Allowed, other)
			hud := filepath.Join(other, "Mods", "HUD")
			files := []string{"ModInfo.xml", filepath.Join("Config", "a.xml"), filepath.Join("Config", "b.xml")}
			for _, f := range files {
				write(filepath.Join(hud, f), "my "+f)
			}
			twoDrives(t, other)
			if kind == "rename" {
				drives := osRename
				osRename = func(src, dst string) error {
					if src == hud && strings.HasSuffix(dst, oldSuffix) {
						return errors.New("in use")
					}
					return drives(src, dst)
				}
			} else {
				osRemoveAll = func(p string) error {
					os.RemoveAll(filepath.Join(p, "Config")) // gets this far
					return errors.New("in use")
				}
				t.Cleanup(func() { osRemoveAll = os.RemoveAll })
			}
			tx, _ := m.Begin("7dtd", "install")
			err := tx.Apply(zipSource(t, map[string]string{"HUD/ModInfo.xml": "new"}), Plan{Ops: []Op{{Kind: ReplaceDir, Src: "HUD", Dst: hud}}})
			if err == nil {
				t.Fatal("no error although the mod is in use")
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				want(t, filepath.Join(hud, f), "my "+f)
			}
			if ents, _ := os.ReadDir(filepath.Dir(hud)); len(ents) != 1 {
				t.Errorf("left over in Mods: %v", ents)
			}
			if l := leftovers(t, m); len(l) != 0 || len(m.History()) != 0 {
				t.Errorf("left over: %v", l)
			}
			_ = game
		})
	}
}

// Finding 3: a rollback that failed deleted the backup.
func TestFailedRollbackCanBeFinished(t *testing.T) {
	m, game := gameManager(t)
	a, b := filepath.Join(game, "Mods", "A"), filepath.Join(game, "Mods", "B")
	write(filepath.Join(a, "a.dll"), "A old")
	write(filepath.Join(a, "settings.txt"), "mine")
	write(filepath.Join(b, "b.dll"), "B old")
	src := zipSource(t, map[string]string{"A/a.dll": "A new", "B/b.dll": "B new"})
	tx, _ := m.Begin("7dtd", "install")
	if err := tx.Apply(src, Plan{Ops: []Op{{Kind: ReplaceDir, Src: "A", Dst: a}, {Kind: ReplaceDir, Src: "B", Dst: b}}}); err != nil {
		t.Fatal(err)
	}
	unlock := failRename(t, errors.New("virus scanner"), func(src, _ string) bool { return src == a })
	if err := tx.Rollback(); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("rollback = %v, want ErrIncomplete", err)
	}
	want(t, filepath.Join(b, "b.dll"), "B old")
	h := m.History()
	if len(h) != 1 || !h[0].Unfinished || len(h[0].Mods) != 2 {
		t.Fatalf("history = %+v", h)
	}
	unlock()
	undo(t, m)
	want(t, filepath.Join(a, "a.dll"), "A old")
	want(t, filepath.Join(a, "settings.txt"), "mine")
	want(t, filepath.Join(b, "b.dll"), "B old")
	if len(m.History()) != 0 {
		t.Error("history not empty")
	}
}

// Finding 15: if the record could not be written, the new version stayed
// and the old one was out of reach.
func TestFailedCommitRollsBack(t *testing.T) {
	m, game := gameManager(t)
	hud := filepath.Join(game, "Mods", "HUD")
	write(filepath.Join(hud, "ModInfo.xml"), "old")
	tx, _ := m.Begin("7dtd", "install")
	if err := tx.Apply(zipSource(t, map[string]string{"HUD/ModInfo.xml": "new"}), Plan{Ops: []Op{{Kind: ReplaceDir, Src: "HUD", Dst: hud}}}); err != nil {
		t.Fatal(err)
	}
	unlock := failRename(t, errors.New("drive full"), func(_, dst string) bool { return filepath.Base(dst) == recordFile })
	err := tx.Commit([]string{"HUD"})
	if err == nil || errors.Is(err, ErrIncomplete) {
		t.Fatalf("commit = %v", err)
	}
	unlock()
	if err := tx.Rollback(); err != nil {
		t.Errorf("rollback after a failed commit: %v", err)
	}
	want(t, filepath.Join(hud, "ModInfo.xml"), "old")
	if l := leftovers(t, m); len(l) != 0 || len(m.History()) != 0 {
		t.Errorf("left over: %v", l)
	}
}

// TestHelperInstall is not a test: TestRecover starts it as a second
// program that is killed in the middle of an install.
func TestHelperInstall(t *testing.T) {
	game := os.Getenv("ANYINSTALL_TEST_GAME")
	if game == "" {
		t.Skip("only used by TestRecover")
	}
	m := &Manager{Root: filepath.Join(game, "AnyInstall-Backup"), Allowed: []string{game}, Keep: 10}
	tx, err := m.Begin("7dtd", "install")
	if err != nil {
		t.Fatal(err)
	}
	src := zipSource(t, map[string]string{"A/f": "A new", "B/f": "B new"})
	if err := tx.Apply(src, Plan{Ops: []Op{
		{Kind: ReplaceDir, Src: "A", Dst: filepath.Join(game, "Mods", "A")},
		{Kind: ReplaceDir, Src: "B", Dst: filepath.Join(game, "New", "B")},
	}}); err != nil {
		t.Fatal(err)
	}
	st, _ := tx.stage()
	write(st, "half unpacked")
	fmt.Println("ready")
	time.Sleep(time.Minute)
}

// Findings 4 and 114, engine side: a program that is killed in the middle
// of an install.
func TestRecover(t *testing.T) {
	m, game := gameManager(t)
	a := filepath.Join(game, "Mods", "A", "f")
	write(a, "A old")
	change(t, m, "X", map[string]string{"X/f": "x"}, Op{Kind: ReplaceDir, Src: "X", Dst: filepath.Join(game, "Mods", "X")})

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperInstall$")
	tmp := t.TempDir() // the killed program cannot clean up after itself
	cmd.Env = append(os.Environ(), "ANYINSTALL_TEST_GAME="+game, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for sc := bufio.NewScanner(out); sc.Scan(); {
		if strings.Contains(sc.Text(), "ready") {
			break
		}
	}
	want(t, a, "A new")
	// Still running: hands off.
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	want(t, a, "A new")
	if h := m.History(); len(h) != 1 || h[0].Mods[0] != "X" {
		t.Fatalf("a running change is in the history: %+v", h)
	}
	if len(leftovers(t, m)) != 2 {
		t.Fatalf("files of the running change are gone: %v", leftovers(t, m))
	}

	cmd.Process.Kill()
	cmd.Wait()
	for i := 0; i < 50 && len(m.History()) < 2; i++ {
		time.Sleep(50 * time.Millisecond) // until Windows has released the lock
	}
	if h := m.History(); len(h) != 2 || !h[0].Unfinished {
		t.Fatalf("history after the kill: %+v", h)
	}
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	want(t, a, "A old")
	if exists(filepath.Join(game, "New")) {
		t.Error("the unfinished change left files behind")
	}
	if h := m.History(); len(h) != 1 || h[0].Mods[0] != "X" {
		t.Fatalf("history after Recover: %+v", h)
	}
	for _, l := range leftovers(t, m) {
		if l != binFolder {
			t.Errorf("left over: %s", l)
		}
	}
}

// Also in the same program: "Meine Mods" is loaded while an install runs.
func TestRecoverLeavesRunningChangeAlone(t *testing.T) {
	m, game := gameManager(t)
	tx, _ := m.Begin("game", "install")
	f := filepath.Join(game, "f")
	if err := tx.WriteFile(f, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	want(t, f, "new")
	if err := tx.WriteFile(f, []byte("newer")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit([]string{"f"}); err != nil {
		t.Fatal(err)
	}
	want(t, f, "newer")
}

// Program ended while a mod was being copied to another drive.
func TestRecoverHalfCopied(t *testing.T) {
	m, game := gameManager(t)
	hud := filepath.Join(game, "Mods", "HUD")
	write(filepath.Join(hud, "f"), "old")
	tx, _ := m.Begin("7dtd", "install")
	if err := tx.backup(hud); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(hud+oldSuffix, "f"), "rest of the old one")
	write(filepath.Join(hud+partSuffix, "f"), "half of the new one")
	tx.closeJournal() // what the system does when the program ends
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	want(t, filepath.Join(hud, "f"), "old")
	if ents, _ := os.ReadDir(filepath.Dir(hud)); len(ents) != 1 {
		t.Errorf("left over in Mods: %v", ents)
	}
}

// A locked file must not make Recover undo changes from the wrong end.
func TestRecoverOnlyTheNewest(t *testing.T) {
	m, game := gameManager(t)
	hud := filepath.Join(game, "Mods", "HUD")
	write(filepath.Join(hud, "f"), "1")
	tx, _ := m.Begin("7dtd", "install")
	src := zipSource(t, map[string]string{"HUD/f": "2"})
	if err := tx.Apply(src, Plan{Ops: []Op{{Kind: ReplaceDir, Src: "HUD", Dst: hud}}}); err != nil {
		t.Fatal(err)
	}
	tx.closeJournal()
	change(t, m, "HUD", map[string]string{"HUD/f": "3"}, Op{Kind: ReplaceDir, Src: "HUD", Dst: hud})
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	want(t, filepath.Join(hud, "f"), "3")
	undo(t, m)
	want(t, filepath.Join(hud, "f"), "2")
	undo(t, m)
	want(t, filepath.Join(hud, "f"), "1")
}

// Finding 13: what the player changed or added is moved to the bin.
func TestUndoKeepsPlayersChanges(t *testing.T) {
	m, game := gameManager(t)
	hud := filepath.Join(game, "Mods", "HUD")
	op := Op{Kind: ReplaceDir, Src: "HUD", Dst: hud}
	write(filepath.Join(hud, "f"), "1")

	change(t, m, "HUD", map[string]string{"HUD/f": "2", "HUD/config.xml": "default"}, op)
	write(filepath.Join(hud, "config.xml"), "my settings")
	r := undo(t, m)
	want(t, filepath.Join(hud, "f"), "1")
	want(t, filepath.Join(hud, "config.xml"), "<missing>")
	want(t, filepath.Join(r.SavedTo, "HUD", "config.xml"), "my settings")

	// Removed in the program, then installed by hand.
	change(t, m, "HUD", nil, Op{Kind: Remove, Dst: hud})
	write(filepath.Join(hud, "f"), "3 by hand")
	r = undo(t, m)
	want(t, filepath.Join(hud, "f"), "1")
	want(t, filepath.Join(r.SavedTo, "HUD", "f"), "3 by hand")

	// Nothing changed: nothing to keep.
	change(t, m, "HUD", map[string]string{"HUD/f": "2"}, op)
	if r = undo(t, m); r.SavedTo != "" {
		t.Errorf("SavedTo = %s", r.SavedTo)
	}

	for i := 0; i < keepBins+2; i++ {
		change(t, m, "HUD", map[string]string{"HUD/f": "2"}, op)
		write(filepath.Join(hud, "f"), fmt.Sprintf("changed %d", i))
		r = undo(t, m)
		want(t, filepath.Join(r.SavedTo, "HUD", "f"), fmt.Sprintf("changed %d", i))
	}
	if ents, _ := os.ReadDir(filepath.Join(m.Root, binFolder)); len(ents) != keepBins {
		t.Errorf("%d folders in the bin, want %d", len(ents), keepBins)
	}
}

// Findings 18 and 108: the order does not depend on the clock.
func TestUndoOrder(t *testing.T) {
	m, game := gameManager(t)
	f := filepath.Join(game, "Mods", "HUD", "v")
	write(f, "0")
	// A record of an old version, with a clock that was far ahead.
	id := "20991231-235959-ffffff"
	write(filepath.Join(m.Root, id, "files", "1-old.txt"), "old backup")
	entry, _ := json.Marshal(filepath.Join(game, "old.txt"))
	write(filepath.Join(m.Root, id, "record.json"), `{"id":"`+id+`","mods":["old"],"entries":[{"dst":`+string(entry)+`,"backup":"files/1-old.txt"}]}`)
	const n = 9
	for i := 1; i <= n; i++ {
		change(t, m, "HUD", map[string]string{"HUD/v": fmt.Sprint(i)}, Op{Kind: ReplaceDir, Src: "HUD", Dst: filepath.Dir(f)})
	}
	for i := n - 1; i >= 0; i-- {
		undo(t, m)
		want(t, f, fmt.Sprint(i))
	}
	if r := undo(t, m); r.Mods[0] != "old" {
		t.Errorf("last one is %v", r.Mods)
	}
	want(t, filepath.Join(game, "old.txt"), "old backup")
}

// Findings 12 and 107: mods that were switched off after the change.
func TestUndoAfterSwitching(t *testing.T) {
	m, game := gameManager(t)
	on, off := filepath.Join(game, "Mods", "HUD"), filepath.Join(game, "Mods_disabled", "HUD")
	other, otherOff := filepath.Join(game, "Mods", "Map"), filepath.Join(game, "Mods_disabled", "Map")
	sw := func(from, to string) {
		t.Helper()
		if err := m.MoveAll([][2]string{{from, to}}); err != nil {
			t.Fatal(err)
		}
	}
	update := func(dst, v string) {
		t.Helper()
		change(t, m, "HUD", map[string]string{"HUD/f": v}, Op{Kind: ReplaceDir, Src: "HUD", Dst: dst})
	}
	state := func(step, wantOn, wantOff string) {
		t.Helper()
		if a, b := read(filepath.Join(on, "f")), read(filepath.Join(off, "f")); a != wantOn || b != wantOff {
			t.Fatalf("%s: on=%q off=%q, want %q and %q", step, a, b, wantOn, wantOff)
		}
	}
	const no = "<missing>"
	write(filepath.Join(other, "f"), "map")

	update(on, "1")
	sw(on, off)
	undo(t, m)
	state("undo the first install", no, no)

	update(on, "1")
	update(on, "2")
	sw(on, off)
	sw(other, otherOff)
	undo(t, m)
	state("undo an update", "1", no)
	want(t, filepath.Join(otherOff, "f"), "map")

	sw(on, off)
	update(off, "2") // the update of a switched off mod stays off
	sw(off, on)
	sw(on, off)
	sw(off, on)
	undo(t, m)
	state("undo the update of a switched off mod", no, "1")
	undo(t, m)
	state("undo the install after switching off", no, no)
	want(t, filepath.Join(otherOff, "f"), "map")

	// The old place is taken by something the player put there.
	update(on, "1")
	update(on, "2")
	sw(on, off)
	write(filepath.Join(on, "f"), "3 by hand")
	r := undo(t, m)
	state("undo with a third version", "1", no)
	want(t, filepath.Join(r.SavedTo, "HUD", "f"), "3 by hand")
}

// A mod with several files comes back as a whole, also the file that the
// update did not touch.
func TestUndoSwitchesWholeModBack(t *testing.T) {
	m, game := gameManager(t)
	dir := filepath.Join(game, "mods")
	write(filepath.Join(dir, "roll.dll"), "old")
	write(filepath.Join(dir, "roll.ini"), "mine")
	change(t, m, "roll", map[string]string{"mods/roll.dll": "new"}, Op{Kind: MergeDir, Src: "mods", Dst: dir})
	if err := m.MoveAll([][2]string{
		{filepath.Join(dir, "roll.dll"), filepath.Join(dir+"_disabled", "roll.dll")},
		{filepath.Join(dir, "roll.ini"), filepath.Join(dir+"_disabled", "roll.ini")},
	}); err != nil {
		t.Fatal(err)
	}
	undo(t, m)
	want(t, filepath.Join(dir, "roll.dll"), "old")
	want(t, filepath.Join(dir, "roll.ini"), "mine")
}

func TestMoveAll(t *testing.T) {
	m, game := gameManager(t)
	a, b, c := filepath.Join(game, "a"), filepath.Join(game, "b"), filepath.Join(game, "off", "c")
	write(a, "a")
	write(b, "b")
	moves := [][2]string{{a, c}, {b, filepath.Join(game, "off", "b")}}
	unlock := failRename(t, errors.New("locked"), func(src, _ string) bool { return src == b })
	if err := m.MoveAll(moves); err == nil {
		t.Fatal("no error")
	}
	unlock()
	want(t, a, "a")
	want(t, c, "<missing>")
	for i := 0; i < 2; i++ { // the second time there is nothing left to do
		if err := m.MoveAll(moves); err != nil {
			t.Fatal(err)
		}
	}
	want(t, c, "a")
	write(a, "another")
	if err := m.MoveAll(moves); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("err = %v, want ErrExist", err)
	}
	want(t, a, "another")
	if err := m.MoveAll([][2]string{{filepath.Join(game, "x"), filepath.Join(game, "y")}}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want ErrNotExist", err)
	}
}

// A virus scanner that holds a new file for a moment is waited for.
func TestShortLockIsWaitedFor(t *testing.T) {
	m, game := gameManager(t)
	tries := 0
	failRename(t, errInUse, func(src, _ string) bool { tries++; return tries < 3 })
	f := filepath.Join(game, "new.dll")
	tx, _ := m.Begin("game", "install")
	if err := tx.WriteFile(f, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	want(t, f, "x")

	// But not for ever, and not for each file again.
	w := newPatience()
	start := time.Now()
	for i := 0; i < 5; i++ {
		if err := w.try(func() error { return errInUse }); err == nil {
			t.Fatal("no error")
		}
	}
	if d := time.Since(start); d > patienceTime+time.Second {
		t.Errorf("waited %v", d)
	}
}

// A pack with many mods: each one is locked for a moment. Together that is
// longer than the program waits for a single file.
func TestManyShortLocks(t *testing.T) {
	w := newPatience()
	for i := 0; i < 12; i++ {
		tries := 0
		if err := w.try(func() error {
			if tries++; tries < 4 {
				return errInUse
			}
			return nil
		}); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
	}
}

// The change fails because a file stays locked. Taking it back must have
// time to wait again.
func TestRollbackWaitsAgain(t *testing.T) {
	m, game := gameManager(t)
	a, b := filepath.Join(game, "a.dll"), filepath.Join(game, "b.dll")
	write(a, "old a")
	write(b, "old b")
	short := 0
	failRename(t, errInUse, func(src, dst string) bool {
		if src == b {
			return true // for ever
		}
		if src == a && short > 0 { // the new a.dll is being scanned
			short--
			return true
		}
		return false
	})
	tx, _ := m.Begin("game", "install")
	if err := tx.WriteFile(a, []byte("new a")); err != nil {
		t.Fatal(err)
	}
	if err := tx.WriteFile(b, []byte("new b")); err == nil {
		t.Fatal("b.dll is locked")
	}
	short = 2
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	want(t, a, "old a")
	want(t, b, "old b")
}

// Finding 19: the game was moved to another Steam library.
func TestUndoAfterMovingTheGame(t *testing.T) {
	m, game := gameManager(t)
	car := filepath.Join(game, "archive", "car.archive")
	write(car, "old")
	tx, _ := m.Begin("cyberpunk", "install")
	if err := tx.Apply(zipSource(t, map[string]string{"car.archive": "new"}), Plan{Ops: []Op{{Kind: PutFile, Src: "car.archive", Dst: car}}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Track(TrackedMod{ID: "car", Files: []string{car}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit([]string{"car"}); err != nil {
		t.Fatal(err)
	}
	if err := m.MoveAll([][2]string{{car, filepath.Join(game, "off", "car.archive")}}); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "library2")
	if err := os.Rename(game, moved); err != nil {
		t.Fatal(err)
	}
	m2 := &Manager{Root: filepath.Join(moved, "AnyInstall-Backup"), Allowed: []string{moved}, Keep: 10}
	car = filepath.Join(moved, "archive", "car.archive")
	if l := m2.Tracked(); len(l) != 1 || l[0].Files[0] != car {
		t.Errorf("tracked = %+v", l)
	}
	undo(t, m2)
	want(t, car, "old")
	if len(m2.Tracked()) != 0 {
		t.Error("the undone mod is still tracked")
	}
}

// Finding 24: Mods is a link to a drive that is not connected.
func TestDeadLinkSurvives(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need special rights on Windows")
	}
	m, game := gameManager(t)
	os.MkdirAll(game, 0o755)
	link := filepath.Join(game, "Mods")
	if err := os.Symlink(filepath.Join(game, "not-mounted", "Mods"), link); err != nil {
		t.Fatal(err)
	}
	tx, _ := m.Begin("7dtd", "install")
	err := tx.Apply(zipSource(t, map[string]string{"HUD/f": "x"}), Plan{Ops: []Op{{Kind: ReplaceDir, Src: "HUD", Dst: filepath.Join(link, "HUD")}}})
	if !errors.Is(err, ErrDriveMissing) {
		t.Fatalf("err = %v, want ErrDriveMissing", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Readlink(link); err != nil {
		t.Errorf("the player's link is gone: %v", err)
	}
}

func TestVersionIsUndoneToo(t *testing.T) {
	m, game := gameManager(t)
	set := func(v string) {
		t.Helper()
		tx, _ := m.Begin("eldenring", "install")
		if err := tx.WriteFile(filepath.Join(game, "ersc.dll"), []byte(v)); err != nil {
			t.Fatal(err)
		}
		if err := tx.SetVersion("Coop", v); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit([]string{"coop"}); err != nil {
			t.Fatal(err)
		}
	}
	set("1.8.5")
	set("1.8.6")
	set("")
	for _, v := range []string{"", "1.8.6", "1.8.5"} {
		if got := m.Version("coop"); got != v {
			t.Fatalf("version = %q, want %q", got, v)
		}
		if r := undo(t, m); r.SavedTo != "" {
			t.Errorf("the program's own list ended up in the bin: %s", r.SavedTo)
		}
	}
	if got := m.Version("coop"); got != "" {
		t.Errorf("version = %q after undoing everything", got)
	}
}

func TestMergeIniSections(t *testing.T) {
	old := "\ufeff[Player]\r\nspeed = 5\r\n[Enemy]\r\nspeed = 1\r\n[PASSWORD]\r\ncooppassword = geheim\r\n"
	got := MergeIni("[player]\nspeed = 0\n[enemy]\nspeed = 0\n[boss]\nspeed = 9\n[SESSION]\ncooppassword =\n", ParseIni(old))
	want := "[player]\nspeed = 5\n[enemy]\nspeed = 1\n[boss]\nspeed = 9\n[SESSION]\ncooppassword = geheim\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if ParseIni(old)["cooppassword"] != "geheim" {
		t.Error("a key alone has to work as well")
	}
}

// If the new ini cannot be read, the player's settings cannot be put into
// it. That must not look like a success. A folder in its place stands for
// a file that cannot be read.
func TestUnreadableIniIsAnError(t *testing.T) {
	m, game := gameManager(t)
	coop := filepath.Join(game, "SeamlessCoop")
	ini := filepath.Join(coop, "settings.ini")
	write(ini, "cooppassword = geheim\n")
	update := func(files map[string]string) error {
		tx, err := m.Begin("eldenring", "install")
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return tx.Apply(zipSource(t, files), Plan{Ops: []Op{{Kind: ReplaceDir, Src: "C", Dst: coop}}, KeepIni: []string{ini}})
	}
	if update(map[string]string{"C/settings.ini/x": "x"}) == nil {
		t.Error("no error although the settings are lost")
	}
	want(t, ini, "cooppassword = geheim\n")
	if err := update(map[string]string{"C/ersc.dll": "a version without an ini"}); err != nil {
		t.Error(err)
	}
}
