package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/moster803/Any_Install/internal/archive"
)

// texts reads one language from web/i18n.js: a flat object whose keys and
// values are plain strings.
func texts(t *testing.T, lang string) map[string]string {
	t.Helper()
	b, err := webFS.ReadFile("web/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(b), "\n  "+lang+": {")
	if !ok {
		t.Fatalf("language %s not found", lang)
	}
	out := map[string]string{}
	token := regexp.MustCompile(`^(?:[\s,]+|//[^\n]*|(?:"([^"]+)"|(\w+)):\s*"((?:[^"\\]|\\.)*)")`)
	for !strings.HasPrefix(body, "}") {
		m := token.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("cannot read i18n.js at %.60q", body)
		}
		body = body[len(m[0]):]
		if key := m[1] + m[2]; key != "" {
			if _, twice := out[key]; twice {
				t.Errorf("%s: %q is there twice", lang, key)
			}
			out[key] = m[3]
		}
	}
	return out
}

func TestTextsInBothLanguages(t *testing.T) {
	de, en := texts(t, "de"), texts(t, "en")
	if len(de) < 200 {
		t.Fatalf("only %d texts found", len(de))
	}
	params := func(s string) string {
		p := regexp.MustCompile(`\{\w+\}`).FindAllString(s, -1)
		sort.Strings(p)
		return strings.Join(p, "")
	}
	for k, v := range de {
		if _, ok := en[k]; !ok {
			t.Errorf("%q has no English text", k)
		} else if params(v) != params(en[k]) {
			t.Errorf("%q: different placeholders: %q and %q", k, v, en[k])
		}
	}
	for k := range en {
		if _, ok := de[k]; !ok {
			t.Errorf("%q has no German text", k)
		}
	}
}

// Every message code the program sends needs a text, otherwise the player
// sees the bare code or only "something went wrong".
func TestEveryCodeHasAText(t *testing.T) {
	de := texts(t, "de")
	codes := map[string]string{} // key -> file
	for _, c := range []string{"in_use", "disk_full", "permission", "read_only", "path_too_long", "broken", "wrong_type", "multi_part", "busy", "virus"} {
		codes["err."+c] = "error kinds"
	}
	find := func(dir, prefix, pattern string) {
		files, _ := filepath.Glob(filepath.Join("internal", dir, "*.go"))
		n := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(b), -1) {
				codes[prefix+m[1]] = f
				n++
			}
		}
		if n == 0 {
			t.Errorf("no codes found in %s with %s", dir, pattern)
		}
	}
	find("games", "note.", `\bnote\("\w+",\s*"(\w+)"`)
	find("games", "note.", `Unsupported: +"(\w+)"`)
	find("server", "err.", `\bfail\(w, [\w.]+, "(\w+)"`)
	b, _ := os.ReadFile(filepath.Join("internal", "server", "server.go"))
	_, fn, _ := strings.Cut(string(b), "\nfunc errorCode(")
	fn, _, _ = strings.Cut(fn, "\nfunc ")
	for _, m := range regexp.MustCompile(`return "(\w+)"`).FindAllStringSubmatch(fn, -1) {
		codes["err."+m[1]] = "errorCode"
	}
	for key, file := range codes {
		if de[key] == "" {
			t.Errorf("%s: no text for %q in web/i18n.js", file, key)
		}
	}
}

// The window accepts the same files as the program.
func TestFileTypesOfTheWindow(t *testing.T) {
	js, err := webFS.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	ui := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  const (?:ARCHIVES|FILE_TYPES) = \[(.*)\];`).FindAllStringSubmatch(string(js), -1) {
		for _, x := range regexp.MustCompile(`"(\w+)"`).FindAllStringSubmatch(m[1], -1) {
			ui[x[1]] = true
			if !archive.SupportedExt("mod." + x[1]) {
				t.Errorf(".%s is offered but cannot be opened", x[1])
			}
		}
	}
	src, err := os.ReadFile(filepath.Join("internal", "archive", "archive.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`"\.(\w+)"`).FindAllStringSubmatch(string(src), -1) {
		if archive.SupportedExt("mod."+m[1]) && !ui[m[1]] {
			t.Errorf(".%s can be opened but the window refuses it", m[1])
		}
	}
}
