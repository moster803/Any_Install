package install

import "strings"

// ParseIni reads "key = value" lines. Keys are lower case. Every value is
// there twice: under its key alone, and under "[section]key" for files that
// use the same key in several sections.
func ParseIni(s string) map[string]string { return parseIni(s, false) }

// parseIni can leave out lists: keys that are there several times in one
// section.
func parseIni(s string, noLists bool) map[string]string {
	out := map[string]string{}
	seen, list := map[string]bool{}, map[string]bool{}
	section := "[]"
	for _, line := range strings.Split(s, "\n") {
		if name, ok := iniSection(line); ok {
			section = name
		} else if k, v, ok := iniLine(line); ok {
			if seen[section+k] {
				list[k], list[section+k] = true, true
			}
			seen[section+k] = true
			out[k] = v
			out[section+k] = v
		}
	}
	if noLists {
		for k := range list {
			delete(out, k)
		}
	}
	return out
}

// iniSection returns the lower case header of a line like "[GAMEPLAY]".
func iniSection(line string) (string, bool) {
	t := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	end := strings.IndexByte(t, ']')
	if end < 0 || t[0] != '[' {
		return "", false
	}
	return strings.ToLower(t[:end+1]), true
}

func iniLine(line string) (key, value string, ok bool) {
	t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if t == "" || t[0] == ';' || t[0] == '#' || t[0] == '[' {
		return "", "", false
	}
	i := strings.IndexByte(t, '=')
	if i <= 0 {
		return "", "", false
	}
	return strings.ToLower(strings.TrimSpace(t[:i])), strings.TrimSpace(t[i+1:]), true
}

// MergeIni keeps the layout of the new file but takes the values of keys
// that also existed in the old file (see ParseIni) in the same section. A
// key that moved to another section is only recognised if it exists once in
// both files. A key that is there several times in one section is a list,
// which stays as it is in the new file.
func MergeIni(newText string, old map[string]string) string {
	inOld := map[string]int{} // key -> number of sections that have it
	for k := range old {
		if i := strings.IndexByte(k, ']'); i > 0 && k[0] == '[' {
			inOld[k[i+1:]]++
		}
	}
	lines := strings.Split(newText, "\n")
	inNew := map[string]int{} // by key, and by "[section]key"
	section := "[]"
	for _, line := range lines {
		if name, ok := iniSection(line); ok {
			section = name
		} else if k, _, ok := iniLine(line); ok {
			inNew[k]++
			inNew[section+k]++
		}
	}
	section = "[]"
	for i, line := range lines {
		if name, ok := iniSection(line); ok {
			section = name
			continue
		}
		k, _, ok := iniLine(line)
		if !ok || inNew[section+k] > 1 {
			continue
		}
		v, found := old[section+k]
		if !found && inOld[k] <= 1 && inNew[k] == 1 {
			v, found = old[k]
		}
		if found {
			lines[i] = setValue(line, v)
		}
	}
	return strings.Join(lines, "\n")
}

// SetIniValue sets key to value in an ini text. If the key does not exist
// it is appended to the given section (created if needed).
func SetIniValue(text, section, key, value string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		k, _, ok := iniLine(line)
		if ok && k == strings.ToLower(key) {
			lines[i] = setValue(line, value)
			return strings.Join(lines, "\n")
		}
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	header := "[" + section + "]"
	for i, line := range lines {
		if strings.EqualFold(strings.TrimSpace(strings.TrimSuffix(line, "\r")), header) {
			entry := key + " = " + value
			if strings.HasSuffix(line, "\r") {
				entry += "\r"
			}
			lines = append(lines[:i+1], append([]string{entry}, lines[i+1:]...)...)
			return strings.Join(lines, "\n")
		}
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += eol
	}
	return text + eol + header + eol + key + " = " + value + eol
}

func setValue(line, value string) string {
	cr := strings.HasSuffix(line, "\r")
	body := strings.TrimSuffix(line, "\r")
	i := strings.IndexByte(body, '=')
	out := strings.TrimRight(body[:i], " \t") + " = " + value
	if cr {
		out += "\r"
	}
	return out
}
