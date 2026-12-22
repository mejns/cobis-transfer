package main

// Vorschau nach der Kartenauswahl: Was liegt auf der Karte? Passt sie zur Station?

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var stationInName = regexp.MustCompile(`(?i)(?:^|[-_ ])(S\d{1,3})(?:$|[-_ ])`)

func apiPreview(w http.ResponseWriter, r *http.Request) {
	src := normalizeSource(cleanSourcePath(r.URL.Query().Get("path"))) // wie beim Start (gleicher Pfad)
	logf("Vorschau: gewählt %q → %q", r.URL.Query().Get("path"), src)
	wavs, others, err := scanSource(src)
	if err != nil {
		errJSON(w, err)
		return
	}
	var size int64
	var first, last time.Time
	recs := map[string]bool{}
	inData, nFlac := 0, 0
	for _, f := range wavs {
		if strings.EqualFold(filepath.Ext(f.Rel), ".flac") {
			nFlac++
		}
		size += f.Size
		if strings.HasPrefix(strings.ToLower(f.Rel), "data/") {
			inData++
		}
		if t, p, ok := fileTime(f.Rel); ok {
			recs[p] = true
			if first.IsZero() || t.Before(first) {
				first = t
			}
			if t.After(last) {
				last = t
			}
		}
	}
	summaries, diags, configs := []string{}, []string{}, []string{}
	for _, o := range others {
		n := strings.ToLower(o.Rel)
		switch {
		case strings.HasSuffix(n, ".minidiags"):
			diags = append(diags, o.Rel)
		case strings.HasSuffix(n, ".miniconfig"):
			configs = append(configs, o.Rel)
		case strings.Contains(n, "summary") && strings.HasSuffix(n, ".txt"):
			summaries = append(summaries, o.Rel)
		}
	}
	recList, warnings := []string{}, []string{}
	cfg := loadConfig()
	if cfg.multi() {
		res := previewMulti(cfg, src, recs)
		res["wavs"], res["flacs"], res["bytes"] = len(wavs), nFlac, size
		res["summaries"], res["diags"], res["configs"], res["others"], res["source"] = summaries, diags, configs, len(others), src
		if !first.IsZero() {
			res["first"], res["last"] = first.Format("02.01.2006"), last.Format("02.01.2006")
		}
		ws := res["warnings"].([]string)
		if len(wavs) == 0 {
			ws = append(ws, msgNoRecordings())
		}
		if len(summaries) == 0 && len(wavs) > 0 {
			ws = append(ws, tr("Keine Summary-Logdatei gefunden.", "No summary log file found."))
		}
		res["warnings"] = ws
		okJSON(w, res)
		return
	}
	mismatch := map[string][]string{} // Stationskürzel aus Rekordername → Rekorder
	for rcd := range recs {
		recList = append(recList, rcd)
		if code := stationOfRecorder(rcd); code != "" && cfg.StationCode != "" && !strings.EqualFold(code, cfg.StationCode) {
			mismatch[code] = append(mismatch[code], rcd)
		}
	}
	sort.Strings(recList)
	suggest := ""
	for code, rs := range mismatch {
		sort.Strings(rs)
		warnings = append(warnings, tr("Die Aufnahmen stammen laut Rekordername ("+strings.Join(rs, ", ")+") von Station "+code+
			" – eingestellt ist aber "+cfg.StationCode+" "+cfg.StationName+".",
			"According to the recorder name ("+strings.Join(rs, ", ")+") the recordings are from station "+code+
				" – but this program is set to "+cfg.StationCode+" "+cfg.StationName+"."))
		suggest = code
	}
	if len(mismatch) != 1 {
		suggest = ""
	}
	if len(wavs) == 0 {
		warnings = append(warnings, msgNoRecordings())
	}
	_ = inData
	if len(summaries) == 0 && len(wavs) > 0 {
		warnings = append(warnings, tr("Keine Summary-Logdatei gefunden.", "No summary log file found."))
	}
	res := map[string]any{
		"wavs": len(wavs), "flacs": nFlac, "bytes": size, "recorders": recList,
		"summaries": summaries, "diags": diags, "configs": configs, "others": len(others), "warnings": warnings, "suggest": suggest, "source": src,
	}
	if !first.IsZero() {
		res["first"], res["last"] = first.Format("02.01.2006"), last.Format("02.01.2006")
	}
	okJSON(w, res)
}

// normalizeSource: Wurde der Ordner „Data“ der Karte gewählt, die Logs liegen aber eine
// Ebene höher (Kartenwurzel), wird automatisch die Kartenwurzel verwendet.
func normalizeSource(p string) string {
	if !strings.EqualFold(filepath.Base(p), "data") {
		return p
	}
	parent := filepath.Dir(p)
	ents, err := os.ReadDir(parent)
	if err != nil {
		return p
	}
	for _, e := range ents {
		n := strings.ToLower(e.Name())
		if !e.IsDir() && (strings.HasSuffix(n, "_summary.txt") || strings.HasSuffix(n, ".minidiags") || strings.HasSuffix(n, ".miniconfig")) {
			return parent
		}
	}
	return p
}

// previewMulti: Helfer mit mehreren Stationen – Station aus dem Dateinamen erkennen.
// station = erkannte Station; choose = Oberfläche muss kurz nachfragen.
func previewMulti(cfg Config, src string, recs map[string]bool) map[string]any {
	from := "datei" // woher die Station stammt: Dateiname oder begonnene Übertragung
	recList := []string{}
	for r := range recs {
		recList = append(recList, r)
	}
	sort.Strings(recList)
	warnings := []string{}
	ks := cardStations(recList)
	station, choose := "", false
	var foreign []string
	for _, k := range ks {
		if _, ok := cfg.findStation(k); !ok {
			foreign = append(foreign, k)
		}
	}
	switch {
	case len(foreign) > 0:
		warnings = append(warnings, tr("Laut Dateinamen stammen Aufnahmen von "+strings.Join(foreign, ", ")+
			" – diese Station gehört nicht zu deinem Programm. Bitte prüf die Karte und wähl unten die richtige Station.",
			"According to the file names, recordings are from "+strings.Join(foreign, ", ")+
				" – this station is not part of your program. Please check the card and choose the right station below."))
		choose = true
	case len(ks) == 1:
		station = ks[0]
	case len(ks) > 1:
		warnings = append(warnings, tr("Auf der Karte sind Aufnahmen mehrerer Stationen ("+strings.Join(ks, ", ")+"). Bitte pro Station eine eigene Karte übertragen.",
			"The card contains recordings from several stations ("+strings.Join(ks, ", ")+"). Please transfer one card per station."))
		choose = true
	default:
		if k := sessionStationForSource(src); k != "" {
			station, from = k, "sitzung"
		} else {
			choose = true
		}
	}
	return map[string]any{"recorders": recList, "warnings": warnings, "station": station, "choose": choose, "suggest": "", "station_quelle": from}
}

func msgNoRecordings() string {
	return tr("Keine Aufnahmen (WAV/FLAC) gefunden. Bitte das Laufwerk der SD-Karte wählen (dort liegt der Ordner „Data“).",
		"No recordings (WAV/FLAC) found. Please choose the drive of the SD card (it contains the folder “Data”).")
}
