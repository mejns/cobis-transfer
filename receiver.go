package main

// Empfänger-Modus (Ralph): überwacht den Eingangsordner, sichert jede fertige
// FLAC-Datei auf Platte 1 UND Platte 2, prüft beide Kopien per SHA-256 gegen das
// Protokoll des Helfers und zeigt pro Station den Fortschritt. Löscht nichts.
//
// Quelle ist vorerst ein Ordner (z. B. per Nextcloud-/OneDrive-Programm synchronisiert
// oder der Zielordner der Helfer-App beim Testen). Später kommt hier der direkte
// Download aus der Cloud (WebDAV) dazu.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	// Ort dieses Rechners auf der Cloud-Karte (ab 0.9.12); leer = Freiburg.
	Ort *Standort `json:"ort,omitempty"`
}

type RecvSession struct {
	Key          string      `json:"key"` // Ordnername der Sitzung
	Station      string      `json:"station"`
	StationName  string      `json:"station_name"`
	Helper       string      `json:"helfer"`
	Recorder     string      `json:"rekorder"`
	FirstFile    string      `json:"erste_aufnahme"`
	LastFile     string      `json:"letzte_aufnahme"`
	HelperPhase  string      `json:"phase_helfer"`
	HelperUpdate string      `json:"aktualisiert_helfer"`
	HelperVer    string      `json:"version_helfer,omitempty"` // Programmversion beim Helfer (aus status.json)
	HelperUpd    string      `json:"update_helfer,omitempty"`  // Update-Stand beim Helfer (ab Sender 0.9.18)
	Meld         *SenderMeld `json:"meldungen,omitempty"`      // Reparaturen/Fehler/Hinweise des Senders (ab 0.9.18)
	TotalFiles   int         `json:"dateien_gesamt"`
	Arrived      int         `json:"angekommen"`
	Secured      int         `json:"gesichert"`  // auf mindestens einer Platte
	Secured2     int         `json:"gesichert2"` // auf Platte 2
	Unusable     int         `json:"unbrauchbar"`
	Repaired     int         `json:"repariert"`
	BadCopies    int         `json:"pruefsummenfehler"`
	TotalBytes   int64       `json:"wav_bytes_gesamt"`
	FlacBytes    int64       `json:"flac_bytes_gesichert"`
	FirstSeen    time.Time   `json:"zuerst_gesehen"`
	Complete     bool        `json:"komplett"`
	Note         string      `json:"hinweis"`
	Uploaded     int         `json:"hochgeladen"`     // vom Helfer in der Cloud angekommen (inkl. schon gesicherter)
	Secured1     int         `json:"gesichert1"`      // auf Platte 1 (Gesichert: auf mind. einer Platte; Secured2: auf Platte 2)
	Both         int         `json:"gesichert_beide"` // auf beiden Platten
	NoDisk       bool        `json:"keine_platte"`    // keine Platte angeschlossen
	Folder       string      `json:"ordner"`
	Notified     bool        `json:"komplett_gemeldet,omitempty"` // „komplett“ schon einmal gemeldet
	ReceiptBoth  bool        `json:"quittung_beide,omitempty"`    // Quittung „auf beiden Platten“ an den Helfer gesendet
	Leistung     *perfInfo   `json:"leistung,omitempty"`          // Leistung beim Helfer (ab Sender 0.9.9)
	Eingelesen   string      `json:"eingelesen,omitempty"`        // Karte im Sender eingelesen (ab 0.9.12)
	AkkuLetzte   float64     `json:"akku_letzte,omitempty"`       // letzte Akkuspannung laut Rekorder-Log (V)
	AkkuMax      float64     `json:"akku_max,omitempty"`          // höchste Akkuspannung laut Rekorder-Log (V)
	Format       int         `json:"format,omitempty"`            // 2 = ab 0.9.8 (gleichwertige Platten)
	Extern       bool        `json:"extern,omitempty"`            // außerhalb des Tools übertragen (z. B. OneDrive), von Hand als erledigt markiert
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
	evChanged bool                // Verlauf seit letzter Veröffentlichung geändert
	ralph     *RalphInfo          // nur Beobachter: letzte Meldung von Ralphs Empfänger
	cloud     *CloudInfo          // Was liegt gerade in der Cloud (ab 0.8.7)
	seen      map[string]Conflict // Konflikte des laufenden Durchlaufs
	singles   singleStats         // Dateien nur auf einer Platte
	synced    bool                // Stand aus der Cloud übernommen, seit dieser Rechner aktiv ist
	formers   []string            // angeschlossene frühere Platten (nur Quelle)
	evGen     int                 // zählt hoch, wenn der Verlauf zusammengeführt wurde
	evRechner string              // Beobachter: Rechner, von dem der angezeigte Verlauf stammt (ab 0.9.26)
	erbe      [2]string           // je Linie: Seriennummer der vollen Vorgängerin, deren Liste gilt
	attached  [2]string           // Platten-ID der zuletzt angeschlossenen Platten (für die Stichprobe)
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
		"conflicts":   cl,
		"sessions":    list,
		"wartung":     wartungSnapshot(),
		"events":      lastEvents(r.events, 1000),
		"busy":        r.busy,
		"disks":       r.disk,
		"inbox":       r.inbox,
		"last_scan":   r.lastScan.Format("15:04:05"),
		"beobachter":  observer,
		"ralph":       r.ralph,
		"cloud":       r.cloud,
		"einzel":      r.singles,
		"fruehere":    r.formers,
		"verlauf_gen": r.evGen,
		"erbe":        r.erbe,
		"sperre":      lockForeign(), // anderer Rechner arbeitet → hier nur Anzeige
		"rechner":     hostName(),
	}
}

func (r *Receiver) setBusy(s string) {
	r.mu.Lock()
	r.busy = s
	r.mu.Unlock()
}

// Loop prüft regelmäßig die Cloud (bzw. den Eingangsordner).
func (r *Receiver) Loop() {
	r.loadVerlauf()
	go r.karteLoop()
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

func (r *Receiver) scanOnce() (more bool) { return r.scan(false) }

var scanQueued atomic.Bool

var listFails int // Durchläufe in Folge, in denen die Cloud nicht vollständig lesbar war (unter scanMu)

// requestScan: Durchlauf anstoßen (nach einer Entscheidung o. Ä.) – höchstens einer wartet, statt
// dass jede Entscheidung einen eigenen vollen Durchlauf in die Schlange stellt (ab 0.9.23).
func (r *Receiver) requestScan() {
	if !scanQueued.CompareAndSwap(false, true) {
		return
	}
	go func() {
		scanMu.Lock() // bis der laufende Durchlauf fertig ist
		scanQueued.Store(false)
		scanMu.Unlock()
		r.scanOnce()
	}()
}

// scan: ein Durchlauf. force: Sperre übernehmen (Knopf „Hier übernehmen“).
func (r *Receiver) scan(force bool) (more bool) {
	if observer {
		return false // der Beobachter liest nur (observeLoop)
	}
	scanMu.Lock()
	defer scanMu.Unlock()
	cfg := loadRecvConfig()
	scanStart := timeNow().Truncate(time.Second) // Ledger-Zeiten haben Sekundengenauigkeit
	r.mu.Lock()
	r.lastScan = time.Now()
	r.mu.Unlock()
	if cfg.Cloud.Empty() {
		r.setInbox("nicht eingerichtet – Cloud-Zugang unter „Einstellungen“ eintragen")
		return false
	}

	// Zuordnung der Platten: die Cloud gilt (ohne Internet: zuletzt bekannter Stand).
	var reg *registry
	regLive, regMissing := false, false
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		r.setInbox("Fehler: " + err.Error())
		return false
	}
	{
		// Wartungstage auch auf einem Rechner, der nur anzeigt
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		refreshWartung(ctx, rm)
		cancel()
	}
	{
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		reg, err = fetchRegistry(ctx, rm)
		cancel()
		switch {
		case err == nil:
			regLive = true
		case errors.Is(err, errNotFound):
			regMissing = true
			reg = loadRegistryCache() // ein einzelnes 404 (z. B. während MOVE) darf „voll/erbt“ nicht verlieren
		case errors.Is(err, errRegistryBroken):
			regMissing = true // wird vom aktiven Rechner neu geschrieben (aus dem letzten Stand)
			reg = loadRegistryCache()
		default:
			reg = loadRegistryCache()
		}
		if m := reg.readOnly(); m != "" {
			r.setInbox(m)
			return false
		}
		if reg != nil {
			cfg = syncCfgFromRegistry(cfg, reg)
		}
	}
	// Platten über ihre Kennungsdatei finden (neuer Rechner, anderer Laufwerksbuchstabe).
	roots := scanRoots()
	cfg = r.discoverDisks(cfg, reg, roots)
	r.noteStrangers(reg, roots)
	formers := formerLines(reg, roots)
	var fnames []string
	for _, f := range formers {
		fnames = append(fnames, f.name())
	}
	r.mu.Lock()
	r.formers = fnames
	r.mu.Unlock()

	var s1, s2 diskState
	cfg, s1, s2 = r.checkDisks(cfg)
	msg := [2]string{s1.Msg, s2.Msg}
	ok := [2]bool{s1.OK, s2.OK}
	if ok[0] && isDriveRoot(cfg.Disk1) {
		msg[0], ok[0] = "wähl einen Unterordner (z. B. E:\\CoBiS_Audio), nicht das ganze Laufwerk", false
	}
	if ok[0] && ok[1] && sameDiskCheck(cfg.Disk1, cfg.Disk2) {
		msg[1], ok[1] = "gleiche Festplatte wie Platte 1 – wähl eine andere", false
	}
	if ok[1] && isDriveRoot(cfg.Disk2) {
		msg[1], ok[1] = "wähl einen Unterordner (z. B. F:\\CoBiS_Audio), nicht das ganze Laufwerk", false
	}
	r.mu.Lock()
	r.disk = msg
	r.mu.Unlock()

	// Nur ein Rechner arbeitet (Sperre in der Cloud); weitere zeigen nur an. Ohne Internet
	// (Sperre unklar) nur der Abgleich der Platten – der braucht die Cloud nicht.
	// eligible: hier steckt eine eingerichtete Platte (laut Zuordnung der Cloud erkannt).
	eligible := (ok[0] && metaFits(cfg.Disk1, cfg.Disk1ID, 1, reg)) || (ok[1] && metaFits(cfg.Disk2, cfg.Disk2ID, 2, reg))
	active, lmsg, offline := r.checkLock(cfg, force, eligible)
	if !active && !offline {
		r.setInbox(lmsg)
		r.mu.Lock()
		r.synced = false
		r.mu.Unlock()
		return false
	}
	metas := r.prepareDisks(cfg, &ok, &msg, reg)
	lines := r.buildLines(cfg, ok, metas)
	r.showDisks(lines, msg)
	r.noteAttached(lines)
	if !active {
		r.setInbox(lmsg)
		r.loadInheritance(context.Background(), nil, reg, lines)
		more = r.reconcile(lines, formers)
		r.updateSingles(lines)
		return more
	}
	r.noteOldCache(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
	defer cancel()
	r.mu.Lock()
	taken := lockTaken.Swap(false)
	needSync := !r.synced || taken
	r.mu.Unlock()
	if needSync { // gerade aktiv geworden: Stand des bisher aktiven Rechners übernehmen
		ok := r.syncFromCloud(ctx, rm)
		r.mu.Lock()
		r.synced = ok
		r.mu.Unlock()
		if !ok {
			// ohne den Stand des bisherigen Rechners nichts veröffentlichen (würde ihn überschreiben)
			r.setInbox("Stand aus der Cloud nicht lesbar – wird beim nächsten Durchlauf erneut versucht")
			r.loadInheritance(ctx, rm, reg, lines) // sonst hielte der Abgleich Geerbtes für fehlend
			more = r.reconcile(lines, formers)
			r.updateSingles(lines)
			return more
		}
	}
	reg = r.updateRegistry(ctx, rm, cfg, metas, lines, reg, regLive, regMissing && eligible)
	r.loadLineMirrors(ctx, rm, reg, lines)
	r.loadInheritance(ctx, rm, reg, lines)
	r.showInheritance(reg, lines)
	defer r.publishAll(cfg, lines)
	// Lebenszeichen während langer Runden (Download + Abgleich), damit der Beobachter nicht
	// „nicht aktiv“ zeigt und Plattenänderungen früh sieht
	hb, hbDone := make(chan struct{}), make(chan struct{})
	defer func() { close(hb); <-hbDone }() // Runde endet erst, wenn auch das Lebenszeichen fertig ist
	every := heartbeatEvery
	go func() {
		defer close(hbDone)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-hb:
				return
			case <-t.C:
				if lockActive() {
					r.publish(cfg)
				}
			}
		}
	}()

	sessions, err := r.fetchSessions(ctx, rm)
	if err != nil {
		listFails++
		if listFails == 3 { // dauerhaft: in den Verlauf, nicht nur in die Statuszeile
			r.event("fehler", "Cloud lässt sich seit 3 Durchläufen nicht vollständig lesen – es wird nichts geladen oder gesichert: "+err.Error())
		}
		r.setInbox("Fehler: " + err.Error())
		more = r.reconcile(lines, formers)
		r.updateSingles(lines)
		return more
	}
	listFails = 0
	switch {
	case !lines[0].ok && !lines[1].ok:
		r.setInbox("verbunden – wartet auf eine Platte")
	case !lines[0].usable() && !lines[1].usable():
		r.setInbox("verbunden – alle angeschlossenen Platten sind voll")
	default:
		r.setInbox("ok")
	}
	r.beginConflicts()
	defer r.endConflicts()
	if lines[0].usable() || lines[1].usable() {
		// je Runde höchstens ca. 8 GB, gerecht auf die Übertragungen verteilt (mind. 1 GB
		// je Übertragung), damit eine große Station die anderen nicht lange warten lässt
		budget := int64(8e9)
		if len(sessions) > 0 {
			budget /= int64(len(sessions))
		}
		if budget < 1e9 {
			budget = 1e9
		}
		for _, cs := range sessions {
			if r.downloadAudio(ctx, rm, cs, lines, budget) {
				more = true
			}
		}
	}
	// Abgleich vor dem Zählen, damit die Anzeige gleich beide Kopien zeigt.
	if r.reconcile(lines, formers) {
		more = true
	}
	// Platte inzwischen abgezogen? Dann gilt sie für die Zählung als unbekannt (Runde
	// „partial“) – sonst lieferte ihr Ledger leer und „beide Platten“ würde für alle
	// Übertragungen zurückgenommen (ab 0.9.26).
	for _, l := range lines {
		if l.isOK() && !l.still() {
			r.lost(l)
		}
	}
	mine := lockStillMine(ctx, rm)
	for _, cs := range sessions {
		if _, err := os.Stat(filepath.Join(cs.local, "state.jsonl")); err == nil {
			r.processSession(ctx, rm, cs, lines, mine)
		}
	}
	r.recountGone(sessions, lines)
	r.cleanupCloud(ctx, rm, sessions, lines, scanStart)
	r.updateSingles(lines)
	r.persist()
	return more
}

// updateRegistry: Platten-ID/Hauptordner der angeschlossenen Platten (und neu gelernte
// Seriennummern) in platten.json eintragen – frisch gelesen, damit eine inzwischen
// gespeicherte Neuzuordnung nicht überschrieben wird. migrate: platten.json fehlt (oder ist
// unlesbar) und hier steckt eine eingerichtete Platte → aus dem letzten Stand anlegen.
func (r *Receiver) updateRegistry(ctx context.Context, rm Remote, cfg RecvConfig, metas [2]*diskMeta, lines [2]*archLine, reg *registry, live, migrate bool) *registry {
	if !live && !migrate {
		return reg
	}
	recvCfgMu.Lock() // nicht gleichzeitig mit dem Speichern der Einstellungen
	defer recvCfgMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Minute) // Einstellungen nie lange blockieren
	defer cancel()
	if !live { // neu anlegen nur, wenn sie auch jetzt (unter der Sperre) noch fehlt (ab 0.9.23)
		if _, err := fetchRegistry(ctx, rm); err == nil {
			live = true
		} else if !errors.Is(err, errNotFound) && !errors.Is(err, errRegistryBroken) {
			return reg
		}
	}
	if live {
		fresh, err := fetchRegistry(ctx, rm)
		if err != nil {
			return reg
		}
		changed := fresh.noteMetas(cfg, metas)
		for _, l := range lines {
			if d := fresh.bySerial(l.serial); d != nil && l.ok && l.full && !d.GesehenVoll {
				d.GesehenVoll, changed = true, true
			}
		}
		if changed {
			if err := putRegistry(ctx, rm, fresh); err != nil {
				logf("Plattenzuordnung in die Cloud: %v", err)
			}
		}
		return fresh
	}
	g := registryFromConfig(cfg, reg)
	g.noteMetas(cfg, metas)
	if err := putRegistry(ctx, rm, g); err != nil {
		logf("Plattenzuordnung in die Cloud: %v", err)
		return reg
	}
	r.event("info", "Plattenzuordnung in die Cloud übernommen (Rechner "+hostName()+")")
	return g
}

// showDisks: Anzeige je Platte (Meldung der Plattenprüfung, ergänzt um „voll“).
func (r *Receiver) showDisks(lines [2]*archLine, msg [2]string) {
	for i, l := range lines {
		if l.ok && l.full {
			msg[i] = "voll – nur noch Quelle für den Abgleich. Bitte eine neue " + l.name() + " einrichten"
		}
	}
	r.mu.Lock()
	r.disk = msg
	r.mu.Unlock()
}

// showInheritance: „übernimmt die Liste der vollen Vorgängerin …“ an die Anzeige hängen.
func (r *Receiver) showInheritance(reg *registry, lines [2]*archLine) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.erbe = [2]string{}
	for i, l := range lines {
		if cur := reg.current(l.n); cur != nil && cur.Erbt && cur.Vorgaenger != "" {
			r.disk[i] += " · übernimmt die Liste der vollen Platte " + cur.Vorgaenger
			r.erbe[i] = cur.Vorgaenger
		}
	}
}

// noteAttached: beim (erneuten) Anschließen einer Platte eine Stichprobe prüfen.
func (r *Receiver) noteAttached(lines [2]*archLine) {
	for i, l := range lines {
		id := ""
		if l.ok && l.meta != nil {
			id = l.meta.PlattenID
		}
		r.mu.Lock()
		fresh := id != "" && r.attached[i] != id
		r.attached[i] = id
		r.mu.Unlock()
		if fresh {
			if dueDiskCheck(l) {
				r.checkDisk(l) // ganze Liste gegen die Platte: höchstens alle 20 h
			}
			r.sampleCheck(l, 5) // Stichprobe bei jedem Anschließen
		}
	}
}

// noteOldCache: Zwischenspeicher bis 0.9.8 wird nicht mehr gebraucht – einmal melden.
func (r *Receiver) noteOldCache(cfg RecvConfig) {
	p := oldCacheRoot(cfg)
	if p == "" {
		return
	}
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		if _, dup := warned.LoadOrStore("altcache|"+p, true); !dup {
			r.event("info", "Der alte Zwischenspeicher "+p+" wird nicht mehr gebraucht (Dateien kommen jetzt direkt auf die Platte) und kann gelöscht werden.")
		}
	}
}

// loadLineMirrors: Spiegel der gerade nicht angeschlossenen Platten aus der Cloud (Anzeige).
func (r *Receiver) loadLineMirrors(ctx context.Context, rm Remote, reg *registry, lines [2]*archLine) {
	for _, l := range lines {
		if l.ok {
			continue
		}
		cur := reg.current(l.n)
		if cur == nil {
			continue // Linie nicht eingerichtet → Stand unbekannt
		}
		if cur.PlattenID == "" {
			continue // seit dem Update noch nie angeschlossen → Stand unbekannt (nicht „leer“)
		}
		if m, err := loadMirrors(ctx, rm, cur.PlattenID); err == nil {
			l.mirror = m
		}
	}
}

func (r *Receiver) updateSingles(lines [2]*archLine) {
	st := computeSingles(lines)
	r.mu.Lock()
	r.singles = st
	r.mu.Unlock()
}

// publishAll: Cloud-Übersicht, Stand, Verlauf und Zustand in die Cloud – nur der aktive Rechner.
func (r *Receiver) publishAll(cfg RecvConfig, lines [2]*archLine) {
	if !lockActive() {
		return
	}
	r.surveyCloud(cfg, false)
	r.publish(cfg)
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	// Spiegel nur von Platten, die am Ende des Durchlaufs noch dieselben sind
	var metas [2]*diskMeta
	var paths [2]string
	for i, l := range lines {
		if l.still() {
			metas[i], paths[i] = l.meta, l.path
		}
	}
	publishState(ctx, rm, metas, paths)
}

// readAkku: Akkuspannung laut Song-Meter-Log (aus bericht.json des Senders): letzte Spannung
// der zeitlich letzten Log-Datei und höchste über alle. Die Logs der Minis sind nicht immer
// zuverlässig – nur als Hinweis verwenden.
func readAkku(dir string) (last, maxV float64) {
	b, err := os.ReadFile(filepath.Join(dir, "bericht.json"))
	if err != nil {
		return 0, 0
	}
	var rep struct {
		Logs []LogSummary `json:"logs"`
	}
	if json.Unmarshal(b, &rep) != nil {
		return 0, 0
	}
	sort.Slice(rep.Logs, func(a, b int) bool { return rep.Logs[a].Datei < rep.Logs[b].Datei })
	for _, l := range rep.Logs {
		if len(l.SpannungV) == 3 && l.SpannungV[1] > 0 {
			maxV = max(maxV, l.SpannungV[1])
			last = l.SpannungV[2]
		}
	}
	return last, maxV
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

type ledgerEntry struct {
	sha, rel, zeit string
	discard        bool // nur beim Übernehmen alter Ledger: bewusst verworfen
}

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
				if s.Format < 2 {
					// gespeichert bis 0.9.7: „gesichert“ hieß „auf Platte 1“
					s.Secured1, s.Both = s.Secured, min(s.Secured, s.Secured2)
					s.Notified = s.Notified || s.Complete
					s.BadCopies = 0 // früher je Versuch gezählt; jetzt: Dateien, die wiederholt scheitern
					s.Format = 2
				}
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
		c.Format = 2
		list = append(list, &c)
	}
	r.mu.Unlock()
	writeJSON(filepath.Join(appDir, "sitzungen.json"), list)
}

// processSession: Logs, Berichte und defekte Originale auf die angeschlossenen Platten,
// Stand der Übertragung zählen, Quittung an den Helfer, Ereignisse.
func (r *Receiver) processSession(ctx context.Context, rm Remote, cs *cloudSession, lines [2]*archLine, mine bool) {
	key, dir := cs.key, cs.local
	st := readStatus(dir)
	state := loadStateCached(filepath.Join(dir, "state.jsonl"))
	akkuLast, akkuMax := readAkku(dir)

	r.mu.Lock()
	s, known := r.sessions[key]
	if known && s.Extern { // als außerhalb übertragen erledigt: nicht mehr zählen (Rest in der Cloud wird
		s.Complete = true // weiter je Datei geladen und gesichert; gelöscht wird nur Gesichertes)
		r.mu.Unlock()
		return
	}
	if !known {
		s = &RecvSession{Key: key, FirstSeen: time.Now()}
		r.sessions[key] = s
	}
	if st.Station != "" {
		s.Station, s.StationName, s.Helper, s.Recorder = st.Station, st.StationName, st.Helper, st.Recorder
		s.FirstFile, s.LastFile, s.HelperPhase, s.HelperUpdate = st.FirstFile, st.LastFile, st.Phase, st.Updated
		s.HelperVer = st.Version
		s.HelperUpd = helperUpdText(st)
		s.Leistung = st.Leistung
		if st.Eingelesen != "" {
			s.Eingelesen = st.Eingelesen
		}
		if akkuMax > 0 {
			s.AkkuLetzte, s.AkkuMax = akkuLast, akkuMax
		}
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
	si := readSessionInfo(dir, key)

	for _, l := range lines {
		if l.ok {
			r.placeExtras(cs, si, l)
		}
	}

	// Stand einer Platte unbekannt (nicht angeschlossen und kein Spiegel, oder mitten im
	// Durchlauf abgezogen): ihre Zahlen bleiben, wie sie waren – kein Kippen, keine Meldungen.
	k1 := lines[0].known() && !lines[0].inheritUnknown
	k2 := lines[1].known() && !lines[1].inheritUnknown
	arrived, secured, sec1, sec2, both, unusable, repaired, uploaded := 0, 0, 0, 0, 0, 0, 0, 0
	var flacBytes int64
	for _, e := range state {
		switch e.Status {
		case "unbrauchbar":
			unusable++
			arrived++
			secured++
			sec1++
			sec2++
			both++
			uploaded++
			continue
		case "fehler":
			continue
		}
		if e.Status == "repariert" {
			repaired++
		}
		if e.Flac == "" {
			continue
		}
		sz, inCloud := cs.remote[e.Flac]
		inCloud = inCloud && sz == e.Bytes
		on1 := k1 && lines[0].has(key, e.Flac, e.SHA256)
		on2 := k2 && lines[1].has(key, e.Flac, e.SHA256)
		if !inCloud && !on1 && !on2 {
			continue // noch nicht (vollständig) angekommen
		}
		arrived++
		uploaded++
		if on1 {
			sec1++
		}
		if on2 {
			sec2++
		}
		if on1 || on2 {
			secured++
			flacBytes += e.Bytes
		}
		if on1 && on2 {
			both++
		}
	}
	pending := r.pendingFor(key)

	note := ""
	switch {
	case !lines[0].ok && !lines[1].ok:
		note = "Keine Platte angeschlossen – es wird nichts gesichert."
	case !lines[0].usable() && !lines[1].usable():
		note = "Angeschlossene Platte ist voll – bitte eine neue Platte einrichten."
	}
	if pending > 0 {
		note = fmt.Sprintf("Entscheidung nötig: %d gleich benannte Datei(en) mit anderem Inhalt", pending)
	}
	folder := ""
	for _, l := range lines {
		if l.ok && !si.lastRec.IsZero() {
			folder = filepath.Join(l.path, stationYearDir(si.lastRec.Year(), si.short))
			break
		}
	}

	meldSum := summarizeState(state) // außerhalb der Sperre (bei großen Karten etwas Rechenzeit)
	r.mu.Lock()
	if s.Extern { // während dieses Durchlaufs als extern markiert: nicht überschreiben
		r.mu.Unlock()
		return
	}
	wasGap := s.Both < s.Secured
	partial := !k1 || !k2
	if partial {
		if !k1 {
			sec1 = s.Secured1
		}
		if !k2 {
			sec2 = s.Secured2
		}
		both = s.Both
		secured = max(secured, min(s.Secured, s.TotalFiles))
	}
	s.Arrived, s.Secured, s.Secured1, s.Secured2, s.Both = arrived, secured, sec1, sec2, both
	s.Unusable, s.Repaired, s.FlacBytes, s.Note, s.Uploaded = unusable, repaired, flacBytes, note, uploaded
	if m := applyStatusMeld(meldSum, st, false); !m.empty() {
		s.Meld = m
	} else {
		s.Meld = nil
	}
	s.BadCopies = badCountFor(key)
	s.NoDisk = !lines[0].ok && !lines[1].ok
	if folder != "" {
		s.Folder = folder
	}
	if s.TotalFiles == 0 {
		s.TotalFiles = len(state)
	}
	done := s.HelperPhase == "done" && s.TotalFiles > 0 && pending == 0
	// Quittung für den Helfer, sobald alles auf mindestens einer Platte liegt.
	needReceipt := done && secured >= s.TotalFiles && !cs.hasReceipt
	gap := done && secured >= s.TotalFiles && both < s.TotalFiles
	// „1 Kopie“ nur melden, solange die Übertragung noch nie komplett war (nach einem
	// Plattenwechsel füllt der Abgleich still nach)
	announceGap := gap && !wasGap && !partial && !s.Notified
	if !partial {
		s.Complete = done && both >= s.TotalFiles
	}
	nowComplete := s.Complete && !wasComplete && !s.Notified
	if s.Complete {
		s.Notified = true
	}
	name := strings.TrimSpace(s.Station + " " + s.StationName)
	zr := ""
	if s.FirstFile != "" {
		zr = s.FirstFile + " – " + s.LastFile
	}
	total := s.TotalFiles
	complete, receiptBoth := s.Complete && !partial, s.ReceiptBoth
	lacking := !partial && s.Both < s.TotalFiles // wirklich etwas nicht auf beiden Platten
	r.mu.Unlock()
	fp := st.Fingerprint
	if complete && fp == "" {
		// ohne Fingerabdruck kann der Sender die Freigabe nicht zuordnen → nächste Runde
		if _, seen := fpWarned.LoadOrStore(key, true); !seen {
			logf("Quittung %s: Fingerabdruck fehlt in status.json – „beide Platten“ später", key)
		}
		complete = false
	}

	if needReceipt && mine {
		q := Receipt{Empfangen: time.Now().Format("02.01.2006 15:04"), Dateien: total, Station: name, Zeitraum: zr, Fingerabdruck: fp}
		if complete {
			q.BeidePlatten, q.Komplett = true, q.Empfangen
		}
		if err := sendReceipt(ctx, rm, cs, q); err != nil {
			logf("Quittung %s: %v", key, err)
		} else {
			if complete {
				r.mu.Lock()
				s.ReceiptBoth = true
				r.mu.Unlock()
			}
			r.sevent("info", s, "Alles gesichert – Quittung an den Helfer", "Quittung an den Helfer gesendet: "+name+" ("+key+")")
		}
	} else if complete && !receiptBoth && mine && cs.hasReceipt {
		// zweite Quittung: jetzt auf beiden Platten → der Helfer darf formatieren
		q := readCloudReceipt(ctx, rm, cs)
		if q.Empfangen == "" {
			q = Receipt{Empfangen: time.Now().Format("02.01.2006 15:04"), Station: name, Zeitraum: zr}
		}
		q.Dateien, q.Fingerabdruck = total, fp
		q.BeidePlatten, q.Komplett = true, time.Now().Format("02.01.2006 15:04")
		if err := sendReceipt(ctx, rm, cs, q); err != nil {
			logf("Quittung (beide Platten) %s: %v", key, err)
		} else {
			r.mu.Lock()
			s.ReceiptBoth = true
			r.mu.Unlock()
			r.sevent("info", s, "Auf beiden Platten – Helfer darf formatieren", "Quittung „auf beiden Platten“ an den Helfer gesendet: "+name+" ("+key+")")
		}
	} else if lacking && receiptBoth && mine && cs.hasReceipt {
		// nicht mehr komplett (neue Dateien in derselben Übertragung o. Ä.): Freigabe zurücknehmen
		q := readCloudReceipt(ctx, rm, cs)
		if q.Empfangen == "" {
			q = Receipt{Empfangen: time.Now().Format("02.01.2006 15:04"), Station: name, Zeitraum: zr}
		}
		q.Dateien, q.Fingerabdruck = total, fp
		q.BeidePlatten, q.Komplett = false, ""
		if err := sendReceipt(ctx, rm, cs, q); err == nil {
			r.mu.Lock()
			s.ReceiptBoth = false
			r.mu.Unlock()
		}
	}
	if announceGap {
		r.sevent("backup", s, "Gesichert (1 Kopie) – zweite Platte folgt", "Auf einer Platte gesichert – die zweite Kopie folgt beim Abgleich, sobald beide Platten stecken: "+name)
	}
	if nowComplete {
		r.sevent("komplett", s, "Komplett auf beiden Platten", "Vollständig auf beiden Platten gesichert: "+name+" ("+key+")")
	}
}

var fpWarned sync.Map

// recountGone: Übertragungen, die nicht mehr in der Cloud liegen (schon gesichert und dort
// gelöscht), zählt processSession nicht mehr. Damit ihre Anzeige trotzdem nachzieht – vor
// allem Platte 2 nach dem Abgleich –, werden sie hier aus den Plattenlisten nachgezählt.
// Nur Zahlen, Hinweis und „komplett“; keine Quittung, keine Ablage.
func (r *Receiver) recountGone(sessions []*cloudSession, lines [2]*archLine) {
	inCloud := map[string]bool{}
	for _, cs := range sessions {
		inCloud[cs.key] = true
	}
	r.mu.Lock()
	var keys []string
	for k, s := range r.sessions {
		if !inCloud[k] && !s.Extern && (!s.Complete || s.Note != "") {
			keys = append(keys, k)
		}
	}
	r.mu.Unlock()
	sort.Strings(keys)
	k1 := lines[0].known() && !lines[0].inheritUnknown
	k2 := lines[1].known() && !lines[1].inheritUnknown
	for _, key := range keys {
		var n1, n2, nAny, both, unusable int
		var has1, has2, exact bool
		// Liegt der Arbeitsstand der Übertragung noch vor: genau wie processSession zählen
		// (Name + Prüfsumme je Datei). Sonst aus den Plattenlisten.
		if state := loadStateCached(filepath.Join(tempRoot(), safeName(key), "state.jsonl")); len(state) > 0 {
			exact = true
			for _, e := range state {
				if e.Status == "unbrauchbar" {
					unusable++
					continue
				}
				if e.Flac == "" || e.Status == "fehler" {
					continue
				}
				on1 := k1 && lines[0].has(key, e.Flac, e.SHA256)
				on2 := k2 && lines[1].has(key, e.Flac, e.SHA256)
				if on1 {
					n1++
				}
				if on2 {
					n2++
				}
				if on1 || on2 {
					nAny++
				}
				if on1 && on2 {
					both++
				}
			}
			has1, has2 = k1, k2
		} else {
			var l1, l2 map[string]ledgerEntry
			if k1 {
				l1 = lines[0].ledger(key)
			}
			if k2 {
				l2 = lines[1].ledger(key)
			}
			audio := func(f string) bool { return !strings.Contains(f, "#") && !strings.HasPrefix(f, "defekt/") }
			for f, e := range l1 {
				if !audio(f) {
					continue
				}
				n1++
				nAny++
				if holds(l2, f, e.sha) {
					both++
				}
			}
			for f, e := range l2 {
				if !audio(f) {
					continue
				}
				n2++
				if !holds(l1, f, e.sha) {
					nAny++
				}
			}
			// eine Linie ohne Liste für diese Übertragung (z. B. beim Übernehmen ausgelassen):
			// ihre Zahl nicht auf 0 setzen
			has1, has2 = k1 && n1 > 0, k2 && n2 > 0
		}
		pending := r.pendingFor(key)
		r.mu.Lock()
		s := r.sessions[key]
		if s == nil {
			r.mu.Unlock()
			continue
		}
		if !exact {
			unusable = s.Unusable
		}
		clip := func(n int) int {
			if s.TotalFiles > 0 {
				return min(n, s.TotalFiles)
			}
			return n
		}
		if has1 {
			s.Secured1 = clip(unusable + n1)
		}
		if has2 {
			s.Secured2 = clip(unusable + n2)
		}
		if has1 && has2 {
			s.Both = clip(unusable + both)
			s.Secured = clip(unusable + nAny)
		} else {
			s.Secured = max(s.Secured, s.Secured1, s.Secured2)
		}
		s.Both = min(s.Both, s.Secured1, s.Secured2)
		s.NoDisk = !lines[0].ok && !lines[1].ok
		// alte Hinweise (z. B. aus früheren Versionen) gelten nicht mehr; „keine Platte“
		// passt nicht zu einer Übertragung, die schon gesichert und aus der Cloud weg ist
		s.Note = ""
		if pending > 0 {
			s.Note = fmt.Sprintf("Entscheidung nötig: %d gleich benannte Datei(en) mit anderem Inhalt", pending)
		}
		nowComplete := false
		if has1 && has2 && !s.Complete && s.HelperPhase == "done" && s.TotalFiles > 0 && s.Both >= s.TotalFiles && pending == 0 {
			s.Complete = true
			nowComplete = !s.Notified
			s.Notified = true
		}
		name := strings.TrimSpace(s.Station + " " + s.StationName)
		r.mu.Unlock()
		if nowComplete {
			r.sevent("komplett", s, "Komplett auf beiden Platten", "Vollständig auf beiden Platten gesichert: "+name+" ("+key+")")
		}
	}
}

// placeExtras: Logs (JJJJ/JJJJ_KÜR/JJJJMMTT_<Name>), Bericht und defekte Originale einer
// Übertragung auf eine angeschlossene Platte.
func (r *Receiver) placeExtras(cs *cloudSession, si sessionInfo, l *archLine) {
	key := cs.key
	filepath.WalkDir(filepath.Join(cs.local, "logs"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".laden") || !l.ok {
			return nil
		}
		t := logDate(p)
		name := d.Name()
		if prefix := t.Format("20060102"); !strings.HasPrefix(name, prefix) {
			name = prefix + "_" + name
		}
		dst := filepath.Join(l.path, stationYearDir(t.Year(), si.short), name)
		if fi, err := d.Info(); err == nil && existsSize(dst, fi.Size()) {
			return nil // schon da (Logs ändern sich nur durch Anhängen)
		}
		_, sum, err := hashFile(p)
		if err != nil {
			return nil
		}
		c := Conflict{ID: conflictID(key+"|log|"+d.Name(), l.n), Station: si.station, Session: key, File: d.Name()}
		r.placeSmall(l, p, dst, sum, c)
		return nil
	})
	berichte, defekt := archiveSiblings(l.path)
	if b, err := os.ReadFile(filepath.Join(cs.local, "Bericht.txt")); err == nil && !si.lastRec.IsZero() {
		d := filepath.Join(berichte, stationYearDir(si.lastRec.Year(), si.short))
		dst := filepath.Join(d, si.lastRec.Format("20060102")+"_"+safeName(si.station)+"_Bericht.txt")
		if old, err := os.ReadFile(dst); err != nil || !bytes.Equal(old, b) {
			if l.still() {
				os.MkdirAll(d, 0o755)
				os.WriteFile(dst, b, 0o644)
			}
		}
	}
	filepath.WalkDir(filepath.Join(cs.local, "defekt"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".laden") || !l.ok {
			return nil
		}
		rel, _ := filepath.Rel(filepath.Join(cs.local, "defekt"), p)
		lk := defektKey(filepath.ToSlash(rel))
		if _, ok := l.entry(key, lk); ok {
			return nil
		}
		_, sum, err := hashFile(p)
		if err != nil {
			return nil
		}
		dst := si.audioDest(defekt, d.Name())
		c := Conflict{ID: conflictID(key+"|defekt|"+d.Name(), l.n), Station: si.station, Session: key, File: d.Name()}
		if arel, ok := r.placeSmall(l, p, dst, sum, c); ok {
			l.record(key, lk, sum, arel)
		}
		return nil
	})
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

// errSourceBad: Quelle passt nicht zur erwarteten Prüfsumme.
var errSourceBad = errors.New("Quelle passt nicht zur Prüfsumme")

// copyVerified kopiert src nach dst (über .part), prüft dabei die Quelle gegen die erwartete
// Prüfsumme und setzt die Kopie erst nach dem Gegenlesen endgültig ein.
func copyVerified(src, dst, want string) error {
	if sumMatches(dst, want) {
		return nil // liegt schon korrekt dort
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("Quelle nicht lesbar: %v", err)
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
	if hex.EncodeToString(h.Sum(nil)) != want && !flacBlockFixMatches(src, want) {
		out.Close()
		os.Remove(tmp)
		return errSourceBad
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	out.Close()
	return installVerified(tmp, dst, want)
}

// installVerified setzt die fertige Datei tmp an die Stelle von dst und liest sie gegen.
// Eine vorhandene dst (nur bei „überschreiben“) wird erst nach erfolgreichem Gegenlesen
// entfernt; schlägt das Gegenlesen fehl, kommt sie zurück und die fehlerhafte Kopie geht weg.
func installVerified(tmp, dst, sha string) error {
	bak := ""
	if _, err := os.Stat(dst); err == nil {
		bak = dst + ".alt"
		os.Remove(bak)
		if err := os.Rename(dst, bak); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		if bak != "" {
			os.Rename(bak, dst)
		}
		return err
	}
	if !sumMatches(dst, sha) {
		os.Remove(dst)
		if bak != "" {
			os.Rename(bak, dst)
		}
		return fmt.Errorf("Kopie auf der Platte fehlerhaft (gegengelesen)")
	}
	if bak != "" {
		os.Remove(bak)
	}
	return nil
}

func (r *Receiver) setInbox(s string) {
	r.mu.Lock()
	r.inbox = s
	r.mu.Unlock()
}

// markExtern: Übertragung, deren Daten außerhalb des Tools (z. B. per OneDrive) zu Ralph kamen,
// als erledigt markieren. Nur der aktive Empfänger; danach wird sie nicht mehr gezählt.
// Es geht keine Quittung an den Helfer (das Tool hat die Dateien nicht selbst geprüft).
func (r *Receiver) markExtern(key string, undo bool) error {
	if observer {
		return fmt.Errorf("der Beobachter kann nichts markieren")
	}
	if !lockActive() {
		return fmt.Errorf("nur der gerade arbeitende Empfänger-Rechner kann das")
	}
	r.mu.Lock()
	s := r.sessions[key]
	if s == nil {
		r.mu.Unlock()
		return fmt.Errorf("Übertragung nicht gefunden")
	}
	if undo { // Fehlklick zurücknehmen: der nächste Durchlauf zählt wieder normal
		if !s.Extern {
			r.mu.Unlock()
			return nil
		}
		s.Extern, s.Complete, s.Notified = false, false, false
		name := strings.TrimSpace(s.Station + " " + s.StationName)
		r.mu.Unlock()
		r.persist()
		r.sevent("info", s, "Markierung „außerhalb übertragen“ zurückgenommen", "Markierung „außerhalb übertragen“ zurückgenommen: "+name+" ("+key+")")
		return nil
	}
	if s.HelperPhase != "done" {
		r.mu.Unlock()
		return fmt.Errorf("der Helfer ist mit dieser Übertragung noch nicht fertig")
	}
	s.Extern, s.Complete, s.Notified = true, true, true
	s.Note = ""
	name := strings.TrimSpace(s.Station + " " + s.StationName)
	r.mu.Unlock()
	r.persist()
	r.sevent("info", s, "Außerhalb übertragen – erledigt", "Als außerhalb des Tools übertragen markiert (erledigt): "+name+" ("+key+")")
	return nil
}

// helperUpdText: Update-Stand des Senders für die Anzeige („jetzt“ und vom vorigen Lauf).
func helperUpdText(st statusFile) string {
	t := strings.TrimSpace(st.Update)
	if p := strings.TrimSpace(st.UpdateVorher); p != "" && (t == "" || !strings.Contains(p, t)) {
		if t != "" {
			t += " · "
		}
		t += "vorher: " + p
	}
	return t
}
