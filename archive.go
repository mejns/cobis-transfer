package main

// Archivstruktur bei Ralph (abgestimmt 25.11.2026):
//
//   <Hauptordner>/JJJJ/JJJJ_KÜR/MM-MM/<Audiodatei>          Audio nach Aufnahme-Quartal
//   <Hauptordner>/JJJJ/JJJJ_KÜR/JJJJMMTT_<Logdatei>          Logs, Datum = letzter Eintrag
//   <Hauptordner>/../Berichte/JJJJ/JJJJ_KÜR/JJJJMMTT_Sxx_Bericht.txt
//   <Hauptordner>/../defekte Files/JJJJ/JJJJ_KÜR/MM-MM/<Original>
//
// Gleich benannte Dateien mit anderem Inhalt werden nie stillschweigend überschrieben:
// Ralph entscheidet im Panel (behalten als _2 / überschreiben / neue verwerfen).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Stationskürzel laut Tabelle „aktive_Standorte_Details“ (Spalte Kürzel).
var stationKuerzel = map[string]string{
	"S1": "GRO", "S2": "MEL", "S3": "GLB", "S4": "HLG", "S5": "SOG", "S6": "FEH", "S7": "DSK",
	"S8": "AMR", "S9": "BOR", "S10": "SPI", "S11": "NEY", "S12": "SYS", "S13": "SKA", "S14": "NIG",
	"S15": "DAO", "S16": "KAR", "S17": "HIS", "S18": "KIO", "S19": "SMH", "S20": "SAA", "S21": "SPB",
	"S22": "USD", "S23": "BOT", "S25": "TRI", "S26": "HUS", "S32": "ALF",
	"ALF": "ALF", "USD": "USD", // alte Kürzel ohne Sxx (vor 30.11.2026)
}

// stationOfRecorder liefert das Stationskürzel (Sxx) aus dem Dateinamen-Präfix, z. B.
// „SMMK10-S10“ → S10. Der Rekordername (SMMK…) sagt nichts über die Station aus.
func stationOfRecorder(rcd string) string {
	if m := stationInName.FindStringSubmatch(rcd); m != nil {
		// Führende Nullen weg: Rekorder heißen teils „-S05“, intern gilt „S5“.
		if n, err := strconv.Atoi(m[1][1:]); err == nil {
			return "S" + strconv.Itoa(n)
		}
		return strings.ToUpper(m[1])
	}
	return ""
}

func stationShort(code string) string {
	if k, ok := stationKuerzel[strings.ToUpper(strings.TrimSpace(code))]; ok {
		return k
	}
	return safeName(code)
}

func quarterDir(m time.Month) string {
	return [...]string{"01-03", "04-06", "07-09", "10-12"}[(int(m)-1)/3]
}

func stationYearDir(year int, short string) string {
	return filepath.Join(fmt.Sprint(year), fmt.Sprintf("%d_%s", year, short))
}

// archiveSiblings: Ordner „Berichte“ und „defekte Files“ eine Ebene über dem Hauptordner.
func archiveSiblings(main string) (berichte, defekt string) {
	parent := filepath.Dir(filepath.Clean(main))
	return filepath.Join(parent, "Berichte"), filepath.Join(parent, "defekte Files")
}

func isDriveRoot(p string) bool {
	c := filepath.Clean(p)
	return filepath.Dir(c) == c
}

var dateLayouts = []string{"2006-Jan-02", "2006-01-02", "2006/01/02", "02.01.2006", "2006-1-2", "20060102", "Jan-02-2006", "02-Jan-2006"}

// logDate: Summary → Datum der letzten Zeile; sonst Datum im Dateinamen; sonst Änderungsdatum.
func logDate(path string) time.Time {
	name := filepath.Base(path)
	if strings.Contains(strings.ToLower(name), "summary") {
		if t, ok := lastSummaryDate(path); ok {
			return t
		}
	}
	if t, _, ok := fileTime(name); ok {
		return t
	}
	if m := regexp.MustCompile(`(\d{8})`).FindStringSubmatch(name); m != nil {
		if t, err := time.Parse("20060102", m[1]); err == nil && t.Year() > 2000 {
			return t
		}
	}
	if st, err := os.Stat(path); err == nil {
		return st.ModTime()
	}
	return time.Now()
}

func lastSummaryDate(path string) (time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var last time.Time
	ok := false
	for sc.Scan() {
		first := strings.TrimSpace(strings.SplitN(sc.Text(), ",", 2)[0])
		for _, l := range dateLayouts {
			if t, err := time.Parse(l, first); err == nil {
				last, ok = t, true
				break
			}
		}
	}
	return last, ok
}

// ---- Konflikte (gleicher Name, anderer Inhalt) ----

type Conflict struct {
	ID      string `json:"id"`
	Station string `json:"station"`
	Session string `json:"sitzung"`
	File    string `json:"datei"`
	Target  string `json:"ziel"`
	OldSize int64  `json:"groesse_vorhanden"`
	OldTime string `json:"datum_vorhanden"`
	NewSize int64  `json:"groesse_neu"`
	Seen    string `json:"gemeldet"`
}

var (
	decMu     sync.Mutex
	decisions map[string]string // id → keep2 | overwrite | discard
)

func decisionsPath() string { return filepath.Join(appDir, "entscheidungen.json") }

func getDecision(id string) string {
	decMu.Lock()
	defer decMu.Unlock()
	if decisions == nil {
		decisions = map[string]string{}
		if b, err := os.ReadFile(decisionsPath()); err == nil {
			json.Unmarshal(b, &decisions)
		}
	}
	return decisions[id]
}

func setDecision(id, action string) {
	getDecision("") // laden
	decMu.Lock()
	decisions[id] = action
	m := make(map[string]string, len(decisions))
	for k, v := range decisions {
		m[k] = v
	}
	decMu.Unlock()
	writeJSON(decisionsPath(), m)
}

// mergeDecisions übernimmt Entscheidungen aus der Cloud, die hier fehlen (lokale gelten bei
// Widerspruch – sie sind auf diesem Rechner getroffen und noch nicht hochgeladen). Liefert
// den zusammengeführten Stand.
func mergeDecisions(cloud map[string]string) map[string]string {
	getDecision("") // laden
	decMu.Lock()
	changed := false
	for k, v := range cloud {
		if _, ok := decisions[k]; !ok && k != "" {
			decisions[k] = v
			changed = true
		}
	}
	m := make(map[string]string, len(decisions))
	for k, v := range decisions {
		if k != "" {
			m[k] = v
		}
	}
	decMu.Unlock()
	if changed {
		writeJSON(decisionsPath(), m)
	}
	return m
}

// placeResult beschreibt, was mit einer Datei auf einer Platte passiert ist.
type placeResult int

const (
	placedOK placeResult = iota
	placedConflict
	placedError
)

// place sichert src (Prüfsumme sha) nach dst. Bei Namensgleichheit mit anderem Inhalt
// wird je nach Entscheidung verfahren oder ein Konflikt gemeldet.
func (r *Receiver) place(src, dst, sha string, c Conflict) (placeResult, string, error) {
	if fi, err := os.Stat(dst); err == nil {
		if sumMatches(dst, sha) {
			return placedOK, dst, nil
		}
		switch getDecision(c.ID) {
		case "discard":
			return placedOK, "", nil
		case "overwrite":
			// weiter unten normal kopieren (ersetzt die vorhandene Datei)
		case "keep2":
			dst = altName(dst, sha)
			if sumMatches(dst, sha) {
				return placedOK, dst, nil
			}
		default:
			c.Target, c.OldSize, c.NewSize = dst, fi.Size(), 0
			if s, err := os.Stat(src); err == nil {
				c.NewSize = s.Size()
			}
			c.OldTime = fi.ModTime().Format("02.01.2006 15:04")
			c.Seen = time.Now().Format("02.01. 15:04")
			r.addConflict(c)
			return placedConflict, "", nil
		}
	}
	if err := copyVerified(src, dst, sha); err != nil {
		return placedError, "", err
	}
	return placedOK, dst, nil
}

// altName: datei.flac → datei_2.flac (oder _3 …), freie oder bereits identische Variante.
func altName(p, sha string) string {
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; i < 100; i++ {
		cand := fmt.Sprintf("%s_%d%s", base, i, ext)
		if _, err := os.Stat(cand); err != nil {
			return cand
		}
		if sumMatches(cand, sha) {
			return cand
		}
	}
	return base + "_x" + ext
}

// beginConflicts/endConflicts: Konflikte werden in jedem Durchlauf neu erkannt; am Ende
// gilt nur, was in diesem Durchlauf noch offen war.
func (r *Receiver) beginConflicts() {
	r.mu.Lock()
	r.seen = map[string]Conflict{}
	r.mu.Unlock()
}

func (r *Receiver) endConflicts() {
	r.mu.Lock()
	if r.seen != nil {
		r.conflicts, r.seen = r.seen, nil
	}
	r.mu.Unlock()
}

// pendingFor: offene Konflikte einer Übertragung im laufenden Durchlauf.
func (r *Receiver) pendingFor(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	src := r.seen
	if src == nil {
		src = r.conflicts
	}
	n := 0
	for _, c := range src {
		if c.Session == key {
			n++
		}
	}
	return n
}

func (r *Receiver) addConflict(c Conflict) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conflicts == nil {
		r.conflicts = map[string]Conflict{}
	}
	if r.seen != nil {
		r.seen[c.ID] = c
	}
	_, known := r.conflicts[c.ID]
	r.conflicts[c.ID] = c
	if r.announced == nil {
		r.announced = map[string]bool{}
	}
	if !known && !r.announced[c.ID] {
		r.announced[c.ID] = true
		go r.event("konflikt", "Gleicher Dateiname, anderer Inhalt – bitte entscheiden: "+filepath.Base(c.File)+" ("+c.Station+")")
	}
}

func (r *Receiver) decide(id, action string, all bool) {
	r.mu.Lock()
	var ids []string
	for k := range r.conflicts {
		if all || k == id {
			ids = append(ids, k)
		}
	}
	for _, k := range ids {
		delete(r.conflicts, k)
		delete(r.seen, k)
	}
	r.mu.Unlock()
	for _, k := range ids {
		setDecision(k, action)
	}
	label := map[string]string{"keep2": "beide behalten (_2)", "overwrite": "überschreiben", "discard": "neue verwerfen"}[action]
	r.event("info", fmt.Sprintf("Entscheidung für %d Datei(en): %s", len(ids), label))
	go r.scanOnce()
}
