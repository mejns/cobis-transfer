package main

// Gleichwertige Platten, Schritt 6: Abgleich. Stecken beide Platten, bekommt jede, was die
// andere hat – in beide Richtungen, unter demselben Archivpfad wie auf der Quelle (auch bei
// „_2“-Namen), die Quelle vorher gegen die Prüfsumme geprüft. Läuft auch ohne Internet.
//
// Schritt 7 (Anzeige): Zählung „nur auf Platte X“ mit dem Alter der ältesten Einzelkopie.

import (
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// reconcileBudget: so lange darf ein Abgleich je Durchlauf laufen (danach gleich weiter).
var reconcileBudget = 15 * time.Minute

// reconcile gleicht die Platten ab: beide aktuellen Linien gegenseitig, dazu angeschlossene
// frühere Platten als Quelle. Liefert, ob noch etwas übrig ist.
func (r *Receiver) reconcile(lines [2]*archLine, formers []*archLine) (more bool) {
	type pair struct{ src, dst *archLine }
	var pairs []pair
	if lines[0].ok && lines[1].ok {
		pairs = append(pairs, pair{lines[0], lines[1]}, pair{lines[1], lines[0]})
	}
	for _, f := range formers {
		for _, d := range lines {
			if d.ok {
				pairs = append(pairs, pair{f, d})
			}
		}
	}
	if len(pairs) == 0 {
		return false
	}
	deadline := time.Now().Add(reconcileBudget)
	copied := 0
	defer func() {
		r.setBusy("")
		if copied > 0 {
			r.event("info", fmt.Sprintf("Abgleich der Platten: %d Dateien kopiert", copied))
		}
	}()
pairs:
	for _, p := range pairs {
		src, dst := p.src, p.dst
		if dst.inheritUnknown {
			r.warnOnce(fmt.Sprintf("erbe%d", dst.n), dst.name()+": Liste der vollen Vorgängerin gerade nicht abrufbar (Cloud) – Abgleich auf diese Platte erst mit Internet")
			continue
		}
		for _, key := range diskLedgerKeys(src.path) {
			if !src.ok || !dst.ok {
				break
			}
			for _, flac := range missingOn(src, dst, key) {
				e, _ := src.entry(key, flac)
				if e.rel == "" { // auf der Quelle bewusst verworfen → auch hier erledigt
					if err := dst.record(key, targetKey(dst, key, flac, e), e.sha, ""); err != nil {
						return false
					}
					continue
				}
				if time.Now().After(deadline) {
					return true
				}
				if !dst.usable() {
					continue pairs
				}
				r.setBusy(fmt.Sprintf("Abgleich %s → %s: %s", src.name(), dst.name(), key))
				switch r.copyAcross(src, dst, key, flac, e) {
				case copyDone:
					copied++
				case copyStop:
					return false
				case copyFull:
					continue pairs // Ziel voll: nur dieses Paar beenden
				}
			}
		}
	}
	return false
}

// missingOn: eigene Einträge der Quelle, deren Fassung (Name + Prüfsumme, auch als ältere
// Fassung „name#sha“) dem Ziel (auch geerbt) fehlt – sortiert.
func missingOn(src, dst *archLine, key string) []string {
	have := dst.ledger(key)
	var out []string
	for flac, e := range src.own(key) {
		if !holds(have, flac, e.sha) {
			out = append(out, flac)
		}
	}
	sort.Strings(out)
	return out
}

// targetKey: unter welchem Namen eine Fassung auf dem Ziel eingetragen wird. Hat das Ziel
// unter dem Namen schon eine neuere andere Fassung, kommt diese als ältere Fassung dazu;
// sonst gewinnt die neuere den Namen (die bisherige bleibt dann als „name#sha“, siehe record).
func targetKey(dst *archLine, key, flac string, e ledgerEntry) string {
	if strings.Contains(flac, "#") {
		return flac
	}
	if x, ok := dst.entry(key, flac); ok && x.sha != e.sha && x.zeit > e.zeit {
		return flac + "#" + shortSHA(e.sha)
	}
	return flac
}

type copyResult int

const (
	copyDone copyResult = iota
	copySkip            // Konflikt, Quelle fehlerhaft o. Ä. – nächste Datei
	copyStop            // Platte weg – Abgleich beenden
	copyFull            // Ziel voll – dieses Paar beenden
)

// copyAcross kopiert eine Datei von src nach dst unter demselben Archivpfad.
func (r *Receiver) copyAcross(src, dst *archLine, key, flac string, e ledgerEntry) copyResult {
	if !validRel(e.rel) {
		logf("Abgleich %s: ungültiger Pfad %q", key, e.rel)
		return copySkip
	}
	from, to := src.abs(e.rel), dst.abs(e.rel)
	fi, err := os.Stat(from)
	if err != nil {
		if !src.still() { // Quellplatte abgezogen: einmal melden, nicht je Datei (ab 0.9.26)
			r.lost(src)
			return copyStop
		}
		r.warnOnce("quelle|"+key+"|"+flac+"|"+src.name(), fmt.Sprintf("Abgleich: %s fehlt auf %s (laut deren Liste vorhanden) – nicht kopiert", e.rel, src.name()))
		return copySkip
	}
	c := Conflict{ID: conflictID(conflictBase(key, flac, e.sha), dst.n), Session: key, File: fi.Name(), Station: stationOfKey(key)}
	to, done, err := r.resolveTarget(dst, key, flac, e.sha, to, fi.Size(), c, false)
	if err != nil {
		logf("Abgleich %s: %v", flac, err)
		return copySkip
	}
	if done {
		return copySkip
	}
	if !r.checkFree(dst, fi.Size()) {
		return copyFull
	}
	if !src.still() {
		r.lost(src)
		return copyStop
	}
	if !dst.still() {
		r.lost(dst)
		return copyStop
	}
	if err := copyVerified(from, to, e.sha); err != nil {
		if !src.still() {
			r.lost(src)
			return copyStop
		}
		if !dst.still() {
			r.lost(dst)
			return copyStop
		}
		if err == errSourceBad {
			r.warnOnce("defekt|"+key+"|"+flac, fmt.Sprintf("Abgleich: %s auf %s passt nicht zu seiner Prüfsumme – nicht kopiert, bitte prüfen", e.rel, src.name()))
		} else {
			logf("Abgleich %s: %v", flac, err)
		}
		return copySkip
	}
	rel, err := dst.relOf(to)
	if err != nil {
		return copySkip
	}
	if err := dst.record(key, targetKey(dst, key, flac, e), e.sha, rel); err != nil {
		return copyStop
	}
	return copyDone
}

func stationOfKey(key string) string {
	if n := len(key); n > 0 {
		for i := 0; i < n; i++ {
			if key[i] == '_' {
				return key[:i]
			}
		}
	}
	return key
}

// ---------- Einzelkopien (Anzeige) ----------

type singleStats struct {
	Bekannt  bool   `json:"bekannt"` // Stand beider Platten bekannt (angeschlossen oder Spiegel)
	Nur1     int    `json:"nur_platte1"`
	Nur2     int    `json:"nur_platte2"`
	Aelteste string `json:"aelteste,omitempty"` // RFC3339 der ältesten Einzelkopie
}

// computeSingles zählt Dateien, die nur auf einer der beiden Platten liegen.
func computeSingles(lines [2]*archLine) singleStats {
	st := singleStats{Bekannt: lines[0].known() && lines[1].known() && !lines[0].inheritUnknown && !lines[1].inheritUnknown}
	if !st.Bekannt {
		return st
	}
	oldest := ""
	for _, key := range sessionKeys(lines) {
		l1, l2 := lines[0].ledger(key), lines[1].ledger(key)
		count := func(a, b map[string]ledgerEntry, n *int) {
			for f, e := range a {
				if e.rel == "" {
					continue
				}
				if holds(b, f, e.sha) {
					continue
				}
				*n++
				if e.zeit != "" && (oldest == "" || e.zeit < oldest) {
					oldest = e.zeit
				}
			}
		}
		count(l1, l2, &st.Nur1)
		count(l2, l1, &st.Nur2)
	}
	st.Aelteste = oldest
	return st
}

// ---------- Stichprobe beim Anschließen ----------

// sampleCheck prüft beim (erneuten) Anschließen einer Platte ein paar zufällige Dateien aus
// ihrem Ledger (vorhanden, Prüfsumme). Abwesende Platten können unbemerkt kaputtgehen – das
// fällt so beim nächsten Anschließen auf.
func (r *Receiver) sampleCheck(l *archLine, n int) {
	type item struct {
		key, flac string
		e         ledgerEntry
	}
	var all []item
	for _, k := range diskLedgerKeys(l.path) {
		for f, e := range l.own(k) { // nur eigene Einträge – Geerbtes liegt nicht auf dieser Platte
			if e.rel != "" {
				all = append(all, item{k, f, e})
			}
		}
	}
	if len(all) == 0 {
		return
	}
	rand.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	bad := 0
	for _, it := range all[:min(n, len(all))] {
		p := l.abs(it.e.rel)
		if _, err := os.Stat(p); err != nil || !sumMatches(p, it.e.sha) {
			if !l.still() { // Platte während der Stichprobe abgezogen: kein Dateischaden
				return
			}
			bad++
			// genaue Diagnose (ab 0.9.24): fehlt / leer / anderer Inhalt, und ob der Ton selbst
			// noch heil ist – unterscheidet echten Schaden von einer falsch gespeicherten Prüfsumme
			r.event("fehler", fmt.Sprintf("Stichprobe: %s auf %s – %s", it.e.rel, l.name(), diagnoseSample(p, it.e.sha)))
		}
	}
	if bad == 0 {
		logf("Stichprobe %s: %d Dateien in Ordnung", l.name(), min(n, len(all)))
	}
}

// ---------- Prüfung beim Anschließen: Liste gegen Platte, Reste aufräumen ----------

// leftoverAge: so alte .laden/.part-Reste gehören zu keinem laufenden Kopiervorgang mehr.
var leftoverAge = time.Hour

// checkDisk läuft, wenn eine Platte (neu) angeschlossen wird:
//   - Reste abgebrochener Kopien (.laden, .part) entfernen; eine .alt-Datei (beim
//     Überschreiben gesichertes Original) zurückholen, wenn die Datei selbst fehlt.
//   - Jeden Eintrag der Sicherungsliste gegen die Platte prüfen: Fehlt die Datei, wird der
//     Eintrag aus der Liste genommen („die Datei schlägt das Ledger“) – der Abgleich holt sie
//     dann von der anderen Platte. Fehlt auffällig viel (falscher Ordner, Lesefehler), wird
//     nichts verändert, nur gewarnt.
func (r *Receiver) checkDisk(l *archLine) {
	if !l.isOK() || l.readonly || !l.still() {
		return
	}
	r.setBusy(l.name() + ": Sicherungsliste wird mit der Platte verglichen …")
	defer r.setBusy("")
	have := map[string]bool{}
	now := time.Now()
	removed, restored := 0, 0
	_, defekt := archiveSiblings(l.path)
	for _, root := range []string{l.path, defekt} {
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if p == metaDir(l.path) {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			switch {
			case ownLeftover(name):
				if fi, err := d.Info(); err == nil && now.Sub(fi.ModTime()) > leftoverAge {
					if os.Remove(p) == nil {
						removed++
					}
				}
				return nil
			case strings.HasSuffix(name, ".alt") && audioName(strings.TrimSuffix(name, ".alt")):
				base := strings.TrimSuffix(p, ".alt")
				if _, err := os.Stat(base); os.IsNotExist(err) {
					if os.Rename(p, base) == nil {
						restored++
						if rel, err := filepath.Rel(l.path, base); err == nil {
							have[strings.ToLower(rel)] = true
						}
					}
				} else {
					r.warnOnce("alt|"+p, fmt.Sprintf("%s: %s ist ein beim Überschreiben aufgehobenes Original – bitte prüfen und dann von Hand löschen", l.name(), p))
				}
				return nil
			case strings.HasSuffix(name, ".alt") && ownFileName(strings.TrimSuffix(name, ".alt")):
				r.warnOnce("alt|"+p, fmt.Sprintf("%s: %s ist ein beim Überschreiben aufgehobenes Original (Protokoll) – bitte prüfen und dann von Hand löschen", l.name(), p))
				return nil
			}
			if rel, err := filepath.Rel(l.path, p); err == nil {
				have[strings.ToLower(rel)] = true
			}
			return nil
		})
	}
	if removed > 0 {
		logf("%s: %d Reste abgebrochener Kopien entfernt", l.name(), removed)
	}
	if restored > 0 {
		r.event("info", fmt.Sprintf("%s: %d beim Überschreiben aufgehobene Originale zurückgeholt", l.name(), restored))
	}
	// Liste gegen Platte
	missing := map[string][]string{}
	total, nMissing := 0, 0
	for _, k := range diskLedgerKeys(l.path) {
		for f, e := range l.own(k) {
			if e.rel == "" {
				continue
			}
			total++
			if !have[strings.ToLower(filepath.Clean(e.rel))] {
				missing[k] = append(missing[k], f)
				nMissing++
			}
		}
	}
	if nMissing == 0 {
		markDiskCheck(l)
		return
	}
	if nMissing > 100 && nMissing*2 > total {
		r.event("fehler", fmt.Sprintf("%s: %d von %d Dateien der Sicherungsliste fehlen auf der Platte – falscher Ordner oder Lesefehler? Nichts verändert, bitte die Platte prüfen.", l.name(), nMissing, total))
		return
	}
	dropped, incomplete := 0, false
	for k, files := range missing {
		if !l.still() { // Platte weg (abgezogen, Netzaussetzer): nichts kürzen
			return
		}
		l.mu.Lock()
		m := loadDiskLedger(l.path, k)
		cut := 0
		if len(m) == 0 {
			incomplete = true // leer gelesen (Lesefehler)? dann nichts zurückschreiben
		} else {
			for _, f := range files {
				if e, ok := m[f]; ok && e.rel != "" {
					if _, err := os.Lstat(l.abs(e.rel)); os.IsNotExist(err) { // noch einmal einzeln
						delete(m, f)
						cut++
					}
				}
			}
		}
		var err error
		if cut > 0 {
			if stillDisk(l.path, l.serial) && metaUnchanged(l) { // ohne l.mu erneut zu nehmen
				if err = writeDiskLedger(l.path, k, m); err == nil {
					dropped += cut
					logf("%s: %d fehlende Dateien aus der Liste %s genommen", l.name(), cut, k)
				} else {
					incomplete = true
				}
			} else {
				incomplete = true
			}
		}
		if l.ledgers != nil {
			delete(l.ledgers, safeName(k))
		}
		l.occ = nil
		l.mu.Unlock()
		if err != nil {
			logf("%s: Liste %s nicht schreibbar: %v", l.name(), k, err)
		}
	}
	if dropped > 0 {
		r.event("fehler", fmt.Sprintf("%s: %d Dateien standen in der Sicherungsliste, fehlen aber auf der Platte – aus der Liste genommen. Der Abgleich holt sie von der anderen Platte, sobald beide stecken.", l.name(), dropped))
	}
	if !incomplete { // sonst beim nächsten Anschließen noch einmal
		markDiskCheck(l)
	}
}

// metaUnchanged: Kennungsdatei der Platte ist noch dieselbe (ohne l.mu).
func metaUnchanged(l *archLine) bool {
	m, err := readDiskMeta(l.path)
	return err == nil && l.meta != nil && m.PlattenID == l.meta.PlattenID && m.Linie == l.n
}

// audioName: Archivdatei, die der Empfänger selbst kopiert (Audio, defektes Original).
func audioName(n string) bool {
	n = strings.ToLower(n)
	return strings.HasSuffix(n, ".flac") || strings.HasSuffix(n, ".wav")
}

// ownFileName: Dateiart, die der Empfänger aufs Archiv legt (Audio, Protokolle der Rekorder).
func ownFileName(n string) bool {
	if audioName(n) {
		return true
	}
	n = strings.ToLower(n)
	for _, ext := range []string{".txt", ".minidiags", ".csv", ".log", ".json"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

// ownLeftover: Rest einer eigenen abgebrochenen Kopie (x.flac.laden, x_Summary.txt.part …) –
// fremde .part-Dateien (z. B. Browser-Downloads) bleiben unangetastet.
func ownLeftover(n string) bool {
	for _, suf := range []string{".laden", ".part"} {
		if strings.HasSuffix(n, suf) && ownFileName(strings.TrimSuffix(n, suf)) {
			return true
		}
	}
	return false
}

// dueDiskCheck: die vollständige Prüfung höchstens einmal am Tag je Platte (dieser Rechner).
func dueDiskCheck(l *archLine) bool {
	if l.meta == nil {
		return false
	}
	fi, err := os.Stat(diskCheckMark(l.meta.PlattenID))
	return err != nil || time.Since(fi.ModTime()) > 20*time.Hour
}

func diskCheckMark(pid string) string {
	return filepath.Join(appDir, "gesichert", ".geprueft_"+safeName(pid))
}

func markDiskCheck(l *archLine) {
	if l.meta == nil {
		return
	}
	os.MkdirAll(filepath.Dir(diskCheckMark(l.meta.PlattenID)), 0o755)
	os.WriteFile(diskCheckMark(l.meta.PlattenID), []byte(time.Now().Format(time.RFC3339)), 0o644)
}

// diagnoseSample: was genau mit einer Datei nicht stimmt, die bei der Stichprobe durchfiel.
func diagnoseSample(p, want string) string {
	st, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return "fehlt auf der Platte (verschoben oder umbenannt?) – wird bei der nächsten vollständigen Prüfung (beim Anschließen, höchstens einmal täglich) aus der Liste genommen und dann von der anderen Platte geholt, sofern sie dort liegt"
		}
		return "nicht lesbar (" + err.Error() + ") – bitte die Platte prüfen"
	}
	if st.Size() == 0 {
		return "ist leer (0 Byte) – beschädigt, bitte die Platte prüfen"
	}
	short := func(h string) string {
		if len(h) > 12 {
			return h[:12]
		}
		return h
	}
	_, got, err := hashFile(p)
	if err != nil {
		return "nicht lesbar (" + err.Error() + ") – bitte die Platte prüfen"
	}
	head, isFlac := "", false
	if f, err := os.Open(p); err == nil {
		hdr := make([]byte, 42)
		if _, err := io.ReadFull(f, hdr); err == nil && string(hdr[:4]) == "fLaC" && hdr[4]&0x7f == 0 {
			isFlac = true
			si := hdr[8:]
			n := (uint64(si[13]&0x0f) << 32) | uint64(binary.BigEndian.Uint32(si[14:18]))
			head = fmt.Sprintf(", Kopf: Block %d/%d, %d Samples", binary.BigEndian.Uint16(si[0:2]), binary.BigEndian.Uint16(si[2:4]), n)
		} else {
			head = ", Kopf: keine FLAC-Kennung"
		}
		f.Close()
	}
	sums := fmt.Sprintf("Prüfsumme Platte %s…, erwartet %s…", short(got), short(want))
	if !isFlac { // z. B. defektes WAV-Original: Ton hier nicht prüfbar
		return fmt.Sprintf("vorhanden (%s), aber Inhalt weicht von der Prüfsumme ab (keine FLAC-Datei, Ton nicht prüfbar); %s – bitte die Platte prüfen", human(st.Size()), sums)
	}
	if err := VerifyFlac(p, nil); err != nil {
		return fmt.Sprintf("vorhanden (%s), aber Ton beschädigt (%v); %s%s – bitte die Platte prüfen", human(st.Size()), err, sums, head)
	}
	return fmt.Sprintf("vorhanden (%s), Ton vollständig und unbeschädigt, aber die Datei entspricht nicht der eingetragenen Fassung (Kopf/Metadaten geändert oder andere Fassung; %s%s)", human(st.Size()), sums, head)
}
