package main

// Empfänger-Modus (Ralph): überwacht den Eingangsordner, sichert jede fertige
// FLAC-Datei auf Platte 1 UND Platte 2, prüft beide Kopien per SHA-256 gegen das
// Protokoll des Helfers und zeigt pro Station den Fortschritt. Löscht nichts.
//
// Quelle ist vorerst ein Ordner (z. B. per Nextcloud-/OneDrive-Programm synchronisiert
// oder der Zielordner der Helfer-App beim Testen). Später kommt hier der direkte
// Download aus der Cloud (WebDAV) dazu.

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type RecvConfig struct {
	InboxDir string `json:"eingang,omitempty"` // alt: lokaler/synchronisierter Ordner (nur Tests)
	Disk1    string `json:"platte1"`
	Disk2    string `json:"platte2"`
	// Volume-Seriennummern der Platten (diskid.go); leer = noch nicht bekannt.
	Disk1ID string `json:"platte1_id,omitempty"`
	Disk2ID string `json:"platte2_id,omitempty"`
	// Alle Platten, die schon einmal Platte 1 oder 2 waren (Seriennummer → Rolle, seit).
	Known map[string]string `json:"platten_bekannt,omitempty"`
	Cloud Access            `json:"cloud"` // Hauptzugang zum Cloud-Speicher
	// CloudTB: Größe des Cloud-Speichers laut Tarif (Hetzner meldet sie nicht); 0 = 1 TB (BX11).
	CloudTB float64 `json:"cloud_tb,omitempty"`
}

type RecvSession struct {
	Key          string    `json:"key"` // Ordnername der Sitzung
	Station      string    `json:"station"`
	StationName  string    `json:"station_name"`
	Helper       string    `json:"helfer"`
	Recorder     string    `json:"rekorder"`
	FirstFile    string    `json:"erste_aufnahme"`
	LastFile     string    `json:"letzte_aufnahme"`
	HelperPhase  string    `json:"phase_helfer"`
	HelperUpdate string    `json:"aktualisiert_helfer"`
	TotalFiles   int       `json:"dateien_gesamt"`
	Arrived      int       `json:"angekommen"`
	Secured      int       `json:"gesichert"`
	Secured2     int       `json:"gesichert2"`
	Unusable     int       `json:"unbrauchbar"`
	Repaired     int       `json:"repariert"`
	BadCopies    int       `json:"pruefsummenfehler"`
	TotalBytes   int64     `json:"wav_bytes_gesamt"`
	FlacBytes    int64     `json:"flac_bytes_gesichert"`
	FirstSeen    time.Time `json:"zuerst_gesehen"`
	Complete     bool      `json:"komplett"`
	Note         string    `json:"hinweis"`
	Uploaded     int       `json:"hochgeladen"` // vom Helfer in der Cloud angekommen (inkl. schon gesicherter)
	NoDisk1      bool      `json:"platte1_fehlt"`
	CloudWait    bool      `json:"cloud_wartet"`
	Folder       string    `json:"ordner"`
}

type RecvEvent struct {
	TS   string `json:"ts,omitempty"` // RFC3339 (dauerhafter Verlauf)
	Time string `json:"zeit"`
	Kind string `json:"art"` // neu | komplett | fehler | info
	Text string `json:"text"`
	ID   int64  `json:"id"`
	// ab 0.8.7: Bezug zur Übertragung (für den Verlauf je Station)
	Key         string `json:"key,omitempty"`
	Station     string `json:"station,omitempty"`
	StationName string `json:"station_name,omitempty"`
	Was         string `json:"was,omitempty"` // kurze Beschreibung ohne Stationsname
	Von         string `json:"von,omitempty"`
	Bis         string `json:"bis,omitempty"`
	Dateien     int    `json:"dateien,omitempty"`
}

type Receiver struct {
	mu        sync.Mutex
	sessions  map[string]*RecvSession
	events    []RecvEvent
	nextID    int64
	busy      string
	disk      [2]string // Status je Platte
	lastScan  time.Time
	conflicts map[string]Conflict
	announced map[string]bool
	inbox     string
	evChanged bool       // Verlauf seit letzter Veröffentlichung geändert
	ralph     *RalphInfo // nur Beobachter: letzte Meldung von Ralphs Empfänger
	cloud     *CloudInfo // Was liegt gerade in der Cloud (ab 0.8.7)
}

var recv = &Receiver{sessions: map[string]*RecvSession{}}

var scanMu sync.Mutex // verhindert parallele Durchläufe

func recvConfigPath() string { return filepath.Join(appDir, recvFile("empfaenger.json")) }

func loadRecvConfig() RecvConfig {
	var c RecvConfig
	if b, err := os.ReadFile(recvConfigPath()); err == nil {
		json.Unmarshal(b, &c)
	}
	return c
}

func saveRecvConfig(c RecvConfig) error { return writeJSON(recvConfigPath(), c) }

func (r *Receiver) event(kind, text string) { r.eventFor(kind, text, "", nil) }

// sevent: Ereignis einer Übertragung (Station, Zeitraum, Dateizahl werden mitgeschrieben).
func (r *Receiver) sevent(kind string, s *RecvSession, was, text string) {
	r.eventFor(kind, text, was, s)
}

func (r *Receiver) eventFor(kind, text, was string, s *RecvSession) {
	r.mu.Lock()
	r.nextID++
	now := time.Now()
	e := RecvEvent{TS: now.Format(time.RFC3339), Time: now.Format("02.01.06 15:04"), Kind: kind, Text: text, ID: r.nextID, Was: was}
	if s != nil {
		e.Key, e.Station, e.StationName = s.Key, s.Station, s.StationName
		e.Von, e.Bis, e.Dateien = s.FirstFile, s.LastFile, s.TotalFiles
	}
	r.events = append(r.events, e)
	if len(r.events) > maxEvents {
		r.events = r.events[len(r.events)-maxEvents:]
	}
	r.evChanged = true
	r.mu.Unlock()
	appendVerlauf(e)
	logf("[%s] %s", kind, text)
	if f, err := os.OpenFile(filepath.Join(appDir, "ereignisse.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "%s\t%s\t%s\n", time.Now().Format(time.RFC3339), kind, text)
		f.Close()
	}
}

func (r *Receiver) Snapshot() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []RecvSession
	for _, s := range r.sessions {
		list = append(list, *s)
	}
	sort.Slice(list, func(a, b int) bool { return list[a].Key < list[b].Key })
	cl := []Conflict{}
	for _, c := range r.conflicts {
		cl = append(cl, c)
	}
	sort.Slice(cl, func(a, b int) bool { return cl[a].ID < cl[b].ID })
	return map[string]any{
		"conflicts":  cl,
		"sessions":   list,
		"events":     lastEvents(r.events, 1000),
		"busy":       r.busy,
		"disks":      r.disk,
		"inbox":      r.inbox,
		"last_scan":  r.lastScan.Format("15:04:05"),
		"beobachter": observer,
		"ralph":      r.ralph,
		"cloud":      r.cloud,
	}
}

// Loop prüft regelmäßig die Cloud (bzw. den Eingangsordner).
func (r *Receiver) Loop() {
	r.loadVerlauf()
	if observer {
		r.observeLoop()
		return
	}
	r.loadLedgerSessions()
	for {
		more := r.scanOnce()
		switch {
		case more:
			time.Sleep(2 * time.Second)
		case !loadRecvConfig().Cloud.Empty():
			time.Sleep(2 * time.Minute)
		default:
			time.Sleep(10 * time.Second)
		}
	}
}

func diskOK(p string) (string, bool) {
	if strings.TrimSpace(p) == "" {
		return "nicht eingerichtet", false
	}
	st, err := os.Stat(p)
	if err != nil || !st.IsDir() {
		return "nicht erreichbar (Platte angeschlossen?)", false
	}
	if free, ok := freeSpace(p); ok {
		return "ok, frei " + human(int64(free)), true
	}
	return "ok", true
}

// findSessions: Ordner mit status.json oder state.jsonl (bis 3 Ebenen tief).
func findSessions(root string) []string {
	var out []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if _, err := os.Stat(filepath.Join(dir, "state.jsonl")); err == nil {
			out = append(out, dir)
			return
		}
		if _, err := os.Stat(filepath.Join(dir, "status.json")); err == nil {
			out = append(out, dir)
			return
		}
		if depth == 0 {
			return
		}
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				walk(filepath.Join(dir, e.Name()), depth-1)
			}
		}
	}
	walk(root, 3)
	return out
}

func (r *Receiver) scanOnce() (more bool) {
	scanMu.Lock()
	defer scanMu.Unlock()
	cfg := loadRecvConfig()
	var s1, s2 diskState
	cfg, s1, s2 = r.checkDisks(cfg)
	d1, ok1 := s1.Msg, s1.OK
	d2, ok2 := s2.Msg, s2.OK
	if ok1 && isDriveRoot(cfg.Disk1) {
		d1, ok1 = "wähl einen Unterordner (z. B. E:\\CoBiS_Audio), nicht das ganze Laufwerk", false
	}
	if ok1 && ok2 && sameDisk(cfg.Disk1, cfg.Disk2) {
		d2, ok2 = "gleiche Festplatte wie Platte 1 – wähl eine andere", false
	}
	if ok2 && isDriveRoot(cfg.Disk2) {
		d2, ok2 = "wähl einen Unterordner (z. B. F:\\CoBiS_Audio), nicht das ganze Laufwerk", false
	}
	r.mu.Lock()
	r.disk = [2]string{d1, d2}
	r.lastScan = time.Now()
	r.mu.Unlock()
	if !cfg.Cloud.Empty() {
		defer r.publish(cfg)
		defer r.surveyCloud(cfg, false)
		if !ok1 {
			r.setInbox("verbunden – wartet auf Platte 1")
			return false
		}
		sessions, m, err := r.syncCloud(cfg)
		if err != nil {
			r.setInbox("Fehler: " + err.Error())
			return false
		}
		r.setInbox("ok")
		for _, cs := range sessions {
			if _, err := os.Stat(filepath.Join(cs.local, "state.jsonl")); err == nil {
				r.processSession(cs.local, cfg, ok1, ok2)
			}
		}
		r.cleanupCloud(cfg, sessions)
		r.persist()
		return m
	}
	inboxSt := "ok"
	if cfg.InboxDir == "" {
		inboxSt = "nicht eingerichtet"
	} else if st, err := os.Stat(cfg.InboxDir); err != nil || !st.IsDir() {
		inboxSt = "Ordner nicht gefunden – wähl ihn über „Wählen …“ auf diesem Rechner"
	}
	r.setInbox(inboxSt)
	if inboxSt != "ok" {
		return false
	}
	for _, dir := range findSessions(cfg.InboxDir) {
		r.processSession(dir, cfg, ok1, ok2)
	}
	return false
}

func readStatus(dir string) statusFile {
	var s statusFile
	if b, err := os.ReadFile(filepath.Join(dir, "status.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func ledgerPath(key string) string {
	return filepath.Join(appDir, "gesichert", safeName(key)+".jsonl")
}

type ledgerEntry struct{ sha, rel string }

// loadLedgers: Platte 1 (<key>.jsonl: datei\tsha\trel) und Platte 2 (<key>.p2.jsonl: datei\tsha).
// Alte Einträge ohne rel stammen aus Versionen, die nur bei beiden Platten gesichert haben.
func loadLedgers(key string) (map[string]ledgerEntry, map[string]string) {
	l1, l2 := map[string]ledgerEntry{}, map[string]string{}
	if b, err := os.ReadFile(ledgerPath(key)); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			p := strings.Split(line, "\t")
			switch len(p) {
			case 2:
				l1[p[0]] = ledgerEntry{sha: p[1]}
				l2[p[0]] = p[1]
			case 3:
				l1[p[0]] = ledgerEntry{sha: p[1], rel: p[2]}
			}
		}
	}
	if b, err := os.ReadFile(ledgerPath(key + ".p2")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if p := strings.SplitN(line, "\t", 2); len(p) == 2 {
				l2[p[0]] = p[1]
			}
		}
	}
	return l1, l2
}

func (r *Receiver) loadLedgerSessions() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b, err := os.ReadFile(filepath.Join(appDir, "sitzungen.json")); err == nil {
		var list []*RecvSession
		if json.Unmarshal(b, &list) == nil {
			for _, s := range list {
				r.sessions[s.Key] = s
			}
		}
	}
}

func (r *Receiver) persist() {
	r.mu.Lock()
	var list []*RecvSession
	for _, s := range r.sessions {
		c := *s
		list = append(list, &c)
	}
	r.mu.Unlock()
	writeJSON(filepath.Join(appDir, "sitzungen.json"), list)
}

func (r *Receiver) processSession(dir string, cfg RecvConfig, ok1, ok2 bool) {
	key := filepath.Base(dir)
	st := readStatus(dir)
	state := loadState(filepath.Join(dir, "state.jsonl"))
	led1, led2 := loadLedgers(key)

	r.mu.Lock()
	s, known := r.sessions[key]
	if !known {
		s = &RecvSession{Key: key, FirstSeen: time.Now()}
		r.sessions[key] = s
	}
	if st.Station != "" {
		s.Station, s.StationName, s.Helper, s.Recorder = st.Station, st.StationName, st.Helper, st.Recorder
		s.FirstFile, s.LastFile, s.HelperPhase, s.HelperUpdate = st.FirstFile, st.LastFile, st.Phase, st.Updated
		s.TotalFiles, s.TotalBytes = st.TotalFiles, st.TotalBytes
	} else if s.Station == "" {
		s.Station = strings.SplitN(key, "_", 2)[0]
	}
	wasComplete := s.Complete
	r.mu.Unlock()
	if !known {
		name := strings.TrimSpace(s.Station + " " + s.StationName)
		r.sevent("neu", s, "Neue Übertragung", "Neue Daten eingetroffen: "+name+" ("+key+")")
	}

	short := stationShort(s.Station)
	var lastRec time.Time
	if t, err := time.Parse("02.01.2006 15:04", s.LastFile); err == nil {
		lastRec = t
	}
	// Zielpfad einer Audiodatei: JJJJ/JJJJ_KÜR/Quartal/Name (Datum aus dem Dateinamen)
	audioDest := func(main, flacRel string) string {
		name := filepath.Base(filepath.FromSlash(flacRel))
		t, _, ok := fileTime(name)
		if !ok {
			t = lastRec
		}
		if t.IsZero() {
			t = time.Now()
		}
		return filepath.Join(main, stationYearDir(t.Year(), short), quarterDir(t.Month()), name)
	}

	keys := make([]string, 0, len(state))
	for k := range state {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	arrived, secured, secured2, unusable, repaired, pending := 0, 0, 0, 0, 0, 0
	var flacBytes int64
	note := ""
	switch {
	case !ok1:
		note = "Platte 1 fehlt – noch wird nichts gesichert. Wähl sie unter „Einstellungen“."
	case !ok2:
		note = "Platte 2 fehlt – Backup wird nachgeholt"
	}
	// Alte Konflikte dieser Sitzung zurücksetzen; sie werden beim Durchlauf neu erkannt.
	r.mu.Lock()
	for id, c := range r.conflicts {
		if c.Session == key {
			delete(r.conflicts, id)
		}
	}
	r.mu.Unlock()
	stName := strings.TrimSpace(s.Station + " " + s.StationName)

	cloudWait := false
files:
	for _, k := range keys {
		e := state[k]
		switch e.Status {
		case "unbrauchbar":
			unusable++
			arrived++
			secured++
			secured2++
			continue
		case "fehler":
			continue
		}
		if e.Status == "repariert" {
			repaired++
		}
		src := filepath.Join(dir, "audio", filepath.FromSlash(e.Flac))
		inInbox := false
		if fi, err := os.Stat(src); err == nil && fi.Size() == e.Bytes {
			inInbox = true
		}
		l1, done1 := led1[e.Flac]
		done1 = done1 && l1.sha == e.SHA256
		if !inInbox && !done1 {
			continue // noch nicht (vollständig) angekommen
		}
		arrived++
		c := Conflict{ID: key + "|" + e.Flac, Station: stName, Session: key, File: filepath.Base(e.Flac)}

		// 1) Platte 1
		if !done1 && ok1 && !stillDisk(cfg.Disk1, cfg.Disk1ID) {
			r.event("fehler", "Platte 1 wurde während des Sicherns abgezogen oder getauscht – Durchlauf abgebrochen, nichts weiter gesichert")
			ok1, ok2 = false, false
			break files
		}
		if !done1 && ok1 {
			r.mu.Lock()
			r.busy = "Sichere " + filepath.Base(e.Flac)
			r.mu.Unlock()
			res, final, err := r.place(src, audioDest(cfg.Disk1, e.Flac), e.SHA256, c)
			switch res {
			case placedConflict:
				pending++
			case placedError:
				if isCloudErr(err) {
					cloudWait = true
					break files
				}
				r.mu.Lock()
				s.BadCopies++
				r.mu.Unlock()
				r.sevent("fehler", s, "Fehler bei "+filepath.Base(e.Flac)+": "+err.Error(), key+": "+filepath.Base(e.Flac)+" – "+err.Error())
			case placedOK:
				rel := ""
				if final != "" {
					rel, _ = filepath.Rel(cfg.Disk1, final)
				}
				appendLedger(key, e.Flac, e.SHA256, rel)
				l1, done1 = ledgerEntry{sha: e.SHA256, rel: rel}, true
			}
		}
		if !done1 {
			continue
		}
		secured++
		flacBytes += e.Bytes

		// 2) Platte 2 spiegelt Platte 1 (auch nachträglich, Quelle notfalls Platte 1)
		done2 := led2[e.Flac] == e.SHA256
		if !done2 && ok2 {
			if l1.rel == "" && led1[e.Flac].rel == "" && getDecision(c.ID) == "discard" {
				done2 = true
			} else {
				if l1.rel == "" { // alter Eintrag ohne Pfad
					rel, _ := filepath.Rel(cfg.Disk1, audioDest(cfg.Disk1, e.Flac))
					l1.rel = rel
				}
				from := src
				if !inInbox && ok1 {
					from = filepath.Join(cfg.Disk1, l1.rel)
				}
				dst2 := filepath.Join(cfg.Disk2, l1.rel)
				if !stillDisk(cfg.Disk2, cfg.Disk2ID) {
					r.event("fehler", "Platte 2 wurde während des Sicherns abgezogen oder getauscht – Backup wird später nachgeholt")
					ok2 = false
					continue
				}
				c2 := c
				c2.ID += "|platte2"
				res, _, err := r.place(from, dst2, e.SHA256, c2)
				switch res {
				case placedConflict:
					pending++
				case placedError:
					r.sevent("fehler", s, "Backup-Fehler bei "+filepath.Base(e.Flac)+": "+err.Error(), key+": Backup "+filepath.Base(e.Flac)+" – "+err.Error())
				case placedOK:
					appendLedger(key+".p2", e.Flac, e.SHA256)
					done2 = true
				}
			}
		}
		if done2 {
			secured2++
		}
	}

	// Logs: JJJJ/JJJJ_KÜR/JJJJMMTT_<Name>, Datum = letzter Eintrag (Platte 1 führt, Platte 2 spiegelt)
	if ok1 && stillDisk(cfg.Disk1, cfg.Disk1ID) {
		filepath.WalkDir(filepath.Join(dir, "logs"), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			t := logDate(p)
			name := d.Name()
			if prefix := t.Format("20060102"); !strings.HasPrefix(name, prefix) {
				name = prefix + "_" + name
			}
			_, sum, err := hashFile(p)
			if err != nil {
				return nil
			}
			c := Conflict{ID: key + "|log|" + d.Name(), Station: strings.TrimSpace(s.Station + " " + s.StationName), Session: key, File: d.Name()}
			dst1 := filepath.Join(cfg.Disk1, stationYearDir(t.Year(), short), name)
			main2 := ""
			if ok2 && stillDisk(cfg.Disk2, cfg.Disk2ID) {
				main2 = cfg.Disk2
			}
			if res, _ := r.placeBoth(p, dst1, cfg.Disk1, main2, sum, c); res == placedConflict {
				pending++
			}
			return nil
		})
	}
	// Bericht und defekte Originale: auf jede angeschlossene Platte
	var mains []string
	if ok1 {
		mains = append(mains, cfg.Disk1)
	}
	if ok2 {
		mains = append(mains, cfg.Disk2)
	}
	{
		for _, main := range mains {
			berichte, defekt := archiveSiblings(main)
			// Bericht
			if _, err := os.Stat(filepath.Join(dir, "Bericht.txt")); err == nil && !lastRec.IsZero() {
				d := filepath.Join(berichte, stationYearDir(lastRec.Year(), short))
				os.MkdirAll(d, 0o755)
				copyFile(filepath.Join(dir, "Bericht.txt"), filepath.Join(d, lastRec.Format("20060102")+"_"+safeName(s.Station)+"_Bericht.txt"))
			}
			// defekte Originale: gleiche Struktur unter „defekte Files“
			filepath.WalkDir(filepath.Join(dir, "defekt"), func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				dst := audioDest(defekt, d.Name())
				if _, err := os.Stat(dst); err != nil {
					os.MkdirAll(filepath.Dir(dst), 0o755)
					copyFile(p, dst)
				}
				return nil
			})
		}
	}
	if !lastRec.IsZero() && cfg.Disk1 != "" {
		r.mu.Lock()
		s.Folder = filepath.Join(cfg.Disk1, stationYearDir(lastRec.Year(), short))
		r.mu.Unlock()
	}
	if pending > 0 {
		note = fmt.Sprintf("Entscheidung nötig: %d gleich benannte Datei(en) mit anderem Inhalt", pending)
	}

	if cloudWait {
		note = "Die Dateien sind im Eingang noch nicht heruntergeladen (nur online in der Cloud). Im Explorer Rechtsklick auf den Eingangsordner → „Immer auf diesem Gerät beibehalten“ und warten, bis OneDrive fertig ist. Danach geht es automatisch weiter."
	}
	r.mu.Lock()
	wasBackupGap := s.Secured2 < s.Secured
	s.Arrived, s.Secured, s.Secured2, s.Unusable, s.Repaired, s.FlacBytes, s.Note = arrived, secured, secured2, unusable, repaired, flacBytes, note
	s.NoDisk1 = !ok1
	firstCloud := cloudWait && !s.CloudWait
	s.CloudWait = cloudWait
	onlyDisk1 := s.HelperPhase == "done" && s.TotalFiles > 0 && secured >= s.TotalFiles && secured2 < s.TotalFiles && pending == 0
	announceGap := onlyDisk1 && !wasBackupGap
	// Quittung für den Helfer: alles vollständig auf Platte 1 heruntergeladen (Backup ist Ralphs Sache)
	needReceipt := s.HelperPhase == "done" && s.TotalFiles > 0 && secured >= s.TotalFiles && pending == 0
	if s.TotalFiles == 0 {
		s.TotalFiles = len(state)
	}
	s.Complete = s.HelperPhase == "done" && s.TotalFiles > 0 && secured >= s.TotalFiles && secured2 >= s.TotalFiles && pending == 0
	nowComplete := s.Complete && !wasComplete
	r.busy = ""
	name := strings.TrimSpace(s.Station + " " + s.StationName)
	r.mu.Unlock()
	if firstCloud {
		r.sevent("fehler", s, "Dateien liegen nur online (OneDrive)", name+": Dateien liegen im Eingang nur online (OneDrive). Rechtsklick auf den Eingangsordner → „Immer auf diesem Gerät beibehalten“.")
	}
	if needReceipt {
		qp := filepath.Join(dir, "quittung.json")
		if _, err := os.Stat(qp); err != nil {
			zr := ""
			if s.FirstFile != "" {
				zr = s.FirstFile + " – " + s.LastFile
			}
			if writeJSON(qp, Receipt{Empfangen: time.Now().Format("02.01.2006 15:04"), Dateien: s.TotalFiles, Station: name, Zeitraum: zr}) == nil {
				r.sevent("info", s, "Alles auf Platte 1 – Quittung an den Helfer", "Quittung an den Helfer gesendet: "+name+" ("+key+")")
			}
		}
	}
	if announceGap {
		r.sevent("backup", s, "Platte 2 fehlt – Backup wird nachgeholt", "Auf Platte 1 gesichert – Backup auf Platte 2 fehlt noch: "+name+" (Platte 2 anschließen)")
	}
	if nowComplete {
		r.sevent("komplett", s, "Komplett auf beiden Platten", "Vollständig auf beiden Platten gesichert: "+name+" ("+key+")")
	}
	r.persist()
}

func appendLedger(key string, fields ...string) {
	os.MkdirAll(filepath.Dir(ledgerPath(key)), 0o755)
	f, err := os.OpenFile(ledgerPath(key), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintln(f, strings.Join(fields, "\t"))
	f.Sync()
	f.Close()
}

// copyVerified kopiert und prüft die Kopie auf der Platte gegen die erwartete Prüfsumme.
func copyVerified(src, dst, want string) error {
	if _, sum, err := hashFile(dst); err == nil && sum == want {
		return nil // liegt schon korrekt dort
	}
	if _, sum, err := hashFile(src); err != nil {
		return fmt.Errorf("Eingang nicht lesbar: %v", err)
	} else if sum != want {
		return fmt.Errorf("Prüfsumme im Eingang falsch (Übertragungsfehler) – wird erneut versucht")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	out.Close()
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	if _, sum, err := hashFile(dst); err != nil || sum != want {
		return fmt.Errorf("Kopie auf der Platte fehlerhaft")
	}
	return nil
}

func copyTree(src, dst string) {
	filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if a, e1 := os.Stat(p); e1 == nil {
			if b, e2 := os.Stat(t); e2 == nil && b.Size() == a.Size() {
				return nil
			}
		}
		os.MkdirAll(filepath.Dir(t), 0o755)
		copyFile(p, t)
		return nil
	})
}

// isCloudErr erkennt Lesefehler, weil eine Datei nur als Platzhalter in der Cloud liegt
// (OneDrive „Dateien bei Bedarf“: Download beim Lesen zu langsam / abgebrochen).
func isCloudErr(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "cloud")
}

func (r *Receiver) setInbox(s string) {
	r.mu.Lock()
	r.inbox = s
	r.mu.Unlock()
}
