package archive

import (
	"archive/zip"
	"encoding/binary"
	"hash/crc32"
	"path"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"
)

// cp850 holds the characters 0x80 to 0xFF of the DOS code page 850.
const cp850 = "ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜø£Ø×ƒáíóúñÑªº¿®¬½¼¡«»" +
	"░▒▓│┤ÁÂÀ©╣║╗╝¢¥┐└┴┬├─┼ãÃ╚╔╩╦╠═╬¤ðÐÊËÈıÍÎÏ┘┌█▄¦Ì▀" +
	"ÓßÔÒõÕµþÞÚÛÙýÝ¯´\u00ad±‗¾¶§÷¸°¨·¹³²■\u00a0"

var cp850Runes = []rune(cp850)

// decodeName returns a stored name as valid UTF-8. Zips made with Windows
// itself or with 7-Zip store names in the DOS code page of the computer
// they were made on, without saying which one. Code page 850 is the one of
// Germany and the rest of Western Europe. The zip standard names 437, the
// American one, but has the same umlauts and accents at the same places,
// and lacks others. Names from other regions get wrong letters, but every
// file still has a valid name of its own.
func decodeName(raw string) string {
	if utf8.ValidString(raw) {
		return raw
	}
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x80 {
			b.WriteByte(raw[i])
		} else {
			b.WriteRune(cp850Runes[raw[i]-0x80])
		}
	}
	return b.String()
}

// zipName returns the name of a zip entry as valid UTF-8. Some programs
// add the real name in an extra field (Info-ZIP Unicode Path, 0x7075) next
// to the one in the old code page. It counts only if its checksum shows
// that it was made for the stored name.
func zipName(f *zip.File) string {
	for x := f.Extra; len(x) >= 4; {
		id, n := binary.LittleEndian.Uint16(x), int(binary.LittleEndian.Uint16(x[2:]))
		x = x[4:]
		if n > len(x) {
			break
		}
		if d := x[:n]; id == 0x7075 && n > 5 && d[0] == 1 && utf8.Valid(d[5:]) &&
			binary.LittleEndian.Uint32(d[1:]) == crc32.ChecksumIEEE([]byte(f.Name)) {
			return string(d[5:])
		}
		x = x[n:]
	}
	return decodeName(f.Name)
}

// onWindows is a variable so that the tests can check the rules for
// Windows names everywhere.
var onWindows = runtime.GOOS == "windows"

// deviceName matches names that Windows takes for a device, whatever the
// folder and the extension.
var deviceName = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|conin\$|conout\$|(?:com|lpt)[0-9¹²³]) *(?:\.|$)`)

// IsDevice reports whether Windows takes a name for a device ("NUL.txt").
func IsDevice(name string) bool { return deviceName.MatchString(name) }

// windowsName makes a cleaned name usable on Windows, like 7-Zip does:
// characters that are not allowed there and dots or spaces at the end of a
// part become "_", and device names get one in front. Without this, a file
// "NUL" would vanish and "a:b" would end up in a hidden stream of "a".
func windowsName(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		p = strings.Map(func(r rune) rune {
			if r < 32 || strings.ContainsRune(`<>:"|?*`, r) {
				return '_'
			}
			return r
		}, p)
		if t := strings.TrimRight(p, ". "); t != p {
			p = t + strings.Repeat("_", len(p)-len(t))
		}
		if IsDevice(p) {
			p = "_" + p
		}
		parts[i] = p
	}
	return strings.Join(parts, "/")
}

// folders gives every folder one spelling, the first one seen. "MyMod/"
// and "mymod/" are the same folder on Windows and for games in Proton.
type folders map[string]string

func (f folders) path(dir string) string {
	if dir == "." {
		return ""
	}
	key := strings.ToLower(dir)
	p, ok := f[key]
	if !ok {
		p = path.Join(f.path(path.Dir(dir)), path.Base(dir))
		f[key] = p
	}
	return p
}
