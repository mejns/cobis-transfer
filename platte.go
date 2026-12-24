package main

// Gleichwertige Platten, Schritt 1: Jede Archivplatte beschreibt sich selbst.
//
//   <Laufwerk>:\_CoBiS\platte.json            Linie (1/2), Platten-ID, Seriennummer, Hauptordner
//   <Laufwerk>:\_CoBiS\ledger\<Übertragung>.tsv   je Zeile: datei \t sha \t rel \t zeit
//
// „rel“ ist der Archivpfad relativ zum Hauptordner, immer mit „/“ geschrieben. Leeres rel
// heißt: Datei wurde auf Ralphs Entscheidung verworfen („neue verwerfen“) – zählt als
// erledigt, liegt aber nicht auf der Platte. Spätere Zeilen ersetzen frühere.
//
// Bei Widerspruch gilt für „was liegt auf mir“ die Platte (und die Datei selbst schlägt das
// Ledger), für die Zuordnung der Platten die Cloud (platten.json, zustand.go).

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	diskMetaFormat = 1
	diskMetaName   = "platte.json"
	diskLedgerExt  = ".tsv"
)

type diskMeta struct {
	Format       int    `json:"format"`
	Linie        int    `json:"linie"`
	PlattenID    string `json:"platten_id"`
	Seriennummer string `json:"seriennummer,omitempty"`
	Hauptordner  string `json:"hauptordner"` // relativ zum Laufwerk, mit „/“
	Angelegt     string `json:"angelegt"`
	Vorgaenger   string `json:"vorgaenger,omitempty"` // Platten-ID der Vorgängerin derselben Linie
	LedgerVoll   bool   `json:"ledger_vollstaendig"`
	Ausgelassen  int    `json:"ledger_ausgelassen,omitempty"` // beim Aufbau nicht übernommene Einträge
}

var errMetaBroken = errors.New("Kennungsdatei unlesbar")

// metaDir: <Laufwerk>:\_CoBiS (ohne Laufwerksbuchstaben: neben dem Hauptordner).
func metaDir(diskPath string) string {
	if vol, _ := splitVol(diskPath); vol != "" {
		return filepath.Join(vol+string(filepath.Separator), "_CoBiS")
	}
	return filepath.Join(filepath.Dir(filepath.Clean(diskPath)), "_CoBiS")
}

// mainRel: Hauptordner relativ zum Laufwerk, mit „/“ (z. B. „/CoBiS_Audio“).
func mainRel(diskPath string) string {
	if vol, rest := splitVol(diskPath); vol != "" {
		return filepath.ToSlash(rest)
	}
	return filepath.ToSlash(filepath.Base(filepath.Clean(diskPath)))
}

func sameMain(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.Trim(filepath.ToSlash(s), "/")) }
	return norm(a) == norm(b)
}

func randomID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// readDiskMeta: os.ErrNotExist, wenn es keine Kennungsdatei gibt; errMetaBroken bei
// kaputtem Inhalt (z. B. halb geschrieben).
func readDiskMeta(diskPath string) (*diskMeta, error) {
	b, err := os.ReadFile(filepath.Join(metaDir(diskPath), diskMetaName))
	if err != nil {
		return nil, err
	}
	var m diskMeta
	if err := json.Unmarshal(b, &m); err != nil || m.PlattenID == "" || m.Linie < 1 {
		return nil, errMetaBroken
	}
	return &m, nil
}

func writeDiskMeta(diskPath string, m *diskMeta) error {
	if err := os.MkdirAll(filepath.Join(metaDir(diskPath), "ledger"), 0o755); err != nil {
		return err
	}
	return writeJSON(filepath.Join(metaDir(diskPath), diskMetaName), m)
}

// ensureDiskMeta legt platte.json an bzw. prüft sie gegen Linie, Seriennummer und Hauptordner.
// knownID: Platten-ID laut Cloud für diese Seriennummer (leer = unbekannt); wird beim Anlegen
// und beim Reparieren einer kaputten Kennungsdatei verwendet, damit die Spiegel in der Cloud
// weiter passen.
func ensureDiskMeta(diskPath, serial string, linie int, knownID string) (m *diskMeta, created bool, err error) {
	m, err = readDiskMeta(diskPath)
	switch {
	case err == nil:
		switch {
		case m.Format > diskMetaFormat:
			return m, false, fmt.Errorf("Kennungsdatei stammt von einer neueren Programmversion – bitte aktualisieren; bis dahin wird auf diese Platte nichts geschrieben")
		case m.Linie != linie:
			return m, false, fmt.Errorf("laut Kennungsdatei ist das Platte %d – nichts gesichert", m.Linie)
		case m.Seriennummer != "" && serial != "" && m.Seriennummer != serial:
			return m, false, fmt.Errorf("Kennungsdatei gehört zu einer anderen Platte (Seriennummer %s, hier %s; kopiert oder geklont?) – nichts gesichert", m.Seriennummer, serial)
		case knownID != "" && m.PlattenID != knownID:
			return m, false, fmt.Errorf("Platten-ID passt nicht zur Cloud (hier %s, Cloud %s) – nichts gesichert", m.PlattenID, knownID)
		case !sameMain(m.Hauptordner, mainRel(diskPath)):
			return m, false, fmt.Errorf("auf dieser Platte ist der Hauptordner %s eingerichtet, nicht %s – unter „Einstellungen“ den richtigen Ordner wählen", m.Hauptordner, mainRel(diskPath))
		}
		if m.Seriennummer == "" && serial != "" {
			m.Seriennummer = serial
			err = writeDiskMeta(diskPath, m)
		}
		return m, false, err
	case errors.Is(err, errMetaBroken):
		logf("Kennungsdatei auf %s unlesbar – wird neu geschrieben", diskPath)
	case !os.IsNotExist(err):
		return nil, false, err
	}
	id := knownID
	if id == "" {
		id = randomID()
	}
	m = &diskMeta{Format: diskMetaFormat, Linie: linie, PlattenID: id, Seriennummer: serial,
		Hauptordner: mainRel(diskPath), Angelegt: timeNow().Format(time.RFC3339)}
	return m, true, writeDiskMeta(diskPath, m)
}

// ---------- Ledger auf der Platte ----------

func diskLedgerDir(diskPath string) string { return filepath.Join(metaDir(diskPath), "ledger") }

func diskLedgerPath(diskPath, key string) string {
	return filepath.Join(diskLedgerDir(diskPath), safeName(key)+diskLedgerExt)
}

// parseLedgerTSV: datei → Eintrag (rel mit Betriebssystem-Trenner, leer = verworfen).
func parseLedgerTSV(b []byte, into map[string]ledgerEntry) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		p := strings.Split(sc.Text(), "\t")
		if len(p) < 3 || p[0] == "" || p[1] == "" {
			continue // unvollständige Zeile (z. B. Abbruch beim Schreiben)
		}
		e := ledgerEntry{sha: p[1], rel: filepath.FromSlash(p[2])}
		if len(p) >= 4 {
			e.zeit = p[3]
		}
		into[p[0]] = e
	}
	if err := sc.Err(); err != nil {
		logf("Sicherungsliste: Rest nicht lesbar (%v)", err)
	}
}

type ledgerCacheEntry struct {
	size    int64
	mtime   time.Time
	entries map[string]ledgerEntry
}

var (
	ledgerCacheMu sync.Mutex
	ledgerCache   = map[string]ledgerCacheEntry{} // Datei → zuletzt gelesener Stand
)

// loadDiskLedger: Ledger einer Übertragung (Kopie; zwischengespeichert nach Größe und
// Änderungszeit, damit nicht jeder Durchlauf alle Ledger neu liest).
func loadDiskLedger(diskPath, key string) map[string]ledgerEntry {
	p := diskLedgerPath(diskPath, key)
	out := map[string]ledgerEntry{}
	fi, err := os.Stat(p)
	if err != nil {
		return out
	}
	ledgerCacheMu.Lock()
	c, ok := ledgerCache[p]
	ledgerCacheMu.Unlock()
	if !ok || c.size != fi.Size() || !c.mtime.Equal(fi.ModTime()) {
		b, err := os.ReadFile(p)
		if err != nil {
			return out
		}
		m := map[string]ledgerEntry{}
		parseLedgerTSV(b, m)
		c = ledgerCacheEntry{size: fi.Size(), mtime: fi.ModTime(), entries: m}
		ledgerCacheMu.Lock()
		ledgerCache[p] = c
		ledgerCacheMu.Unlock()
	}
	for f, e := range c.entries {
		out[f] = e
	}
	return out
}

func ledgerLine(flac string, e ledgerEntry) string {
	z := e.zeit
	if z == "" {
		z = timeNow().Format(time.RFC3339)
	}
	return flac + "\t" + e.sha + "\t" + filepath.ToSlash(e.rel) + "\t" + z + "\n"
}

// appendDiskLedger hängt einen Eintrag an (nur wenn die Platte eine Kennungsdatei hat).
func appendDiskLedger(diskPath, key, flac, sha, rel string) error {
	if strings.TrimSpace(diskPath) == "" || flac == "" || sha == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(metaDir(diskPath), diskMetaName)); err != nil {
		return err
	}
	lp := diskLedgerPath(diskPath, key)
	f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	line := ledgerLine(flac, ledgerEntry{sha: sha, rel: rel})
	// letzte Zeile abgebrochen (Platte beim Schreiben abgezogen)? Dann erst Zeilenende, sonst klebte
	// der neue Eintrag an den Rest und wäre unlesbar (ab 0.9.23)
	if st, serr := f.Stat(); serr == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, rerr := f.ReadAt(last, st.Size()-1); rerr == nil && last[0] != '\n' {
			line = "\n" + line
		}
	}
	_, err = f.WriteString(line)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// writeDiskLedger schreibt ein komplettes Ledger (über Temp-Datei + Umbenennen).
func writeDiskLedger(diskPath, key string, m map[string]ledgerEntry) error {
	names := make([]string, 0, len(m))
	for f := range m {
		names = append(names, f)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	for _, f := range names {
		buf.WriteString(ledgerLine(f, m[f]))
	}
	p := diskLedgerPath(diskPath, key)
	tmp := p + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	if serr := f.Sync(); err == nil {
		err = serr // erst sicher auf der Platte, dann das alte Ledger ersetzen
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}

// diskLedgerKeys: Übertragungen mit Ledger auf der Platte.
func diskLedgerKeys(diskPath string) []string {
	ents, _ := os.ReadDir(diskLedgerDir(diskPath))
	var keys []string
	for _, e := range ents {
		if n := e.Name(); !e.IsDir() && strings.HasSuffix(n, diskLedgerExt) {
			keys = append(keys, strings.TrimSuffix(n, diskLedgerExt))
		}
	}
	sort.Strings(keys)
	return keys
}

// guessRel: Archivpfad für alte Ledger-Einträge ohne Pfad (wie audioDest: Datum aus dem
// Dateinamen, Station aus dem Namen der Übertragung).
func guessRel(key, flac string) string {
	name := filepath.Base(filepath.FromSlash(flac))
	t, _, ok := fileTime(name)
	if !ok {
		return ""
	}
	short := stationShort(strings.SplitN(key, "_", 2)[0])
	return filepath.Join(stationYearDir(t.Year(), short), quarterDir(t.Month()), name)
}

// findVariant: unter rel bzw. rel_2, rel_3 … die Datei mit dieser Prüfsumme suchen
// (leer, wenn keine passt).
func findVariant(diskPath, rel, sha string) string {
	ext := filepath.Ext(rel)
	base := strings.TrimSuffix(rel, ext)
	for i := 1; i < 100; i++ {
		cand := rel
		if i > 1 {
			cand = fmt.Sprintf("%s_%d%s", base, i, ext)
		}
		p := filepath.Join(diskPath, cand)
		if _, err := os.Stat(p); err != nil {
			if i > 1 {
				return ""
			}
			continue
		}
		if sumMatches(p, sha) {
			return cand
		}
	}
	return ""
}

// localLineEntries: Einträge des lokalen (alten) Ledgers für eine Linie; rel wird bei alten
// Einträgen ohne Pfad aus Platte 1 übernommen bzw. erraten (leer = unbekannt).
func localLineEntries(key string, linie int) map[string]ledgerEntry {
	l1, l2 := loadLedgers(key)
	out := map[string]ledgerEntry{}
	if linie == 1 {
		for f, e := range l1 {
			out[f] = e
		}
		return out
	}
	for f, sha := range l2 {
		e := ledgerEntry{sha: sha}
		if x, ok := l1[f]; ok && x.sha == sha {
			e.rel = x.rel
		}
		out[f] = e
	}
	return out
}

// backfillDiskLedger übernimmt das lokale Ledger dieses Rechners einmalig auf die Platte:
// nur Einträge, deren Datei dort wirklich liegt (bzw. bewusst verworfene). Vorhandene
// Einträge auf der Platte bleiben (zusammenführen, nicht überschreiben).
func backfillDiskLedger(diskPath string, m *diskMeta, progress func(string)) error {
	omitted := 0
	keys := ledgerKeys()
	for i, k := range keys {
		if progress != nil && i%20 == 0 {
			progress(fmt.Sprintf("Platte %d: Sicherungsliste wird angelegt (%d/%d)", m.Linie, i, len(keys)))
		}
		have := loadDiskLedger(diskPath, k)
		changed := false
		entries := localLineEntries(k, m.Linie)
		if m.Linie == 2 {
			// Auf Platte 1 verworfene Dateien galten auch für Platte 2 als erledigt.
			l1, _ := loadLedgers(k)
			for f, e := range l1 {
				if _, ok := entries[f]; !ok && e.rel == "" && getDecision(k+"|"+f) == "discard" {
					entries[f] = ledgerEntry{sha: e.sha, discard: true}
				}
			}
		}
		for f, e := range entries {
			// Vorhandene Einträge der Platte haben Vorrang: das lokale Ledger dieses Rechners
			// kann älter sein (Neu-Umwandlung, Reparatur, „überschreiben“ an einem anderen
			// Rechner) – früher wurden sie hier ersetzt (ab 0.9.26 nicht mehr).
			if _, ok := have[f]; ok {
				continue
			}
			decID := k + "|" + f
			if m.Linie == 2 {
				decID += "|platte2"
			}
			dec := getDecision(decID)
			if e.discard || (dec == "discard" && (e.rel == "" || m.Linie == 2)) {
				have[f] = ledgerEntry{sha: e.sha}
				changed = true
				continue
			}
			if e.rel == "" {
				e.rel = guessRel(k, f)
			}
			if m.Linie == 2 && dec == "keep2" && e.rel != "" {
				// Platte 2 hat bei gleichem Namen die Variante _2 (_3 …) bekommen.
				e.rel = findVariant(diskPath, e.rel, e.sha)
			}
			if e.rel == "" {
				omitted++
				continue
			}
			if _, err := os.Stat(filepath.Join(diskPath, e.rel)); err != nil {
				omitted++
				continue
			}
			have[f] = ledgerEntry{sha: e.sha, rel: e.rel}
			changed = true
		}
		if changed {
			if err := writeDiskLedger(diskPath, k, have); err != nil {
				return err
			}
		}
	}
	if omitted > 0 {
		logf("Sicherungsliste Platte %d: %d Einträge ohne Datei auf der Platte nicht übernommen", m.Linie, omitted)
	}
	m.LedgerVoll, m.Ausgelassen = true, omitted
	return writeDiskMeta(diskPath, m)
}

// prepareDisks: für jede erkannte Platte Kennungsdatei sicherstellen und das Ledger einmalig
// aus dem lokalen Ledger aufbauen. Passt die Kennungsdatei nicht (andere Linie, andere
// Seriennummer, anderer Hauptordner, andere Platten-ID als in der Cloud), wird auf diese
// Platte nichts geschrieben (ok=false, Meldung in msg).
func (r *Receiver) prepareDisks(cfg RecvConfig, ok *[2]bool, msg *[2]string, reg *registry) [2]*diskMeta {
	var metas [2]*diskMeta
	for i, d := range [2]struct{ path, id string }{{cfg.Disk1, cfg.Disk1ID}, {cfg.Disk2, cfg.Disk2ID}} {
		if !ok[i] {
			continue // (ältere Einrichtung ohne Seriennummer: ok erst nach dem Lernen; ohne
			// Nummer ok heißt Netzlaufwerk – Kennung über platte.json allein)
		}
		knownID := ""
		if rd := reg.bySerial(d.id); rd != nil {
			knownID = rd.PlattenID
		}
		// Kennungsdatei fehlt, obwohl die Cloud diese Seriennummer als Platte kennt: das ist
		// entweder die echte Platte (_CoBiS gelöscht) oder eine andere Platte mit gleicher
		// Seriennummer (Fabrik-Image, Klon). Nur übernehmen, wenn ihre Dateien laut Cloud-Spiegel
		// wirklich darauf liegen – sonst bekäme eine fremde Platte die Identität (ab 0.9.26).
		if knownID != "" {
			if _, err := readDiskMeta(d.path); os.IsNotExist(err) {
				if why := mirrorPlausible(knownID, d.path); why != "" {
					ok[i], msg[i] = false, why
					if mirrorKnown(knownID) { // „Prüfung steht noch aus“ ist ein normaler Zwischenschritt
						r.warnOnce(fmt.Sprintf("metaneu%d", i+1), fmt.Sprintf("Platte %d: %s", i+1, why))
					}
					continue
				}
			}
		}
		m, created, err := ensureDiskMeta(d.path, d.id, i+1, knownID)
		if err == nil && created {
			if rd := reg.bySerial(d.id); rd != nil && rd.Vorgaenger != "" {
				if p := reg.bySerial(rd.Vorgaenger); p != nil && p.PlattenID != "" {
					m.Vorgaenger = p.PlattenID
					err = writeDiskMeta(d.path, m)
				}
			}
		}
		if err != nil {
			ok[i], msg[i] = false, err.Error()
			r.warnOnce(fmt.Sprintf("meta%d", i+1), fmt.Sprintf("Platte %d: %v", i+1, err))
			continue
		}
		if created {
			r.event("info", fmt.Sprintf("Platte %d: Kennungsdatei angelegt (%s)", i+1, filepath.Join(metaDir(d.path), diskMetaName)))
		}
		// Das lokale Ledger liegt je Rechner: jeder Rechner führt seines einmal je Platte zu.
		if !backfillDone(m.PlattenID) {
			n := i + 1
			err := backfillDiskLedger(d.path, m, func(s string) { r.setBusy(s) })
			r.setBusy("")
			if err != nil {
				ok[i], msg[i] = false, fmt.Sprintf("Sicherungsliste auf der Platte nicht schreibbar: %v", err)
				continue
			}
			markBackfill(m.PlattenID)
			if len(ledgerKeys()) == 0 {
				metas[i] = m
				continue // dieser Rechner hat kein altes Ledger – nichts zu melden
			}
			t := fmt.Sprintf("Platte %d: Sicherungsliste dieses Rechners auf die Platte übernommen", n)
			if m.Ausgelassen > 0 {
				t += fmt.Sprintf(" (%d Einträge ohne Datei auf der Platte nicht übernommen)", m.Ausgelassen)
			}
			r.event("info", t)
		}
		metas[i] = m
	}
	return metas
}

func mirrorKnown(pid string) bool {
	mirrorMu.Lock()
	defer mirrorMu.Unlock()
	_, ok := mirrorCache[pid]
	return ok
}

// mirrorPlausible: liegen Dateien laut Cloud-Spiegel der Platte pid unter diskPath? "" = ja
// (oder die Platte hatte noch nichts), sonst der Grund für die Ablehnung.
func mirrorPlausible(pid, diskPath string) string {
	mirrorMu.Lock()
	cache, known := mirrorCache[pid]
	var rels []string
	for _, mf := range cache {
		for _, e := range mf.entries {
			if e.rel != "" {
				rels = append(rels, e.rel)
			}
			if len(rels) >= 400 {
				break
			}
		}
		if len(rels) >= 400 {
			break
		}
	}
	mirrorMu.Unlock()
	if !known {
		return "Kennungsdatei fehlt – Prüfung gegen die Sicherungsliste in der Cloud steht noch aus (Internet nötig), bis dahin wird nichts gesichert"
	}
	if len(rels) == 0 {
		return ""
	}
	mrand.Shuffle(len(rels), func(a, b int) { rels[a], rels[b] = rels[b], rels[a] })
	if len(rels) > 20 {
		rels = rels[:20]
	}
	found := 0
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(diskPath, filepath.FromSlash(rel))); err == nil {
			found++
		}
	}
	if found*10 >= len(rels)*8 {
		return ""
	}
	logf("Plattenprüfung %s: nur %d von %d Stichproben-Dateien gefunden", diskPath, found, len(rels))
	return "diese Platte hat dieselbe Seriennummer wie die bisherige, aber keine Kennungsdatei, und deren Dateien liegen nicht darauf – vermutlich eine andere Platte (gleiche Werksnummer?). Nichts gesichert. Bitte die richtige Platte anschließen oder Jonas Bescheid geben"
}

func backfillMark(pid string) string {
	return filepath.Join(appDir, "gesichert", ".uebernommen_"+safeName(pid))
}

func backfillDone(pid string) bool {
	_, err := os.Stat(backfillMark(pid))
	return err == nil
}

func markBackfill(pid string) {
	os.MkdirAll(filepath.Dir(backfillMark(pid)), 0o755)
	os.WriteFile(backfillMark(pid), []byte(timeNow().Format(time.RFC3339)+" "+hostName()), 0o644)
}

var warned sync.Map

// warnOnce meldet eine Warnung nur einmal je Programmlauf.
func (r *Receiver) warnOnce(id, text string) {
	if _, dup := warned.LoadOrStore(id+"\x00"+text, true); !dup {
		r.event("fehler", text)
	}
}

// metaFits: passt eine vorhandene Kennungsdatei zu Linie, Seriennummer und Zuordnung?
// (Fehlt sie oder ist sie kaputt, wird sie beim Aktivwerden angelegt bzw. repariert.)
func metaFits(path, serial string, linie int, reg *registry) bool {
	m, err := readDiskMeta(path)
	if os.IsNotExist(err) { // keine Kennung, aber die Cloud kennt die Platte: erst prüfen (prepareDisks)
		// nur bei geladenem Spiegel ablehnen – sonst bliebe der Rechner passiv und der Spiegel
		// würde nie geladen; prepareDisks schreibt bis zur Prüfung ohnehin nichts
		if rd := reg.bySerial(serial); rd != nil && rd.PlattenID != "" && mirrorKnown(rd.PlattenID) && mirrorPlausible(rd.PlattenID, path) != "" {
			return false
		}
		return true
	}
	if err != nil {
		return true
	}
	if m.Linie != linie || (m.Seriennummer != "" && serial != "" && m.Seriennummer != serial) {
		return false
	}
	if rd := reg.bySerial(serial); rd != nil && rd.PlattenID != "" && rd.PlattenID != m.PlattenID {
		return false
	}
	return true
}
