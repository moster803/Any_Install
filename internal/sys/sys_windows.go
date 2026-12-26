package sys

import (
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openLink does not start rundll32 hidden: it may hand that on, and then
// the browser or Steam has no window. There is no console to hide anyway.
func openLink(target string) error {
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", target).Start()
}

// openFolder shows a folder in Explorer. Explorer has its own rules for
// its command line: without quotes, a comma ends the path.
func openFolder(p string) error {
	if !strings.HasSuffix(p, `\`) { // a whole drive like D:\ stays as it is
		p = `"` + p + `"`
	}
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "explorer.exe " + p}
	return cmd.Start()
}

func start(exe string) error {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	return cmd.Start()
}

// GameRunning reports whether a process matches the query. A process that
// Windows does not let us look into only counts by its name.
func GameRunning(q Query) bool {
	m := newMatcher(q)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	self := uint32(os.Getpid())
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ProcessID == self {
			continue
		}
		name := windows.UTF16ToString(pe.ExeFile[:])
		if m.names[strings.ToLower(name)] {
			return true
		}
		java := len(m.args) > 0 && isJava(name)
		if len(m.dirs) == 0 && !java {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID)
		if err != nil {
			continue
		}
		hit := m.inDirs(programPath(h)) || java && m.inArgs(commandLine(h))
		windows.CloseHandle(h)
		if hit {
			return true
		}
	}
	return false
}

// programPath returns the full path of a process's program, or "".
func programPath(h windows.Handle) string {
	for n := uint32(windows.MAX_PATH); n <= 1<<15; n *= 8 {
		buf := make([]uint16, n)
		size := n
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) == nil {
			return windows.UTF16ToString(buf[:size])
		}
	}
	return ""
}

// commandLine returns the command line of a process, or "".
func commandLine(h windows.Handle) string {
	size := uint32(8 << 10)
	for range 2 {
		// Windows writes a UNICODE_STRING followed by its text. The buffer
		// holds numbers and not pointers, so the garbage collector does not
		// look at it, and it is pinned because the string points into it.
		buf := make([]uint64, (size+7)/8)
		size = uint32(len(buf) * 8)
		start := unsafe.Pointer(&buf[0])
		var pin runtime.Pinner
		pin.Pin(&buf[0])
		var need uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, start, size, &need)
		text := ""
		if err == nil {
			length := uintptr(*(*uint16)(start)) // in bytes
			at := *(*uintptr)(unsafe.Add(start, unsafe.Offsetof(windows.NTUnicodeString{}.Buffer)))
			if off := at - uintptr(start); at >= uintptr(start) && off <= uintptr(size) && length <= uintptr(size)-off {
				text = windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Add(start, off)), length/2))
			}
		}
		pin.Unpin()
		if err == nil || need <= size {
			return text
		}
		size = need
	}
	return ""
}

// ErrorKind tells what went wrong with a file, independent of the system's
// language: "in_use", "disk_full", "permission", "read_only",
// "path_too_long", or "" if it is something else.
func ErrorKind(err error) string {
	is := func(numbers ...error) bool {
		for _, n := range numbers {
			if errors.Is(err, n) {
				return true
			}
		}
		return false
	}
	switch {
	case is(windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_USER_MAPPED_FILE,
		windows.ERROR_DELETE_PENDING, windows.ERROR_BUSY):
		return "in_use"
	case is(windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL, windows.ERROR_DISK_QUOTA_EXCEEDED):
		return "disk_full"
	case is(windows.ERROR_VIRUS_INFECTED, windows.ERROR_VIRUS_DELETED):
		return "virus"
	case is(windows.ERROR_WRITE_PROTECT):
		return "read_only"
	case is(windows.ERROR_FILENAME_EXCED_RANGE, windows.ERROR_BUFFER_OVERFLOW):
		return "path_too_long"
	case is(fs.ErrPermission):
		// "Access denied" is also what Windows says when a folder with an
		// open file is renamed or a running program is deleted. Whoever may
		// not write to a folder at all already fails at creating files.
		if moving(err) {
			return "in_use"
		}
		return "permission"
	}
	return ""
}

// moving reports whether an error comes from renaming or deleting.
func moving(err error) bool {
	if le, ok := errors.AsType[*os.LinkError](err); ok {
		return le.Op == "rename"
	}
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		switch pe.Op {
		case "remove", "unlinkat", "openfdat": // os.Remove and os.RemoveAll
			return true
		}
	}
	return false
}

func freeSpace(dir string) (int64, bool) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var free, total uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, nil); err != nil || total == 0 {
		return 0, false
	}
	return int64(min(free, 1<<62)), true
}

// drive returns the serial number of the drive that p is on.
func drive(p string) (uint64, bool) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, false
	}
	// The flag is needed to open folders. Without rights to read anything
	// this works everywhere.
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil {
		return 0, false
	}
	return uint64(info.VolumeSerialNumber), info.VolumeSerialNumber != 0
}

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// KeepAwake keeps the computer and its screen on until release is called.
// Handhelds go to standby together with the screen. Windows remembers this
// for a thread, so one has to wait for the end.
func KeepAwake() (release func()) {
	const continuous, system, display = 0x80000000, 1, 2
	end, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		setThreadExecutionState.Call(continuous | system | display)
		<-end
		setThreadExecutionState.Call(continuous)
	}()
	return func() { close(end); <-ended }
}

// PickFolder shows the Windows folder picker. The title and the chosen
// path travel in ways that no quote, umlaut or code page can break: as an
// environment variable and as base64.
func PickFolder(title string) (string, error) {
	const script = `$ErrorActionPreference = 'Stop';` +
		`Add-Type -AssemblyName System.Windows.Forms;` +
		// The owner is never shown; it only puts the dialog in front of
		// all other windows.
		`$f = New-Object System.Windows.Forms.Form -Property @{TopMost=$true};` +
		`$d = New-Object System.Windows.Forms.FolderBrowserDialog;` +
		`$d.Description = $env:ANYINSTALL_TITLE;` +
		`if ($d.ShowDialog($f) -eq 'OK') { 'OK ' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($d.SelectedPath)) } else { 'CANCEL' }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-Command", script)
	// Only the console is hidden. HideWindow could also hide the dialog.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.Env = append(os.Environ(), "ANYINSTALL_TITLE="+title)
	out, err := cmd.Output()
	if err != nil {
		return "", ErrNoPicker
	}
	return pickedFolder(string(out))
}

// pickedFolder reads what the script above printed. Anything unexpected
// means that PowerShell could not show the dialog.
func pickedFolder(out string) (string, error) {
	out = strings.TrimSpace(strings.TrimPrefix(out, "\ufeff"))
	if out == "CANCEL" {
		return "", ErrCancelled
	}
	code, ok := strings.CutPrefix(out, "OK ")
	p, err := base64.StdEncoding.DecodeString(code)
	if !ok || err != nil || len(p) == 0 {
		return "", ErrNoPicker
	}
	return string(p), nil
}

// ScreenSize returns the size of the main screen in scaled pixels (the
// unit browsers use for window sizes), so 1920x1080 at 150% is 1280x720.
func ScreenSize() (int, int) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	gsm := user32.NewProc("GetSystemMetrics")
	w, _, _ := gsm.Call(0) // SM_CXSCREEN
	h, _, _ := gsm.Call(1) // SM_CYSCREEN
	// Our manifest declares DPI awareness, so the values above are real
	// pixels. GetDpiForSystem exists from Windows 10 on.
	if p := user32.NewProc("GetDpiForSystem"); p.Find() == nil {
		if dpi, _, _ := p.Call(); dpi > 0 {
			return int(w) * 96 / int(dpi), int(h) * 96 / int(dpi)
		}
	}
	return int(w), int(h)
}

// MessageBox shows a simple error window. It is used when the program
// cannot open its main window at all.
func MessageBox(title, text string) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(text)
	windows.MessageBox(0, m, t, windows.MB_OK|windows.MB_ICONERROR)
}
