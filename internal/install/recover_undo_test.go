package install

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The program is ended in the middle of an undo: one mod is old again, the
// other one still new. The next start has to finish that.
func TestRecoverFinishesUndo(t *testing.T) {
	m, game := gameManager(t)
	a, b := filepath.Join(game, "Mods", "A"), filepath.Join(game, "Mods", "B")
	write(filepath.Join(a, "f"), "A old")
	write(filepath.Join(b, "f"), "B old")
	change(t, m, "A+B", map[string]string{"A/f": "A new", "B/f": "B new"},
		Op{Kind: ReplaceDir, Src: "A", Dst: a}, Op{Kind: ReplaceDir, Src: "B", Dst: b})
	// Everything from A on does not happen anymore.
	unlock := failRename(t, errors.New("killed"), func(src, _ string) bool { return src == a })
	m.UndoLast()
	unlock()
	want(t, filepath.Join(a, "f"), "A new")
	want(t, filepath.Join(b, "f"), "B old")

	if err := m.Recover(); err != nil { // the next start
		t.Fatal(err)
	}
	want(t, filepath.Join(a, "f"), "A old")
	want(t, filepath.Join(b, "f"), "B old")
	if len(m.History()) != 0 {
		t.Error("the undone change is still in the history")
	}
}

// A key that is there several times in a section is a list of the mod.
func TestMergeIniKeepsLists(t *testing.T) {
	old := ParseIni("[Items]\nadd = axe\nadd = bow\n[View]\nzoom = 7\n")
	got := MergeIni("[Items]\nadd = axe\nadd = bow\nadd = gun\n[View]\nzoom = 1\n", old)
	if want := "[Items]\nadd = axe\nadd = bow\nadd = gun\n[View]\nzoom = 7\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// An undo that was cut off and cannot be finished, because the game is
// somewhere else now, may not stop installs for good.
func TestRecoverGoesOnWithoutUndo(t *testing.T) {
	m, game := gameManager(t)
	a, b := filepath.Join(game, "Mods", "A"), filepath.Join(game, "Mods", "B")
	write(filepath.Join(a, "f"), "A old")
	write(filepath.Join(b, "f"), "B old")
	change(t, m, "A+B", map[string]string{"A/f": "A new", "B/f": "B new"},
		Op{Kind: ReplaceDir, Src: "A", Dst: a}, Op{Kind: ReplaceDir, Src: "B", Dst: b})
	unlock := failRename(t, errors.New("in use"), func(src, _ string) bool { return src == a })
	if _, err := m.UndoLast(); err == nil {
		t.Fatal("undo should fail while A is in use")
	}
	if err := m.Recover(); err != nil {
		t.Errorf("a file of an old change is in use: %v", err)
	}
	unlock()
	m.Allowed = []string{t.TempDir()}
	if err := m.Recover(); err != nil {
		t.Errorf("the game has moved: %v", err)
	}
	want(t, filepath.Join(a, "f"), "A new")
	if h := m.History(); len(h) != 1 || !h[0].Unfinished {
		t.Errorf("history = %+v", h)
	}
}

// A power cut spoils the list of steps that are undone already. The old
// file, which is back in its place, may not count as the new one.
func TestUndoAfterPowerCut(t *testing.T) {
	for name, list := range map[string]string{"empty": "", "zeros": "\x00\x00\x00\x00"} {
		t.Run(name, func(t *testing.T) {
			m, game := gameManager(t)
			x, y := filepath.Join(game, "mods", "x.jar"), filepath.Join(game, "mods", "y.jar")
			write(x, "x old")
			write(y, "y old")
			change(t, m, "Y+X", map[string]string{"x.jar": "x new", "y.jar": "y new"},
				Op{Kind: Remove, Dst: y}, Op{Kind: PutFile, Src: "y.jar", Dst: y},
				Op{Kind: Remove, Dst: x}, Op{Kind: PutFile, Src: "x.jar", Dst: x})
			unlock := failRename(t, errors.New("killed"), func(src, _ string) bool { return src == y })
			m.UndoLast()
			unlock()
			want(t, x, "x old")
			want(t, y, "y new")
			if err := os.WriteFile(filepath.Join(m.dir(m.History()[0].ID), undoneFile), []byte(list), 0o644); err != nil {
				t.Fatal(err)
			}
			undo(t, m)
			want(t, x, "x old")
			want(t, y, "y old")
		})
	}
}

// A list of the old file stays a list, even if the new one has only one
// entry of it.
func TestInstallKeepsNewListOfIni(t *testing.T) {
	m, game := gameManager(t)
	ini := filepath.Join(game, "mod.ini")
	write(ini, "[Items]\nadd = axe\nadd = bow\n[View]\nzoom = 7\n")
	tx, _ := m.Begin("game", "install")
	if err := tx.Apply(zipSource(t, map[string]string{"mod.ini": "[Items]\nadd = gun\n[View]\nzoom = 1\n"}),
		Plan{Ops: []Op{{Kind: PutFile, Src: "mod.ini", Dst: ini}}, KeepIni: []string{ini}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	want(t, ini, "[Items]\nadd = gun\n[View]\nzoom = 7\n")
}

// The same with a mod that is a folder, into which files are put one by one.
func TestUndoAfterPowerCutKeepsFolder(t *testing.T) {
	m, game := gameManager(t)
	sky := filepath.Join(game, "~mods", "Sky")
	write(filepath.Join(sky, "Sky.pak"), "old")
	change(t, m, "Sky", map[string]string{"Sky.pak": "new"},
		Op{Kind: Remove, Dst: sky}, Op{Kind: PutFile, Src: "Sky.pak", Dst: filepath.Join(sky, "Sky.pak")})
	r := m.History()[0]
	u := undoing{m: m, r: &r, wait: newPatience()}
	if err := u.run(true); err != nil { // everything but finish
		t.Fatal(err)
	}
	want(t, filepath.Join(sky, "Sky.pak"), "old")
	if err := os.WriteFile(filepath.Join(m.dir(r.ID), undoneFile), []byte{0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	want(t, filepath.Join(sky, "Sky.pak"), "old")
	if len(m.History()) != 0 {
		t.Error("the undone change is still in the history")
	}
}

// One mod cannot be put back yet. The other one is old again, and what the
// player switches from then on stays.
func TestSwitchAfterHalfUndo(t *testing.T) {
	m, game := gameManager(t)
	a, b, off := filepath.Join(game, "Mods", "A"), filepath.Join(game, "Mods", "B"), filepath.Join(game, "Off", "B")
	write(filepath.Join(a, "f"), "A old")
	write(filepath.Join(b, "f"), "B old")
	change(t, m, "A+B", map[string]string{"A/f": "A new", "B/f": "B new"},
		Op{Kind: ReplaceDir, Src: "A", Dst: a}, Op{Kind: ReplaceDir, Src: "B", Dst: b})
	unlock := failRename(t, errors.New("in use"), func(src, _ string) bool { return src == a })
	if _, err := m.UndoLast(); err == nil {
		t.Fatal("undo should fail while A is in use")
	}
	if err := m.MoveAll([][2]string{{b, off}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.Recover(); err != nil {
			t.Fatal(err)
		}
		want(t, filepath.Join(off, "f"), "B old")
		unlock() // the second time it works
	}
	want(t, filepath.Join(a, "f"), "A old")
	if len(m.History()) != 0 {
		t.Error("the undone change is still in the history")
	}
}
