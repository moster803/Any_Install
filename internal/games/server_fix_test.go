package games

import "testing"

func TestVersionStatus(t *testing.T) {
	for _, c := range []struct{ have, got, want string }{
		{"", "", StatusInstalled},
		{"1.0", "", StatusInstalled}, // or it would be an update for ever
		{"", "1.0", StatusUpdate},
		{"1.0", "1.1", StatusUpdate},
		{"1.1", "1.0", StatusOlder},
		{"1.0", "1.0.0", StatusInstalled},
	} {
		if got := versionStatus(c.have, c.got); got != c.want {
			t.Errorf("installed %q, download %q: %s, want %s", c.have, c.got, got, c.want)
		}
	}
}

func TestSafeFolderName(t *testing.T) {
	for in, want := range map[string]string{
		"My: Mod?": "My_ Mod_", " .Mod. ": "Mod", "...": "Mod",
		// Windows takes these for devices, a folder can not have the name.
		"Con": "_Con", "aux.1": "_aux.1", "COM1": "_COM1", "Console": "Console",
	} {
		if got := SafeFolderName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
