package main

// Empfänger: holt die Übertragungen aus dem Cloud-Speicher.
//
// Ab Release 2 „gleichwertige Platten“ ohne Zwischenspeicher: Jede Audiodatei wird direkt
// auf eine angeschlossene Platte geladen (<Zielpfad>.laden), gegen die Prüfsumme des Helfers
// geprüft, umbenannt, gegengelesen, ins Ledger der Platte eingetragen – und erst dann in der
// Cloud gelöscht. Stecken beide Platten, lädt eine; die andere bekommt die Datei per Abgleich.
// Ein Abbruch hinterlässt höchstens eine .laden-Datei, die Cloud-Datei bleibt.
//
// Protokolle (state/status/manifest/Bericht), Logs und defekte Originale kommen in einen
// Arbeitsordner im Windows-Temp (nur Zwischenablage, nichts Wichtiges). Protokolle und Logs
// bleiben in der Cloud; defekte Originale werden wie Audio nach dem Sichern gelöscht.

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
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type cloudSession struct {
	rel        string           // Pfad in der Cloud (z. B. „S10/S10_Spiekeroog_…“)
	key        string           // Ordnername der Übertragung
	local      string           // Arbeitsordner im Temp (Protokolle, Logs, defekte Originale)
	remote     map[string]int64 // Dateien unter audio/ (rel → Größe)
	defekt     map[string]int64 // Dateien unter defekt/
	hasReceipt bool             // quittung.json liegt schon in der Cloud
}

// tempRoot: Arbeitsordner im Temp des Rechners.
var tempRoot = func() string { return filepath.Join(os.TempDir(), "CoBiS-Empfaenger") }

// oldCacheRoot: Zwischenspeicher bis 0.9.8 (neben Platte 1) – wird nicht mehr benutzt.
func oldCacheRoot(cfg RecvConfig) string {
	if strings.TrimSpace(cfg.Disk1) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Clean(cfg.Disk1)), "_CoBiS_Zwischenspeicher")
}

// findCloudSessions: Ordner mit state.jsonl auf Ebene 1 oder 2 (Ebene 1 = Unterkonto/Station).
func findCloudSessions(ctx context.Context, rm Remote) ([]string, error) {
	top, err := rm.List(ctx, "")
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, err
	}
	var out []string
	has := func(es []RemoteEntry, n string) bool {
		for _, e := range es {
			if !e.Dir && e.Name == n {
				return true
			}
		}
		return false
	}
	for _, d := range top {
		if !d.Dir || strings.HasPrefix(d.Name, ".") {
			continue
		}
		es, err := rm.List(ctx, d.Name)
		if err != nil {
			if errors.Is(err, errNotFound) {
				continue
			}
			return nil, err // Stationsordner unlesbar: lieber diese Runde auslassen als Übertragungen „verschwinden“ lassen
		}
		if has(es, "state.jsonl") {
			out = append(out, d.Name)
			continue
		}
		for _, s := range es {
			if !s.Dir || strings.HasPrefix(s.Name, ".") {
				continue
			}
			ss, err := rm.List(ctx, path.Join(d.Name, s.Name))
			if err != nil && !errors.Is(err, errNotFound) {
				return nil, err
			}
			if err == nil && has(ss, "state.jsonl") {
				out = append(out, path.Join(d.Name, s.Name))
			}
		}
	}
	return out, nil
}

// listTree: alle Dateien unterhalb rel (bis depth Ebenen), Schlüssel relativ zu rel.
func listTree(ctx context.Context, rm Remote, rel string, depth int) map[string]RemoteEntry {
	out, _ := listTreeErr(ctx, rm, rel, depth)
	return out
}

// listTreeErr: wie listTree, meldet aber Lesefehler (außer „nicht vorhanden“) – dann ist die
// Liste unvollständig und darf nicht als Stand der Cloud gelten (ab 0.9.23).
func listTreeErr(ctx context.Context, rm Remote, rel string, depth int) (map[string]RemoteEntry, error) {
	out := map[string]RemoteEntry{}
	var firstErr error
	var walk func(sub string, d int)
	walk = func(sub string, d int) {
		es, err := rm.List(ctx, path.Join(rel, sub))
		if err != nil {
			if !errors.Is(err, errNotFound) && firstErr == nil {
				firstErr = err
			}
			return
		}
		for _, e := range es {
			p := path.Join(sub, e.Name)
			if e.Dir {
				if d > 0 {
					walk(p, d-1)
				}
			} else if !strings.HasSuffix(e.Name, ".part") {
				out[p] = e
			}
		}
	}
	walk("", depth)
	return out, firstErr
}

// cloudDownload: kleine Datei in den Arbeitsordner laden.
func cloudDownload(ctx context.Context, rm Remote, rel, dst string) error {
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := dst + ".laden"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	err = rm.Get(ctx, rel, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	os.Remove(dst)
	return os.Rename(tmp, dst)
}

var smallFiles = []string{"state.jsonl", "status.json", "manifest.json", "bericht.json", "Bericht.txt"}

// fetchSessions: Übertragungen in der Cloud finden, Protokolle/Logs/defekte Originale in
// den Arbeitsordner holen (nur wenn neu oder geändert).
func (r *Receiver) fetchSessions(ctx context.Context, rm Remote) ([]*cloudSession, error) {
	rels, err := findCloudSessions(ctx, rm)
	if err != nil {
		return nil, err
	}
	noteKarteRels(rels)
	now := time.Now()
	var out []*cloudSession
	for _, rel := range rels {
		key := path.Base(rel)
		cs := &cloudSession{rel: rel, key: key, local: filepath.Join(tempRoot(), safeName(key)), remote: map[string]int64{}, defekt: map[string]int64{}}
		tree, err := listTreeErr(ctx, rm, rel, 4)
		if err != nil { // unvollständige Liste: Zahlen, Quittung und Aufräumen dieser Runde wären falsch
			return nil, err
		}
		for _, n := range smallFiles {
			e, ok := tree[n]
			if !ok {
				continue
			}
			lp := filepath.Join(cs.local, n)
			if fi, err := os.Stat(lp); err == nil && fi.Size() == e.Size {
				// Zeit der Cloud-Datei vergleichen (lokale Kopie trägt sie, ab 0.9.23) – nicht die
				// lokale Uhr: geht sie vor, würde eine neue status.json gleicher Größe verpasst
				if e.MTime.IsZero() || fi.ModTime().Truncate(time.Second).Equal(e.MTime.Truncate(time.Second)) {
					continue
				}
			}
			if err := cloudDownload(ctx, rm, path.Join(rel, n), lp); err != nil {
				r.event("fehler", key+": "+n+" nicht ladbar – "+err.Error())
			} else if !e.MTime.IsZero() {
				os.Chtimes(lp, e.MTime, e.MTime)
			}
		}
		_, cs.hasReceipt = tree["quittung.json"]
		noteStatus(readStatus(cs.local), key, now) // Tempo für die Cloud-Karte
		for p, e := range tree {
			switch {
			case strings.HasPrefix(p, "audio/"):
				cs.remote[strings.TrimPrefix(p, "audio/")] = e.Size
			case strings.HasPrefix(p, "logs/"), strings.HasPrefix(p, "defekt/"):
				if strings.HasPrefix(p, "defekt/") {
					cs.defekt[strings.TrimPrefix(p, "defekt/")] = e.Size
				}
				lp := filepath.Join(cs.local, filepath.FromSlash(p))
				if fi, err := os.Stat(lp); err == nil && fi.Size() == e.Size {
					continue
				}
				if err := cloudDownload(ctx, rm, path.Join(rel, p), lp); err != nil {
					logf("%s: %s nicht ladbar – %v", key, p, err)
				}
			}
		}
		out = append(out, cs)
	}
	return out, nil
}

// sessionInfo: Station, Kürzel und letzte Aufnahme einer Übertragung (für die Zielpfade).
type sessionInfo struct {
	key, station, short string
	lastRec             time.Time
}

func readSessionInfo(dir, key string) sessionInfo {
	st := readStatus(dir)
	si := sessionInfo{key: key, station: st.Station}
	if si.station == "" {
		si.station = strings.SplitN(key, "_", 2)[0]
	}
	si.short = stationShort(si.station)
	if t, err := time.Parse("02.01.2006 15:04", st.LastFile); err == nil {
		si.lastRec = t
	}
	return si
}

// audioDest: Zielpfad einer Audiodatei: <main>/JJJJ/JJJJ_KÜR/Quartal/Name (Datum aus dem
// Dateinamen, sonst letzte Aufnahme der Übertragung).
func (si sessionInfo) audioDest(main, flacRel string) string {
	name := filepath.Base(filepath.FromSlash(flacRel))
	t, _, ok := fileTime(name)
	if !ok {
		t = si.lastRec
	}
	if t.IsZero() {
		t = time.Now()
	}
	return filepath.Join(main, stationYearDir(t.Year(), si.short), quarterDir(t.Month()), name)
}

// conflictID: Platte 1 ohne Zusatz (wie bisher), Platte 2 mit „|platte2“.
func conflictID(base string, n int) string {
	if n == 2 {
		return base + "|platte2"
	}
	return base
}

// downloadAudio lädt noch auf keiner angeschlossenen Platte liegende Audiodateien direkt
// auf eine Platte (bevorzugt Platte 1). budget: höchstens so viele Bytes. Liefert, ob noch
// etwas übrig ist.
func (r *Receiver) downloadAudio(ctx context.Context, rm Remote, cs *cloudSession, lines [2]*archLine, budget int64) (more bool) {
	si := readSessionInfo(cs.local, cs.key)
	state := loadStateCached(filepath.Join(cs.local, "state.jsonl"))
	names := make([]string, 0, len(state))
	for k := range state {
		names = append(names, k)
	}
	sort.Strings(names)
	var todo []FileEntry
	for _, k := range names {
		e := state[k]
		if e.Flac == "" || e.SHA256 == "" || e.Status == "unbrauchbar" || e.Status == "fehler" {
			continue
		}
		if sz, ok := cs.remote[e.Flac]; !ok || sz != e.Bytes {
			continue // noch nicht (vollständig) hochgeladen
		}
		if securedOnDisk(lines, cs.key, e.Flac, e.SHA256, e.Bytes, time.Time{}) != nil {
			continue // liegt schon auf einer angeschlossenen Platte (Löschen folgt)
		}
		if skipBadDownload(cs.key, e.Flac) {
			continue
		}
		// offene, unveränderte Konflikte nicht aufs Budget anrechnen und nicht neu prüfen
		base := conflictBase(cs.key, e.Flac, e.SHA256)
		if r.stillConflict(conflictID(base, 1)) || r.stillConflict(conflictID(base, 2)) {
			continue
		}
		if budget <= 0 {
			more = true
			break
		}
		budget -= e.Bytes
		todo = append(todo, e)
	}
	if len(todo) == 0 {
		return more
	}
	for _, l := range lines { // Belegungsindex vor dem Start der Goroutinen aufbauen
		if l.usable() {
			l.occupant(".")
		}
	}
	r.setBusy("Lade " + cs.key + " aus der Cloud (" + strconv.Itoa(len(todo)) + " Dateien)")
	defer r.setBusy("")
	ch := make(chan FileEntry)
	var wg sync.WaitGroup
	var stop sync.Once
	var okCount atomic.Int64
	done := make(chan struct{})
	for w := 0; w < 2; w++ { // Hetzner: max. 10 Verbindungen je Box
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range ch {
				target := lines[0]
				if !target.usable() {
					target = lines[1]
				}
				if !target.usable() {
					stop.Do(func() { close(done) })
					continue
				}
				err := r.fetchAudio(ctx, rm, cs, si, e, target)
				if err == nil {
					okCount.Add(1)
				}
				if err == nil && securedOnDisk(lines, cs.key, e.Flac, e.SHA256, e.Bytes, time.Time{}) != nil {
					badMu.Lock()
					delete(badDown, cs.key+"|"+e.Flac) // gesichert (auch ohne Laden): nicht mehr zählen
					badMu.Unlock()
				}
				if err != nil {
					logf("Download %s: %v", e.Flac, err)
					if errors.Is(err, errFileBad) && target.isOK() {
						// Platte inzwischen weg oder nicht mehr ansprechbar: Plattenfehler, kein
						// Dateifehler – nicht als „Prüfsummenfehler“ zählen (ab 0.9.26)
						if !target.still() {
							r.lost(target)
						} else {
							r.noteBadDownload(cs.key, e.Flac, err)
						}
					}
				}
			}
		}()
	}
feed:
	for _, e := range todo {
		select {
		case ch <- e:
		case <-done: // keine Platte mehr beschreibbar – nicht im 2-s-Takt weiterversuchen
			more = false
			break feed
		case <-ctx.Done():
			more = true
			break feed
		}
	}
	close(ch)
	wg.Wait()
	// Nur gleich weitermachen, wenn diese Runde etwas gesichert hat – sonst bei dauerhaft
	// scheiternden Downloads (5xx, Verbindungslimit) kein Vollumlauf im 2-s-Takt (ab 0.9.26)
	if more && okCount.Load() == 0 && ctx.Err() == nil {
		more = false
	}
	return more
}

var (
	errNoSpace = errors.New("kein Platz")
	// errFileBad: Fehler, der an dieser Datei liegt (Prüfsumme, Pfad, Schreiben) – zählt für
	// „wiederholt nicht sicherbar“. Netz- und Plattenausfälle zählen nicht.
	errFileBad = errors.New("Datei")
)

// conflictBase: Kennung eines Konflikts – mit der Prüfsumme der neuen Datei, damit eine
// Entscheidung nur für genau diesen Inhalt gilt (nicht für eine spätere andere Fassung).
func conflictBase(key, flac, sha string) string {
	return key + "|" + flac + "|" + shortSHA(sha)
}

// busyTargets: Zieldateien, die gerade geladen werden (zwei Goroutinen nie auf dasselbe Ziel).
var busyTargets sync.Map

// fetchAudio: eine Audiodatei direkt auf die Platte laden und eintragen.
func (r *Receiver) fetchAudio(ctx context.Context, rm Remote, cs *cloudSession, si sessionInfo, e FileEntry, l *archLine) error {
	dst := si.audioDest(l.path, e.Flac)
	c := Conflict{ID: conflictID(conflictBase(cs.key, e.Flac, e.SHA256), l.n), Station: si.station, Session: cs.key, File: filepath.Base(e.Flac)}
	dst, done, err := r.resolveTarget(l, cs.key, e.Flac, e.SHA256, dst, e.Bytes, c, true)
	if done || err != nil {
		return err
	}
	if _, busy := busyTargets.LoadOrStore(strings.ToLower(dst), true); busy {
		return nil // gleiches Ziel wird gerade von der anderen Goroutine geladen → nächster Durchlauf
	}
	defer busyTargets.Delete(strings.ToLower(dst))
	if !r.checkFree(l, e.Bytes) {
		return errNoSpace
	}
	if !l.still() {
		r.lost(l)
		return errors.New(l.name() + " nicht mehr da")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("%w: %v", errFileBad, err)
	}
	tmp := dst + ".laden"
	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("%w: %v", errFileBad, err)
	}
	h := sha256.New()
	err = rm.Get(ctx, path.Join(cs.rel, "audio", e.Flac), io.MultiWriter(f, h, countWriter{dlMeter}))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		os.Remove(tmp)
		return fmt.Errorf("%w: Prüfsumme nach dem Laden falsch", errFileBad)
	}
	if !l.still() {
		os.Remove(tmp)
		r.lost(l)
		return errors.New(l.name() + " nicht mehr da")
	}
	if err := installVerified(tmp, dst, e.SHA256); err != nil {
		return fmt.Errorf("%w: %s: %v", errFileBad, l.name(), err)
	}
	rel, err := l.relOf(dst)
	if err != nil {
		return fmt.Errorf("%w: %v", errFileBad, err)
	}
	if err := l.record(cs.key, e.Flac, e.SHA256, rel); err != nil {
		return err
	}
	badMu.Lock()
	delete(badDown, cs.key+"|"+e.Flac) // geklappt: nicht mehr als „scheitert wiederholt“ zählen
	badMu.Unlock()
	return nil
}

// ---------- Konflikte: bekannte merken (nicht jedes Mal neu prüfen) ----------

type knownConflict struct {
	c     Conflict
	size  int64
	mtime time.Time
}

var (
	confMu    sync.Mutex
	confCache = map[string]knownConflict{} // Konflikt-ID → Ziel unverändert seit der Meldung?
)

// stillConflict: Konflikt ist bekannt, unentschieden und das Ziel unverändert → ohne
// erneutes Prüfen wieder melden.
func (r *Receiver) stillConflict(id string) bool {
	if getDecision(id) != "" {
		return false
	}
	confMu.Lock()
	k, ok := confCache[id]
	confMu.Unlock()
	if !ok {
		return false
	}
	fi, err := os.Stat(k.c.Target)
	if err != nil || fi.Size() != k.size || !fi.ModTime().Equal(k.mtime) {
		return false
	}
	r.addConflict(k.c)
	return true
}

// ---------- wiederholt scheiternde Dateien (falsche Prüfsumme, Pfad zu lang …) ----------

type badDownload struct {
	n     int
	until time.Time
}

var (
	badMu   sync.Mutex
	badDown = map[string]*badDownload{}
)

func (r *Receiver) noteBadDownload(key, flac string, cause error) {
	badMu.Lock()
	b := badDown[key+"|"+flac]
	if b == nil {
		b = &badDownload{}
		badDown[key+"|"+flac] = b
	}
	b.n++
	n := b.n
	if n >= 3 {
		b.until = time.Now().Add(time.Hour)
	}
	badMu.Unlock()
	if n == 3 {
		r.event("fehler", fmt.Sprintf("%s: %s lässt sich wiederholt nicht sichern (%v) – neuer Versuch stündlich. Bitte prüfen.", key, filepath.Base(flac), cause))
	}
}

// badCountFor: Dateien einer Übertragung, die wiederholt nicht gesichert werden konnten
// (je Datei einmal gezählt).
func badCountFor(key string) int {
	badMu.Lock()
	defer badMu.Unlock()
	n := 0
	for k, b := range badDown {
		if strings.HasPrefix(k, key+"|") && b.n >= 3 {
			n++
		}
	}
	return n
}

func skipBadDownload(key, flac string) bool {
	badMu.Lock()
	defer badMu.Unlock()
	b := badDown[key+"|"+flac]
	return b != nil && time.Now().Before(b.until)
}

// resolveTarget prüft das Ziel auf der Platte: liegt dort schon dieselbe Datei, wird sie nur
// eingetragen (die Datei selbst schlägt das Ledger); gleicher Name mit anderem Inhalt →
// Entscheidung (beide behalten / überschreiben / verwerfen) oder Rückfrage.
// „Überschreiben“ gilt nie für eine Datei, die laut Ledger dieser Platte schon gesichert ist
// (andere Übertragung, gleicher Name) und nie im Abgleich – dann wie „beide behalten“.
// done=true: nichts mehr zu laden/kopieren.
func (r *Receiver) resolveTarget(l *archLine, key, flac, sha, dst string, newSize int64, c Conflict, mayOverwrite bool) (string, bool, error) {
	fi, err := os.Stat(dst)
	if err != nil {
		return dst, false, nil
	}
	if r.stillConflict(c.ID) {
		return "", true, nil
	}
	if sumMatches(dst, sha) {
		rel, err := l.relOf(dst)
		if err != nil {
			return "", true, err
		}
		return dst, true, l.record(key, flac, sha, rel)
	}
	dec := getDecision(c.ID)
	if dec == "overwrite" {
		rel, _ := l.relOf(dst)
		if _, taken := l.occupant(rel); taken || !mayOverwrite {
			dec = "keep2" // gesicherte Datei nie überschreiben
		}
	}
	switch dec {
	case "discard":
		return "", true, l.record(key, flac, sha, "")
	case "overwrite":
		return dst, false, nil
	case "keep2":
		alt := altName(dst, sha)
		if sumMatches(alt, sha) {
			rel, err := l.relOf(alt)
			if err != nil {
				return "", true, err
			}
			return alt, true, l.record(key, flac, sha, rel)
		}
		return alt, false, nil
	}
	c.Target, c.OldSize, c.NewSize = dst, fi.Size(), newSize
	c.OldTime = fi.ModTime().Format("02.01.2006 15:04")
	c.Seen = time.Now().Format("02.01. 15:04")
	r.addConflict(c)
	confMu.Lock()
	confCache[c.ID] = knownConflict{c: c, size: fi.Size(), mtime: fi.ModTime()}
	confMu.Unlock()
	return "", true, nil
}

// placeSmall: Log/defektes Original aus dem Arbeitsordner auf eine Platte (mit Konfliktregel).
// Liefert den Archivpfad (leer = verworfen); ok=false bei Konflikt oder Fehler.
func (r *Receiver) placeSmall(l *archLine, src, dst, sha string, c Conflict) (string, bool) {
	if !l.still() {
		r.lost(l)
		return "", false
	}
	if getDecision(c.ID) == "overwrite" {
		if rel, err := l.relOf(dst); err == nil {
			if _, taken := l.occupant(rel); taken { // gesicherte Datei nie überschreiben
				dst = altName(dst, sha)
				c.ID += "|neben"
			}
		}
	}
	res, final, err := r.place(src, dst, sha, c)
	switch res {
	case placedOK:
		if final == "" {
			return "", true
		}
		rel, err := l.relOf(final)
		return rel, err == nil
	case placedError:
		logf("%s: %v", filepath.Base(src), err)
	}
	return "", false
}

// cleanupCloud: alles, was auf einer angeschlossenen Platte geprüft liegt (Ledger der Platte
// + Datei mit richtiger Größe), in der Cloud löschen. Nie aufgrund eines Spiegels.
func (r *Receiver) cleanupCloud(ctx context.Context, rm Remote, sessions []*cloudSession, lines [2]*archLine, before time.Time) {
	if !lockStillMine(ctx, rm) { // ein anderer Rechner hat übernommen (oder Sperre unklar)
		logf("Cloud nicht aufgeräumt: Sperre gehört nicht (mehr) diesem Rechner")
		return
	}
	for _, cs := range sessions {
		state := loadStateCached(filepath.Join(cs.local, "state.jsonl"))
		deleted := 0
		for _, e := range state {
			if e.Flac == "" || e.SHA256 == "" {
				continue
			}
			sz, inCloud := cs.remote[e.Flac]
			if !inCloud || sz != e.Bytes {
				continue
			}
			l := securedOnDisk(lines, cs.key, e.Flac, e.SHA256, e.Bytes, before)
			if l == nil {
				continue
			}
			if !l.still() {
				r.lost(l)
				continue
			}
			if rm.Delete(ctx, path.Join(cs.rel, "audio", e.Flac)) == nil {
				delete(cs.remote, e.Flac)
				deleted++
			}
		}
		for name, size := range cs.defekt {
			l := securedOnDisk(lines, cs.key, defektKey(name), "", size, before)
			if l == nil {
				continue
			}
			if !l.still() {
				r.lost(l)
				continue
			}
			if rm.Delete(ctx, path.Join(cs.rel, "defekt", name)) == nil {
				delete(cs.defekt, name)
				os.Remove(filepath.Join(cs.local, "defekt", filepath.FromSlash(name)))
				deleted++
			}
		}
		if deleted > 0 {
			logf("%s: %d gesicherte Dateien in der Cloud gelöscht", cs.key, deleted)
		}
	}
}

// securedOnDisk: angeschlossene Platte, auf der die Datei laut ihrem eigenen Ledger liegt und
// mit der erwarteten Größe vorhanden ist (bzw. bewusst verworfen wurde). sha leer: beliebig
// (defekte Originale haben keine Prüfsumme des Helfers). before (nicht null): nur Einträge,
// die vor diesem Zeitpunkt geschrieben wurden – gelöscht wird erst im Durchlauf nach dem
// Sichern (Schreibpuffer der Platte, Umbenennen auf exFAT).
func securedOnDisk(lines [2]*archLine, key, name, sha string, size int64, before time.Time) *archLine {
	for _, l := range lines {
		if !l.isOK() {
			continue
		}
		e, ok := l.entry(key, name)
		if sha != "" && (!ok || e.sha != sha) {
			e, ok = l.entry(key, name+"#"+shortSHA(sha)) // als ältere Fassung abgelegt
			ok = ok && e.sha == sha
		}
		if !ok {
			continue
		}
		if !before.IsZero() {
			// erst im Durchlauf nach dem Sichern; ohne lesbare Zeit (alte Einträge) oder mit
			// einer Zeit weit in der Zukunft (vorgehende Uhr eines anderen Rechners) gilt er als alt
			if t, err := time.Parse(time.RFC3339, e.zeit); err == nil && !t.Before(before) && !t.After(timeNow().Add(10*time.Minute)) {
				continue
			}
		}
		if e.rel == "" { // bewusst verworfen (Entscheidung „neue verwerfen“)
			return l
		}
		if existsSize(l.abs(e.rel), size) {
			return l
		}
	}
	return nil
}

func defektKey(name string) string { return "defekt/" + name }

// readCloudReceipt: vorhandene Quittung lesen (für die zweite Quittung „beide Platten“).
func readCloudReceipt(ctx context.Context, rm Remote, cs *cloudSession) Receipt {
	var b bytes.Buffer
	var q Receipt
	if rm.Get(ctx, path.Join(cs.rel, "quittung.json"), &b) == nil {
		json.Unmarshal(b.Bytes(), &q)
	}
	return q
}

// sendReceipt: Quittung für den Helfer direkt in die Cloud.
func sendReceipt(ctx context.Context, rm Remote, cs *cloudSession, q Receipt) error {
	b, _ := json.MarshalIndent(q, "", "  ")
	if err := rm.PutBytes(ctx, path.Join(cs.rel, "quittung.json"), b); err != nil {
		return err
	}
	cs.hasReceipt = true
	return nil
}

type stateCacheEntry struct {
	size  int64
	mtime time.Time
	state map[string]FileEntry
}

var (
	stateCacheMu sync.Mutex
	stateCache   = map[string]stateCacheEntry{}
)

// loadStateCached: state.jsonl einer Übertragung, zwischengespeichert nach Größe und
// Änderungszeit (wird je Durchlauf mehrfach gebraucht). Nur lesen – nicht verändern.
func loadStateCached(p string) map[string]FileEntry {
	fi, err := os.Stat(p)
	if err != nil {
		return map[string]FileEntry{}
	}
	stateCacheMu.Lock()
	c, ok := stateCache[p]
	stateCacheMu.Unlock()
	if ok && c.size == fi.Size() && c.mtime.Equal(fi.ModTime()) {
		return c.state
	}
	st := loadState(p)
	stateCacheMu.Lock()
	stateCache[p] = stateCacheEntry{size: fi.Size(), mtime: fi.ModTime(), state: st}
	stateCacheMu.Unlock()
	return st
}
