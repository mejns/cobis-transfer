package main

// Dauerhafter Verlauf + Beobachter-Modus.
//
// Ralphs Empfänger schreibt seinen Verlauf dauerhaft nach verlauf.jsonl und
// meldet nach jedem Durchgang seinen Stand in die Cloud:
//   .cobis/empfaenger.json  – Übertragungen, Platten, Zeitpunkt
//   .cobis/verlauf.jsonl    – kompletter Verlauf (Ereignisse)
// Der Beobachter (Jonas, „CoBiS-Beobachter.exe“) liest das plus die
// status.json der Helfer direkt aus der Cloud. Er lädt nichts herunter und
// löscht nichts; er braucht keine Platten. Schreiben darf er nur die Wartungstage
// (.cobis/wartung.json, siehe wartung.go).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxEvents = 5000

// observer: Programm läuft als Beobachter (eigene Einstellungsdateien, Port 47833).
var observer bool

// recvFile: Dateiname im Einstellungsordner – der Beobachter hat eigene Dateien,
// damit er auf demselben PC neben einem Empfänger laufen kann.
func recvFile(name string) string {
	if observer {
		return "beobachter_" + name
	}
	return name
}

func observerByName() bool {
	for _, a := range os.Args[1:] {
		if strings.Contains(strings.ToLower(a), "beob") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(filepath.Base(os.Args[0])), "beob")
}

var verlaufMu sync.Mutex // Anhängen und Neuschreiben des Verlaufs

func verlaufPath() string { return filepath.Join(appDir, recvFile("verlauf.jsonl")) }

func appendVerlauf(e RecvEvent) {
	if observer {
		return // der Beobachter übernimmt Ralphs Verlauf komplett (saveVerlauf)
	}
	b, _ := json.Marshal(e)
	verlaufMu.Lock()
	defer verlaufMu.Unlock()
	if e.ID <= mergedUpTo {
		return // steht schon in der beim Zusammenführen geschriebenen Datei
	}
	if f, err := os.OpenFile(verlaufPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		f.Write(append(b, '\n'))
		f.Close()
	}
}

func parseVerlauf(b []byte) []RecvEvent {
	var out []RecvEvent
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e RecvEvent
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Text != "" {
			out = append(out, e)
		}
	}
	if len(out) > maxEvents {
		out = out[len(out)-maxEvents:]
	}
	return out
}

// loadVerlauf: Verlauf beim Start wieder einlesen (bleibt dauerhaft stehen).
func (r *Receiver) loadVerlauf() {
	b, err := os.ReadFile(verlaufPath())
	if err != nil {
		return
	}
	ev := parseVerlauf(b)
	r.mu.Lock()
	r.events = ev
	for _, e := range ev {
		if e.ID > r.nextID {
			r.nextID = e.ID
		}
	}
	r.evChanged = true
	r.mu.Unlock()
}

// RalphInfo: Stand von Ralphs Empfänger, wie er ihn in die Cloud meldet.
type RalphInfo struct {
	Zeit     string        `json:"zeit"`
	Rechner  string        `json:"rechner,omitempty"` // Rechner, auf dem der Empfänger arbeitet
	Version  string        `json:"version"`
	Disks    [2]string     `json:"platten"`
	Inbox    string        `json:"cloud"`
	Busy     string        `json:"busy"`
	Sessions []RecvSession `json:"sessions"`
	Cloud    *CloudInfo    `json:"cloud_info,omitempty"`
	Einzel   singleStats   `json:"einzel"`
	Fruehere []string      `json:"fruehere,omitempty"`
	Error    string        `json:"fehler,omitempty"` // nur Beobachter: Abruf fehlgeschlagen
}

// publish (Ralphs Empfänger): Stand + Verlauf in die Cloud schreiben.
var heartbeatEvery = 5 * time.Minute

var pubMu sync.Mutex // Lebenszeichen und Rundenende nicht gleichzeitig

func (r *Receiver) publish(cfg RecvConfig) {
	pubMu.Lock()
	defer pubMu.Unlock()
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return
	}
	r.mu.Lock()
	info := RalphInfo{Zeit: time.Now().Format(time.RFC3339), Rechner: hostName(), Version: appVersion, Disks: r.disk, Inbox: r.inbox, Busy: r.busy, Cloud: r.cloud, Einzel: r.singles, Fruehere: r.formers}
	for _, s := range r.sessions {
		info.Sessions = append(info.Sessions, *s)
	}
	changed := r.evChanged
	r.evChanged = false // vor dem Lesen zurücksetzen: ein Ereignis währenddessen setzt es wieder
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b, _ := json.Marshal(info)
	resetChanged := func() {
		if changed {
			r.mu.Lock()
			r.evChanged = true
			r.mu.Unlock()
		}
	}
	if err := rm.PutBytes(ctx, ".cobis/empfaenger.json", b); err != nil {
		logf("Stand in die Cloud melden: %v", err)
		resetChanged()
		return
	}
	if changed {
		vb, err := os.ReadFile(verlaufPath())
		if err == nil {
			err = rm.PutBytes(ctx, ".cobis/verlauf.jsonl", vb)
		}
		if err != nil {
			resetChanged()
		}
	}
}

// observeLoop (Beobachter): jede Minute Ralphs Stand, Verlauf und die
// Lebenszeichen der Helfer aus der Cloud lesen.
func (r *Receiver) observeLoop() {
	for {
		r.observeOnce()
		time.Sleep(time.Minute)
	}
}

func (r *Receiver) observeOnce() {
	cfg := loadRecvConfig()
	r.mu.Lock()
	r.lastScan = time.Now()
	r.mu.Unlock()
	if cfg.Cloud.Empty() {
		r.setInbox("nicht eingerichtet")
		return
	}
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		r.setInbox("Fehler: " + err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	refreshWartung(ctx, rm)

	// 1. Ralphs Stand
	var info RalphInfo
	var buf bytes.Buffer
	switch err := rm.Get(ctx, ".cobis/empfaenger.json", &buf); {
	case errors.Is(err, errNotFound):
		info.Error = "Ralphs Empfänger hat sich noch nicht gemeldet"
	case err != nil:
		r.setInbox("Fehler: " + err.Error())
		return
	default:
		if json.Unmarshal(buf.Bytes(), &info) != nil {
			info.Error = "Meldung von Ralphs Empfänger unlesbar"
		}
	}
	// Einzelner Aussetzer (Ralph schreibt gerade): letzten guten Stand stehen lassen statt alle
	// Stationen eine Minute lang als „nicht angekommen“ zu zeigen; erst nach 3 Runden leeren
	if info.Error != "" {
		r.mu.Lock()
		had := r.ralph != nil && r.ralph.Error == ""
		r.mu.Unlock()
		if had && obsBad < 3 {
			obsBad++
			r.setInbox("ok")
			return
		}
	} else {
		obsBad = 0
	}
	r.setInbox("ok")

	// 2. Verlauf (Ralphs Datei ist die Quelle; lokale Kopie bleibt stehen)
	buf.Reset()
	if rm.Get(ctx, ".cobis/verlauf.jsonl", &buf) == nil && buf.Len() > 0 {
		ev := parseVerlauf(buf.Bytes())
		r.mu.Lock()
		old := len(r.events)
		// Rechnerwechsel bei Ralph (Verlauf neu nummeriert) oder erste Runde nach dem Start:
		// in derselben Sperre wie das Ersetzen kennzeichnen – sonst sah die Oberfläche die neuen
		// Nummern mit altem verlauf_gen und meldete alles als neu (ab 0.9.26)
		var maxNew int64
		for _, e := range ev {
			maxNew = max(maxNew, e.ID)
		}
		if r.evRechner == "" || (info.Rechner != "" && r.evRechner != info.Rechner) || maxNew < r.nextID {
			r.evGen++
		}
		if info.Rechner != "" {
			r.evRechner = info.Rechner
		} else if r.evRechner == "" {
			r.evRechner = "?"
		}
		r.events = ev
		r.nextID = 0
		for _, e := range ev {
			if e.ID > r.nextID {
				r.nextID = e.ID
			}
		}
		r.mu.Unlock()
		if len(ev) >= old {
			os.WriteFile(verlaufPath(), buf.Bytes(), 0o644)
		}
	}

	// 3. Übertragungen: Ralphs Sicht + Live-Stand der Helfer aus der Cloud
	sess := map[string]*RecvSession{}
	for i := range info.Sessions {
		s := info.Sessions[i]
		s.Folder = "" // Ordner liegt auf Ralphs Rechner
		sess[s.Key] = &s
	}
	if rels, err := findCloudSessions(ctx, rm); err == nil {
		for _, rel := range rels {
			key := path.Base(rel)
			var st statusFile
			var sb bytes.Buffer
			if rm.Get(ctx, path.Join(rel, "status.json"), &sb) == nil {
				json.Unmarshal(sb.Bytes(), &st)
				noteStatus(st, key, time.Now()) // Tempo für die Cloud-Karte
			}
			inCloud := 0
			for p := range listTree(ctx, rm, path.Join(rel, "audio"), 4) {
				if strings.HasSuffix(strings.ToLower(p), ".flac") {
					inCloud++
				}
			}
			s := sess[key]
			if s == nil {
				s = &RecvSession{Key: key, Station: st.Station, StationName: st.StationName}
				if s.Station == "" {
					s.Station = strings.SplitN(key, "_", 2)[0]
				}
				s.Note = "noch nicht bei Ralph angekommen"
				sess[key] = s
			}
			if st.Eingelesen != "" {
				s.Eingelesen = st.Eingelesen
			}
			if st.Phase != "" {
				s.HelperPhase, s.HelperUpdate = st.Phase, st.Updated
				s.HelperVer = st.Version
				s.HelperUpd = helperUpdText(st)
				var base *SenderMeld // Ralphs Auswertung bleibt, Sender-Angaben kommen dazu (auf einer Kopie)
				if s.Meld != nil {
					c := *s.Meld
					base = &c
				}
				if m := applyStatusMeld(base, st, base == nil); !m.empty() {
					s.Meld = m
				} else if base != nil {
					s.Meld = nil // nichts mehr zu melden
				}
				s.Helper, s.Recorder = st.Helper, st.Recorder
				if st.Leistung != nil { // Tempo und Rückstand frisch vom Helfer, nicht aus Ralphs älterem Stand
					s.Leistung = st.Leistung
				}
				if st.TotalFiles > 0 {
					s.TotalFiles = st.TotalFiles
				}
				s.Repaired, s.Unusable = st.Repaired, st.Unusable
				if st.FirstFile != "" {
					s.FirstFile, s.LastFile = st.FirstFile, st.LastFile
				}
			}
			// gerade gesicherte Dateien liegen bis zur nächsten Runde noch in der Cloud und
			// stecken dann in beiden Summanden: „✓ fertig“ erst, wenn der Helfer selbst „done“
			// meldet (ab 0.9.26)
			ralphUp := s.Uploaded
			if up := s.Secured + inCloud; up > s.Uploaded {
				s.Uploaded = up
			}
			if s.TotalFiles > 0 && s.Uploaded >= s.TotalFiles && ralphUp < s.TotalFiles && s.HelperPhase != "done" {
				s.Uploaded = max(s.TotalFiles-1, 0)
			}
			if s.TotalFiles > 0 && s.Uploaded > s.TotalFiles {
				s.Uploaded = s.TotalFiles
			}
		}
	}
	r.mu.Lock()
	r.sessions = sess
	r.disk = info.Disks
	r.busy = ""
	r.cloud = info.Cloud
	r.singles = info.Einzel
	r.formers = info.Fruehere
	ri := info
	ri.Sessions = nil
	ri.Cloud = nil
	r.ralph = &ri
	r.mu.Unlock()
}

var obsBad int // Runden in Folge ohne lesbaren Stand von Ralph (nur der Beobachter-Durchlauf schreibt)

func lastEvents(ev []RecvEvent, n int) []RecvEvent {
	if len(ev) > n {
		ev = ev[len(ev)-n:]
	}
	return append([]RecvEvent(nil), ev...)
}
