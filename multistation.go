package main

// Mehrere Stationen pro Helfer (ab 0.8.5).
//
// Eine Programmdatei kann die Zugänge mehrerer Stationen enthalten (je Station ein
// eigenes Unterkonto). Welche Station eine Karte ist, ergibt sich aus dem
// Stationskürzel im Dateinamen (z. B. SMMK10-S15_20261101_…); fehlt es, fragt die
// Oberfläche kurz nach. Einzel-Dateien (nur eine Station) funktionieren wie bisher.

import (
	"fmt"
	"path/filepath"
	"strings"
)

// StationAccess: eine Station des Helfers mit ihrem Cloud-Zugang.
type StationAccess struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Cloud Access `json:"cloud"`
}

// PresetStation: Station im eingebauten Einrichtungsblock.
type PresetStation struct {
	Code string `json:"station"`
	Name string `json:"station_name"`
	Zug  string `json:"code"` // COBIS-… Zugangscode des Unterkontos
}

func (c Config) multi() bool { return len(c.Stations) > 1 }

// findStation sucht ein Kürzel unter den Stationen des Helfers.
func (c Config) findStation(code string) (StationAccess, bool) {
	code = strings.ToUpper(strings.TrimSpace(code))
	for _, s := range c.Stations {
		if strings.EqualFold(s.Code, code) {
			return s, true
		}
	}
	if code != "" && strings.EqualFold(c.StationCode, code) {
		return StationAccess{Code: c.StationCode, Name: c.StationName, Cloud: c.Cloud}, true
	}
	return StationAccess{}, false
}

// stationCodes: alle Kürzel des Helfers (mindestens die eingestellte Station).
func (c Config) stationCodes() []string {
	var out []string
	for _, s := range c.Stations {
		out = append(out, strings.ToUpper(s.Code))
	}
	if len(out) == 0 && c.StationCode != "" {
		out = append(out, strings.ToUpper(c.StationCode))
	}
	return out
}

// withStation: Konfiguration auf eine Station des Helfers umstellen.
func (c Config) withStation(code string) (Config, error) {
	s, ok := c.findStation(code)
	if !ok {
		return c, fmt.Errorf(tr("Station %s gehört nicht zu dieser Programmdatei", "station %s is not part of this program file"), code)
	}
	c.StationCode, c.StationName = s.Code, s.Name
	if !s.Cloud.Empty() {
		c.Cloud = s.Cloud
	}
	return c, nil
}

// accessFor: Cloud-Zugang für eine Station (Fallback: eingestellter Zugang).
func accessFor(code string) Access {
	c := loadConfig()
	if s, ok := c.findStation(code); ok && !s.Cloud.Empty() {
		return s.Cloud
	}
	return c.Cloud
}

// stationOfDir: Kürzel aus einem Sitzungsordner „S15_Darß_2026-11-01_…“.
func stationOfDir(dir string) string {
	b := filepath.Base(dir)
	if i := strings.LastIndexAny(b, `\/`); i >= 0 {
		b = b[i+1:]
	}
	if i := strings.Index(b, "_"); i > 0 {
		k := strings.ToUpper(b[:i])
		if (len(k) >= 2 && k[0] == 'S') || k == "TEST" {
			return k
		}
	}
	return ""
}

// cardStations: Stationskürzel, die in den Rekordernamen der Karte stehen.
func cardStations(recorders []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range recorders {
		if k := stationOfRecorder(r); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// sessionStationForSource: Station einer schon begonnenen Übertragung DIESER Karte – erkannt am
// Fingerabdruck der Aufnahmen, nicht am Laufwerk (ab 0.9.23: eine neue Karte einer anderen
// Station im selben Laufwerk bekam sonst die Station der alten Übertragung).
func sessionStationForSource(src string) string {
	wavs, _, err := scanSource(src)
	if err != nil || len(wavs) == 0 {
		return ""
	}
	cfgMu.Lock()
	m := loadSessions()
	cfgMu.Unlock()
	if s, ok := m[fingerprint(wavs)]; ok { // auch nach fertiger Umwandlung (Hochladen kann noch offen sein)
		return stationOfDir(s.Dir)
	}
	return ""
}

// stationsLabel: „S15 · Darß, S17 · Hiddensee“
func stationsLabel(c Config) string {
	if !c.multi() {
		return strings.TrimSpace(c.StationCode + " · " + c.StationName)
	}
	var p []string
	for _, s := range c.Stations {
		p = append(p, s.Code+" · "+s.Name)
	}
	return strings.Join(p, ", ")
}

// recordersOf: Rekorder-Präfixe der Aufnahmen (Teil vor _JJJJMMTT_hhmmss).
func recordersOf(wavs []srcFile) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range wavs {
		if _, p, ok := fileTime(w.Rel); ok && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
