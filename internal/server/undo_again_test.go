package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/moster803/Any_Install/internal/games"
)

// Undoing fails halfway, and somebody presses "try again": only the change
// they saw may be undone, never the one before it.
func TestUndoAgainKeepsTheChangeBefore(t *testing.T) {
	s, base, env := testServer(t)
	dl := clearDownloads(t, env)
	mods := filepath.Join(env["ANYINSTALL_7DTD_USERDATA"], "Mods")
	put := func(name string) {
		p := filepath.Join(dl, name+".zip")
		makeZip(t, p, 0, map[string]string{name + "/ModInfo.xml": info7d(name, "1")})
		body := map[string]any{"game": "7dtd", "items": []any{map[string]string{"path": p, "key": firstKey(t, s, base, "7dtd", p)}}}
		if code := call(t, s, "POST", base+"/api/install", body, nil); code != 200 {
			t.Fatalf("install %s: %d", name, code)
		}
	}
	last := func() string {
		var inst struct{ Last struct{ ID string } }
		call(t, s, "GET", base+"/api/installed?game=7dtd", nil, &inst)
		return inst.Last.ID
	}
	undo := func(id string) (int, map[string]any) {
		out := map[string]any{}
		code := call(t, s, "POST", base+"/api/undo", map[string]any{"game": "7dtd", "id": id}, &out)
		return code, out
	}
	there := func(name string) bool {
		_, err := os.Stat(filepath.Join(mods, name))
		return err == nil
	}
	put("First")
	first := last()
	put("Second")
	second := last()
	if first == "" || first == second {
		t.Fatalf("ids %q, %q", first, second)
	}
	// Something newer came in between.
	if code, out := undo(first); code != 409 || out["error"] != "changed_since" || !there("First") || !there("Second") {
		t.Errorf("undoing an older change: %d %v", code, out)
	}
	// The player has changed the mod, so its folder is kept.
	putFile(t, filepath.Join(mods, "Second", "mine.txt"), "mine")
	_, loc, _ := s.gameFor("7dtd")
	m := games.Manager(loc)
	if _, err := m.UndoLast(); err != nil { // like a Recover that has finished it
		t.Fatal(err)
	}
	code, out := undo(second)
	if code != 200 || there("Second") || !there("First") || last() != first {
		t.Errorf("trying again: %d %v, First %v, Second %v", code, out, there("First"), there("Second"))
	}
	if saved, _ := out["saved"].(string); saved == "" || saved != m.SavedTo(second) {
		t.Errorf("not told where the changed files are: %v", out)
	}
	if code, _ := undo(first); code != 200 || there("First") {
		t.Errorf("undoing the first one: %d", code)
	}
}
