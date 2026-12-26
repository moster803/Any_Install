package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// metaPath is where Version and SetVersion keep the versions of mods whose
// files carry no version information (for example Seamless Co-op).
func (m *Manager) metaPath() string { return filepath.Join(m.Root, "versions.json") }

// readMeta reads one of the manager's lists. A missing or damaged file is
// an empty list. An error means it is there but cannot be read right now;
// writing a new list would then lose the old one.
func readMeta(p string, out any) error {
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = json.Unmarshal(b, out)
	return nil
}

func (m *Manager) versions() (map[string]string, error) {
	var out map[string]string
	err := readMeta(m.metaPath(), &out)
	if out == nil {
		out = map[string]string{}
	}
	return out, err
}

// Version returns the remembered version of a mod, or "".
func (m *Manager) Version(modID string) string {
	v, _ := m.versions()
	return v[strings.ToLower(modID)]
}

// SetVersion remembers the version of a mod; "" forgets it. During an
// install or removal use Tx.SetVersion, which undo takes back.
func (m *Manager) SetVersion(modID, version string) error {
	v, err := m.versions()
	if err != nil {
		return err
	}
	if version == "" {
		delete(v, strings.ToLower(modID))
	} else {
		v[strings.ToLower(modID)] = version
	}
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return writeFileAtomic(m.metaPath(), b)
}

// SetVersion remembers the version of a mod as part of the transaction, so
// that undoing it also brings back the old number. "" forgets it: for a
// removed mod, or a download that does not say its version.
func (tx *Tx) SetVersion(modID, version string) error {
	v, err := tx.m.versions()
	if err != nil {
		return err
	}
	id := strings.ToLower(modID)
	if v[id] == version {
		return nil
	}
	if version == "" {
		delete(v, id)
	} else {
		v[id] = version
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return tx.WriteFile(tx.m.metaPath(), b)
}

// TrackedMod is a mod whose files are spread over the game folder (for
// example a Cyberpunk 2077 mod with files in archive/ and r6/). Its file
// list is kept so it can be shown, switched off and removed as one.
type TrackedMod struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Version string   `json:"version,omitempty"`
	Files   []string `json:"files"`
}

func (m *Manager) trackPath() string { return filepath.Join(m.Root, "tracked.json") }

// Tracked returns the remembered mods.
func (m *Manager) Tracked() []TrackedMod {
	out, _ := m.tracked()
	return out
}

func (m *Manager) tracked() ([]TrackedMod, error) {
	var out []TrackedMod
	err := readMeta(m.trackPath(), &out)
	for _, t := range out {
		for i := range t.Files {
			t.Files[i] = m.full(t.Files[i])
		}
	}
	return out, err
}

// Track records the files of a mod as part of the transaction, so that
// undoing the install also brings back the old list. The mod's earlier
// list is replaced (the plan removed files it no longer has), and files
// it now owns are taken away from other mods, so switching those off
// cannot move them.
func (tx *Tx) Track(mod TrackedMod) error { return tx.track(mod, false) }

// TrackShared is Track for games whose mods may bring the same library: a
// mod that keeps a DLL of its own also keeps the files both have.
func (tx *Tx) TrackShared(mod TrackedMod) error { return tx.track(mod, true) }

func (tx *Tx) track(mod TrackedMod, shared bool) error {
	key := func(f string) string {
		if runtime.GOOS == "windows" {
			return strings.ToLower(f)
		}
		return f
	}
	mine := map[string]bool{}
	for _, f := range mod.Files {
		mine[key(f)] = true
	}
	old, err := tx.m.tracked()
	if err != nil {
		return err
	}
	var list []TrackedMod
	for _, t := range old {
		if strings.EqualFold(t.ID, mod.ID) {
			continue
		}
		var keep []string
		for _, f := range t.Files {
			if !mine[key(f)] {
				keep = append(keep, f)
			}
		}
		if len(keep) > 0 {
			if !shared || !hasDLL(keep) {
				t.Files = keep
			}
			list = append(list, t)
		}
	}
	list = append(list, mod)
	for i := range list {
		files := make([]string, len(list[i].Files))
		for j, f := range list[i].Files {
			files[j] = tx.m.short(f)
		}
		list[i].Files = files
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return tx.WriteFile(tx.m.trackPath(), b)
}

func hasDLL(files []string) bool {
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f), ".dll") {
			return true
		}
	}
	return false
}
