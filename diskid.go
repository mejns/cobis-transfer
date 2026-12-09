package main

// Erkennung der Archivplatten über die Volume-Seriennummer (Windows: wird beim
// Formatieren vergeben). Damit verwechselt der Empfänger Platte 1 und Platte 2
// nicht, auch wenn Windows die Laufwerksbuchstaben anders vergibt, und findet
// eine Platte unter einem neuen Buchstaben wieder.
//
// Regeln:
//   - Ist eine Seriennummer gespeichert, wird nur auf genau diese Platte geschrieben.
//     Steckt eine andere oder ist die Nummer nicht lesbar: nichts sichern, nichts löschen.
//   - Eine gespeicherte Nummer geht nie verloren (auch nicht, wenn der Ordner leer
//     gelassen oder geändert wird, während die Platte nicht steckt).
//   - Ältere Einrichtung ohne Nummern: gelernt wird erst, wenn beide Platten gleichzeitig
//     stecken (bzw. keine Platte 2 eingerichtet ist) und der Inhalt zum Ledger passt.
//   - Neue Platte (z. B. weil die alte voll ist): in den Einstellungen Ordner wählen und
//     speichern. Eine Platte, die schon einmal Platte 1 oder 2 war, lässt sich nicht
//     umwidmen (kein Tausch 1↔2, keine alte Platte zurück).
//   - Notausgang bei Fehlzuordnung: in empfaenger.json den Eintrag unter
//     „platten_bekannt“ bzw. „platte1_id“/„platte2_id“ entfernen (bei beendetem Programm).

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Austauschbar für Tests.
var (
	timeNow   = time.Now
	volSerial = volumeSerial
	diskRoots = archiveRoots
	splitVol  = splitVolume
)

// recvCfgMu schützt Laden–Ändern–Speichern der Empfänger-Einstellungen
// (Plattenprüfung im Durchlauf und Speichern über die Oberfläche).
var recvCfgMu sync.Mutex

// splitVolume trennt „E:\CoBiS_Audio“ in „E:“ und „\CoBiS_Audio“ (nur Laufwerksbuchstaben;
// UNC-Pfade werden nicht unter anderem Namen gesucht).
func splitVolume(p string) (vol, rest string) {
	c := filepath.Clean(p)
	if len(c) >= 2 && c[1] == ':' {
		return c[:2], c[2:]
	}
	return "", c
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

type diskState struct {
	Path, Msg, ID  string
	OK             bool
	Moved, Learned bool // Learned: Nummer neu erkannt (noch zu bestätigen, s. checkDisks)
}

// resolveDisk prüft, ob unter path die eingerichtete Platte (id) steckt.
// other/otherID: die jeweils andere Platte (für eine klare Meldung).
func resolveDisk(path, id, otherID, other string, known map[string]string) diskState {
	msg, ok := diskOK(path)
	st := diskState{Path: path, ID: id, Msg: msg, OK: ok}
	if strings.TrimSpace(path) == "" {
		st.OK = false
		return st
	}
	cur, err := "", error(nil)
	if ok {
		cur, err = volSerial(path)
	}
	wrong := func() bool {
		switch {
		case otherID != "" && cur == otherID:
			st.Msg = "hier steckt " + other + " – nichts gesichert, bitte die richtige Platte anschließen"
		case known[cur] != "":
			st.Msg = "hier steckt eine frühere Platte (" + known[cur] + ") – nichts gesichert, bitte die aktuelle Platte anschließen"
		default:
			return false
		}
		st.OK = false
		return true
	}
	if id == "" { // ältere Einrichtung ohne Seriennummer
		if !ok {
			return st
		}
		if err != nil {
			if v, _ := splitVol(path); v != "" { // lokales Laufwerk: Nummer muss lesbar sein
				st.OK, st.Msg = false, "Seriennummer der Platte nicht lesbar – nichts gesichert"
			} else {
				st.Msg += " (Netzlaufwerk – ohne Verwechslungsschutz)"
			}
			return st
		}
		if !wrong() {
			st.ID, st.Learned = cur, true
		}
		return st
	}
	if ok && err == nil && cur == id {
		return st
	}
	// Falsche, keine oder nicht prüfbare Platte unter dem Pfad: dieselbe Platte
	// unter anderem Laufwerksbuchstaben suchen.
	if p, drive := findDiskByID(path, id); p != "" {
		m, ok2 := diskOK(p)
		return diskState{Path: p, ID: id, Msg: m, OK: ok2, Moved: true}
	} else if drive != "" {
		st.OK = false
		st.Msg = "Platte steckt unter " + drive + ", aber der Ordner " + path + " fehlt dort – unter „Einstellungen“ den Ordner neu wählen"
		return st
	}
	st.OK = false
	switch {
	case !ok:
		// Meldung von diskOK („nicht erreichbar …“)
	case err != nil:
		st.Msg = "Seriennummer der Platte nicht lesbar – nichts gesichert"
	case wrong():
	default:
		st.Msg = "andere Festplatte als eingerichtet – nichts gesichert. Neue Platte? Dann unter „Einstellungen“ den Ordner wählen und speichern"
	}
	return st
}

// findDiskByID sucht auf allen Laufwerken die Platte mit dieser Seriennummer und dort
// denselben Ordner wie bisher. drive: Laufwerk, auf dem die Platte steckt (auch wenn
// der Ordner fehlt).
func findDiskByID(path, id string) (found, drive string) {
	_, rest := splitVol(path)
	if rest == "" {
		return "", ""
	}
	for _, r := range diskRoots() {
		s, err := volSerial(r)
		if err != nil || s != id {
			continue
		}
		rv, _ := splitVol(r)
		if rv == "" {
			rv = strings.TrimRight(r, `\/`)
		}
		drive = rv
		cand := rv + rest
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() && !samePath(cand, path) {
			return cand, drive
		}
	}
	return "", drive
}

// stillDisk: steckt unter path (noch) die Platte mit dieser Nummer? Vor jedem Schreiben
// und vor dem Löschen in der Cloud geprüft (Platte könnte mitten im Durchlauf getauscht
// worden sein). Ohne gespeicherte Nummer: keine Prüfung möglich.
func stillDisk(path, id string) bool {
	if id == "" {
		return true
	}
	s, err := volSerial(path)
	return err == nil && s == id
}

// serialForSave: Seriennummer der gewählten Platte (leer, wenn nicht lesbar).
func serialForSave(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if _, ok := diskOK(path); !ok {
		return ""
	}
	s, err := volSerial(path)
	if err != nil {
		return ""
	}
	return s
}

// rememberDisk trägt eine Platte in die Liste der bekannten Platten ein.
func rememberDisk(c *RecvConfig, id, role string) {
	if id == "" {
		return
	}
	if c.Known == nil {
		c.Known = map[string]string{}
	}
	if _, ok := c.Known[id]; !ok {
		c.Known[id] = role + " seit " + timeNow().Format("02.01.2006")
	}
}

// askPrefix: Meldung, die die Oberfläche als Rückfrage zeigt; bestätigt wird mit
// „platte_trotzdem“.
const askPrefix = "RÜCKFRAGE: "

// applyDiskSave: Seriennummern beim Speichern der Einstellungen zuordnen.
// Je Platte erlaubt: dieselbe wie bisher (auch anderer Ordner/Buchstabe) oder eine noch
// nie benutzte. Eine bekannte Platte wird nie umgewidmet. Steckt unter dem unveränderten
// Ordner gerade eine andere bekannte Platte, bleibt die Zuordnung einfach unverändert.
// Riskante, aber mögliche Fälle brauchen eine Bestätigung (force):
//   - ältere Einrichtung ohne Nummer, Ordner unverändert, schon Dateien gesichert,
//   - neue Platte unter unverändertem Ordner (unbeabsichtigter Wechsel?),
//   - neue Platte 1, während Platte 2 noch Rückstand hat.
func applyDiskSave(old, c RecvConfig, force bool) (RecvConfig, error) {
	c.Known = map[string]string{}
	for k, v := range old.Known {
		c.Known[k] = v
	}
	rememberDisk(&c, old.Disk1ID, "Platte 1") // ältere Einrichtung ohne Liste
	rememberDisk(&c, old.Disk2ID, "Platte 2")
	newKnown := map[string]string{}
	var asks []string
	for i := 0; i < 2; i++ {
		name := []string{"Platte 1", "Platte 2"}[i]
		path, oldPath, oldID := c.Disk1, old.Disk1, old.Disk1ID
		id := &c.Disk1ID
		if i == 1 {
			path, oldPath, oldID, id = c.Disk2, old.Disk2, old.Disk2ID, &c.Disk2ID
		}
		*id = oldID // eine gespeicherte Nummer geht nie verloren
		if strings.TrimSpace(path) == "" {
			continue
		}
		s := serialForSave(path)
		pathSame := samePath(path, oldPath)
		switch {
		case s == "" || s == oldID:
			// nicht lesbar (Platte steckt nicht) oder dieselbe Platte: Zuordnung bleibt
			continue
		case c.Known[s] != "":
			if pathSame {
				continue // falsche Platte steckt gerade – Zuordnung bleibt, nichts ändern
			}
			return old, fmt.Errorf("Die Festplatte unter %s ist schon bekannt (%s, Seriennummer %s) und kann nicht als %s eingerichtet werden. Bitte die aktuelle %s oder eine neue Festplatte wählen", path, c.Known[s], s, name, name)
		}
		// unbekannte Platte
		switch {
		case oldID == "" && pathSame && len(ledgerKeys()) > 0:
			asks = append(asks, fmt.Sprintf("Für %s ist noch keine Seriennummer gespeichert. Unter %s steckt die Festplatte %s. Ist das wirklich %s? Nur bestätigen, wenn du sicher bist – bei einer Verwechslung könnten Dateien aus der Cloud gelöscht werden, die auf der echten %s fehlen.", name, path, s, name, name))
		case oldID != "" && pathSame:
			asks = append(asks, fmt.Sprintf("Unter %s steckt eine neue Festplatte (Seriennummer %s). Als neue %s einrichten? Die bisherige %s gilt danach als frühere Platte und kann nicht mehr verwendet werden.", path, s, name, name))
		}
		if i == 0 && oldID != "" && old.Disk2ID != "" && strings.TrimSpace(old.Disk2) != "" {
			if n := backupBacklog(); n > 0 {
				asks = append(asks, fmt.Sprintf("Platte 2 hat noch nicht alles von Platte 1 (%d Dateien fehlen). Diese Dateien liegen danach nur auf der bisherigen Platte 1. Trotzdem die neue Platte 1 einrichten?", n))
			}
		}
		*id = s
		newKnown[s] = name
	}
	if c.Disk1ID != "" && c.Disk1ID == c.Disk2ID {
		return old, fmt.Errorf("Platte 1 und 2 haben dieselbe Seriennummer (%s) – entweder dieselbe Festplatte oder eine geklonte Platte. Das ist kein sicheres Backup: Platte 2 bitte neu formatieren oder eine andere wählen", c.Disk1ID)
	}
	if len(asks) > 0 && !force {
		return old, fmt.Errorf("%s%s", askPrefix, strings.Join(asks, "\n\n"))
	}
	for s, role := range newKnown {
		rememberDisk(&c, s, role)
	}
	return c, nil
}

// ---------- Abgleich mit dem Ledger ----------

// ledgerKeys: alle Übertragungen, für die es ein Ledger gibt.
func ledgerKeys() []string {
	ents, _ := os.ReadDir(filepath.Join(appDir, "gesichert"))
	var keys []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".jsonl") || strings.HasSuffix(n, ".p2.jsonl") {
			continue
		}
		keys = append(keys, strings.TrimSuffix(n, ".jsonl"))
	}
	sort.Strings(keys)
	return keys
}

// backupBacklog: Dateien, die auf Platte 1 gesichert sind, auf Platte 2 aber noch fehlen.
func backupBacklog() int {
	n := 0
	for _, k := range ledgerKeys() {
		l1, l2 := loadLedgers(k)
		for f, e := range l1 {
			if l2[f] != e.sha {
				n++
			}
		}
	}
	return n
}

// ledgerSample: bis zu max Archivpfade (relativ), die laut Ledger auf Platte 1 bzw.
// Platte 2 liegen müssen. Für Platte 1 bevorzugt Dateien, die Platte 2 noch fehlen –
// nur daran lässt sich eine Vertauschung erkennen.
func ledgerSample(max int) (on1, on2 []string) {
	var rest1 []string
	for _, k := range ledgerKeys() {
		l1, l2 := loadLedgers(k)
		for f, e := range l1 {
			if e.rel == "" {
				continue
			}
			if l2[f] == e.sha {
				if len(on2) < max {
					on2 = append(on2, e.rel)
				}
				if len(rest1) < max {
					rest1 = append(rest1, e.rel)
				}
			} else if len(on1) < max {
				on1 = append(on1, e.rel)
			}
		}
	}
	for _, r := range rest1 {
		if len(on1) >= max {
			break
		}
		on1 = append(on1, r)
	}
	return
}

// fitsLedger: liegen die Stichproben unter root?
func fitsLedger(root string, rels []string) bool {
	for _, r := range rels {
		if _, err := os.Stat(filepath.Join(root, r)); err != nil {
			return false
		}
	}
	return true
}

// checkDisks: Platten zuordnen (neuer Laufwerksbuchstabe → Pfad anpassen; ältere
// Einrichtung → Seriennummern lernen, aber nur abgesichert). Liefert die Zustände für
// den Durchlauf und die (ggf. angepasste) Konfiguration.
func (r *Receiver) checkDisks(cfg RecvConfig) (RecvConfig, diskState, diskState) {
	s1 := resolveDisk(cfg.Disk1, cfg.Disk1ID, cfg.Disk2ID, "Platte 2", cfg.Known)
	s2 := resolveDisk(cfg.Disk2, cfg.Disk2ID, cfg.Disk1ID, "Platte 1", cfg.Known)

	// Lernen nur, wenn eindeutig: beide stecken (oder keine Platte 2 eingerichtet),
	// verschiedene Nummern, Inhalt passt zum Ledger.
	if s1.Learned || s2.Learned {
		have2 := strings.TrimSpace(cfg.Disk2) != ""
		ids := func() (a, b string) {
			a, b = cfg.Disk1ID, cfg.Disk2ID
			if s1.Learned {
				a = s1.ID
			}
			if s2.Learned {
				b = s2.ID
			}
			return
		}
		id1, id2 := ids()
		on1, on2 := ledgerSample(5)
		reason := ""
		switch {
		case have2 && !(s1.OK && s2.OK):
			reason = "einmalig beide Platten gleichzeitig anschließen, damit der Empfänger sie sich merken kann – bis dahin wird nichts gesichert"
		case id1 != "" && id1 == id2:
			reason = "beide Platten haben dieselbe Seriennummer (geklont?) – Verwechslung nicht erkennbar, nichts gesichert. Platte 2 bitte neu formatieren"
		case s1.Learned && !fitsLedger(s1.Path, on1), s2.Learned && !fitsLedger(s2.Path, on2):
			reason = "Inhalt der Platten passt nicht zum bisherigen Stand (vertauscht?) – nichts gesichert. Bitte die Platten prüfen"
		}
		if reason != "" {
			for _, s := range []*diskState{&s1, &s2} {
				if s.Learned {
					s.Learned, s.OK, s.ID, s.Msg = false, false, "", reason
				}
			}
			if s1.ID == "" { // ohne bestätigte Nummer nicht sichern
				s1.OK = false
			}
		}
	}

	if !(s1.Moved || s2.Moved || s1.Learned || s2.Learned) {
		return cfg, s1, s2
	}
	recvCfgMu.Lock()
	fresh := loadRecvConfig()
	// Hat jemand inzwischen die Einstellungen gespeichert, nichts überschreiben.
	if !samePath(fresh.Disk1, cfg.Disk1) || !samePath(fresh.Disk2, cfg.Disk2) || fresh.Disk1ID != cfg.Disk1ID || fresh.Disk2ID != cfg.Disk2ID {
		recvCfgMu.Unlock()
		return fresh, diskState{Msg: "Einstellungen wurden geändert – nächster Durchlauf"}, diskState{Msg: "Einstellungen wurden geändert – nächster Durchlauf"}
	}
	for i, s := range []diskState{s1, s2} {
		name := []string{"Platte 1", "Platte 2"}[i]
		path, id, otherPath := &fresh.Disk1, &fresh.Disk1ID, fresh.Disk2
		if i == 1 {
			path, id, otherPath = &fresh.Disk2, &fresh.Disk2ID, fresh.Disk1
		}
		if s.Moved && !samePath(s.Path, otherPath) { // nicht auf den Pfad der anderen Platte festschreiben
			r.event("info", name+" unter neuem Laufwerksbuchstaben gefunden: "+s.Path+" (vorher "+*path+")")
			*path = s.Path
		}
		if s.Learned {
			r.event("info", name+" erkannt (Seriennummer "+s.ID+")")
			*id = s.ID
			rememberDisk(&fresh, s.ID, name)
		}
	}
	if err := saveRecvConfig(fresh); err != nil {
		logf("Plattenzuordnung speichern: %v", err)
	}
	recvCfgMu.Unlock()
	// Für diesen Durchlauf die tatsächlich gefundenen Pfade verwenden.
	fresh.Disk1, fresh.Disk2 = s1.Path, s2.Path
	return fresh, s1, s2
}
