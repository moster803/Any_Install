package install

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Purge deletes all of what a change has removed or, while a file in it is
// open (Windows), nothing. Then it can be tried again.
func TestPurgeWithAnOpenFile(t *testing.T) {
	m, game := gameManager(t)
	a, b, c := filepath.Join(game, "Mods", "A"), filepath.Join(game, "Mods", "B"), filepath.Join(game, "Mods", "C")
	write(filepath.Join(a, "f"), "A old")
	write(filepath.Join(b, "f"), "B old")
	change(t, m, "C", map[string]string{"C/f": "C new"},
		Op{Kind: Remove, Dst: a}, Op{Kind: Remove, Dst: b}, Op{Kind: ReplaceDir, Src: "C", Dst: c})
	r := m.History()[0]
	if names, size := r.Removed(); len(names) != 2 || names[0] != "A" || names[1] != "B" || size != 10 {
		t.Fatalf("removed: %v %d", names, size)
	}

	// The second folder cannot be moved.
	n := 0
	unlock := failRename(t, errors.New("locked"), func(src, _ string) bool {
		if inFiles := filepath.Dir(src) == filepath.Join(m.dir(r.ID), "files"); inFiles {
			n++
			return n == 2
		}
		return false
	})
	if err := m.Purge(r.ID); err == nil {
		t.Fatal("no error")
	}
	if names, _ := m.History()[0].Removed(); len(names) != 2 {
		t.Fatalf("after the failure: %v", names)
	}
	unlock()
	undo(t, m)
	want(t, filepath.Join(a, "f"), "A old")
	want(t, filepath.Join(b, "f"), "B old")
	if _, err := os.Stat(c); err == nil {
		t.Error("C is still there")
	}

	change(t, m, "C", map[string]string{"C/f": "C new"},
		Op{Kind: Remove, Dst: a}, Op{Kind: Remove, Dst: b}, Op{Kind: ReplaceDir, Src: "C", Dst: c})
	r = m.History()[0]
	if err := m.Purge(r.ID); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(filepath.Join(m.dir(r.ID), "files")); len(ents) != 0 {
		t.Errorf("still in the backup: %v", ents)
	}
	if err := m.Recover(); err != nil || len(leftovers(t, m)) != 0 {
		t.Errorf("%v %v", err, leftovers(t, m))
	}
	undo(t, m)
	if ents, _ := os.ReadDir(filepath.Join(game, "Mods")); len(ents) != 0 {
		t.Errorf("after undo: %v", ents)
	}
}
