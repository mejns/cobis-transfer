package main

// Abschlussbericht: manifest.json (maschinenlesbar, mit Prüfsummen für Ralph),
// bericht.json und Bericht.txt (für Menschen). Wertet auch die Song-Meter-Logs aus.

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type LogSummary struct {
	Datei     string    `json:"datei"`
	Zeilen    int       `json:"zeilen"`
	SpannungV []float64 `json:"spannung_min_max_letzte,omitempty"`
	TempC     []float64 `json:"temperatur_min_max,omitempty"`
	Neustarts int       `json:"neustarts"` // wiederholte Kopfzeilen = Neustarts des Rekorders
}

type Gap struct {
	Von     string  `json:"von"`
	Bis     string  `json:"bis"`
	Stunden float64 `json:"stunden"`
}

type Report struct {
	Version        string       `json:"version"`
	Erstellt       string       `json:"erstellt"`
	Station        string       `json:"station"`
	StationName    string       `json:"station_name"`
	Helfer         string       `json:"helfer,omitempty"`
	Rekorder       string       `json:"rekorder_praefix,omitempty"`
	Fingerabdruck  string       `json:"fingerabdruck"`
	ErsteAufnahme  string       `json:"erste_aufnahme,omitempty"`
	LetzteAufnahme string       `json:"letzte_aufnahme,omitempty"`
	DateienGesamt  int          `json:"dateien_gesamt"`
	Ok             int          `json:"ok"`
	Repariert      int          `json:"repariert"`
	Unbrauchbar    int          `json:"unbrauchbar"`
	Fehler         int          `json:"fehler"`
	WavBytes       int64        `json:"wav_bytes"`
	FlacBytes      int64        `json:"flac_bytes"`
	Luecken        []Gap        `json:"aufnahmeluecken,omitempty"`
	Logs           []LogSummary `json:"logs,omitempty"`
	Diagnosen      []string     `json:"minidiags,omitempty"` // automatische Diagnosedateien = unerwartete Neustarts
}

func writeReport(dir string, cfg Config, wavs []srcFile, st map[string]FileEntry, first, last time.Time, prefix, fp string) error {
	r := Report{
		Version: appVersion, Erstellt: time.Now().Format(time.RFC3339),
		Station: cfg.StationCode, StationName: cfg.StationName, Helfer: cfg.Helper,
		Rekorder: prefix, Fingerabdruck: fp, DateienGesamt: len(wavs),
	}
	if !first.IsZero() {
		r.ErsteAufnahme = first.Format("2006-01-02 15:04:05")
		r.LetzteAufnahme = last.Format("2006-01-02 15:04:05")
	}
	var entries []FileEntry
	for _, w := range wavs {
		e, ok := st[w.Rel]
		if !ok {
			e = FileEntry{Rel: w.Rel, Status: "fehler", Error: "nicht verarbeitet", WavSize: w.Size}
		}
		e.Lokal = "" // Ablage auf der Helfer-Platte ist für Ralph ohne Belang
		entries = append(entries, e)
		r.WavBytes += e.WavSize
		r.FlacBytes += e.Bytes
		switch e.Status {
		case "ok":
			r.Ok++
		case "repariert":
			r.Repariert++
		case "unbrauchbar":
			r.Unbrauchbar++
		default:
			r.Fehler++
		}
	}
	r.Luecken = findGaps(wavs, 2*time.Hour)
	r.Logs = summarizeLogs(filepath.Join(dir, "logs"))
	r.Diagnosen = findDiags(filepath.Join(dir, "logs"))

	if err := writeJSON(filepath.Join(dir, "manifest.json"), map[string]any{
		"station": cfg.StationCode, "fingerabdruck": fp, "dateien": entries,
	}); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "bericht.json"), r); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "Bericht.txt"), []byte(reportText(r, entries)), 0o644)
}

func reportText(r Report, entries []FileEntry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CoBiS-Sender – Bericht\r\n======================\r\n\r\n")
	fmt.Fprintf(&b, "Station:        %s %s\r\n", r.Station, r.StationName)
	if r.Helfer != "" {
		fmt.Fprintf(&b, "Bearbeitet von: %s\r\n", r.Helfer)
	}
	fmt.Fprintf(&b, "Rekorder:       %s\r\n", r.Rekorder)
	fmt.Fprintf(&b, "Zeitraum:       %s bis %s\r\n", r.ErsteAufnahme, r.LetzteAufnahme)
	fmt.Fprintf(&b, "Dateien:        %d (ok %d, repariert %d, unbrauchbar %d, Fehler %d)\r\n",
		r.DateienGesamt, r.Ok, r.Repariert, r.Unbrauchbar, r.Fehler)
	ratio := 0.0
	if r.WavBytes > 0 {
		ratio = 100 * float64(r.FlacBytes) / float64(r.WavBytes)
	}
	fmt.Fprintf(&b, "Datenmenge:     Quelle %s → FLAC %s (%.0f %%)\r\n\r\n", human(r.WavBytes), human(r.FlacBytes), ratio)

	if len(r.Luecken) > 0 {
		fmt.Fprintf(&b, "Aufnahmelücken über 2 Stunden:\r\n")
		for _, g := range r.Luecken {
			fmt.Fprintf(&b, "  %s bis %s (%.1f h)\r\n", g.Von, g.Bis, g.Stunden)
		}
		b.WriteString("\r\n")
	}
	for _, l := range r.Logs {
		fmt.Fprintf(&b, "Log %s: %d Einträge", l.Datei, l.Zeilen)
		if len(l.SpannungV) == 3 {
			fmt.Fprintf(&b, ", Spannung min %.2f / max %.2f / zuletzt %.2f V", l.SpannungV[0], l.SpannungV[1], l.SpannungV[2])
		}
		if len(l.TempC) == 2 {
			fmt.Fprintf(&b, ", Temperatur %.1f bis %.1f °C", l.TempC[0], l.TempC[1])
		}
		if l.Neustarts > 0 {
			fmt.Fprintf(&b, ", %d Neustart(s) im Log", l.Neustarts)
		}
		b.WriteString("\r\n")
	}
	if len(r.Diagnosen) > 0 {
		fmt.Fprintf(&b, "\r\nDiagnosedateien (.minidiags, entstehen u. a. nach unerwartetem Neustart/Spannungseinbruch):\r\n")
		for _, d := range r.Diagnosen {
			fmt.Fprintf(&b, "  %s\r\n", d)
		}
	}
	var bad []FileEntry
	for _, e := range entries {
		if e.Status != "ok" {
			bad = append(bad, e)
		}
	}
	if len(bad) > 0 {
		b.WriteString("\r\nAuffällige Dateien:\r\n")
		for _, e := range bad {
			msg := e.Error
			if len(e.Repairs) > 0 {
				msg = strings.Join(e.Repairs, "; ")
			}
			fmt.Fprintf(&b, "  [%s] %s – %s\r\n", e.Status, e.Rel, msg)
		}
	}
	return b.String()
}

func findGaps(wavs []srcFile, limit time.Duration) []Gap {
	var ts []time.Time
	for _, w := range wavs {
		if t, _, ok := fileTime(w.Rel); ok {
			ts = append(ts, t)
		}
	}
	sort.Slice(ts, func(a, b int) bool { return ts[a].Before(ts[b]) })
	var gaps []Gap
	for i := 1; i < len(ts); i++ {
		if d := ts[i].Sub(ts[i-1]); d > limit {
			gaps = append(gaps, Gap{
				Von: ts[i-1].Format("02.01.2006 15:04"), Bis: ts[i].Format("02.01.2006 15:04"),
				Stunden: float64(int(d.Hours()*10)) / 10,
			})
		}
	}
	return gaps
}

// summarizeLogs liest Song-Meter-Summary-Dateien (CSV) möglichst tolerant aus.
func summarizeLogs(dir string) []LogSummary {
	var out []LogSummary
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		n := strings.ToLower(d.Name())
		if !strings.Contains(n, "summary") || !(strings.HasSuffix(n, ".txt") || strings.HasSuffix(n, ".csv")) {
			return nil
		}
		if s, ok := parseSummary(p); ok {
			rel, _ := filepath.Rel(dir, p)
			s.Datei = filepath.ToSlash(rel)
			out = append(out, s)
		}
		return nil
	})
	return out
}

func parseSummary(p string) (LogSummary, bool) {
	f, err := os.Open(p)
	if err != nil {
		return LogSummary{}, false
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	hdr, err := r.Read()
	if err != nil {
		return LogSummary{}, false
	}
	vi, ti := -1, -1
	for i, h := range hdr {
		u := strings.ToUpper(h)
		if vi < 0 && (strings.Contains(u, "POWER") || strings.Contains(u, "BATT") || strings.Contains(u, "VOLT")) {
			vi = i
		}
		if ti < 0 && strings.Contains(u, "TEMP") {
			ti = i
		}
	}
	s := LogSummary{}
	vmin, vmax, vlast, tmin, tmax := 1e9, -1e9, 0.0, 1e9, -1e9
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				continue // kaputte Zeile überspringen
			}
			break // Lesefehler (Platte weg, defekter Sektor): nicht endlos wiederholen
		}
		if len(rec) > 0 && len(hdr) > 0 && strings.TrimSpace(rec[0]) == strings.TrimSpace(hdr[0]) {
			s.Neustarts++
			continue
		}
		s.Zeilen++
		if v, ok := num(rec, vi); ok {
			vmin, vmax, vlast = min(vmin, v), max(vmax, v), v
		}
		if t, ok := num(rec, ti); ok {
			tmin, tmax = min(tmin, t), max(tmax, t)
		}
	}
	if vmax > -1e9 {
		s.SpannungV = []float64{vmin, vmax, vlast}
	}
	if tmax > -1e9 {
		s.TempC = []float64{tmin, tmax}
	}
	return s, s.Zeilen > 0
}

func num(rec []string, i int) (float64, bool) {
	if i < 0 || i >= len(rec) {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(rec[i], ",", ".")), 64)
	return v, err == nil
}

// findDiags listet .minidiags-Dateien mit lesbarem Zeitpunkt aus dem Dateinamen.
func findDiags(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".minidiags") {
			return nil
		}
		label := d.Name()
		if t, _, ok := fileTime(d.Name()); ok {
			label = t.Format("02.01.2006 15:04") + "  (" + d.Name() + ")"
		}
		out = append(out, label)
		return nil
	})
	sort.Strings(out)
	return out
}
