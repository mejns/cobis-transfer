package main

// Gleichwertige Platten, Schritt 2: Zustand in der Cloud, damit Ralph mit jedem seiner
// Rechner weiterarbeiten kann (nichts Wichtiges nur lokal).
//
//   .cobis/empfaenger/platten.json                 Zuordnung der Platten (gilt vor der lokalen)
//   .cobis/empfaenger/entscheidungen.json          Entscheidungen bei gleichen Dateinamen
//   .cobis/empfaenger/ledger/<Platten-ID>/<k>.tsv  Spiegel der Ledger auf den Platten
//   .cobis/empfaenger/lokal/<Rechner>/<k>.jsonl    altes lokales Ledger je Rechner (Migration)
//
// Gelöscht wird in der Cloud nie aufgrund eines Spiegels, nur aufgrund der angeschlossenen
// Platte. Migration: Gibt es noch keine platten.json, legt der erste aktive Rechner sie aus
// seinen Einstellungen an (nur Platten mit gespeicherter Seriennummer; ohne Nummer greift die
// bisherige Rückfrage bzw. das Lernen in checkDisks) – auch wenn gerade keine Platte steckt.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const registryFormat = 1

type regDisk struct {
	Seriennummer string `json:"seriennummer"`
	PlattenID    string `json:"platten_id,omitempty"` // aus platte.json, sobald die Platte einmal steckte
	Linie        int    `json:"linie"`
	Seit         string `json:"seit,omitempty"` // „Platte 1 seit 01.12.2026“
	Aktuell      bool   `json:"aktuell"`
	Hauptordner  string `json:"hauptordner,omitempty"`
	Voll         bool   `json:"voll,omitempty"`         // frühere Platte, voll: nur noch Quelle
	Vorgaenger   string `json:"vorgaenger,omitempty"`   // Seriennummer der Vorgängerin (gleiche Linie)
	Erbt         bool   `json:"erbt,omitempty"`         // übernimmt die Sicherungsliste der Vorgängerin
	GesehenVoll  bool   `json:"gesehen_voll,omitempty"` // Empfänger hat die Platte als voll erkannt
}

type registry struct {
	Format         int       `json:"format"`
	Mindestversion string    `json:"mindestversion,omitempty"`
	Stand          string    `json:"stand"`
	Rechner        string    `json:"rechner"`
	Platten        []regDisk `json:"platten"`
}

func defaultHostName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unbekannt"
	}
	return safeName(h)
}

func (g *registry) current(linie int) *regDisk {
	if g == nil {
		return nil
	}
	for i := range g.Platten {
		if d := &g.Platten[i]; d.Aktuell && d.Linie == linie {
			return d
		}
	}
	return nil
}

func (g *registry) bySerial(s string) *regDisk {
	if g == nil || s == "" {
		return nil
	}
	for i := range g.Platten {
		if g.Platten[i].Seriennummer == s {
			return &g.Platten[i]
		}
	}
	return nil
}

func (g *registry) byID(id string) *regDisk {
	if g == nil || id == "" {
		return nil
	}
	for i := range g.Platten {
		if g.Platten[i].PlattenID == id {
			return &g.Platten[i]
		}
	}
	return nil
}

// roleLine: „Platte 2 seit …“ → 2.
func roleLine(role string) int {
	if strings.HasPrefix(role, "Platte 2") {
		return 2
	}
	return 1
}

// registryFromConfig: neue Zuordnung = bisherige Cloud-Zuordnung plus die lokale Wahl.
// Eine aktuelle Platte wird nur herabgestuft, wenn für ihre Linie ausdrücklich eine andere
// gewählt ist; nichts aus der Cloud geht verloren (Platten-ID, Hauptordner, voll, Vorgängerin).
func registryFromConfig(c RecvConfig, old *registry) *registry {
	g := &registry{Format: registryFormat}
	if old != nil {
		g.Mindestversion = old.Mindestversion
		g.Platten = append(g.Platten, old.Platten...)
	}
	today := timeNow().Format("02.01.2006")
	for s, role := range c.Known {
		if s != "" && g.bySerial(s) == nil {
			g.Platten = append(g.Platten, regDisk{Seriennummer: s, Linie: roleLine(role), Seit: role})
		}
	}
	for i, id := range []string{c.Disk1ID, c.Disk2ID} {
		n := i + 1
		if id == "" {
			continue // nichts gewählt bzw. unbekannt: Zuordnung der Linie bleibt
		}
		for j := range g.Platten {
			if d := &g.Platten[j]; d.Linie == n && d.Seriennummer != id {
				d.Aktuell = false
			}
		}
		d := g.bySerial(id)
		if d == nil {
			role := c.Known[id]
			if role == "" {
				role = "Platte " + strconv.Itoa(n) + " seit " + today
			}
			g.Platten = append(g.Platten, regDisk{Seriennummer: id, Linie: n, Seit: role})
			d = &g.Platten[len(g.Platten)-1]
		}
		d.Linie, d.Aktuell = n, true
	}
	g.sortDisks()
	return g
}

func (g *registry) sortDisks() {
	sort.Slice(g.Platten, func(a, b int) bool {
		if g.Platten[a].Linie != g.Platten[b].Linie {
			return g.Platten[a].Linie < g.Platten[b].Linie
		}
		return g.Platten[a].Seriennummer < g.Platten[b].Seriennummer
	})
}

// applyTo übernimmt die Zuordnung der Cloud in die lokalen Einstellungen (Cloud gilt):
// nennt die Cloud für eine Linie eine aktuelle Platte, gilt diese; sonst bleibt die lokale
// Nummer (eine gespeicherte Nummer geht nie verloren). Bekannte Platten werden vereinigt.
// Pfade bleiben lokale Hinweise; die Platte wird über ihre Seriennummer gefunden.
func (g *registry) applyTo(c RecvConfig) RecvConfig {
	if d := g.current(1); d != nil {
		c.Disk1ID = d.Seriennummer
	}
	if d := g.current(2); d != nil {
		c.Disk2ID = d.Seriennummer
	}
	known := map[string]string{}
	for k, v := range c.Known {
		known[k] = v
	}
	for _, d := range g.Platten {
		if d.Seriennummer == "" {
			continue
		}
		role := d.Seit
		if role == "" {
			role = "Platte " + strconv.Itoa(d.Linie)
		}
		known[d.Seriennummer] = role
	}
	c.Known = known
	return c
}

// readOnly: Zuordnung stammt von einer neueren Programmversion → nichts schreiben.
func (g *registry) readOnly() string {
	if g == nil {
		return ""
	}
	if g.Format > registryFormat || (g.Mindestversion != "" && versionLess(appVersion, g.Mindestversion)) {
		v := g.Mindestversion
		if v == "" {
			v = "eine neuere"
		}
		return "Die Plattenzuordnung in der Cloud stammt von einer neueren Programmversion (mindestens " + v + ") – bitte dieses Programm aktualisieren. Bis dahin wird hier nichts geladen oder gelöscht."
	}
	return ""
}

// content: Vergleich ohne Zeitstempel/Rechner (nur hochladen, wenn sich etwas geändert hat).
func (g *registry) sameContent(o *registry) bool {
	if g == nil || o == nil {
		return g == o
	}
	a, b := *g, *o
	a.Stand, b.Stand, a.Rechner, b.Rechner = "", "", "", ""
	a.sortDisks()
	b.sortDisks()
	return reflect.DeepEqual(a, b)
}

func registryCachePath() string { return filepath.Join(appDir, recvFile("platten_cache.json")) }

func loadRegistryCache() *registry {
	var g registry
	if b, err := os.ReadFile(registryCachePath()); err == nil && json.Unmarshal(b, &g) == nil && g.Format > 0 {
		return &g
	}
	return nil
}

var errRegistryBroken = errors.New("platten.json in der Cloud unlesbar")

// fetchRegistry: platten.json aus der Cloud (errNotFound, wenn es sie noch nicht gibt;
// errRegistryBroken bei unlesbarem Inhalt).
func fetchRegistry(ctx context.Context, rm Remote) (*registry, error) {
	var buf bytes.Buffer
	if err := rm.Get(ctx, cloudStateDir+"/platten.json", &buf); err != nil {
		return nil, err
	}
	var g registry
	if err := json.Unmarshal(buf.Bytes(), &g); err != nil || g.Format == 0 {
		return nil, errRegistryBroken
	}
	writeJSON(registryCachePath(), g)
	return &g, nil
}

// registryMinVersion: älteste Programmversion, die platten.json im Format 1 versteht (ältere
// Versionen kennen die Datei nicht und arbeiten ohne Sperre – sie aktualisieren sich aber
// beim Start automatisch).
const registryMinVersion = "0.9.8"

func putRegistry(ctx context.Context, rm Remote, g *registry) error {
	g.Format = registryFormat
	if g.Mindestversion == "" || versionLess(g.Mindestversion, registryMinVersion) {
		g.Mindestversion = registryMinVersion
	}
	g.Stand = timeNow().Format(time.RFC3339)
	g.Rechner = hostName()
	g.sortDisks()
	b, _ := json.MarshalIndent(g, "", "  ")
	if err := putAtomic(ctx, rm, cloudStateDir+"/platten.json", b); err != nil {
		return err
	}
	writeJSON(registryCachePath(), g)
	return nil
}

// syncCfgFromRegistry: lokale Einstellungen an die Cloud anpassen und speichern.
func syncCfgFromRegistry(cfg RecvConfig, g *registry) RecvConfig {
	n := g.applyTo(cfg)
	if n.Disk1ID == cfg.Disk1ID && n.Disk2ID == cfg.Disk2ID && reflect.DeepEqual(n.Known, cfg.Known) {
		return cfg
	}
	recvCfgMu.Lock()
	fresh := loadRecvConfig()
	fresh = g.applyTo(fresh)
	if err := saveRecvConfig(fresh); err != nil {
		logf("Plattenzuordnung aus der Cloud speichern: %v", err)
	}
	recvCfgMu.Unlock()
	logf("Plattenzuordnung aus der Cloud übernommen (Platte 1 %s, Platte 2 %s)", n.Disk1ID, n.Disk2ID)
	return n
}

// noteMetas trägt Platten-ID und Hauptordner der angeschlossenen Platten in die Zuordnung
// ein und nimmt per Lernen (checkDisks) neu erkannte Seriennummern auf. true = geändert.
func (g *registry) noteMetas(cfg RecvConfig, metas [2]*diskMeta) bool {
	changed := false
	for i, id := range []string{cfg.Disk1ID, cfg.Disk2ID} {
		if id == "" {
			continue
		}
		d := g.bySerial(id)
		if d == nil && g.current(i+1) == nil {
			role := "Platte " + strconv.Itoa(i+1) + " seit " + timeNow().Format("02.01.2006")
			g.Platten = append(g.Platten, regDisk{Seriennummer: id, Linie: i + 1, Seit: role, Aktuell: true})
			d = &g.Platten[len(g.Platten)-1]
			changed = true
		}
		if d == nil || metas[i] == nil {
			continue
		}
		if d.PlattenID == "" {
			d.PlattenID, changed = metas[i].PlattenID, true
		}
		if d.Hauptordner != metas[i].Hauptordner {
			d.Hauptordner, changed = metas[i].Hauptordner, true
		}
	}
	return changed
}

// ---------- Entscheidungen ----------

// syncDecisions führt die Entscheidungen lokal und in der Cloud zusammen.
func syncDecisions(ctx context.Context, rm Remote) error {
	cloud := map[string]string{}
	var buf bytes.Buffer
	switch err := rm.Get(ctx, cloudStateDir+"/entscheidungen.json", &buf); {
	case err == nil:
		if json.Unmarshal(buf.Bytes(), &cloud) != nil {
			cloud = map[string]string{} // kaputt → neu schreiben
		}
	case !errors.Is(err, errNotFound):
		return err
	}
	merged := mergeDecisions(cloud)
	if reflect.DeepEqual(merged, cloud) {
		return nil
	}
	b, _ := json.MarshalIndent(merged, "", "  ")
	return putAtomic(ctx, rm, cloudStateDir+"/entscheidungen.json", b)
}

// ---------- Ledger-Spiegel ----------

// pushChanged lädt Dateien aus localDir (Endung ext) hoch, deren Größe in der Cloud anders
// ist. Ledger werden nur angehängt bzw. zusammengeführt – gleiche Größe heißt gleicher Stand;
// so wird nach einem Neustart nicht alles neu hochgeladen.
func pushChanged(ctx context.Context, rm Remote, localDir, remoteDir, ext string) error {
	ents, err := os.ReadDir(localDir)
	if err != nil {
		return nil
	}
	have := map[string]RemoteEntry{}
	es, err := rm.List(ctx, remoteDir)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	for _, e := range es {
		have[e.Name] = e
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		// gleich groß und hier nicht später geändert als dort hochgeladen → gleicher Stand
		if x, ok := have[e.Name()]; ok && x.Size == fi.Size() && (x.MTime.IsZero() || !fi.ModTime().After(x.MTime)) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(localDir, e.Name()))
		if err != nil {
			continue
		}
		if err := rm.PutBytes(ctx, path.Join(remoteDir, e.Name()), b); err != nil {
			return err
		}
	}
	return nil
}

func mirrorDir(pid string) string { return path.Join(cloudStateDir, "ledger", pid) }

// publishState: Entscheidungen, lokale Ledger (Migration) und Ledger-Spiegel der
// angeschlossenen Platten in die Cloud (nur der aktive Rechner).
func publishState(ctx context.Context, rm Remote, lines [2]*diskMeta, paths [2]string) {
	if err := syncDecisions(ctx, rm); err != nil {
		logf("Entscheidungen in die Cloud: %v", err)
	}
	if err := pushChanged(ctx, rm, filepath.Join(appDir, "gesichert"), path.Join(cloudStateDir, "lokal", hostName()), ".jsonl"); err != nil {
		logf("lokales Ledger in die Cloud: %v", err)
	}
	for i, m := range lines {
		if m == nil || paths[i] == "" {
			continue
		}
		if err := pushChanged(ctx, rm, diskLedgerDir(paths[i]), mirrorDir(m.PlattenID), diskLedgerExt); err != nil {
			logf("Ledger-Spiegel Platte %d in die Cloud: %v", i+1, err)
		}
	}
}

// ---------- Spiegel lesen (für Anzeige abwesender Platten) ----------

type mirrorFile struct {
	size    int64
	entries map[string]ledgerEntry
}

var (
	mirrorMu    sync.Mutex
	mirrorCache = map[string]map[string]mirrorFile{} // Platten-ID → Übertragung → Spiegel
)

// loadMirrors holt die Spiegel einer Platte (nur geänderte Dateien) und liefert sie je
// Übertragung. Nur Anzeige und Zählung – nie Grundlage für Löschen in der Cloud.
func loadMirrors(ctx context.Context, rm Remote, pid string) (map[string]map[string]ledgerEntry, error) {
	mirrorMu.Lock()
	cache, cached := mirrorCache[pid]
	mirrorMu.Unlock()
	fromCache := func(err error) (map[string]map[string]ledgerEntry, error) {
		if !cached { // ohne früheren Stand: unbekannt
			return nil, err
		}
		out := map[string]map[string]ledgerEntry{} // Cloud kurz weg: letzter bekannter Stand
		for k, v := range cache {
			out[k] = v.entries
		}
		return out, nil
	}
	es, err := rm.List(ctx, mirrorDir(pid))
	if err != nil && !errors.Is(err, errNotFound) {
		return fromCache(err)
	}
	next := map[string]mirrorFile{}
	for _, e := range es {
		if e.Dir || !strings.HasSuffix(e.Name, diskLedgerExt) {
			continue
		}
		key := strings.TrimSuffix(e.Name, diskLedgerExt)
		if c, ok := cache[key]; ok && c.size == e.Size {
			next[key] = c
			continue
		}
		var buf bytes.Buffer
		if err := rm.Get(ctx, path.Join(mirrorDir(pid), e.Name), &buf); err != nil {
			return fromCache(err)
		}
		m := map[string]ledgerEntry{}
		parseLedgerTSV(buf.Bytes(), m)
		next[key] = mirrorFile{size: e.Size, entries: m}
	}
	mirrorMu.Lock()
	mirrorCache[pid] = next
	mirrorMu.Unlock()
	out := map[string]map[string]ledgerEntry{}
	for k, v := range next {
		out[k] = v.entries
	}
	return out, nil
}

// saveRecvSettings: Einstellungen des Empfängers speichern (Handler /api/recv/config).
// Die Zuordnung der Platten gilt aus der Cloud: Erst wird die Cloud-Zuordnung übernommen,
// dann die Wahl geprüft (bekannte Platten nie umwidmen) und – nur wenn sich daran etwas
// ändert – sofort in die Cloud geschrieben. Der Beobachter speichert nur den Cloud-Zugang.
//
// nachfolge: Antwort auf die Rückfrage beim Plattenwechsel („voll“: die bisherige Platte der
// Linie ist voll, die neue erbt ihre Liste; „ersatz“: die neue ersetzt sie und wird per
// Abgleich befüllt). Fehlt sie bei einem Wechsel, kommt die Rückfrage (nachfolgePrefix).
func saveRecvSettings(c RecvConfig, code string, force bool, nachfolge string) error {
	recvCfgMu.Lock()
	defer recvCfgMu.Unlock()
	old := loadRecvConfig()
	c.Cloud, c.InboxDir, c.Ort = old.Cloud, old.InboxDir, old.Ort
	if code = strings.TrimSpace(code); code != "" {
		a, err := parseCode(code)
		if err != nil {
			return err
		}
		c.Cloud = a
	}
	if observer {
		old.Cloud = c.Cloud
		return saveRecvConfig(old)
	}
	c.Disk1, c.Disk2 = strings.TrimSpace(c.Disk1), strings.TrimSpace(c.Disk2)
	if c.Disk1 != "" && c.Disk2 != "" && (filepath.Clean(c.Disk1) == filepath.Clean(c.Disk2) || sameDiskCheck(c.Disk1, c.Disk2)) {
		return fmt.Errorf("Platte 1 und 2 liegen auf derselben Festplatte – das ist kein Backup. Wähl für Platte 2 eine andere (oder lass sie leer)")
	}
	var rm Remote
	var reg *registry
	regOK := false // Zuordnung der Cloud bekannt (oder es gibt noch keine)
	if !c.Cloud.Empty() {
		var err error
		if rm, err = openRemote(c.Cloud); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		reg, err = fetchRegistry(ctx, rm)
		cancel()
		switch {
		case err == nil:
			regOK = true
			if m := reg.readOnly(); m != "" {
				return fmt.Errorf("%s", m)
			}
			old = reg.applyTo(old)
		case errors.Is(err, errNotFound), errors.Is(err, errRegistryBroken):
			reg, regOK = loadRegistryCache(), true
			if reg != nil {
				old = reg.applyTo(old)
			}
		}
	}
	nc, err := applyDiskSave(old, c, force)
	if err != nil {
		return err
	}
	// Plattenwechsel: bisherige aktuelle Platte einer Linie → neue Platte
	var swaps []int
	for i, ids := range [2][2]string{{old.Disk1ID, nc.Disk1ID}, {old.Disk2ID, nc.Disk2ID}} {
		if ids[0] != "" && ids[1] != "" && ids[0] != ids[1] {
			swaps = append(swaps, i+1)
		}
	}
	if len(swaps) > 0 && !c.Cloud.Empty() && !regOK {
		return fmt.Errorf("Cloud nicht erreichbar – die Platten lassen sich nur mit Internet neu zuordnen")
	}
	answers := parseNachfolge(nachfolge)
	for _, n := range swaps {
		if answers[n] == "" {
			ls := make([]string, len(swaps))
			for i, x := range swaps {
				ls[i] = strconv.Itoa(x)
			}
			return fmt.Errorf("%sLinien=%s\n%s", nachfolgePrefix, strings.Join(ls, ","), nachfolgeText(swaps, old, reg, rm))
		}
	}
	if !c.Cloud.Empty() {
		changed := nc.Disk1ID != old.Disk1ID || nc.Disk2ID != old.Disk2ID || !reflect.DeepEqual(nc.Known, old.Known)
		if changed && !regOK {
			return fmt.Errorf("Cloud nicht erreichbar – die Platten lassen sich nur mit Internet neu zuordnen")
		}
		if changed || (reg == nil && (nc.Disk1ID != "" || nc.Disk2ID != "")) {
			g := registryFromConfig(nc, reg)
			for _, n := range swaps {
				oldID, newID := old.Disk1ID, nc.Disk1ID
				if n == 2 {
					oldID, newID = old.Disk2ID, nc.Disk2ID
				}
				voll := answers[n] == "voll"
				if d := g.bySerial(newID); d != nil {
					d.Vorgaenger, d.Erbt = oldID, voll
					// Ersatz für eine Platte, die selbst Erbin war: deren Kette bleibt erhalten
					if o := reg.bySerial(oldID); !voll && o != nil && o.Erbt {
						d.Vorgaenger, d.Erbt = o.Vorgaenger, true
					}
				}
				if d := g.bySerial(oldID); d != nil {
					d.Voll = voll
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			err := putRegistry(ctx, rm, g)
			cancel()
			if err != nil {
				return fmt.Errorf("Plattenzuordnung nicht in der Cloud gespeichert: %v", err)
			}
		}
	}
	return saveRecvConfig(nc)
}

// parseNachfolge: „voll“ / „ersatz“ (gilt für alle gewechselten Platten) oder je Linie
// „1:voll,2:ersatz“.
func parseNachfolge(s string) map[int]string {
	out := map[int]string{}
	s = strings.TrimSpace(s)
	if s == "voll" || s == "ersatz" {
		out[1], out[2] = s, s
		return out
	}
	for _, part := range strings.Split(s, ",") {
		if n, v, ok := strings.Cut(strings.TrimSpace(part), ":"); ok && (v == "voll" || v == "ersatz") && (n == "1" || n == "2") {
			out[int(n[0]-'0')] = v
		}
	}
	return out
}

// undoInheritance: „voll“ zurücknehmen – die aktuelle Platte der Linie erbt nicht mehr; ihre
// Vorgängerin gilt als frühere Platte (nur Quelle). Der Abgleich befüllt die Platte dann von der
// anderen Linie (und von der Vorgängerin, wenn sie steckt).
func undoInheritance(c RecvConfig, linie int) error {
	if observer || c.Cloud.Empty() {
		return fmt.Errorf("nur im Empfänger mit Cloud-Zugang möglich")
	}
	recvCfgMu.Lock()
	defer recvCfgMu.Unlock()
	rm, err := openRemote(c.Cloud)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	g, err := fetchRegistry(ctx, rm)
	if err != nil {
		return fmt.Errorf("Plattenzuordnung nicht lesbar: %v", err)
	}
	if m := g.readOnly(); m != "" {
		return fmt.Errorf("%s", m)
	}
	cur := g.current(linie)
	if cur == nil || !cur.Erbt {
		return fmt.Errorf("Platte %d übernimmt keine Liste", linie)
	}
	if p := g.bySerial(cur.Vorgaenger); p != nil {
		p.Voll = false
	}
	cur.Erbt = false
	return putRegistry(ctx, rm, g)
}

// nachfolgePrefix: Meldung, die die Oberfläche als Auswahl „voll“/„ersetzt“ zeigt.
const nachfolgePrefix = "NACHFOLGE: "

// nachfolgeText: Rückfrage beim Plattenwechsel mit Anzahl der Dateien.
func nachfolgeText(lines []int, old RecvConfig, reg *registry, rm Remote) string {
	var parts []string
	for _, n := range lines {
		oldID := old.Disk1ID
		if n == 2 {
			oldID = old.Disk2ID
		}
		count := -1
		if d := reg.bySerial(oldID); d != nil && d.PlattenID != "" && rm != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if m, err := loadMirrors(ctx, rm, d.PlattenID); err == nil {
				count = 0
				for _, es := range m {
					for _, e := range es {
						if e.rel != "" {
							count++
						}
					}
				}
			}
			cancel()
		}
		cnt := "unbekannt viele"
		if count >= 0 {
			cnt = fmt.Sprintf("laut ihrer Liste %d", count)
		}
		single := 0
		recv.mu.Lock()
		if recv.singles.Bekannt {
			single = recv.singles.Nur1
			if n == 2 {
				single = recv.singles.Nur2
			}
		}
		recv.mu.Unlock()
		t := fmt.Sprintf("Neue Platte %d: Die bisherige Platte %d (Seriennummer %s) hat %s Dateien.", n, n, oldID, cnt)
		if d := reg.bySerial(oldID); d == nil || !d.GesehenVoll {
			t += " ACHTUNG: Diese Platte wurde vom Empfänger nicht als voll erkannt – „voll“ nur wählen, wenn sie wirklich voll und in Ordnung ist."
		}
		if single > 0 {
			t += fmt.Sprintf(" %d davon liegen nur auf ihr (noch nicht auf Platte %d).", single, 3-n)
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, " ") + "\n\n„Voll“: Die bisherige Platte bleibt Archiv (wird nur noch gelesen), die neue übernimmt ihre Liste – nichts wird kopiert.\n„Ersetzt“: Die neue Platte bekommt per Abgleich alles von der anderen Platte; Dateien, die nur auf der bisherigen liegen, kommen dazu, sobald sie noch einmal angeschlossen wird."
}
