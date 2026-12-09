package main

// Gleichwertige Platten, Release 2: Platte 1 und Platte 2 sind gleichwertige „Linien“.
// Jede sichert allein; stecken beide, gleichen sie sich gegenseitig ab (abgleich.go).
// Was auf einer Platte liegt, steht in ihrem eigenen Ledger (platte.go). Für eine gerade
// nicht angeschlossene Platte gibt es nur den Spiegel aus der Cloud – der dient der Anzeige
// und der Zählung, nie als Grundlage für Löschen in der Cloud.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// diskReserve: so viel Platz bleibt auf jeder Platte frei; darunter gilt sie als voll
// (nur noch Quelle für den Abgleich).
var diskReserve int64 = 20e9

type archLine struct {
	n      int    // 1 oder 2
	ok     bool   // steckt, ist erkannt, Kennung passt → darf beschrieben/gelesen werden
	path   string // Hauptordner
	serial string
	meta   *diskMeta
	full   bool
	// readonly: frühere Platte – nur Quelle für den Abgleich, nie beschreiben.
	readonly bool
	// inherit: Sicherungsliste der vollen Vorgängerin(nen) – Dateien liegen dort, gelten für
	// die Linie aber als vorhanden. inheritUnknown: es gibt eine, ihr Stand ist aber gerade
	// nicht bekannt (ohne Cloud) → diese Linie nicht per Abgleich befüllen.
	inherit        map[string]map[string]ledgerEntry
	inheritUnknown bool
	occ            map[string]ledgerEntry // rel (klein) → Eintrag, siehe occupant

	mu      sync.Mutex
	ledgers map[string]map[string]ledgerEntry // je Übertragung (Datei der Platte, im Durchlauf zwischengespeichert)
	mirror  map[string]map[string]ledgerEntry // Spiegel aus der Cloud (nur wenn nicht angeschlossen)
}

func (l *archLine) name() string {
	if l.readonly {
		return fmt.Sprintf("frühere Platte %d (%s)", l.n, l.serial)
	}
	return fmt.Sprintf("Platte %d", l.n)
}

// usable: angeschlossen und beschreibbar (nicht voll, keine frühere Platte). Gelesen unter
// mu, weil die Download-Goroutinen ok/full während des Durchlaufs ändern können.
func (l *archLine) usable() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ok && !l.full && !l.readonly
}

// isOK: angeschlossen (unter mu gelesen).
func (l *archLine) isOK() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ok
}

// known: Stand der Linie bekannt (angeschlossen oder Spiegel vorhanden).
func (l *archLine) known() bool { return l != nil && (l.ok || l.mirror != nil) }

// own: Einträge einer Übertragung, die auf dieser Platte selbst liegen – von der Platte,
// sonst aus dem Spiegel. Kopie (darf vom Aufrufer gelesen werden, während andere eintragen).
func (l *archLine) own(key string) map[string]ledgerEntry {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.ledgerLocked(key)
	out := make(map[string]ledgerEntry, len(m))
	for f, e := range m {
		out[f] = e
	}
	return out
}

// ledger: was für die Linie als vorhanden gilt – eigene Einträge plus die geerbten der
// vollen Vorgängerin.
func (l *archLine) ledger(key string) map[string]ledgerEntry {
	out := l.own(key)
	if l == nil {
		return out
	}
	for f, e := range l.inherit[safeName(key)] {
		if _, ok := out[f]; !ok {
			out[f] = e
		}
	}
	return out
}

func (l *archLine) ledgerLocked(key string) map[string]ledgerEntry {
	k := safeName(key)
	if !l.ok {
		return l.mirror[k]
	}
	if l.ledgers == nil {
		l.ledgers = map[string]map[string]ledgerEntry{}
	}
	m, ok := l.ledgers[k]
	if !ok {
		m = loadDiskLedger(l.path, key)
		l.ledgers[k] = m
	}
	return m
}

// has: liegt die Datei (mit dieser Prüfsumme) laut Ledger auf der Linie (auch geerbt)?
func (l *archLine) has(key, flac, sha string) bool {
	if e, ok := l.entry(key, flac); ok && e.sha == sha {
		return true
	}
	if l == nil {
		return false
	}
	if e, ok := l.entry(key, flac+"#"+shortSHA(sha)); ok && e.sha == sha {
		return true // als ältere Fassung abgelegt
	}
	return holds(l.inherit[safeName(key)], flac, sha)
}

// entry: eigener Eintrag (nur was auf dieser Platte selbst liegt).
func (l *archLine) entry(key, flac string) (ledgerEntry, bool) {
	if l == nil {
		return ledgerEntry{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.ledgerLocked(key)[flac]
	return e, ok
}

// still: steckt noch genau diese Platte? Vor jedem Schreiben und vor jedem Löschen in der
// Cloud geprüft (Platte könnte mitten im Durchlauf getauscht worden sein).
func (l *archLine) still() bool {
	if !l.isOK() {
		return false
	}
	if !stillDisk(l.path, l.serial) {
		return false
	}
	m, err := readDiskMeta(l.path)
	return err == nil && l.meta != nil && m.PlattenID == l.meta.PlattenID && m.Linie == l.n
}

// lost: Platte ist weg – für den Rest des Durchlaufs nicht mehr benutzen.
func (r *Receiver) lost(l *archLine) {
	l.mu.Lock()
	was := l.ok
	l.ok = false
	l.mu.Unlock()
	if was {
		r.event("fehler", l.name()+" wurde während des Durchlaufs abgezogen oder getauscht – auf ihr wird in diesem Durchlauf nichts mehr gesichert")
	}
}

// record trägt eine gesicherte (oder bewusst verworfene: rel leer) Datei ins Ledger der
// Platte ein.
func (l *archLine) record(key, flac, sha, rel string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ok || l.readonly {
		return errors.New(l.name() + " nicht beschreibbar")
	}
	m := l.ledgerLocked(key)
	// Gab es unter diesem Namen schon eine andere, gesicherte Fassung (z. B. neu
	// umgewandelt), bleibt sie unter eigenem Schlüssel im Ledger – sonst läge ihre Datei
	// unbemerkt ohne Eintrag auf der Platte.
	if old, ok := m[flac]; ok && old.sha != sha && old.rel != "" && old.rel != rel && !strings.Contains(flac, "#") {
		ok2 := flac + "#" + shortSHA(old.sha)
		if _, have := m[ok2]; !have {
			if err := appendDiskLedger(l.path, key, ok2, old.sha, old.rel); err != nil {
				return err
			}
			m[ok2] = old
		}
	}
	if err := appendDiskLedger(l.path, key, flac, sha, rel); err != nil {
		return err
	}
	m[flac] = ledgerEntry{sha: sha, rel: rel, zeit: timeNow().Format("2006-01-02T15:04:05Z07:00")}
	if l.occ != nil && rel != "" {
		l.occ[strings.ToLower(filepath.Clean(rel))] = ledgerEntry{sha: sha, rel: rel}
	}
	return nil
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// occupant: Liegt unter rel laut Ledger dieser Platte schon eine gesicherte Datei (welche
// Übertragung auch immer)? Index wird je Durchlauf einmal bei Bedarf gebaut.
func (l *archLine) occupant(rel string) (ledgerEntry, bool) {
	l.mu.Lock()
	idx := l.occ
	l.mu.Unlock()
	if idx == nil {
		// fertig bauen, erst dann zuweisen (die zweite Download-Goroutine darf nie einen
		// halb gefüllten Index sehen)
		idx = map[string]ledgerEntry{}
		for _, k := range diskLedgerKeys(l.path) {
			for _, e := range l.own(k) {
				if e.rel != "" {
					idx[strings.ToLower(filepath.Clean(e.rel))] = e
				}
			}
		}
		l.mu.Lock()
		if l.occ == nil {
			l.occ = idx
		} else {
			idx = l.occ
		}
		l.mu.Unlock()
	}
	l.mu.Lock()
	e, ok := idx[strings.ToLower(filepath.Clean(rel))]
	l.mu.Unlock()
	return e, ok
}

// abs: Pfad einer Archivdatei auf dieser Platte.
func (l *archLine) abs(rel string) string { return filepath.Join(l.path, rel) }

// holds: Liegt diese Fassung (Name + Prüfsumme) auf der Linie – unter dem Namen selbst oder
// als ältere Fassung „name#sha12“? m: Ledger der Linie für die Übertragung.
func holds(m map[string]ledgerEntry, flac, sha string) bool {
	if e, ok := m[flac]; ok && e.sha == sha {
		return true
	}
	if base, _, found := strings.Cut(flac, "#"); found {
		if e, ok := m[base]; ok && e.sha == sha {
			return true
		}
	}
	e, ok := m[flac+"#"+shortSHA(sha)]
	return ok && e.sha == sha
}

// relOf: Archivpfad relativ zum Hauptordner (auch „../defekte Files/…“).
func (l *archLine) relOf(p string) (string, error) {
	rel, err := filepath.Rel(l.path, p)
	if err != nil {
		return "", err
	}
	if !validRel(rel) {
		return "", fmt.Errorf("Pfad %s liegt außerhalb des Archivs", p)
	}
	return rel, nil
}

// validRel: relativer Pfad im Hauptordner oder eine Ebene darüber (Berichte, defekte Files).
func validRel(rel string) bool {
	if rel == "" || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return false
	}
	parts := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	ups := 0
	for i, p := range parts {
		if p == ".." {
			if i > 0 {
				return false
			}
			ups++
		}
	}
	return ups <= 1 && parts[len(parts)-1] != ".."
}

// checkFree: genug Platz für size Bytes? Sonst gilt die Platte als voll.
func (r *Receiver) checkFree(l *archLine, size int64) bool {
	free, ok := freeSpace(l.path)
	if !ok {
		return true
	}
	if int64(free) < size+diskReserve {
		l.mu.Lock()
		was := l.full
		l.full = true
		l.mu.Unlock()
		if !was {
			r.warnOnce(fmt.Sprintf("voll%d-%s", l.n, l.serial), fmt.Sprintf("%s ist voll (%s frei) – auf ihr wird nichts mehr gesichert. Bitte eine neue %s einrichten.", l.name(), human(int64(free)), l.name()))
		}
		return false
	}
	return true
}

// buildLines: Linien für diesen Durchlauf aus Plattenprüfung und Kennungsdateien.
func (r *Receiver) buildLines(cfg RecvConfig, ok [2]bool, metas [2]*diskMeta) [2]*archLine {
	var lines [2]*archLine
	for i := range lines {
		l := &archLine{n: i + 1}
		l.path, l.serial = cfg.Disk1, cfg.Disk1ID
		if i == 1 {
			l.path, l.serial = cfg.Disk2, cfg.Disk2ID
		}
		l.ok = ok[i] && metas[i] != nil
		l.meta = metas[i]
		if l.ok {
			if free, fok := freeSpace(l.path); fok && int64(free) < diskReserve {
				l.full = true
				r.warnOnce(fmt.Sprintf("voll%d-%s", l.n, l.serial), fmt.Sprintf("%s ist voll (%s frei) – auf ihr wird nichts mehr gesichert. Bitte eine neue %s einrichten.", l.name(), human(int64(free)), l.name()))
			}
		}
		lines[i] = l
	}
	return lines
}

// sessionKeys: alle Übertragungen, die in einer der Linien vorkommen.
func sessionKeys(lines [2]*archLine) []string {
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, l := range lines {
		if l == nil {
			continue
		}
		if l.ok {
			for _, k := range diskLedgerKeys(l.path) {
				add(k)
			}
		} else {
			for k := range l.mirror {
				add(k)
			}
		}
		for k := range l.inherit {
			add(k)
		}
	}
	return out
}

// existsSize: Datei liegt dort mit genau dieser Größe (size < 0: beliebig).
func existsSize(p string, size int64) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && (size < 0 || fi.Size() == size)
}
