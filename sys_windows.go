//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
	procGetDiskFreeSpaceExW     = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetLogicalDrives        = kernel32.NewProc("GetLogicalDrives")
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

// keepAwake verhindert den Energiesparmodus, solange konvertiert wird. SetThreadExecutionState
// gilt je Betriebssystem-Thread – „an“ und „aus“ laufen deshalb auf einem festen Thread (sonst
// blieb der Rechner nach der ersten Umwandlung bis zum Beenden wach; ab 0.9.26). Mehrere
// gleichzeitige Wünsche werden gezählt.
var (
	awakeOnce sync.Once
	awakeCh   = make(chan bool, 16)
)

func keepAwake(on bool) {
	awakeOnce.Do(func() {
		go func() {
			runtime.LockOSThread()
			n := 0
			for v := range awakeCh {
				if v {
					n++
				} else if n > 0 {
					n--
				}
				flags := uintptr(esContinuous)
				if n > 0 {
					flags |= esSystemRequired
				}
				procSetThreadExecutionState.Call(flags)
			}
		}()
	})
	awakeCh <- on
}

func freeSpace(path string) (uint64, bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var free uint64
	r, _, _ := procGetDiskFreeSpaceExW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0)
	return free, r != 0
}

func roots() []string {
	mask, _, _ := procGetLogicalDrives.Call()
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) != 0 {
			out = append(out, string(rune('A'+i))+`:\`)
		}
	}
	return out
}

func openURL(u string)    { exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start() }
func openFolder(p string) { exec.Command("explorer", p).Start() }

// sameDisk: liegen beide Ordner auf demselben Laufwerk (gleicher Laufwerksbuchstabe/Freigabe)?
func sameDisk(a, b string) bool {
	va, vb := filepath.VolumeName(filepath.Clean(a)), filepath.VolumeName(filepath.Clean(b))
	return va != "" && strings.EqualFold(va, vb)
}

const exeSuffix = ".exe"

// installDir: %LOCALAPPDATA%\CoBiS (keine Adminrechte nötig).
func installDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "CoBiS")
	}
	return ""
}

// makeShortcuts legt Verknüpfungen auf dem Desktop und im Startmenü an.
func makeShortcuts(target, label string) error {
	ps := `$ws = New-Object -ComObject WScript.Shell
foreach ($d in @([Environment]::GetFolderPath('Desktop'), [Environment]::GetFolderPath('Programs'))) {
  if ($d) { $s = $ws.CreateShortcut((Join-Path $d $env:COBIS_LABEL) + '.lnk'); $s.TargetPath = $env:COBIS_TARGET; $s.WorkingDirectory = Split-Path $env:COBIS_TARGET; $ico = Join-Path (Split-Path $env:COBIS_TARGET) 'CoBiS_logo.ico'; if (Test-Path $ico) { $s.IconLocation = $ico + ',0' } else { $s.IconLocation = $env:COBIS_TARGET + ',0' }; $s.Save() }
}`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", ps)
	cmd.Env = append(os.Environ(), "COBIS_TARGET="+target, "COBIS_LABEL="+label)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startDetached startet die installierte Kopie in einem eigenen Fenster.
func startDetached(p string) error {
	cmd := exec.Command(p)
	cmd.Dir = filepath.Dir(p)
	cmd.Env = append(os.Environ(), "COBIS_INSTALLED=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000010} // CREATE_NEW_CONSOLE
	return cmd.Start()
}

var (
	shell32                  = syscall.NewLazyDLL("shell32.dll")
	ole32                    = syscall.NewLazyDLL("ole32.dll")
	procSHGetKnownFolderPath = shell32.NewProc("SHGetKnownFolderPath")
	procCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
)

// downloadsDir: tatsächlicher Download-Ordner (auch wenn er verschoben wurde).
func downloadsDir() string {
	// FOLDERID_Downloads {374DE290-123F-4565-9164-39C4925E467B}
	id := syscall.GUID{Data1: 0x374DE290, Data2: 0x123F, Data3: 0x4565, Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B}}
	var p *uint16
	r, _, _ := procSHGetKnownFolderPath.Call(uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if uint32(r) != 0 || p == nil {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, "Downloads")
		}
		return ""
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), 2*n)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}

// macDetach: nur auf dem Mac (sys_unix.go).
func macDetach() bool { return false }
