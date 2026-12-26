package games

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Mod systems that Any Install recognises in any game, without knowing
// the game itself.
const (
	SysBepInEx = "bepinex"     // BepInEx: plugins in BepInEx/plugins
	SysMelon   = "melonloader" // MelonLoader: DLLs in Mods
	SysUnreal  = "unreal"      // Unreal Engine: .pak files in Content/Paks/~mods
	SysModsDir = "modsdir"     // the game has its own Mods folder
)

// layout is what a look into a game folder found out.
type layout struct {
	dir       string
	system    string
	modsDir   string // where mods go
	disabled  string // where switched off mods are kept
	loader    bool   // BepInEx or MelonLoader is installed
	unity     string // "mono", "il2cpp" or ""
	project   string // Unreal: the project folder, e.g. <game>/Pal
	windows   bool   // the Windows version is installed (Proton on Linux)
	antiCheat bool
	signed    bool     // Unreal: the game's paks are signed, so mods are ignored
	native    bool     // a program for Linux was found
	exes      []string // program names, to see whether the game runs
	launchers []string // used as exes only if there is nothing else
}

// notTheGame are parts of the names of programs in a game folder that do
// not run while playing, or that say nothing about the game.
var notTheGame = []string{"unins", "crash", "setup", "install", "redist", "prereq", "report", "touchup", "cleanup", "subprocess", "helper"}

// commonTools come with many games, but may just as well run for another
// program (Minecraft is "javaw.exe").
var commonTools = map[string]bool{
	"java": true, "javaw": true, "python": true, "python3": true, "pythonw": true, "node": true, "dotnet": true,
	"createdump": true, "ffmpeg": true, "ffprobe": true, "7z": true, "7za": true, "curl": true, "wget": true,
	"bash": true, "sh": true, "cmd": true, "steam": true,
}

// addProgram remembers a program of the game. It returns false for one
// that is only a tool.
func (l *layout) addProgram(name string) bool {
	lower := strings.ToLower(name)
	if commonTools[strings.TrimSuffix(lower, ".exe")] {
		return false
	}
	for _, p := range notTheGame {
		if strings.Contains(lower, p) {
			return false
		}
	}
	list := &l.exes
	if strings.Contains(lower, "launcher") {
		// The launcher says little about the game itself, which is another
		// program (REDprelauncher.exe, Cyberpunk2077.exe).
		list = &l.launchers
	}
	if !containsFold(*list, name) {
		*list = append(*list, name)
	}
	return true
}

// programDir reports whether games keep their program in folders with this
// name ("bin/x64", "Binaries/Win64", "Game/Bin").
func programDir(lower string) bool {
	for _, p := range []string{"bin", "win", "linux", "x64", "x86"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	switch lower {
	case "game", "system", "client", "retail", "release":
		return true
	}
	return false
}

// addPrograms looks for programs in a folder and, as long as they are
// named like program folders, in its sub-folders.
func (l *layout) addPrograms(dir string, depth int) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		lower := strings.ToLower(e.Name())
		switch {
		case e.IsDir():
			if depth > 1 && programDir(lower) {
				l.addPrograms(filepath.Join(dir, e.Name()), depth-1)
			}
		case strings.HasSuffix(lower, ".exe"):
			if l.addProgram(e.Name()) {
				l.windows = true
			}
		case linuxProgram(e):
			if strings.HasPrefix(strings.ToLower(filepath.Base(dir)), "linux") {
				l.native = true
			}
			l.addProgram(e.Name())
		}
	}
}

// linuxProgram reports whether a file may be a program without ending, as
// native Linux games have them ("eurotrucks2", "StardewValley"). On drives
// shared with Windows that is every file without ending, so this alone
// does not tell that the game is the Linux version.
func linuxProgram(e os.DirEntry) bool {
	if runtime.GOOS == "windows" || filepath.Ext(e.Name()) != "" {
		return false
	}
	st, err := e.Info()
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// antiCheatDirs and antiCheatFile recognise anti-cheat systems by their
// files. A hit means a ban is possible when playing online with mods.
var antiCheatDirs = map[string]bool{
	"easyanticheat": true, "easyanticheat_eos": true, "battleye": true, "gameguard": true,
	"xigncode": true, "anticheatexpert": true,
}

func antiCheatFile(lower string) bool {
	for _, p := range []string{"start_protected_game.exe", "easyanticheat", "beservice", "beclient", "belauncher", "eaanticheat", "eac_server"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return strings.HasSuffix(lower, "_be.exe")
}

// inspect looks at a game folder. It only reads folder listings, so it is
// cheap enough to run for every installed game.
func inspect(dir string) layout {
	l := layout{dir: dir}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return l
	}
	var mods string
	var unity, bins []string // names before "_Data"; folders with programs
	files := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		lower := strings.ToLower(name)
		full := filepath.Join(dir, name)
		if e.IsDir() {
			if programDir(lower) {
				bins = append(bins, full)
			}
			switch {
			case lower == "bepinex":
				if hasAny(filepath.Join(full, "core"), "BepInEx.dll", "BepInEx.Preloader.dll", "BepInEx.Core.dll", "BepInEx.Unity.Mono.dll", "BepInEx.Unity.IL2CPP.dll") {
					l.system, l.loader = SysBepInEx, true
				}
			case lower == "melonloader":
				if l.system == "" {
					l.system, l.loader = SysMelon, true
				}
			case lower == "mods":
				mods = full
			case antiCheatDirs[lower]:
				l.antiCheat = true
			case strings.HasSuffix(lower, "_data"):
				unity = append(unity, name[:len(name)-len("_data")])
				if exists(filepath.Join(full, "Managed", "Assembly-CSharp.dll")) {
					l.unity = "mono"
				}
			case lower != "engine" && l.project == "" && hasPak(filepath.Join(full, "Content", "Paks")):
				l.project = full
			}
			continue
		}
		files[name] = true
		switch {
		case lower == "gameassembly.dll" || lower == "gameassembly.so":
			l.unity = "il2cpp"
		case antiCheatFile(lower):
			l.antiCheat = true
		case strings.HasSuffix(lower, ".exe"):
			l.windows = true
			l.addProgram(name)
		case strings.HasSuffix(lower, ".x86_64") || strings.HasSuffix(lower, ".x86"):
			l.native = true
			l.addProgram(name)
		case linuxProgram(e):
			l.addProgram(name)
		}
	}
	for _, name := range unity {
		if files[name] { // "RimWorldLinux" next to "RimWorldLinux_Data"
			l.native = true
			l.addProgram(name)
		}
	}
	if l.project == "" && hasPak(filepath.Join(dir, "Content", "Paks")) {
		l.project = dir // an Unreal game without a project folder
	}
	if l.project != "" {
		// Unreal games start <Project>/Binaries/Win64/<Project>-Win64-Shipping.exe.
		bins = append(bins, filepath.Join(l.project, "Binaries"))
		if win64, err := os.ReadDir(filepath.Join(l.project, "Binaries", "Win64")); err == nil {
			for _, b := range win64 {
				lower := strings.ToLower(b.Name())
				if antiCheatDirs[lower] || antiCheatFile(lower) {
					l.antiCheat = true
				}
			}
		}
		l.signed = hasSigned(filepath.Join(l.project, "Content", "Paks"))
	}
	// Many games keep their program in a sub-folder, with or without a
	// launcher at the top (bin/x64/Cyberpunk2077.exe, Game/Bin/TS4_x64.exe).
	for _, d := range bins {
		l.addPrograms(d, 3)
	}
	if !l.windows && !l.native {
		for _, name := range nestedExes(dir) {
			if l.addProgram(name) {
				l.windows = true
			}
		}
	}
	if len(l.exes) == 0 {
		l.exes = l.launchers
	}
	switch {
	case l.system == SysBepInEx:
		l.modsDir = filepath.Join(dir, "BepInEx", "plugins")
		l.disabled = filepath.Join(dir, "BepInEx", "plugins_disabled")
	case l.system == SysMelon:
		l.modsDir = filepath.Join(dir, "Mods")
		if mods != "" {
			l.modsDir = mods
		}
		l.disabled = l.modsDir + "_disabled"
	case l.project != "":
		l.system = SysUnreal
		l.modsDir = filepath.Join(l.project, "Content", "Paks", "~mods")
		// Outside of Paks: the engine loads every pak in there, also from
		// sub-folders.
		l.disabled = filepath.Join(l.project, "Content", "Paks_disabled")
	case mods != "":
		l.system = SysModsDir
		l.modsDir = mods
		l.disabled = mods + "_disabled"
	}
	return l
}

func hasAny(dir string, names ...string) bool {
	for _, n := range names {
		if exists(filepath.Join(dir, n)) {
			return true
		}
	}
	return false
}

// nestedExes finds Windows programs up to three folders deep, whatever the
// folders are called. The search is bounded, as game folders can be huge.
func nestedExes(dir string) []string {
	var out []string
	seen := 0
	base := strings.Count(filepath.Clean(dir), string(filepath.Separator))
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if seen++; seen > 5000 {
			return filepath.SkipAll
		}
		lower := strings.ToLower(d.Name())
		if d.IsDir() {
			if p != dir && (strings.Count(p, string(filepath.Separator))-base > 3 || strings.Contains(lower, "redist") || lower == "directx") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(lower, ".exe") {
			out = append(out, d.Name())
		}
		return nil
	})
	return out
}

// hasSigned reports whether the game's own paks come with .sig files. Such
// games check their paks and do not load mods.
func hasSigned(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".sig") {
			return true
		}
	}
	return false
}

func hasPak(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".pak") {
			return true
		}
	}
	return false
}

// proton reports whether a game runs through Proton: on Linux, only
// Steam's Windows version of a game comes with .exe files.
// The demo pretends to be a Windows computer.
func (l layout) proton() bool {
	return runtime.GOOS != "windows" && l.windows && os.Getenv("ANYINSTALL_DEMO") == ""
}
