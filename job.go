package main

// Ablauf einer Übertragung: Quelle scannen → Logs kopieren → WAVs reparieren/konvertieren
// → Bericht. Jeder fertige Schritt wird sofort in state.jsonl festgehalten, damit nach
// einem Neustart (PC aus, Karte neu eingesteckt) genau dort weitergemacht wird.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type FileEntry struct {
	Rel     string   `json:"datei"`
	Status  string   `json:"status"` // ok | repariert | unbrauchbar | fehler
	Flac    string   `json:"flac,omitempty"`
	WavSize int64    `json:"wav_bytes"`
	Bytes   int64    `json:"flac_bytes,omitempty"`
	SHA256  string   `json:"sha256,omitempty"`
	Repairs []string `json:"reparaturen,omitempty"`
	Error   string   `json:"fehler,omitempty"`
	// Lokal: Ablage auf der Sicherungsplatte relativ zu audio/, falls sie vom Namen in der Cloud
	// (Flac) abweicht – auf FAT32-Platten in Tagesordnern (ab 0.9.22). Leer = wie Flac.
	Lokal string `json:"lokal,omitempty"`
}

// localRel: Pfad der FLAC-Datei auf der Sicherungsplatte, relativ zu audio/ (mit /).
func (e FileEntry) localRel() string {
	if e.Lokal != "" && filepath.IsLocal(filepath.FromSlash(e.Lokal)) { // nie aus dem Sitzungsordner heraus
		return e.Lokal
	}
	return e.Flac
}

type srcFile struct {
	Rel  string
	Abs  string
	Size int64
}

// JobStatus wird ans Browserfenster geschickt.
type JobStatus struct {
	Phase      string   `json:"phase"` // idle|scan|convert|done|stopped|error
	Mode       string   `json:"mode"`  // wav | flac | gemischt
	Message    string   `json:"message"`
	Source     string   `json:"source"`
	SessionDir string   `json:"session_dir"`
	TotalFiles int      `json:"total_files"`
	DoneFiles  int      `json:"done_files"`
	TotalBytes int64    `json:"total_bytes"`
	DoneBytes  int64    `json:"done_bytes"`
	FlacBytes  int64    `json:"flac_bytes"`
	Repaired   int      `json:"repaired"`
	Unusable   int      `json:"unusable"`
	Errors     int      `json:"errors"`
	Resumed    int      `json:"resumed"`
	Current    []string `json:"current"`
	EtaSeconds int64    `json:"eta_seconds"`
	RateMBs    float64  `json:"rate_mbs"`
	FirstFile  string   `json:"first_file_date"`
	LastFile   string   `json:"last_file_date"`
	Notes      []string `json:"notes"`
	Warnung    string   `json:"warnung,omitempty"` // z. B. FAT32-Ordnergrenze (ab 0.9.22)
	Transfer   bool     `json:"transfer"`
	TrFiles    int      `json:"transfer_files"`
	TrBytes    int64    `json:"transfer_bytes"`
	TrTotal    int      `json:"transfer_total"`
	TrTotalB   int64    `json:"transfer_total_bytes"`
	Stage      string   `json:"stage"` // "" | transfer (Umwandlung fertig, Übertragung läuft)
	TrDir      string   `json:"transfer_dir"`
	SessionID  string   `json:"session_id"`
	Receipt    *Receipt `json:"quittung,omitempty"`
	// ab 0.8.6: gemeinsame Anzeige Umwandeln + Hochladen
	FlacEst  int64   `json:"flac_est_bytes"` // geschätzte FLAC-Gesamtmenge (= alles Hochzuladende)
	ConvRate float64 `json:"conv_rate_mbs"`  // Umwandeln, MB/s Quelldaten
	UpRate   float64 `json:"up_rate_mbs"`    // Hochladen, MB/s
	ConvEta  int64   `json:"conv_eta"`       // s, -1 = unbekannt
	UpEta    int64   `json:"up_eta"`         // s, -1 = unbekannt
	Slowest  string  `json:"engpass"`        // "umwandeln" | "hochladen" | ""
}

type Job struct {
	mu       sync.Mutex
	st       JobStatus
	cancel   context.CancelFunc
	started  time.Time
	newBytes int64
	current  map[string]bool
	meta     statusMeta
	trStart  time.Time // Beginn des Kopierens in den Übertragungsordner
	trCopied int64     // in diesem Lauf tatsächlich kopierte Bytes
	// Leistungsmessung (ab 0.9.9): Zeit, in der mindestens ein Upload lief
	upActive  int
	upSince   time.Time
	upBusy    time.Duration
	upAudio   int64     // insgesamt hochgeladene FLAC-Bytes der Sitzung (aus dem Upload-Protokoll, dann je fertige Datei)
	flacFiles int       // Dateien der Sitzung mit FLAC (fortgesetzte + in diesem Lauf fertig)
	flacB     int64     // deren Bytes
	upFails   int       // fehlgeschlagene Upload-Versuche
	convLast  float64   // letztes Umwandlungstempo (MB/s), bleibt nach dem Ende stehen
	perfLast  time.Time // letzter Eintrag in leistung.jsonl
	perfFinal bool      // Schlusszeile geschrieben
}

// perfInfo: Leistung beim Helfer – in status.json für Ralphs Empfänger und den Beobachter,
// und alle 10 min als Zeile in leistung.jsonl (Verlauf). Zeigt, ob Umwandeln oder Hochladen
// bremst.
type perfInfo struct {
	Zeit      string  `json:"zeit,omitempty"`
	System    string  `json:"system"`            // z. B. windows/amd64
	CPUs      int     `json:"cpus"`              // logische Prozessoren
	Worker    int     `json:"worker"`            // gleichzeitige Umwandlungen
	ConvMBs   float64 `json:"umwandeln_mb_s"`    // Quelldaten (WAV) je Sekunde
	UpMBs     float64 `json:"hochladen_mb_s"`    // im Schnitt seit Beginn des Hochladens
	LineMBs   float64 `json:"leitung_mb_s"`      // Tempo, während tatsächlich hochgeladen wurde
	UpLoad    float64 `json:"upload_auslastung"` // Anteil der Zeit, in der hochgeladen wurde (0–1)
	ConvDone  bool    `json:"umwandeln_fertig,omitempty"`
	Fails     int     `json:"fehlversuche,omitempty"`
	Waiting   int     `json:"warten_auf_upload"` // umgewandelt, noch nicht hochgeladen
	WaitBytes int64   `json:"warten_bytes"`
	Engpass   string  `json:"engpass,omitempty"` // umwandeln | hochladen
	Phase     string  `json:"phase,omitempty"`
}

// upBegin/upEnd: Zeit messen, in der mindestens ein Upload läuft.
func (j *Job) upBegin() {
	j.mu.Lock()
	if j.upActive == 0 {
		j.upSince = time.Now()
	}
	j.upActive++
	j.mu.Unlock()
}

func (j *Job) upEnd() {
	j.mu.Lock()
	if j.upActive > 0 {
		j.upActive--
		if j.upActive == 0 && !j.upSince.IsZero() {
			j.upBusy += time.Since(j.upSince)
		}
	}
	j.mu.Unlock()
}

// perf: aktuelle Leistungswerte.
func (j *Job) perf(s JobStatus) *perfInfo {
	j.mu.Lock()
	busy := j.upBusy
	if j.upActive > 0 {
		busy += time.Since(j.upSince)
	}
	copied, audio, fails, conv, trStart := j.trCopied, j.upAudio, j.upFails, j.convLast, j.trStart
	flacFiles, flacB := j.flacFiles, j.flacB
	j.mu.Unlock()
	convDone := s.TotalBytes > 0 && s.DoneBytes >= s.TotalBytes
	if s.ConvRate > 0 {
		conv = s.ConvRate
	}
	p := &perfInfo{System: runtime.GOOS + "/" + runtime.GOARCH, CPUs: runtime.NumCPU(), Worker: convWorkers(),
		ConvMBs: round3(conv), UpMBs: round3(s.UpRate), ConvDone: convDone, Fails: fails, Phase: s.Phase}
	if busy > 10*time.Second && copied > 0 {
		p.LineMBs = round3(float64(copied) / busy.Seconds() / 1e6)
	}
	if !trStart.IsZero() {
		if el := time.Since(trStart); el > 30*time.Second {
			p.UpLoad = round3(min(1, busy.Seconds()/el.Seconds()))
		}
	}
	if s.Transfer {
		// umgewandelt (mit FLAC), aber noch nicht hochgeladen
		// (beide Seiten zählen die ganze Sitzung, auch bei Fortsetzung)
		p.Waiting = max(flacFiles-s.TrFiles, 0)
		p.WaitBytes = max(flacB-audio, 0)
		// Engpass aus der Auslastung des Hochladens: läuft fast ständig ein Upload und
		// wächst der Rückstand, bremst das Hochladen; sonst die Umwandlung.
		switch {
		case s.Phase != "convert":
			// angehalten / fertig: nichts bremst gerade
		case convDone && p.Waiting > 0:
			p.Engpass = "hochladen"
		case convDone:
		case p.UpLoad >= 0.85 && p.Waiting > convWorkers():
			p.Engpass = "hochladen"
		case fails > 0 && p.Waiting > convWorkers(): // Netz weg: Versuche scheitern schnell, Auslastung bleibt niedrig
			p.Engpass = "hochladen"
		case p.UpLoad > 0:
			p.Engpass = "umwandeln"
		}
	}
	return p
}

func round3(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }

// convWorkers: gleichzeitige Umwandlungen (ein Prozessor bleibt frei, höchstens 4).
func convWorkers() int {
	w := runtime.NumCPU() - 1
	if w > 4 {
		w = 4
	}
	if w < 1 {
		w = 1
	}
	return w
}

// statusMeta + JobStatus ergeben status.json im Sitzungsordner – daraus liest
// der Empfänger (Ralph) Gesamtumfang und Fortschritt.
type statusMeta struct {
	Station     string `json:"station"`
	StationName string `json:"station_name"`
	Helper      string `json:"helfer,omitempty"`
	Fingerprint string `json:"fingerabdruck"`
	Recorder    string `json:"rekorder_praefix,omitempty"`
	// erstes Einlesen der Karte im Sender (RFC3339) – spätester möglicher Wartungszeitpunkt
	Eingelesen string `json:"eingelesen,omitempty"`
}

type statusFile struct {
	statusMeta
	Version    string    `json:"version"`
	Phase      string    `json:"phase"`
	Updated    string    `json:"aktualisiert"`
	TotalFiles int       `json:"dateien_gesamt"`
	DoneFiles  int       `json:"dateien_fertig"`
	TotalBytes int64     `json:"wav_bytes_gesamt"`
	FlacBytes  int64     `json:"flac_bytes"`
	Repaired   int       `json:"repariert"`
	Unusable   int       `json:"unbrauchbar"`
	FirstFile  string    `json:"erste_aufnahme,omitempty"`
	LastFile   string    `json:"letzte_aufnahme,omitempty"`
	Leistung   *perfInfo `json:"leistung,omitempty"` // ab 0.9.9
	// Update-Stand des Senders (ab 0.9.18): jetzt und Ergebnis des vorigen Programmlaufs
	Update       string `json:"update,omitempty"`
	UpdateVorher string `json:"update_vorher,omitempty"`
	// Meldungen (ab 0.9.18): Fehlerzahl, Meldung bei Halt/Problem, letzte Hinweise
	Fehler   int      `json:"fehler,omitempty"`
	Meldung  string   `json:"meldung,omitempty"`
	Hinweise []string `json:"hinweise,omitempty"`
}

var statusWriteMu sync.Mutex // Lebenszeichen und Schlussstand nicht gleichzeitig schreiben (ab 0.9.23)

// statusTicker: status.json alle 15 s schreiben; stop() wartet, bis der Ticker wirklich steht.
func (j *Job) statusTicker() (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				j.writeStatusFile()
			}
		}
	}()
	return func() { close(quit); <-done }
}

func (j *Job) writeStatusFile() {
	statusWriteMu.Lock()
	defer statusWriteMu.Unlock()
	s := j.Status()
	if s.SessionDir == "" {
		return
	}
	j.mu.Lock()
	m := j.meta
	j.mu.Unlock()
	pf := j.perf(s)
	updCur, updPrv := updateReport()
	meld := ""
	if s.Phase == "error" || s.Phase == "stopped" || (s.Phase == "done" && s.Errors > 0) {
		meld = s.Message
	}
	if s.Warnung != "" { // FAT32-Grenze: Beobachter sieht sie mit Laufwerk und Anzahl
		if meld == "" {
			meld = s.Warnung
		} else {
			meld += " – " + s.Warnung
		}
	}
	writeJSON(filepath.Join(s.SessionDir, "status.json"), statusFile{
		statusMeta: m, Version: appVersion, Phase: s.Phase, Updated: time.Now().Format(time.RFC3339),
		TotalFiles: s.TotalFiles, DoneFiles: s.DoneFiles, TotalBytes: s.TotalBytes, FlacBytes: s.FlacBytes,
		Repaired: s.Repaired, Unusable: s.Unusable, FirstFile: s.FirstFile, LastFile: s.LastFile,
		Leistung: pf, Update: updCur, UpdateVorher: updPrv,
		Fehler: s.Errors, Meldung: meld, Hinweise: senderHinweise(s.Notes, 5),
	})
	// Verlauf der Leistung: alle 10 min eine Zeile (wird mit den Protokollen hochgeladen)
	j.mu.Lock()
	ending := s.Phase == "done" || s.Phase == "stopped" || s.Phase == "error"
	due := (time.Since(j.perfLast) >= 10*time.Minute && !ending && (s.Phase == "convert" || s.Transfer)) ||
		(ending && !j.perfFinal && !j.perfLast.IsZero())
	if due {
		j.perfLast = time.Now()
		j.perfFinal = ending
	}
	j.mu.Unlock()
	if due {
		pf.Zeit = time.Now().Format(time.RFC3339)
		if b, err := json.Marshal(pf); err == nil {
			if f, err := os.OpenFile(filepath.Join(s.SessionDir, "leistung.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				f.Write(append(b, '\n'))
				f.Close()
			}
		}
	}
	if s.TrDir != "" { // Lebenszeichen für den Empfänger
		pushStatus(s.SessionDir, s.TrDir, m.Station, s.Phase != "convert")
	}
}

var job = &Job{st: JobStatus{Phase: "idle"}, current: map[string]bool{}}

func (j *Job) Status() JobStatus {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := j.st
	s.Current = nil
	for k := range j.current {
		s.Current = append(s.Current, k)
	}
	sort.Strings(s.Current)
	s.Notes = append([]string(nil), j.st.Notes...)
	j.estimate(&s)
	if s.Phase == "convert" && s.Transfer && s.TotalBytes > 0 && s.DoneBytes >= s.TotalBytes {
		s.Stage = "transfer"
		el := time.Since(j.trStart).Seconds()
		if !j.trStart.IsZero() && el > 5 && j.trCopied > 0 {
			rate := float64(j.trCopied) / el
			s.RateMBs = rate / 1e6
			s.EtaSeconds = int64(float64(s.TrTotalB-s.TrBytes) / rate)
		} else {
			s.EtaSeconds = -1
		}
	} else if s.Phase == "convert" {
		el := time.Since(j.started).Seconds()
		if el > 5 && j.newBytes > 0 {
			rate := float64(j.newBytes) / el
			s.RateMBs = rate / 1e6
			s.EtaSeconds = int64(float64(s.TotalBytes-s.DoneBytes) / rate)
		} else {
			s.EtaSeconds = -1
		}
	}
	return s
}

// estimate: Gesamtmenge, Tempo und Restzeit für Umwandeln und Hochladen (j.mu gehalten).
func (j *Job) estimate(s *JobStatus) {
	s.ConvEta, s.UpEta = -1, -1
	convDone := s.TotalBytes > 0 && s.DoneBytes >= s.TotalBytes
	switch {
	case convDone && s.TrTotalB > 0:
		s.FlacEst = s.TrTotalB
	case s.Mode == "flac":
		s.FlacEst = s.TotalBytes
	case s.DoneBytes > 0 && s.FlacBytes > 0:
		s.FlacEst = int64(float64(s.FlacBytes) * float64(s.TotalBytes) / float64(s.DoneBytes))
	}
	if s.FlacEst < s.TrTotalB {
		s.FlacEst = s.TrTotalB
	}
	if convDone {
		s.ConvEta = 0
	} else if el := time.Since(j.started).Seconds(); !j.started.IsZero() && el > 5 && j.newBytes > 0 {
		r := float64(j.newBytes) / el
		if s.Phase == "convert" {
			s.ConvRate = r / 1e6
			j.convLast = s.ConvRate
		} else {
			s.ConvRate = j.convLast // angehalten: Tempo nicht weiter absinken lassen
		}
		s.ConvEta = int64(float64(s.TotalBytes-s.DoneBytes) / r)
	}
	if !s.Transfer {
		return
	}
	if el := time.Since(j.trStart).Seconds(); !j.trStart.IsZero() && el > 20 && j.trCopied > 0 {
		r := float64(j.trCopied) / el
		s.UpRate = r / 1e6
		if rest := s.FlacEst - s.TrBytes; rest > 0 && s.FlacEst > 0 {
			s.UpEta = int64(float64(rest) / r)
		} else {
			s.UpEta = 0
		}
	}
	if s.ConvEta >= 0 && s.UpEta >= 0 {
		s.Slowest = "umwandeln"
		if s.UpEta > s.ConvEta {
			s.Slowest = "hochladen"
		}
	}
}

func (j *Job) Running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.st.Phase == "scan" || j.st.Phase == "convert"
}

func (j *Job) set(f func(s *JobStatus)) {
	j.mu.Lock()
	f(&j.st)
	j.mu.Unlock()
}

func (j *Job) note(msg string) {
	j.set(func(s *JobStatus) {
		if strings.HasPrefix(msg, "Cloud:") { // Netzausfall: nur der neueste Cloud-Hinweis bleibt (verdrängt sonst die Datei-Hinweise)
			for i := len(s.Notes) - 1; i >= 0; i-- {
				if strings.HasPrefix(s.Notes[i], "Cloud:") {
					s.Notes = append(s.Notes[:i], s.Notes[i+1:]...)
					break
				}
			}
		}
		s.Notes = append(s.Notes, msg)
		if len(s.Notes) > 200 {
			s.Notes = s.Notes[len(s.Notes)-200:]
		}
	})
}

func (j *Job) Stop() {
	j.mu.Lock()
	c := j.cancel
	j.mu.Unlock()
	if c != nil {
		c()
	}
}

// Start beginnt (oder setzt fort) die Verarbeitung einer Quelle.
func (j *Job) Start(source string, cfg Config) error {
	if j.Running() {
		return fmt.Errorf("%s", msgBusy())
	}
	if cfg.StationCode == "" || cfg.TargetDir == "" {
		return fmt.Errorf("%s", tr("bitte zuerst Station und Zielordner einrichten", "please set up station and target folder first"))
	}
	cfg.TargetDir = resolveTarget(cfg.TargetDir)
	if st, err := os.Stat(cfg.TargetDir); err != nil || !st.IsDir() {
		return fmt.Errorf(tr("die externe Festplatte wurde nicht gefunden (%s). Bitte anschließen oder unter „Einstellungen“ neu auswählen", "the external hard drive was not found (%s). Please connect it or choose it again under “Settings”"), cfg.TargetDir)
	}
	st, err := os.Stat(source)
	if err != nil { // Karte kurz beschäftigt/neu eingebunden: einmal kurz warten und noch einmal
		time.Sleep(time.Second)
		st, err = os.Stat(source)
	}
	if err != nil || !st.IsDir() {
		// Grund nennen (ab 0.9.25): fehlt / kein Zugriff / kein Ordner – sonst lässt sich aus der
		// Ferne nicht klären, ob die Karte weg war oder macOS den Zugriff sperrt
		logf("Start: Quelle %q: %v", source, err)
		switch {
		case err == nil:
			return fmt.Errorf(tr("„%s“ ist kein Ordner – bitte die Karte bzw. den Ordner wählen", "“%s” is not a folder – please choose the card or folder"), source)
		case os.IsPermission(err):
			return fmt.Errorf(tr("kein Zugriff auf „%s“ (%v). Auf dem Mac: Systemeinstellungen → Datenschutz & Sicherheit → Festplattenvollzugriff → CoBiS-Sender einschalten, dann den Sender neu öffnen",
				"no access to “%s” (%v). On a Mac: System Settings → Privacy & Security → Full Disk Access → turn on CoBiS-Sender, then reopen the sender"), source, err)
		case os.IsNotExist(err):
			return fmt.Errorf(tr("Ordner nicht gefunden: „%s“ – ist die Karte noch eingesteckt? Bitte „Karte wählen …“ noch einmal klicken", "folder not found: “%s” – is the card still inserted? Please click “Choose card …” again"), source)
		default:
			return fmt.Errorf(tr("Ordner nicht lesbar: „%s“ (%v)", "folder not readable: “%s” (%v)"), source, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.mu.Lock()
	if j.st.Phase == "scan" || j.st.Phase == "convert" { // zweiter Klick während der Prüfungen oben
		j.mu.Unlock()
		cancel()
		return fmt.Errorf("%s", msgBusy())
	}
	j.st = JobStatus{Phase: "scan", Message: tr("Dateien werden gesucht …", "Searching for files …"), Source: source}
	j.cancel = cancel
	j.current = map[string]bool{}
	j.newBytes = 0
	j.trStart, j.trCopied = time.Time{}, 0
	// upActive nicht zurücksetzen: ein Upload des vorigen Laufs kann noch laufen
	j.upBusy, j.upAudio, j.upFails, j.convLast, j.perfFinal = 0, 0, 0, 0, false
	j.flacFiles, j.flacB = 0, 0
	j.perfLast = time.Now() // erste Verlaufszeile nach 10 min (vorher sind die Werte leer)
	if j.upActive > 0 {
		j.upSince = time.Now()
	}
	j.mu.Unlock()
	go func() {
		keepAwake(true)
		defer keepAwake(false)
		stopTick := j.statusTicker()
		if err := j.run(ctx, source, cfg); err != nil {
			j.set(func(s *JobStatus) { s.Phase = "error"; s.Message = err.Error() })
			logf("Fehler: %v", err)
		}
		stopTick()
		j.writeStatusFile()
	}()
	return nil
}

var skipDirs = map[string]bool{
	"system volume information": true, "$recycle.bin": true, ".trashes": true,
	".spotlight-v100": true, ".fseventsd": true, ".temporaryitems": true,
}

var nameRe = regexp.MustCompile(`^(.+?)_(\d{8})_(\d{6})`)

func scanSource(src string) (wavs, others []srcFile, err error) {
	var readErr error
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			// geschützte Systemordner (z. B. auf einer Festplatte): überspringen. Jeder andere
			// Lesefehler heißt: die Karte ist nicht vollständig lesbar – sonst gälte eine Teilmenge
			// als „alle Aufnahmen“ und die Karte würde zum Formatieren freigegeben (ab 0.9.23)
			if (!os.IsPermission(e) || p == src) && readErr == nil { // Karte selbst nicht lesbar zählt immer
				readErr = e
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != src && (skipDirs[strings.ToLower(name)] || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, "._") || strings.HasPrefix(name, ".") {
			return nil // macOS-Begleitdateien
		}
		info, e := d.Info()
		if e != nil {
			if !os.IsNotExist(e) && readErr == nil {
				readErr = e
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		f := srcFile{Rel: filepath.ToSlash(rel), Abs: p, Size: info.Size()}
		ext := strings.ToLower(filepath.Ext(name))
		switch {
		case ext == ".wav" || ext == ".flac":
			wavs = append(wavs, f)
		case isRecorderLog(f.Rel, info.Size()):
			others = append(others, f)
		}
		return nil
	})
	if err == nil && readErr != nil {
		err = fmt.Errorf(tr("die Karte ist nicht vollständig lesbar (%v) – bitte die Karte neu einstecken (ggf. anderen Kartenleser verwenden) und noch einmal wählen",
			"the card cannot be read completely (%v) – please re-insert the card (try another card reader if needed) and choose it again"), readErr)
	}
	sort.Slice(wavs, func(a, b int) bool { return wavs[a].Rel < wavs[b].Rel })
	return
}

// isRecorderLog: nur Protokolle der Rekorder mitnehmen (Kartenwurzel oder ein Ordner darunter,
// typische Endungen, klein) – keine privaten Dateien, falls ein ganzes Laufwerk gewählt wird (ab 0.9.23).
func isRecorderLog(rel string, size int64) bool {
	if size >= 50<<20 || strings.Count(rel, "/") > 1 { // Summary-Dateien wachsen bei Daueraufnahme
		return false
	}
	switch strings.ToLower(path.Ext(rel)) {
	case ".txt", ".csv", ".log", ".minidiags", ".miniconfig":
		return true
	}
	return false
}

func fingerprint(wavs []srcFile) string {
	h := sha256.New()
	for _, w := range wavs {
		fmt.Fprintf(h, "%s:%d\n", filepath.Base(w.Rel), w.Size)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func fileTime(rel string) (time.Time, string, bool) {
	m := nameRe.FindStringSubmatch(filepath.Base(rel))
	if m == nil {
		return time.Time{}, "", false
	}
	t, err := time.Parse("20060102150405", m[2]+m[3])
	if err != nil {
		return time.Time{}, "", false
	}
	return t, m[1], true
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9ÄÖÜäöüß_-]+`)

func safeName(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	return unsafeChars.ReplaceAllString(s, "-")
}

func (j *Job) run(ctx context.Context, src string, cfg Config) error {
	wavs, others, err := scanSource(src)
	if err != nil {
		return err
	}
	if len(wavs) == 0 {
		return fmt.Errorf("%s", tr("im gewählten Ordner wurden keine Aufnahmen (WAV oder FLAC) gefunden", "no recordings (WAV or FLAC) were found in the chosen folder"))
	}
	fp := fingerprint(wavs)

	var first, last time.Time
	prefixes := map[string]int{}
	for _, w := range wavs {
		if t, p, ok := fileTime(w.Rel); ok {
			if first.IsZero() || t.Before(first) {
				first = t
			}
			if t.After(last) {
				last = t
			}
			prefixes[p]++
		}
	}
	prefix := ""
	for p, n := range prefixes {
		if prefix == "" || n > prefixes[prefix] {
			prefix = p
		}
	}

	// Sitzungsordner: vorhandenen wiederverwenden (Fortsetzen) oder neu anlegen.
	sessionDir := lookupSession(fp)
	if sessionDir == "" {
		date := time.Now().Format("2006-01-02")
		if !last.IsZero() {
			date = last.Format("2006-01-02")
		}
		parts := []string{safeName(cfg.StationCode), safeName(cfg.StationName), date}
		if prefix != "" {
			parts = append(parts, safeName(prefix))
		}
		sessionDir = filepath.Join(cfg.TargetDir, strings.Join(parts, "_"))
	}
	audioDir := filepath.Join(sessionDir, "audio")
	for _, d := range []string{audioDir, filepath.Join(sessionDir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf(tr("Zielordner kann nicht angelegt werden: %w", "target folder cannot be created: %w"), err)
		}
	}
	saveSession(fp, sessionDir, src)
	setSessionTotal(fp, len(wavs))
	j.set(func(s *JobStatus) { s.SessionID = fp })
	cfgMu.Lock()
	started := loadSessions()[fp].Started
	cfgMu.Unlock()
	j.mu.Lock()
	j.meta = statusMeta{Station: cfg.StationCode, StationName: cfg.StationName, Helper: cfg.Helper, Fingerprint: fp, Recorder: prefix}
	if !started.IsZero() {
		j.meta.Eingelesen = started.Format(time.RFC3339)
	}
	j.mu.Unlock()

	statePath := filepath.Join(sessionDir, "state.jsonl")
	done := loadState(statePath)
	// vom Sender selbst gelöscht, weil hochgeladen und bei CoBiS gesichert → nicht neu umwandeln
	gone := loadFreed(sessionDir)
	upl := loadUploaded(sessionDir)
	for k := range gone {
		if !upl[k] {
			delete(gone, k)
		}
	}

	var total, doneBytes int64
	var todo []srcFile
	resumed := 0
	kept := map[string]bool{} // übernommene Einträge (nur diese zählen vorab – die übrigen zählt finish())
	for _, w := range wavs {
		total += w.Size
		if e, ok := done[w.Rel]; ok && (entryStillValid(e, audioDir) || (e.Flac != "" && e.Status != "fehler" && gone["audio/"+e.Flac])) {
			kept[w.Rel] = true
			doneBytes += w.Size
			resumed++
		} else {
			todo = append(todo, w)
		}
	}
	// FAT32: neue Dateien lokal in Tagesordnern ablegen (Cloud und Ralph sehen den gewohnten Pfad)
	fsName := fsTypeFn(audioDir)
	fat := isFAT(fsName)
	if fat {
		logf("FAT32: neue FLAC-Dateien kommen lokal in Tagesordner")
	} else if fsName == "" {
		logf("Dateisystem der Sicherungsplatte unbekannt – Ablage wie gewohnt")
	}
	if n := fatOverflow(audioDir, todo, convWorkers(), fat); n > 0 {
		w := fatWarning(cfg.TargetDir, n)
		j.set(func(s *JobStatus) { s.Warnung = w })
		logf("FAT32: %d Dateien passen nicht in den Zielordner", n)
	}
	var remaining int64 = total - doneBytes
	need := uint64(float64(remaining)*0.8) + (1 << 30)
	if !cfg.Cloud.Empty() {
		// mit Cloud: gesicherte Altdaten werden bei Bedarf gelöscht, notfalls wartet die
		// Umwandlung (waitForRoom) – kein Abbruch wegen Platz
		if free, ok := freeSpaceFn(filepath.Dir(sessionDir)); ok && free < need {
			makeRoom(ctx, filepath.Dir(sessionDir), need, sessionDir)
		}
	} else if free, ok := freeSpace(cfg.TargetDir); ok && free < need {
		return fmt.Errorf(tr("zu wenig Speicherplatz im Zielordner: frei %s, benötigt ca. %s", "not enough space in the target folder: %s free, about %s needed"),
			human(int64(free)), human(int64(float64(remaining)*0.8)))
	}

	nFlac := 0
	for _, w := range wavs {
		if strings.EqualFold(filepath.Ext(w.Rel), ".flac") {
			nFlac++
		}
	}
	mode, msg := "wav", tr("Aufnahmen werden geprüft, ggf. repariert und nach FLAC umgewandelt …", "Recordings are being checked, repaired if needed and converted to FLAC …")
	switch {
	case nFlac == len(wavs):
		mode, msg = "flac", tr("Die Aufnahmen liegen schon als FLAC vor: sie werden nur vollständig geprüft (Prüfsumme) und übernommen – nicht neu umgewandelt.", "The recordings are already FLAC: they are only fully checked (checksum) and taken over – not converted again.")
	case nFlac > 0:
		mode, msg = "gemischt", fmt.Sprintf(tr("%d Aufnahmen werden umgewandelt, %d vorhandene FLAC-Dateien nur geprüft und übernommen …", "%d recordings are converted, %d existing FLAC files are only checked and taken over …"), len(wavs)-nFlac, nFlac)
	}
	j.set(func(s *JobStatus) {
		s.Phase = "convert"
		s.Mode = mode
		s.Message = msg
		s.SessionDir = sessionDir
		s.TotalFiles = len(wavs)
		s.TotalBytes = total
		s.DoneBytes = doneBytes
		s.DoneFiles = resumed
		s.Resumed = resumed
		if !first.IsZero() {
			s.FirstFile = first.Format("02.01.2006 15:04")
			s.LastFile = last.Format("02.01.2006 15:04")
		}
		for rel, e := range done {
			if !kept[rel] {
				continue // wird neu umgewandelt
			}
			s.FlacBytes += e.Bytes
			if e.Flac != "" {
				j.flacFiles++
				j.flacB += e.Bytes
			}
			switch e.Status {
			case "repariert":
				s.Repaired++
			case "unbrauchbar":
				s.Unusable++
				// „fehler“ nicht zählen: diese Dateien werden in diesem Lauf neu versucht (0.9.18)
			}
		}
	})
	j.writeStatusFile()
	if resumed > 0 {
		j.note(fmt.Sprintf(tr("Fortsetzung: %d von %d Dateien waren schon fertig.", "Resumed: %d of %d files were already done."), resumed, len(wavs)))
	}
	j.mu.Lock()
	j.started = time.Now()
	j.mu.Unlock()

	// Logdateien kopieren (klein, jedes Mal aktualisieren).
	for _, o := range others {
		if ctx.Err() != nil {
			break // „Anhalten“ sofort
		}
		dst := filepath.Join(sessionDir, "logs", filepath.FromSlash(o.Rel))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		if err := copyFile(o.Abs, dst); err != nil {
			j.note(tr("Logdatei nicht kopierbar: ", "log file could not be copied: ") + o.Rel)
		}
	}

	// Referenzformat für Dateien ohne Formatkopf.
	var refFmt *WavFormat
	for i := 0; i < len(wavs) && i < 50; i++ {
		if !strings.EqualFold(filepath.Ext(wavs[i].Rel), ".wav") {
			continue
		}
		if wi, err := AnalyzeWav(wavs[i].Abs); err == nil && wi.FormatOK {
			f := wi.Format
			refFmt = &f
			break
		}
	}

	useCloud := !cfg.Cloud.Empty()
	trDone := make(chan struct{})
	if useCloud {
		trDir := cloudPrefix + filepath.Base(sessionDir)
		j.set(func(s *JobStatus) { s.Transfer = true; s.TrDir = trDir })
		setSessionTransfer(fp, trDir)
		go func() {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-trDone:
					return
				case <-t.C:
					j.upload(ctx, sessionDir, false) // schon während der Umwandlung hochladen
				}
			}
		}()
	}
	defer close(trDone)

	stateF, err := os.OpenFile(statePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer stateF.Close()
	// Endet die Datei mit einer abgebrochenen Zeile (Stromausfall beim Anhängen), würde der
	// nächste Eintrag an sie angeklebt und beim Lesen mit verworfen (ab 0.9.26)
	if fi, err := stateF.Stat(); err == nil && fi.Size() > 0 {
		if rf, err := os.Open(statePath); err == nil {
			last := make([]byte, 1)
			if _, err := rf.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
				stateF.Write([]byte{'\n'})
			}
			rf.Close()
		}
	}
	var stateMu sync.Mutex
	var stateErr error
	record := func(e FileEntry) {
		b, _ := json.Marshal(e)
		stateMu.Lock()
		_, err := stateF.Write(append(b, '\n'))
		if err == nil {
			err = stateF.Sync()
		}
		if err != nil && stateErr == nil {
			stateErr = err
		}
		stateMu.Unlock()
	}

	workers := convWorkers()
	jobs := make(chan srcFile)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				e := j.processFile(f, audioDir, sessionDir, refFmt, fat)
				record(e)
			}
		}()
	}
	var roomErr error
loop:
	for _, f := range todo {
		stateMu.Lock()
		bad := stateErr != nil
		stateMu.Unlock()
		if bad { // Protokoll nicht schreibbar: nicht stundenlang weiter umwandeln
			break loop
		}
		if useCloud {
			if err := j.waitForRoom(ctx, filepath.Dir(sessionDir), sessionDir); err != nil {
				if ctx.Err() == nil {
					roomErr = err
				}
				break loop
			}
		}
		select {
		case <-ctx.Done():
			break loop
		case jobs <- f:
		}
	}
	close(jobs)
	wg.Wait()
	if roomErr != nil {
		return roomErr
	}
	if stateErr != nil {
		return fmt.Errorf(tr("Protokoll der Umwandlung kann nicht geschrieben werden (Festplatte voll oder getrennt?): %v", "conversion log cannot be written (disk full or disconnected?): %v"), stateErr)
	}

	if ctx.Err() != nil {
		j.set(func(s *JobStatus) {
			s.Phase = "stopped"
			s.Message = tr("Angehalten. Beim nächsten Start mit derselben Karte geht es hier weiter.", "Paused. Next time you start with the same card, it continues here.")
		})
		return nil
	}

	// Abschluss: Manifest + Bericht.
	all := loadState(statePath)
	sm := summarizeState(all)
	// Fehlerzahl über die Aufnahmen dieser Karte: eine Aufnahme ganz ohne Eintrag (verlorene
	// Protokollzeile) ist ein Fehler, ein alter Fehlereintrag unter anderem Pfad nicht (ab 0.9.26)
	nFehler, nOhne := 0, 0
	for _, w := range wavs {
		if e, ok := all[w.Rel]; !ok || e.Status == "fehler" {
			nFehler++
			if !ok {
				nOhne++
			}
		}
	}
	if nOhne > 0 {
		j.note(fmt.Sprintf(tr("%d Aufnahme(n) ohne Eintrag im Protokoll der Umwandlung (z. B. nach Stromausfall) – bitte die Karte noch einmal wählen und starten.",
			"%d recording(s) without an entry in the conversion log (e.g. after a power cut) – please select the card again and start."), nOhne))
	}
	if sm.Mitte >= 3 { // Häufung: dem Helfer direkt sagen
		j.note(fmt.Sprintf(tr("%d Aufnahmen mitten im Zeitraum waren nicht sauber abgeschlossen – liegen nicht mehrere Karten in diesem Ordner, bitte Akkus und Kontakte des Rekorders prüfen (Strom unterbrochen?).",
			"%d recordings in the middle of the period were not closed properly – unless this folder holds several cards, please check the recorder's batteries and contacts (power interrupted?)."), sm.Mitte))
	}
	if err := writeReport(sessionDir, cfg, wavs, all, first, last, prefix, fp); err != nil {
		return err
	}
	// Umwandlung fertig: schon jetzt vermerken – wird das Hochladen unterbrochen, lässt es sich
	// in „Bisherige Übertragungen“ ohne Karte fortsetzen (ab 0.9.23)
	markSessionComplete(fp)
	if useCloud {
		j.set(func(s *JobStatus) {
			s.Stage = "transfer" // „Weiter“ nach Anhalten: nur noch hochladen, ohne Karte
			s.Message = tr("Umwandlung fertig – Dateien werden zu CoBiS hochgeladen …", "Conversion done – files are being uploaded to CoBiS …")
		})
		j.writeStatusFile()
		if err := j.uploadUntilDone(ctx, sessionDir); err != nil {
			return nil
		}
	}
	j.set(func(s *JobStatus) {
		s.Phase = "done"
		s.Message = tr("Fertig! Alle Aufnahmen sind geprüft und liegen als FLAC auf der Festplatte.", "Done! All recordings are checked and saved as FLAC on the hard drive.")
		if s.Transfer {
			s.Message = tr("Fertig! Alle Aufnahmen sind umgewandelt und zu CoBiS hochgeladen.", "Done! All recordings are converted and uploaded to CoBiS.")
		}
		s.Errors = nFehler // maßgeblich sind die Aufnahmen der Karte (nach Fortsetzen nicht doppelt)
		if s.Errors > 0 {  // nicht „alle“: Dateien mit Fehler fehlen bei CoBiS
			s.Message = fmt.Sprintf(tr("Fertig – aber %d Datei(en) konnten nicht umgewandelt werden (siehe Hinweise). Bitte die Karte noch nicht formatieren: Karte noch einmal wählen und starten, dann werden diese Dateien erneut versucht. Klappt es wieder nicht, CoBiS Bescheid geben.",
				"Done – but %d file(s) could not be converted (see notes). Please do not format the card yet: select the card again and start, these files will be retried. If it fails again, let CoBiS know."), s.Errors)
		}
		if s.Errors > 0 && s.Warnung != "" { // FAT32: erneut starten hilft erst nach dem Umstellen der Platte
			s.Message = fmt.Sprintf(tr("Fertig – aber %d Datei(en) konnten nicht umgewandelt werden, vermutlich weil die Sicherungsplatte FAT32 ist (siehe roter Hinweis). Bitte die Karte noch nicht formatieren und CoBiS Bescheid geben.",
				"Done – but %d file(s) could not be converted, probably because the backup drive is FAT32 (see red note). Please do not format the card yet and let CoBiS know."), s.Errors)
		}
		if s.Errors == 0 {
			s.Warnung = "" // hat doch alles gepasst (z. B. Platz durch gelöschte, gesicherte Dateien)
		}
	})
	return nil
}

func entryStillValid(e FileEntry, audioDir string) bool {
	if e.Status == "unbrauchbar" {
		return true
	}
	if e.Status == "fehler" {
		return false // beim nächsten Lauf erneut versuchen
	}
	st, err := os.Stat(filepath.Join(audioDir, filepath.FromSlash(e.localRel())))
	return err == nil && st.Size() == e.Bytes
}

func (j *Job) processFile(f srcFile, audioDir, sessionDir string, refFmt *WavFormat, fat bool) FileEntry {
	name := filepath.Base(f.Rel)
	j.mu.Lock()
	j.current[name] = true
	j.mu.Unlock()
	var counted int64
	finish := func(e FileEntry) FileEntry {
		j.mu.Lock()
		delete(j.current, name)
		rest := f.Size - counted
		j.st.DoneBytes += rest
		j.newBytes += rest
		j.st.DoneFiles++
		j.st.FlacBytes += e.Bytes
		if e.Flac != "" {
			j.flacFiles++
			j.flacB += e.Bytes
		}
		switch e.Status {
		case "repariert":
			j.st.Repaired++
		case "unbrauchbar":
			j.st.Unusable++
		case "fehler":
			j.st.Errors++
		}
		j.mu.Unlock()
		return e
	}
	e := FileEntry{Rel: f.Rel, WavSize: f.Size}

	// Sonderfall: bereits konvertierte FLAC-Dateien → prüfen und unverändert übernehmen.
	if strings.EqualFold(filepath.Ext(f.Rel), ".flac") {
		cloudRel := stripFatDay(f.Rel) // Quelle ist eine frühere FAT-Sitzung: Tagesordner nicht in die Cloud
		loc := fatLocalRel(cloudRel, fat)
		dst := filepath.Join(audioDir, filepath.FromSlash(loc))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		if err := VerifyFlac(f.Abs, func(n int64) {
			j.mu.Lock()
			j.st.DoneBytes += n
			j.newBytes += n
			j.mu.Unlock()
			counted += n
		}); err != nil {
			e.Status, e.Error = "unbrauchbar", tr("FLAC beschädigt: ", "FLAC damaged: ")+err.Error()
			j.note(name + ": " + e.Error)
			if f.Size < 200<<20 {
				dd := filepath.Join(sessionDir, "defekt")
				os.MkdirAll(dd, 0o755)
				copyFile(f.Abs, filepath.Join(dd, name))
			}
			return finish(e)
		}
		if err := copyFile(f.Abs, dst); err != nil {
			e.Status, e.Error = "fehler", err.Error()
			j.note(name + ": " + err.Error())
			return finish(e)
		}
		size, sum, err := hashFile(dst)
		if err != nil {
			e.Status, e.Error = "fehler", err.Error()
			j.note(name + ": " + err.Error())
			return finish(e)
		}
		e.Status, e.Flac, e.Bytes, e.SHA256 = "ok", cloudRel, size, sum
		if loc != cloudRel {
			e.Lokal = loc
		}
		return finish(e)
	}

	wi, err := AnalyzeWav(f.Abs)
	if err != nil {
		e.Status, e.Error = "fehler", err.Error()
		j.note(name + ": " + err.Error())
		return finish(e)
	}
	if wi.Unusable == "" && !wi.FormatOK {
		if refFmt == nil {
			wi.Unusable = tr("Formatangaben fehlen und es gibt keine intakte Nachbardatei", "format information missing and there is no intact neighbouring file")
		} else {
			wi.Format = *refFmt
			wi.FormatOK = true
			wi.Repairs = append(wi.Repairs, tr("Formatangaben fehlten – von intakter Nachbardatei übernommen", "format information was missing – taken from an intact neighbouring file"))
			if r := wi.DataBytes % int64(refFmt.BlockAlign); r != 0 {
				wi.DataBytes -= r
			}
			if wi.DataBytes <= 0 {
				wi.Unusable = tr("enthält keine Audiodaten", "contains no audio data")
			}
		}
	}
	if wi.Unusable != "" {
		e.Status, e.Error = "unbrauchbar", wi.Unusable
		j.note(name + tr(": unbrauchbar – ", ": unusable – ") + wi.Unusable)
		if f.Size > 0 && f.Size < 200<<20 { // Original für Ralph aufheben
			dd := filepath.Join(sessionDir, "defekt")
			os.MkdirAll(dd, 0o755)
			copyFile(f.Abs, filepath.Join(dd, name))
		}
		return finish(e)
	}

	rel := stripFatDay(strings.TrimSuffix(f.Rel, filepath.Ext(f.Rel)) + ".flac")
	loc := fatLocalRel(rel, fat)
	dst := filepath.Join(audioDir, filepath.FromSlash(loc))
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := dst + ".part"
	res, err := EncodeFlac(f.Abs, wi, tmp, name, func(n int64) {
		j.mu.Lock()
		j.st.DoneBytes += n
		j.newBytes += n
		j.mu.Unlock()
		counted += n
	})
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
		e.Status, e.Error = "fehler", err.Error()
		j.note(name + ": " + err.Error())
		return finish(e)
	}
	e.Flac, e.Bytes, e.SHA256 = rel, res.Bytes, res.SHA256
	if loc != rel {
		e.Lokal = loc
	}
	e.Status = "ok"
	if len(wi.Repairs) > 0 {
		e.Status = "repariert"
		e.Repairs = wi.Repairs
		j.note(name + tr(": repariert, vollständig nutzbar – ", ": repaired, fully usable – ") + strings.Join(wi.Repairs, "; "))
	}
	return finish(e)
}

func loadState(p string) map[string]FileEntry {
	m := map[string]FileEntry{}
	f, err := os.Open(p)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e FileEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Rel != "" {
			m[e.Rel] = e // spätere Einträge überschreiben frühere
		}
	}
	if err := sc.Err(); err != nil {
		logf("%s: Rest nicht lesbar (%v)", filepath.Base(p), err)
	}
	return m
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst + ".part")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst + ".part")
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(dst+".part", dst); err != nil {
		return err
	}
	if st, err := in.Stat(); err == nil { // Änderungsdatum erhalten (wichtig für Logs)
		os.Chtimes(dst, st.ModTime(), st.ModTime())
	}
	return nil
}

func human(b int64) string {
	switch {
	case b >= 1e12:
		return fmt.Sprintf("%.2f TB", float64(b)/1e12)
	case b >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(b)/1e9)
	case b >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(b)/1e6)
	}
	return fmt.Sprintf("%d KB", b/1000)
}

func msgBusy() string {
	return tr("es läuft bereits eine Übertragung", "a transfer is already running")
}
