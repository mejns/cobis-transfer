package main

// Auto-Update über GitHub Releases (github.com/mejns/cobis-updates).
//
// Ablauf beim Start (und alle 6 h, wenn nichts läuft):
//  1. manifest.json + manifest.sig vom neuesten Release laden
//  2. Signatur mit dem eingebauten öffentlichen Schlüssel prüfen (Ed25519) –
//     nur von Jonas signierte Versionen werden akzeptiert
//  3. ist die Version neuer: passende Programmdatei laden, SHA-256 prüfen,
//     laufende Datei umbenennen (.old), neue an ihre Stelle, neu starten
// Während einer Umwandlung/Übertragung wird nie aktualisiert.

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var updateBase = func() string {
	if u := os.Getenv("COBIS_UPDATE_URL"); u != "" { // nur zum Testen
		return u
	}
	return "https://github.com/mejns/cobis-updates/releases/latest/download/"
}()

const (
	updatePubKey = "f4tdfxiQ9tLF7JgUh97JDGExz9zOXY9+A1IEd/ntwc4="
)

type updateManifest struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"` // Dateiname → SHA-256
	Notes   string            `json:"notes"`
}

var (
	updMu     sync.Mutex
	updStatus string // leer = noch nicht geprüft
)

func setUpdStatus(s string) {
	updMu.Lock()
	updStatus = s
	updMu.Unlock()
	logf("Update: %s", s)
}

func updateStatus() string {
	updMu.Lock()
	defer updMu.Unlock()
	if updStatus == "" {
		return tr("noch nicht geprüft", "not checked yet")
	}
	return updStatus
}

func platformAsset() string {
	n := fmt.Sprintf("cobis_%s_%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

func busy() bool {
	if job.Running() {
		return true
	}
	recv.mu.Lock()
	b := recv.busy != ""
	recv.mu.Unlock()
	return b
}

// updateLoop prüft beim Start und danach alle 6 Stunden.
func updateLoop() {
	cleanupOld()
	time.Sleep(5 * time.Second)
	for {
		if !busy() {
			checkAndUpdate()
		}
		time.Sleep(6 * time.Hour)
	}
}

func cleanupOld() {
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
	}
}

var httpc = &http.Client{Timeout: 30 * time.Second}

func fetch(url string, limit int64) ([]byte, error) {
	resp, err := httpc.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func checkAndUpdate() {
	setUpdStatus(tr("prüfe auf neue Version …", "checking for a new version …"))
	man, err := fetch(updateBase+"manifest.json", 1<<20)
	if err != nil && err.Error() == "HTTP 404" {
		setUpdStatus(tr("aktuell (noch keine neuere Version veröffentlicht)", "up to date (no newer version published yet)"))
		return
	} else if err != nil {
		setUpdStatus(tr("Update-Server nicht erreichbar – Programm läuft normal weiter", "update server not reachable – the program keeps running normally"))
		return
	}
	sig, err := fetch(updateBase+"manifest.sig", 4096)
	if err != nil {
		setUpdStatus(tr("Signatur fehlt – Update übersprungen", "signature missing – update skipped"))
		return
	}
	pub, _ := base64.StdEncoding.DecodeString(updatePubKey)
	rawSig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pub), man, rawSig) {
		setUpdStatus(tr("Signatur ungültig – Update abgelehnt", "signature invalid – update rejected"))
		return
	}
	var m updateManifest
	if err := json.Unmarshal(man, &m); err != nil {
		setUpdStatus(tr("Manifest unlesbar", "manifest unreadable"))
		return
	}
	if !versionLess(appVersion, m.Version) {
		setUpdStatus(tr("aktuell (", "up to date (") + appVersion + ")")
		return
	}
	asset := platformAsset()
	want, ok := m.Files[asset]
	if !ok {
		setUpdStatus(tr("kein Update für dieses System", "no update for this system"))
		return
	}
	if busy() {
		setUpdStatus("Version " + m.Version + tr(" verfügbar – wird nach der laufenden Übertragung installiert", " available – will be installed after the current transfer"))
		return
	}
	setUpdStatus(tr("lade Version ", "downloading version ") + m.Version + " …")
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	tmp := exe + ".new"
	if err := download(updateBase+asset, tmp, want); err != nil {
		os.Remove(tmp)
		setUpdStatus(tr("Download fehlgeschlagen: ", "download failed: ") + err.Error())
		return
	}
	if busy() { // in der Zwischenzeit gestartet?
		os.Remove(tmp)
		return
	}
	os.Remove(exe + ".old")
	if err := os.Rename(exe, exe+".old"); err != nil {
		os.Remove(tmp)
		setUpdStatus(tr("Update nicht möglich (Datei gesperrt): ", "update not possible (file locked): ") + err.Error())
		return
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Rename(exe+".old", exe) // zurückrollen
		setUpdStatus(tr("Update nicht möglich: ", "update not possible: ") + err.Error())
		return
	}
	os.Chmod(exe, 0o755)
	logf("Update auf %s installiert – Neustart", m.Version)
	fmt.Println("Update auf Version", m.Version, "installiert – Programm startet neu …")
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "COBIS_UPDATED=1")
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := cmd.Start(); err != nil {
		setUpdStatus(tr("Neustart fehlgeschlagen – bitte Programm neu öffnen", "restart failed – please open the program again"))
		return
	}
	os.Exit(0)
}

func download(url, dst, wantSHA string) error {
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 200<<20)); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(wantSHA) {
		return fmt.Errorf("%s", tr("Prüfsumme stimmt nicht", "checksum does not match"))
	}
	return nil
}
