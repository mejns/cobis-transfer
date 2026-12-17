package main

// Gleichwertige Platten, Schritt 3: Sperre in der Cloud. Ralph nutzt mehrere Rechner;
// es arbeitet immer nur einer (lädt, sichert, löscht, quittiert). Weitere zeigen nur an.
//
//   .cobis/empfaenger/sperre.json   Rechner, Start-ID, Version, Zeit, frei
//
// Regeln:
//   - Die eigene Sperre (gleiche Start-ID) gilt ohne erneutes Schreiben; erneuert wird sie
//     nur vom Lebenszeichen (jede Minute, erst lesen, dann schreiben).
//   - Derselbe Rechner nach Neustart/Update (gleicher Rechnername) nimmt sie sofort wieder.
//   - Sonst nimmt ein Rechner eine Sperre nur, wenn bei ihm eine eingerichtete Platte steckt
//     („eligible“) und die Sperre fehlt, freigegeben ist (Programm beendet), zweimal
//     hintereinander unlesbar ist oder seit 10 min kein Lebenszeichen kam (Zeit laut Server).
//     So greift ein Test- oder Zweitrechner ohne Platten nie still nach Ralphs Empfänger.
//   - Knopf „Hier übernehmen“ nimmt die Sperre immer.
//   - Ist die Cloud kurz nicht erreichbar, bleibt der letzte Zustand (aktiv bzw. passiv).
//   - Der Beobachter fasst die Sperre nie an.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cloudStateDir = ".cobis/empfaenger"
	lockStale     = 10 * time.Minute
	lockHeartbeat = time.Minute
)

type lockInfo struct {
	Rechner string `json:"rechner"`
	StartID string `json:"start_id"`
	Version string `json:"version"`
	Zeit    string `json:"zeit"`
	Linie   int    `json:"linie"` // 0 = alles (später: Sperre je Linie)
	Frei    bool   `json:"frei,omitempty"`
}

type lockState struct {
	mu       sync.Mutex
	known    bool // Zustand mindestens einmal aus der Cloud bestimmt
	active   bool
	released bool // beim Beenden freigegeben – nichts mehr schreiben
	holder   lockInfo
	seen     time.Time // letztes Lebenszeichen des Halters laut Server
	started  bool      // Lebenszeichen-Schleife läuft
}

var (
	lockTaken atomic.Bool
	myStartID = randomID()
	lock      lockState
	lockWait  = 2 * time.Second // Zeit zwischen Schreiben und Gegenlesen
	hostName  = defaultHostName
)

func lockPath() string { return cloudStateDir + "/sperre.json" }

// readLock: errNotFound, wenn es keine Sperre gibt; broken=true bei unlesbarem Inhalt.
func readLock(ctx context.Context, rm Remote) (li *lockInfo, mt time.Time, broken bool, err error) {
	var buf bytes.Buffer
	if err := rm.Get(ctx, lockPath(), &buf); err != nil {
		return nil, time.Time{}, false, err
	}
	var x lockInfo
	if json.Unmarshal(buf.Bytes(), &x) != nil || x.StartID == "" {
		return nil, time.Time{}, true, nil
	}
	if es, err := rm.List(ctx, cloudStateDir); err == nil {
		for _, e := range es {
			if e.Name == "sperre.json" {
				mt = e.MTime
			}
		}
	}
	return &x, mt, false, nil
}

func writeLock(ctx context.Context, rm Remote, free bool) error {
	b, _ := json.Marshal(lockInfo{Rechner: hostName(), StartID: myStartID, Version: appVersion, Zeit: time.Now().Format(time.RFC3339), Frei: free})
	return putAtomic(ctx, rm, lockPath(), b)
}

// serverNow: aktuelle Zeit laut Server (Änderungszeit einer frisch geschriebenen Datei).
// ok=false, wenn der Server keine Zeit liefert – dann wird nichts als verwaist gewertet.
func serverNow(ctx context.Context, rm Remote) (time.Time, bool) {
	if err := rm.PutBytes(ctx, cloudStateDir+"/uhr.txt", []byte(myStartID)); err != nil {
		return time.Time{}, false
	}
	es, err := rm.List(ctx, cloudStateDir)
	if err != nil {
		return time.Time{}, false
	}
	for _, e := range es {
		if e.Name == "uhr.txt" && !e.MTime.IsZero() {
			return e.MTime, true
		}
	}
	return time.Time{}, false
}

// acquireLock: Sperre nehmen, wenn möglich. eligible: bei diesem Rechner steckt eine
// eingerichtete Platte. Liefert, ob dieser Rechner aktiv ist, und den Halter.
func acquireLock(ctx context.Context, rm Remote, force, eligible bool) (bool, lockInfo, time.Time, error) {
	li, mt, broken, err := readLock(ctx, rm)
	if err != nil && !errors.Is(err, errNotFound) {
		return false, lockInfo{}, time.Time{}, err
	}
	// unlesbar oder kurz „nicht da“ (während der andere Rechner sie per MOVE erneuert): noch
	// einmal lesen – erst zweimal „nicht da“ gilt als keine Sperre (ab 0.9.23)
	if broken || (li == nil && errors.Is(err, errNotFound)) {
		time.Sleep(lockWait)
		if li, mt, broken, err = readLock(ctx, rm); err != nil && !errors.Is(err, errNotFound) {
			return false, lockInfo{}, time.Time{}, err
		}
	}
	var holder lockInfo
	if li != nil {
		holder = *li
	}
	take := force
	switch {
	case li != nil && li.StartID == myStartID && !li.Frei:
		return true, holder, mt, nil // eigene Sperre – erneuert wird im Lebenszeichen
	case li != nil && li.Rechner == hostName():
		take = true // derselbe Rechner nach Neustart oder Update
	case li == nil || li.Frei: // keine, zweimal unlesbare oder freigegebene Sperre
		take = take || eligible
	default:
		// Vorfilter mit der eigenen Uhr (spart das Schreiben der Uhr-Datei bei ganz frischer
		// Sperre); entschieden wird mit der Zeit des Servers.
		if !take && eligible && !mt.IsZero() && time.Since(mt) > 2*time.Minute {
			if now, ok := serverNow(ctx, rm); ok && now.Sub(mt) > lockStale {
				take = true
			}
		}
	}
	if !take {
		return false, holder, mt, nil
	}
	if err := writeLock(ctx, rm, false); err != nil {
		return false, holder, mt, err
	}
	lockTaken.Store(true) // neu genommen: Stand des bisherigen Halters übernehmen (syncFromCloud)
	time.Sleep(lockWait)
	li, mt, broken, err = readLock(ctx, rm)
	if err != nil {
		return false, holder, mt, err
	}
	if broken || li == nil {
		return false, holder, mt, errors.New("Sperre nach dem Schreiben unlesbar")
	}
	return li.StartID == myStartID, *li, mt, nil
}

// checkLock vor jedem Durchlauf. Liefert, ob dieser Rechner arbeiten darf, sonst eine
// Meldung für die Anzeige; offline=true, wenn die Cloud gerade nicht erreichbar war.
func (r *Receiver) checkLock(cfg RecvConfig, force, eligible bool) (active bool, msg string, offline bool) {
	if observer {
		return false, "Beobachter", false
	}
	lock.mu.Lock()
	released := lock.released
	lock.mu.Unlock()
	if released {
		return false, "Programm wird beendet", false
	}
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return false, err.Error(), false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	act, li, mt, err := acquireLock(ctx, rm, force, eligible)
	lock.mu.Lock()
	if err != nil {
		// Cloud gerade nicht erreichbar: letzten Zustand behalten.
		known, was := lock.known, lock.active
		lock.mu.Unlock()
		if known && was {
			return true, "Cloud gerade nicht erreichbar", true
		}
		return false, "Cloud nicht erreichbar – nur Abgleich der Platten, nichts wird geladen oder gelöscht", true
	}
	wasActive, wasKnown := lock.active, lock.known
	lock.known, lock.active, lock.holder, lock.seen = true, act, li, mt
	startHB := !lock.started && act
	if startHB {
		lock.started = true
	}
	lock.mu.Unlock()
	if startHB && !noLockHeartbeat {
		go r.heartbeat()
	}
	if act && ((!wasActive && wasKnown) || force) {
		r.event("info", "Empfänger arbeitet jetzt auf diesem Rechner ("+hostName()+")")
	}
	if act {
		return true, "", false
	}
	return false, foreignMsg(li, mt, eligible), false
}

func foreignMsg(li lockInfo, mt time.Time, eligible bool) string {
	since := ""
	if !mt.IsZero() {
		since = " (Lebenszeichen " + mt.Local().Format("02.01. 15:04") + ")"
	}
	switch {
	case li.Rechner == "":
		return "Hier steckt keine eingerichtete Platte – Platte anschließen oder „Hier übernehmen“"
	case li.Frei:
		return "Empfänger zuletzt auf Rechner " + li.Rechner + " beendet – hier steckt keine eingerichtete Platte. Platte anschließen oder „Hier übernehmen“"
	case !eligible:
		return "Empfänger läuft auf Rechner " + li.Rechner + since + " – hier nur Anzeige"
	}
	return "Empfänger läuft auf Rechner " + li.Rechner + since + " – hier nur Anzeige (Übernahme automatisch nach 10 min ohne Lebenszeichen)"
}

// heartbeat erneuert die Sperre jede Minute, solange dieser Rechner aktiv ist – auch während
// langer Durchläufe. Erst lesen, dann schreiben: hat ein anderer Rechner übernommen, wird
// dieser hier passiv und schreibt nichts mehr.
func (r *Receiver) heartbeat() {
	for {
		time.Sleep(lockHeartbeat)
		r.heartbeatOnce()
	}
}

func (r *Receiver) heartbeatOnce() {
	if !lockActive() {
		return
	}
	rm, err := openRemote(loadRecvConfig().Cloud)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	li, mt, broken, err := readLock(ctx, rm)
	switch {
	case err != nil && !errors.Is(err, errNotFound):
		return // Cloud nicht erreichbar: Zustand behalten
	case err == nil && !broken && (li.StartID != myStartID || li.Frei):
		lock.mu.Lock()
		lock.active, lock.holder, lock.seen = false, *li, mt
		lock.mu.Unlock()
		r.event("info", "Rechner "+li.Rechner+" hat den Empfänger übernommen – hier nur noch Anzeige")
		return
	}
	if lockActive() {
		writeLock(ctx, rm, false)
	}
}

// lockActive: Stand im Speicher (für Veröffentlichen und Cloud-Übersicht).
func lockActive() bool {
	if observer {
		return false
	}
	lock.mu.Lock()
	defer lock.mu.Unlock()
	return lock.known && lock.active && !lock.released
}

// lockStillMine liest die Sperre frisch aus der Cloud – direkt vor dem Löschen in der Cloud
// und vor dem Versenden von Quittungen. Im Zweifel (nicht lesbar): nein.
func lockStillMine(ctx context.Context, rm Remote) bool {
	if !lockActive() {
		return false
	}
	li, _, broken, err := readLock(ctx, rm)
	if err != nil || broken || li == nil {
		return false
	}
	if li.StartID != myStartID || li.Frei {
		lock.mu.Lock()
		lock.active, lock.holder = false, *li
		lock.mu.Unlock()
		return false
	}
	return true
}

// lockForeign: Name des Rechners, der gerade arbeitet, wenn dieser hier nur anzeigt
// („-“, wenn niemand die Sperre hält, dieser Rechner sie aber nicht nehmen darf).
func lockForeign() string {
	lock.mu.Lock()
	defer lock.mu.Unlock()
	if lock.known && !lock.active && !lock.released {
		if lock.holder.Rechner == "" {
			return "-"
		}
		return lock.holder.Rechner
	}
	return ""
}

// releaseLock beim Beenden: Sperre als frei markieren (nur wenn sie noch diesem Rechner
// gehört). Danach schreibt dieser Prozess nichts mehr in die Sperre.
func releaseLock() {
	lock.mu.Lock()
	was := lock.known && lock.active && !lock.released
	lock.released, lock.active = true, false
	lock.mu.Unlock()
	if !was || observer {
		return
	}
	rm, err := openRemote(loadRecvConfig().Cloud)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if li, _, broken, err := readLock(ctx, rm); err == nil && !broken && li.StartID == myStartID {
		writeLock(ctx, rm, true)
	}
}

// noLockHeartbeat: nur in Tests – keine Endlos-Goroutine, die globale Einstellungen liest.
var noLockHeartbeat = false
