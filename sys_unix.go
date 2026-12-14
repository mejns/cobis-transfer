//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

var awakeCmd *exec.Cmd

// keepAwake verhindert den Ruhezustand (macOS: caffeinate, Linux: systemd-inhibit).
func keepAwake(on bool) {
	if !on {
		if awakeCmd != nil && awakeCmd.Process != nil {
			awakeCmd.Process.Kill()
			awakeCmd.Wait()
		}
		awakeCmd = nil
		return
	}
	pid := strconv.Itoa(os.Getpid())
	switch runtime.GOOS {
	case "darwin":
		awakeCmd = exec.Command("caffeinate", "-i", "-w", pid)
	default:
		if _, err := exec.LookPath("systemd-inhibit"); err != nil {
			return
		}
		awakeCmd = exec.Command("systemd-inhibit", "--what=sleep:idle", "--who=CoBiS-Sender",
			"--why=Aufnahmen werden umgewandelt", "sleep", "infinity")
	}
	if awakeCmd.Start() != nil {
		awakeCmd = nil
	}
}

func freeSpace(path string) (uint64, bool) {
	var s syscall.Statfs_t
	for p := path; ; p = filepath.Dir(p) {
		if err := syscall.Statfs(p, &s); err == nil {
			return uint64(s.Bavail) * uint64(s.Bsize), true
		}
		if p == filepath.Dir(p) {
			return 0, false
		}
	}
}

func roots() []string {
	home, _ := os.UserHomeDir()
	out := []string{home}
	cands := []string{"/Volumes", "/media", "/run/media", "/mnt"}
	if u := os.Getenv("USER"); u != "" {
		cands = append([]string{"/media/" + u, "/run/media/" + u}, cands...)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			out = append(out, c)
		}
	}
	return out
}

func openURL(u string) {
	if runtime.GOOS == "darwin" {
		exec.Command("open", u).Start()
	} else {
		exec.Command("xdg-open", u).Start()
	}
}
func openFolder(p string) { openURL(p) }

// sameDisk: liegen beide Ordner auf demselben Datenträger (gleiche Geräte-ID)?
func sameDisk(a, b string) bool {
	var sa, sb syscall.Stat_t
	if syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil {
		return false
	}
	return sa.Dev == sb.Dev
}

const exeSuffix = ""

// Unter macOS/Linux keine Selbstinstallation – die Einrichtung wird nur übernommen.
func installDir() string                       { return "" }
func makeShortcuts(target, label string) error { return nil }
func startDetached(p string) error             { return nil }

func downloadsDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, "Downloads")
}

// macDetach (ab 0.9.19): Auf dem Mac startet LaunchServices das App-Paket und hält es für
// „geöffnet“, solange der Prozess läuft. Da der Sender keine Mac-Oberfläche hat (nur Browser),
// kann er die Anfrage beim zweiten Doppelklick nicht beantworten – der Finder meldet dann
// „Das Programm … ist nicht mehr geöffnet“. Deshalb startet der von macOS gestartete Prozess
// das eigentliche Programm abgekoppelt (eigene Sitzung) und beendet sich sofort. Ein weiterer
// Doppelklick startet so wieder neu, findet das laufende Programm und öffnet nur das Fenster.
func macDetach() bool {
	if runtime.GOOS != "darwin" || os.Getenv("COBIS_KIND") == "1" {
		return false
	}
	if _, err := os.Stat(filepath.Join(appDir, "kein-abkoppeln")); err == nil {
		// Notschalter: leere Datei ~/Library/Application Support/CoBiS-Transfer/kein-abkoppeln
		// (z. B. per touch) → Start wie bis 0.9.18
		return false
	}
	exe, err := os.Executable()
	if err != nil || !strings.Contains(exe, ".app/Contents/MacOS/") {
		return false // nur im App-Paket (Terminal-Start einer losen Datei bleibt wie bisher)
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "COBIS_KIND=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false // dann eben selbst weiterlaufen (Verhalten wie bis 0.9.18)
	}
	cmd.Process.Release()
	return true
}
