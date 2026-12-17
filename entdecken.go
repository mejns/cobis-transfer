package main

// Gleichwertige Platten, Release 3:
//
// Schritt 8 – Rechner ohne Einrichtung: Ein neuer Rechner braucht nur den Cloud-Zugang.
// Die Platten findet er über ihre Kennungsdatei (<Laufwerk>:\_CoBiS\platte.json) und die
// Seriennummer laut Zuordnung in der Cloud; der Pfad in den lokalen Einstellungen ist nur
// noch ein Hinweis. Stand der Übertragungen und Verlauf kommen beim Aktivwerden aus der Cloud.
//
// Schritt 9 – Volle Platte und Plattenwechsel: Eine neue Platte einer Linie ist entweder
// Nachfolgerin einer vollen Platte (erbt deren Sicherungsliste, die Dateien bleiben dort –
// nichts wird kopiert) oder Ersatz (alles wird per Abgleich von der anderen Linie kopiert).
// Frühere Platten werden, wenn sie stecken, nur gelesen: als Quelle für den Abgleich.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// rootMeta: Laufwerk mit CoBiS-Kennungsdatei.
type rootMeta struct {
	root, serial, main string
	meta               *diskMeta
}

// scanRoots: alle angeschlossenen Laufwerke mit Kennungsdatei (Seriennummer geprüft).
func scanRoots() []rootMeta {
	var out []rootMeta
	for _, root := range diskRoots() {
		b, err := os.ReadFile(filepath.Join(root, "_CoBiS", diskMetaName))
		if err != nil {
			continue
		}
		var m diskMeta
		if json.Unmarshal(b, &m) != nil || m.PlattenID == "" {
			continue
		}
		s, _ := volSerial(root)
		vol, _ := splitVol(root)
		if vol == "" {
			vol = filepath.Clean(root)
		}
		out = append(out, rootMeta{root: root, serial: s, meta: &m, main: filepath.Join(vol, filepath.FromSlash(m.Hauptordner))})
	}
	return out
}

// discoverDisks: Pfade der aktuellen Platten über ihre Kennung finden, wenn der lokale Pfad
// fehlt oder nicht passt (neuer Rechner, neuer Laufwerksbuchstabe, anderer Rechner hat die
// Platte eingerichtet). Ändert nur Pfade, nie Seriennummern.
func (r *Receiver) discoverDisks(cfg RecvConfig, reg *registry, roots []rootMeta) RecvConfig {
	changed := false
	var set [2]bool
	for i := 0; i < 2; i++ {
		path, id := &cfg.Disk1, cfg.Disk1ID
		if i == 1 {
			path, id = &cfg.Disk2, cfg.Disk2ID
		}
		if id == "" {
			continue
		}
		if s, err := volSerial(*path); err == nil && s == id && dirExists(*path) {
			continue // Pfad passt
		}
		var found []rootMeta
		for _, rm := range roots {
			if rm.serial == id && rm.meta.Linie == i+1 {
				found = append(found, rm)
			}
		}
		if len(found) != 1 || !dirExists(found[0].main) {
			continue // keine oder mehrdeutig (Klon) → bisherige Prüfung meldet es
		}
		if cur := reg.current(i + 1); cur != nil && cur.PlattenID != "" && cur.PlattenID != found[0].meta.PlattenID {
			continue
		}
		if !samePath(*path, found[0].main) {
			logf("Platte %d über ihre Kennung gefunden: %s", i+1, found[0].main)
			*path = found[0].main
			changed, set[i] = true, true
		}
	}
	if changed {
		recvCfgMu.Lock()
		fresh := loadRecvConfig()
		if set[0] && fresh.Disk1ID == cfg.Disk1ID {
			fresh.Disk1 = cfg.Disk1
		}
		if set[1] && fresh.Disk2ID == cfg.Disk2ID {
			fresh.Disk2 = cfg.Disk2
		}
		if err := saveRecvConfig(fresh); err != nil {
			logf("Plattenpfade speichern: %v", err)
		}
		recvCfgMu.Unlock()
	}
	return cfg
}

// regEntryFor: Eintrag der Zuordnung zu einer Kennungsdatei – über die Platten-ID, sonst
// (Platten-ID noch nicht eingetragen) über Seriennummer + Linie.
func regEntryFor(reg *registry, rm rootMeta) *regDisk {
	if d := reg.byID(rm.meta.PlattenID); d != nil {
		return d
	}
	if d := reg.bySerial(rm.serial); d != nil && d.PlattenID == "" && d.Linie == rm.meta.Linie {
		return d
	}
	return nil
}

// strangers: angeschlossene Platten mit CoBiS-Kennung, die keiner bekannten Platte
// entsprechen (fremde Cloud, Kopie/Klon der Kennungsdatei) – werden nicht benutzt.
func (r *Receiver) noteStrangers(reg *registry, roots []rootMeta) {
	if reg == nil {
		return
	}
	for _, rm := range roots {
		d := regEntryFor(reg, rm)
		switch {
		case d == nil:
			r.warnOnce("fremd|"+rm.meta.PlattenID, fmt.Sprintf("Unter %s steckt eine CoBiS-Platte, die hier nicht bekannt ist (Platte %d, Kennung %s) – sie wird nicht benutzt. Gehört sie zu Ralphs Archiv, unter „Einstellungen“ als Platte zuordnen.", rm.root, rm.meta.Linie, rm.meta.PlattenID))
		case d.Seriennummer != "" && rm.serial != "" && d.Seriennummer != rm.serial:
			r.warnOnce("klon|"+rm.root+rm.serial, fmt.Sprintf("Unter %s steckt eine Platte mit der Kennung von %s, aber einer anderen Seriennummer (%s statt %s) – kopiert oder geklont? Sie wird nicht benutzt.", rm.root, d.Seit, rm.serial, d.Seriennummer))
		}
	}
}

// formerLines: angeschlossene frühere Platten (laut Cloud nicht mehr aktuell) – nur lesen,
// als Quelle für den Abgleich.
func formerLines(reg *registry, roots []rootMeta) []*archLine {
	if reg == nil {
		return nil
	}
	var out []*archLine
	for _, rm := range roots {
		d := regEntryFor(reg, rm)
		if d == nil || d.Aktuell || d.Seriennummer == "" || d.Seriennummer != rm.serial || !dirExists(rm.main) {
			continue
		}
		out = append(out, &archLine{n: d.Linie, ok: true, readonly: true, path: rm.main, serial: rm.serial, meta: rm.meta})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].path < out[b].path })
	return out
}

// loadInheritance: Sicherungsliste der Vorgängerin(nen) einer Linie (Nachfolgerin einer
// vollen Platte) aus den Spiegeln in der Cloud. Ohne Cloud unbekannt → die Linie wird nicht
// per Abgleich befüllt (sonst würde alles erneut kopiert).
func (r *Receiver) loadInheritance(ctx context.Context, rm Remote, reg *registry, lines [2]*archLine) {
	for _, l := range lines {
		cur := reg.current(l.n)
		if cur == nil || !cur.Erbt {
			continue
		}
		l.inheritUnknown = true
		if rm == nil {
			continue
		}
		inh := map[string]map[string]ledgerEntry{}
		d, ok := cur, true
		for depth := 0; d != nil && d.Erbt && depth < 10; depth++ {
			p := reg.bySerial(d.Vorgaenger)
			if p == nil {
				break
			}
			if p.PlattenID != "" {
				m, err := loadMirrors(ctx, rm, p.PlattenID)
				if err != nil {
					ok = false
					break
				}
				for k, es := range m {
					if inh[k] == nil {
						inh[k] = map[string]ledgerEntry{}
					}
					for f, e := range es {
						if _, have := inh[k][f]; !have {
							inh[k][f] = e
						}
					}
				}
			}
			d = p
		}
		if ok {
			l.inherit, l.inheritUnknown = inh, false
		}
	}
}

// ---------- Stand und Verlauf beim Aktivwerden aus der Cloud ----------

var syncBroken int // Runden in Folge mit unlesbarem Stand in der Cloud

var syncRetryWait = 3 * time.Second // Pause vor dem zweiten Lesen (Tests: kürzer)

// syncFromCloud: Wird dieser Rechner aktiv, erst den Stand des bisher aktiven Rechners
// übernehmen (Übertragungen, Verlauf), damit beim Veröffentlichen nichts verloren geht.
func (r *Receiver) syncFromCloud(ctx context.Context, rm Remote) bool {
	if err := syncDecisions(ctx, rm); err != nil {
		// Lesen ging, nur Zurückschreiben nicht (z. B. Cloud voll)? Dann trotzdem weiter –
		// publishState versucht es jeden Durchlauf erneut.
		var buf bytes.Buffer
		if gerr := rm.Get(ctx, cloudStateDir+"/entscheidungen.json", &buf); gerr != nil && !errors.Is(gerr, errNotFound) {
			return false
		}
		logf("Entscheidungen in die Cloud: %v", err)
	}
	var buf bytes.Buffer
	var info RalphInfo
	var err error
	readOK, sawBroken := false, false
	// Der andere Rechner schreibt die Datei evtl. gerade (halb gelesen oder kurz „nicht da“
	// während des Umbenennens): kurz warten und noch einmal lesen (ab 0.9.23)
	for try := 0; try < 2; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(syncRetryWait):
			}
		}
		buf.Reset()
		err = rm.Get(ctx, ".cobis/empfaenger.json", &buf)
		if err != nil && !errors.Is(err, errNotFound) {
			return false
		}
		if err == nil {
			if json.Unmarshal(buf.Bytes(), &info) == nil {
				readOK = true
				break
			}
			sawBroken = true
		}
	}
	if errors.Is(err, errNotFound) && sawBroken { // erst unlesbar, dann kurz weg: nicht als „gibt es nicht“ werten
		return false
	}
	if err == nil && !readOK { // dauerhaft unlesbar: höchstens drei Runden warten, dann weiter
		syncBroken++
		if syncBroken < 3 {
			return false
		}
		r.event("fehler", "Stand in der Cloud (.cobis/empfaenger.json) ist unlesbar – wird aus diesem Rechner neu geschrieben")
	} else {
		syncBroken = 0
	}
	if readOK {
		{
			r.mu.Lock()
			for i := range info.Sessions {
				s := info.Sessions[i]
				other := info.Rechner != "" && info.Rechner != hostName() // dort zuletzt gearbeitet: dessen Markierung gilt
				if l, ok := r.sessions[s.Key]; !ok || l.Secured < s.Secured || (!l.Complete && s.Complete) || (other && l.Extern != s.Extern) {
					s.Folder = ""
					if ok {
						s.Folder = l.Folder
					}
					r.sessions[s.Key] = &s
				}
			}
			r.mu.Unlock()
		}
	}
	buf.Reset()
	err = rm.Get(ctx, ".cobis/verlauf.jsonl", &buf)
	if err != nil && !errors.Is(err, errNotFound) {
		return false
	}
	if buf.Len() > 0 {
		r.mergeVerlauf(parseVerlauf(buf.Bytes()))
	}
	return true
}

// mergeVerlauf vereinigt den Verlauf aus der Cloud mit dem lokalen (gleiche Zeit + Text =
// dasselbe Ereignis) und schreibt ihn neu.
func (r *Receiver) mergeVerlauf(cloud []RecvEvent) {
	verlaufMu.Lock() // vor r.mu: kein Anhängen zwischen Zusammenführen und Schreiben
	defer verlaufMu.Unlock()
	r.mu.Lock()
	seen := map[string]bool{}
	var all []RecvEvent
	add := func(e RecvEvent) {
		k := e.TS + "\x00" + e.Time + "\x00" + e.Text
		if !seen[k] {
			seen[k] = true
			all = append(all, e)
		}
	}
	for _, e := range r.events {
		add(e)
	}
	n0 := len(all)
	for _, e := range cloud {
		add(e)
	}
	if len(all) == n0 {
		r.mu.Unlock()
		return
	}
	// Eigene IDs bleiben; übernommene bekommen neue IDs oberhalb aller bisherigen (IDs werden
	// nie kleiner – die Oberfläche erkennt Neues an der ID).
	next := r.nextID
	for _, e := range cloud {
		if e.ID > next {
			next = e.ID
		}
	}
	for i := n0; i < len(all); i++ {
		next++
		all[i].ID = next
	}
	sort.SliceStable(all, func(a, b int) bool { return evTime(all[a]).Before(evTime(all[b])) })
	if len(all) > maxEvents {
		all = all[len(all)-maxEvents:]
	}
	r.events, r.nextID, r.evChanged = all, next, true
	r.evGen++
	mergedUpTo = next
	r.mu.Unlock()
	var buf bytes.Buffer
	for _, e := range all {
		b, _ := json.Marshal(e)
		buf.Write(append(b, '\n'))
	}
	writeFileAtomic(verlaufPath(), buf.Bytes())
}

// mergedUpTo: Ereignisse bis zu dieser ID stehen schon in der neu geschriebenen Datei
// (appendVerlauf hängt sie dann nicht noch einmal an).
var mergedUpTo int64

func evTime(e RecvEvent) time.Time {
	if t, err := time.Parse(time.RFC3339, e.TS); err == nil {
		return t
	}
	if t, err := time.ParseInLocation("02.01.06 15:04", e.Time, time.Local); err == nil {
		return t
	}
	return time.Time{}
}

func writeFileAtomic(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
