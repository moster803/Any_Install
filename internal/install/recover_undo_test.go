package install

import (
	"errors"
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
