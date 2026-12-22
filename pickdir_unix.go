//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// pickDir öffnet das Ordnerauswahlfenster des Systems (macOS: Finder, Linux: zenity/kdialog).
// Leerer Pfad ohne Fehler = abgebrochen.
func pickDir(title, start string) (string, error) {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		s := `POSIX path of (choose folder with prompt "` + strings.ReplaceAll(title, `"`, "'") + `")`
		cmd = exec.Command("osascript", "-e", s)
	case has("zenity"):
		cmd = exec.Command("zenity", "--file-selection", "--directory", "--title="+title)
	case has("kdialog"):
		cmd = exec.Command("kdialog", "--getexistingdirectory", start, "--title", title)
	default:
		return "", errors.New("kein Auswahlfenster verfügbar")
	}
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", nil // abgebrochen
		}
		return "", err
	}
	return strings.TrimRight(strings.TrimRight(string(out), "\r\n"), "/"), nil // Leerzeichen am Namensende bleiben (Kartenname)
}

func has(name string) bool { _, err := exec.LookPath(name); return err == nil }
