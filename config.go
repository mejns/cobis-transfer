package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Config struct {
	StationCode string `json:"station_code"`
	StationName string `json:"station_name"`
	Helper      string `json:"helper"`
	TargetDir   string `json:"target_dir"`
	TransferDir string `json:"transfer_dir,omitempty"`    // alt (OneDrive-Testphase), wird nicht mehr genutzt
	Cloud       Access `json:"cloud"`                     // Zugang zum Cloud-Speicher (Unterkonto der Station)
	Preset      bool   `json:"vorkonfiguriert,omitempty"` // Station + Zugang kamen eingebaut mit der exe
	// Stations: alle Stationen des Helfers mit eigenem Zugang (ab 0.8.5, nur bei mehreren).
	// StationCode/StationName/Cloud sind dann die zuletzt benutzte Station.
	Stations []StationAccess `json:"stationen,omitempty"`
	Lang     string          `json:"sprache,omitempty"` // "de" | "en" (ab 0.8.9)
}

// Session merkt sich, wohin eine Karte (Fingerabdruck) konvertiert wird.
type Session struct {
	Dir      string    `json:"dir"`
	Source   string    `json:"source"`
	Started  time.Time `json:"started"`
	Complete bool      `json:"complete"`
	TrDir    string    `json:"transfer_dir,omitempty"` // Ordner der Übertragung im Cloud-Ordner
	Ack      bool      `json:"quittung_gelesen,omitempty"`
	Hidden   bool      `json:"ausgeblendet,omitempty"` // in „Bisherige Übertragungen“ weggeklickt
	Total    int       `json:"dateien,omitempty"`      // Aufnahmen auf der Karte (für die Quittung)
}

func setSessionTotal(fp string, n int) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	if s, ok := m[fp]; ok && s.Total != n {
		s.Total = n
		m[fp] = s
		writeJSON(filepath.Join(appDir, "sessions.json"), m)
	}
}

// Receipt ist die Quittung des Empfängers (quittung.json im Übertragungsordner).
type Receipt struct {
	Empfangen string `json:"empfangen"`
	Dateien   int    `json:"dateien"`
	Station   string `json:"station"`
	Zeitraum  string `json:"zeitraum"`
	// ab 0.9.11: alles liegt auf beiden Platten – erst dann dürfen SD-Karte und Festplatte
	// des Helfers formatiert werden (vorher: angekommen, aber erst eine Kopie)
	BeidePlatten bool   `json:"beide_platten,omitempty"`
	Komplett     string `json:"komplett,omitempty"`
	// Fingerabdruck der Karte (aus status.json): „beide Platten“ gilt nur für genau diese
	// Übertragung (ein wiederverwendeter Ordner bekommt sonst eine fremde Freigabe)
	Fingerabdruck string `json:"fingerabdruck,omitempty"`
}

// receiptBothValid: „beide Platten“ passt zur Übertragung fp (gleiche Karte, mindestens so
// viele Dateien wie auf der Karte). Die Dateizahl steht in sessions.json, sonst in status.json
// (dafür muss die Festplatte stecken); ist sie unbekannt, genügt der Fingerabdruck.
func receiptBothValid(r *Receipt, fp, sessionDir string) bool {
	if r == nil || !r.BeidePlatten || r.Fingerabdruck == "" || r.Fingerabdruck != fp {
		return false
	}
	cfgMu.Lock()
	total := loadSessions()[fp].Total
	cfgMu.Unlock()
	if total == 0 && sessionDir != "" {
		var sf statusFile
		if b, err := os.ReadFile(filepath.Join(sessionDir, "status.json")); err == nil && json.Unmarshal(b, &sf) == nil {
			total = sf.TotalFiles
		}
	}
	return total == 0 || r.Dateien >= total
}

// receiptFor: Quittung für die Anzeige. Quittung einer anderen Karte (wiederverwendeter
// Ordner): keine. Nicht passende Freigabe „beide Platten“: nur „angekommen“.
func receiptFor(trDir, fp, sessionDir string) *Receipt {
	r := readReceipt(trDir)
	if r == nil {
		return nil
	}
	if r.Fingerabdruck != "" && r.Fingerabdruck != fp {
		return nil
	}
	if r.BeidePlatten && !receiptBothValid(r, fp, sessionDir) {
		c := *r
		c.BeidePlatten, c.Komplett = false, ""
		return &c
	}
	return r
}

func readReceipt(trDir string) *Receipt {
	if trDir == "" {
		return nil
	}
	if name, ok := cloudName(trDir); ok {
		return cloudReceipt(name)
	}
	b, err := os.ReadFile(filepath.Join(trDir, "quittung.json"))
	if err != nil {
		return nil
	}
	var r Receipt
	if json.Unmarshal(b, &r) != nil || r.Empfangen == "" {
		return nil
	}
	return &r
}

func setSessionTransfer(fp, trDir string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	s := m[fp]
	s.TrDir = trDir
	m[fp] = s
	writeJSON(filepath.Join(appDir, "sessions.json"), m)
}

// receipts: Übertragungen mit Quittung, die der Helfer noch nicht bestätigt hat.
func receipts() []map[string]any {
	cfgMu.Lock()
	m := loadSessions()
	cfgMu.Unlock()
	out := []map[string]any{}
	for fp, s := range m {
		if s.Ack || s.TrDir == "" {
			continue
		}
		// Formatier-Freigabe erst, wenn alles auf beiden Platten liegt
		if r := receiptFor(s.TrDir, fp, s.Dir); r != nil && r.BeidePlatten {
			out = append(out, map[string]any{"id": fp, "name": filepath.Base(s.Dir), "quittung": r})
		}
	}
	return out
}

func ackReceipt(fp string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	if s, ok := m[fp]; ok {
		s.Ack = true
		m[fp] = s
		writeJSON(filepath.Join(appDir, "sessions.json"), m)
	}
}

var (
	cfgMu  sync.Mutex
	appDir string
	logger *log.Logger
)

func initAppDir() {
	base, err := os.UserConfigDir()
	if err != nil {
		base, _ = os.UserHomeDir()
	}
	appDir = filepath.Join(base, "CoBiS-Transfer")
	os.MkdirAll(appDir, 0o755)
	lf, err := os.OpenFile(filepath.Join(appDir, "cobis-transfer.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		logger = log.New(lf, "", log.LstdFlags)
	} else {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
}

func logf(format string, a ...any) { logger.Printf(format, a...) }

func loadConfig() Config {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	var c Config
	if b, err := os.ReadFile(filepath.Join(appDir, "config.json")); err == nil {
		json.Unmarshal(b, &c)
	}
	setLang(c.Lang)
	return c
}

func saveConfig(c Config) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if c.TargetDir != "" {
		if err := os.MkdirAll(c.TargetDir, 0o755); err != nil {
			if v := filepath.VolumeName(c.TargetDir); v != "" {
				if _, e := os.Stat(v + `\`); e != nil {
					return fmt.Errorf(tr("die Festplatte %s ist nicht angeschlossen. Bitte anschließen oder über „Festplatte wählen …“ eine andere wählen", "the hard drive %s is not connected. Please connect it or choose another one via “Choose hard drive …”"), v)
				}
			}
			return fmt.Errorf(tr("der Ordner %s kann nicht angelegt werden. Bitte über „Festplatte wählen …“ eine andere Festplatte wählen", "the folder %s cannot be created. Please choose another hard drive via “Choose hard drive …”"), c.TargetDir)
		}
	}
	return writeJSON(filepath.Join(appDir, "config.json"), c)
}

func writeJSON(p string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	perm := os.FileMode(0o644)
	if strings.HasPrefix(filepath.Clean(p), filepath.Clean(appDir)+string(filepath.Separator)) {
		perm = 0o600 // Einstellungen mit Zugangsdaten: nur für den eigenen Benutzer (Mac/Linux)
	}
	os.Remove(tmp) // WriteFile setzt die Rechte nur beim Anlegen
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync() // ab 0.9.26: nach Stromausfall keine leere Datei
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	// Windows: Umbenennen scheitert, solange ein Leser (Virenschutz, Statusabfrage) die Datei
	// offen hält – einige Male kurz wiederholen statt den neuen Stand still zu verlieren
	for i := 0; ; i++ {
		err = os.Rename(tmp, p)
		if err == nil || i >= 5 {
			break
		}
		time.Sleep(time.Duration(50*(i+1)) * time.Millisecond)
	}
	if err != nil {
		logf("Schreiben %s: %v", filepath.Base(p), err)
		os.Remove(tmp)
	}
	return err
}

func loadSessions() map[string]Session {
	m := map[string]Session{}
	p := filepath.Join(appDir, "sessions.json")
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &m); err != nil && len(b) > 0 {
			// beschädigt (z. B. Stromausfall): beiseitelegen statt beim nächsten Speichern
			// still zu überschreiben (ab 0.9.26)
			bak := p + ".defekt"
			if _, e := os.Stat(bak); e != nil {
				os.WriteFile(bak, b, 0o600)
			}
			logf("sessions.json beschädigt (%v) – Kopie in %s", err, filepath.Base(bak))
		}
	}
	return m
}

func lookupSession(fp string) string {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if s, ok := loadSessions()[fp]; ok {
		if st, err := os.Stat(s.Dir); err == nil && st.IsDir() {
			return s.Dir
		}
	}
	return ""
}

func saveSession(fp, dir, src string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	s := m[fp]
	if s.Dir == "" {
		s.Started = time.Now()
	}
	s.Dir, s.Source = dir, src
	s.Hidden = false // wieder benutzt → wieder anzeigen
	m[fp] = s
	writeJSON(filepath.Join(appDir, "sessions.json"), m)
}

func markSessionComplete(fp string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	s := m[fp]
	s.Complete = true
	m[fp] = s
	writeJSON(filepath.Join(appDir, "sessions.json"), m)
}

// openSessions liefert unterbrochene Übertragungen für den Hinweis „Fortsetzen“.
func openSessions() []Session {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	var out []Session
	for _, s := range loadSessions() {
		if !s.Complete {
			out = append(out, s)
		}
	}
	return out
}

// resolveTarget: Externe Festplatten bekommen unter Windows nicht immer denselben
// Laufwerksbuchstaben. Fehlt der Zielordner, wird derselbe Pfad auf den anderen
// Laufwerken gesucht und die Einstellung automatisch angepasst.
func resolveTarget(p string) string {
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	if len(p) < 3 || p[1] != ':' {
		return p
	}
	rest := p[2:]
	for _, r := range roots() {
		cand := filepath.Join(r[:2], rest)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			c := loadConfig()
			c.TargetDir = cand
			saveConfig(c)
			logf("Zielordner auf %s gefunden (vorher %s)", cand, p)
			moveSessionDrive(cand)
			return cand
		}
	}
	return p
}

// moveSessionDrive: Übertragungen auf dem alten Laufwerksbuchstaben umschreiben, wenn sie dort
// fehlen und auf dem neuen liegen (sonst „Festplatte nicht angeschlossen“, kein Fortsetzen und
// kein Platzschaffen für diese Übertragungen; ab 0.9.23).
func moveSessionDrive(target string) {
	if len(target) < 3 || target[1] != ':' {
		return
	}
	newVol := target[:2]
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	changed := false
	for fp, s := range m {
		if len(s.Dir) < 3 || s.Dir[1] != ':' || strings.EqualFold(s.Dir[:2], newVol) {
			continue
		}
		if _, err := os.Stat(s.Dir); err == nil {
			continue
		}
		cand := newVol + s.Dir[2:]
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			s.Dir = cand
			m[fp] = s
			changed = true
		}
	}
	if changed {
		writeJSON(filepath.Join(appDir, "sessions.json"), m)
	}
}

// relocateSessions: Übertragungen, deren Ordner fehlt, auf dem Laufwerk des (vorhandenen)
// Zielordners suchen – auch ohne Karte (Übersicht, „Hochladen fortsetzen“).
func relocateSessions() {
	t := resolveTarget(loadConfig().TargetDir) // Einstellung zeigt evtl. noch auf den alten Buchstaben
	if st, err := os.Stat(t); err == nil && st.IsDir() {
		moveSessionDrive(t)
	}
}

// hideSession: Eintrag aus „Bisherige Übertragungen“ ausblenden (Daten bleiben erhalten).
func hideSession(fp string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := loadSessions()
	if s, ok := m[fp]; ok {
		s.Hidden = true
		m[fp] = s
		writeJSON(filepath.Join(appDir, "sessions.json"), m)
	}
}
