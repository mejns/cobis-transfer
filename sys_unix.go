//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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
