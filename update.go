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
	updMu      sync.Mutex
	updStatus  string    // leer = noch nicht geprüft
	updPending bool      // neue Version gefunden, aber gerade beschäftigt → nach der Arbeit sofort nachholen
	updRetryAt time.Time // Server/Signatur nicht erreichbar → früher erneut versuchen (nicht erst nach 6 h)
	updDlFails int       // Download-Fehlschläge in Folge (Pause verdoppelt sich bis 6 h)
	updPrev    string    // Ergebnis aus dem vorigen Programmlauf (mit Zeit), für status.json
)

const (
	updIdleMin  = 90 * time.Second // so lange Leerlauf, bevor geprüft wird (Schluss-Status kommt zuerst an)
	updRetryNet = 15 * time.Minute
)

// updStatusFile: letztes Update-Ergebnis, damit Ralph es mit der nächsten Übertragung sieht –
// auch wenn das Ersetzen der Datei nach dem Ende einer Übertragung gescheitert ist (ab 0.9.18).
func updStatusFile() string { return filepath.Join(appDir, "update_status.txt") }

func setUpdStatus(s string) {
	updMu.Lock()
	updStatus = s
	updMu.Unlock()
	logf("Update: %s", s)
	if !updTransient(s) && appDir != "" {
		os.WriteFile(updStatusFile(), []byte(time.Now().Format("02.01.2006 15:04")+" "+s), 0o644)
	}
}

// updTransient: Zwischenstände („prüfe …“, „lade …“) werden nicht gemerkt.
func updTransient(s string) bool {
	return strings.HasSuffix(s, "…") || strings.HasSuffix(s, "… ")
}

// updateReport: aktueller Stand und Ergebnis des vorigen Programmlaufs (für status.json).
func updateReport() (cur, prev string) {
	updMu.Lock()
	defer updMu.Unlock()
	return updStatus, updPrev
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
	if !b && updRecvRole { // Empfänger: auch ein laufender Durchlauf (Quittungen, Aufräumen) zählt
		if !scanMu.TryLock() {
			return true
		}
		scanMu.Unlock()
	}
	return b
}

// updRecvRole: Programm läuft als Empfänger/Beobachter (in main gesetzt). Der Sender wartet
// nach der Arbeit kurz (Schluss-Status), der Empfänger nicht – er sichert per scanMu.
var updRecvRole bool

// updateLoop prüft beim Start und danach alle 6 Stunden. War der Sender beim Prüfen
// beschäftigt (Start mitten in einer fortgesetzten Übertragung) oder wartet eine neue Version
// auf das Ende der Arbeit, wird gleich danach geprüft – nicht erst nach 6 Stunden (ab 0.9.18).
func updateLoop() {
	cleanupOld()
	if b, err := os.ReadFile(updStatusFile()); err == nil {
		updMu.Lock()
		updPrev = strings.TrimSpace(string(b))
		updMu.Unlock()
	}
	time.Sleep(5 * time.Second)
	var last, idleSince time.Time
	first := true
	for {
		now := time.Now().Round(0) // Wanduhr: auch Ruhezustand zählt zu den 6 h
		if busy() {
			idleSince = time.Time{}
		} else if idleSince.IsZero() || now.Before(idleSince) { // (Uhr zurückgestellt: neu zählen)
			idleSince = now
			if first { // gleich nach dem Start ohne Arbeit: nicht 90 s warten
				idleSince = now.Add(-updIdleMin)
			}
		}
		first = false
		updMu.Lock()
		pending, retryAt := updPending, updRetryAt
		updMu.Unlock()
		idle := idleSince
		if updRecvRole && !idle.IsZero() {
			idle = now.Add(-updIdleMin) // Empfänger: keine Schonfrist (Durchläufe alle 2 min)
		}
		if shouldCheckUpdate(last, now, idle, pending, retryAt) {
			checkAndUpdate()
			last = time.Now().Round(0)
		}
		time.Sleep(time.Minute)
	}
}

// shouldCheckUpdate: nie während der Arbeit und erst nach kurzem Leerlauf (idleSince, Null =
// beschäftigt); dann beim ersten Mal, wenn eine Version wartet, wenn ein Netzfehler erneut zu
// versuchen ist, oder wenn die letzte Prüfung 6 Stunden her ist.
func shouldCheckUpdate(last, now, idleSince time.Time, pending bool, retryAt time.Time) bool {
	if idleSince.IsZero() || now.Sub(idleSince) < updIdleMin {
		return false
	}
	return last.IsZero() || pending || (!retryAt.IsZero() && !now.Before(retryAt)) ||
		now.Sub(last) >= 6*time.Hour || now.Before(last) // Uhr zurückgestellt: lieber prüfen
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
	updMu.Lock()
	updPending, updRetryAt = false, time.Time{}
	updMu.Unlock()
	retrySoon := func() { // Netz/Signatur (wenige KB): in 15 min erneut, nicht erst nach 6 h
		updMu.Lock()
		updRetryAt = time.Now().Round(0).Add(updRetryNet)
		updMu.Unlock()
	}
	setUpdStatus(tr("prüfe auf neue Version …", "checking for a new version …"))
	man, err := fetch(updateBase+"manifest.json", 1<<20)
	if err != nil && err.Error() == "HTTP 404" {
		setUpdStatus(tr("aktuell (noch keine neuere Version veröffentlicht)", "up to date (no newer version published yet)"))
		return
	} else if err != nil {
		setUpdStatus(tr("Update-Server nicht erreichbar – Programm läuft normal weiter", "update server not reachable – the program keeps running normally"))
		retrySoon()
		return
	}
	sig, err := fetch(updateBase+"manifest.sig", 4096)
	if err != nil {
		setUpdStatus(tr("Signatur fehlt – Update übersprungen", "signature missing – update skipped"))
		retrySoon()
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
		updMu.Lock()
		updPending = true
		updMu.Unlock()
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
		updMu.Lock() // ganze Programmdatei: Pause verdoppeln (15, 30, 60 min … höchstens 6 h)
		updDlFails++
		updRetryAt = time.Now().Round(0).Add(dlRetryDelay(updDlFails))
		updMu.Unlock()
		return
	}
	updMu.Lock()
	updDlFails = 0
	updMu.Unlock()
	// Sender: laufende Status-Uploads (Schluss-Status „fertig“) erst ankommen lassen – VOR der
	// letzten Prüfung, damit ein in der Wartezeit begonnener Auftrag nicht abgebrochen wird
	waitStatusUploads(2 * time.Minute)
	// Empfänger: keinen Durchlauf mittendrin abbrechen – Ersetzen und Neustart nur, wenn
	// gerade kein Durchlauf läuft, und keinen neuen beginnen lassen (Sperre bleibt bis zum Exit)
	if busy() || !scanMu.TryLock() { // in der Zwischenzeit gestartet?
		os.Remove(tmp)
		updMu.Lock()
		updPending = true
		updMu.Unlock()
		return
	}
	unlockScan := func() { scanMu.Unlock() }
	os.Remove(exe + ".old")
	if err := os.Rename(exe, exe+".old"); err != nil {
		os.Remove(tmp)
		unlockScan()
		setUpdStatus(tr("Update nicht möglich (Datei gesperrt): ", "update not possible (file locked): ") + err.Error())
		return
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Rename(exe+".old", exe) // zurückrollen
		unlockScan()
		setUpdStatus(tr("Update nicht möglich: ", "update not possible: ") + err.Error())
		return
	}
	os.Chmod(exe, 0o755)
	setUpdStatus(tr("Version ", "version ") + m.Version + tr(" installiert", " installed")) // ersetzt einen alten Fehlschlag im „vorher“
	logf("Update auf %s installiert – Neustart", m.Version)
	fmt.Println("Update auf Version", m.Version, "installiert – Programm startet neu …")
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "COBIS_UPDATED=1")
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	if err := cmd.Start(); err != nil {
		// neue Datei startet nicht (z. B. vom Virenschutz blockiert): alte Version zurücklegen,
		// sonst ginge beim nächsten Öffnen gar nichts mehr (ab 0.9.23)
		logf("Neustart nach Update fehlgeschlagen: %v – alte Version wird zurückgelegt", err)
		os.Remove(exe + ".bad")
		if os.Rename(exe, exe+".bad") == nil {
			if os.Rename(exe+".old", exe) != nil {
				os.Rename(exe+".bad", exe) // lieber die neue als gar keine
			} else {
				os.Remove(exe + ".bad")
			}
		}
		unlockScan()
		setUpdStatus(tr("Update zurückgenommen – die neue Version ließ sich nicht starten: ", "update reverted – the new version could not be started: ") + err.Error())
		return
	}
	os.Exit(0)
}

func download(url, dst, wantSHA string) error {
	resp, err := (&http.Client{Timeout: 45 * time.Minute}).Get(url) // auch langsame Leitungen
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
	if err := f.Sync(); err != nil { // vor dem Umbenennen wirklich auf der Platte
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

// waitStatusUploads: höchstens d auf laufende Status-Uploads warten.
func waitStatusUploads(d time.Duration) {
	end := time.Now().Add(d)
	for statusRunning.Load() > 0 {
		if time.Now().After(end) {
			logf("Update: Status-Upload noch nicht fertig – Neustart trotzdem")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// dlRetryDelay: Pause nach n Download-Fehlschlägen in Folge (15 min, verdoppelt, höchstens 6 h).
func dlRetryDelay(n int) time.Duration {
	d := updRetryNet
	for i := 1; i < n && d < 6*time.Hour; i++ {
		d *= 2
	}
	if d > 6*time.Hour {
		d = 6 * time.Hour
	}
	return d
}
