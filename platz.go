package main

// Platz auf der Festplatte des Helfers: Der Sender löscht dort selbst alte FLAC-Dateien,
// sobald sie hochgeladen UND beim Empfänger gesichert sind – aber nur, wenn Platz gebraucht
// wird. So muss der Helfer nie selbst Daten von der Festplatte löschen. Die Originale auf der
// SD-Karte bleiben, bis der Sender „doppelt gesichert“ meldet.
//
// „Beim Empfänger gesichert“ heißt:
//   - Quittung „beide Platten“ für genau diese Übertragung (Fingerabdruck), oder
//   - die hochgeladene Datei fehlt im Cloud-Ordner der Übertragung. Der Empfänger löscht dort
//     nur, was mit passender Prüfsumme auf einer seiner Platten liegt. Damit ein von Hand
//     gelöschter und vom Sender neu angelegter Ordner nicht als „alles gesichert“ gilt, muss
//     die Kennung der Übertragung (kennung.txt, einmal hochgeladen) dort noch liegen, und die
//     Liste der Cloud muss vollständig lesbar sein.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// spaceBuffer: so viel bleibt auf der Festplatte immer frei (Umwandlung von 4 Dateien
// gleichzeitig, Protokolle, Dateisystem).
var spaceBuffer uint64 = 5 << 30

var freeSpaceFn = freeSpace // in Tests ersetzbar

const kennungFile = "kennung.txt"

func freedPath(sessionDir string) string { return filepath.Join(sessionDir, "freigegeben.txt") }

// ensureKennung: zufällige Kennung der Übertragung anlegen (einmal).
func ensureKennung(sessionDir string) error {
	p := filepath.Join(sessionDir, kennungFile)
	if b, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(b)) > 0 {
		return nil
	}
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(hex.EncodeToString(r[:])+"\n"), 0o644)
}

// loadFreed: lokal gelöschte (gesicherte) Dateien, Schlüssel wie in hochgeladen.txt („audio/…“).
func loadFreed(sessionDir string) map[string]bool {
	m := map[string]bool{}
	if b, err := os.ReadFile(freedPath(sessionDir)); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				m[l] = true
			}
		}
	}
	return m
}

var roomMu sync.Mutex // nur ein Aufräumen gleichzeitig

var errUnsure = errors.New("cloud state uncertain") // nur intern, wird nicht angezeigt

// listAudio: alle Dateien unter <name>/audio (rekursiv), Schlüssel relativ zu audio/ (mit /),
// „.part“ abgeschnitten. Jeder Lesefehler → Fehler (dann wird nichts gelöscht).
func listAudio(ctx context.Context, rm Remote, name string) (map[string]bool, error) {
	out := map[string]bool{}
	var walk func(sub string, depth int) error
	walk = func(sub string, depth int) error {
		es, err := rm.List(ctx, path.Join(name, "audio", sub))
		if err != nil {
			return err // auch „nicht gefunden“: der Ordner gehört zur Übertragung
		}
		for _, e := range es {
			p := path.Join(sub, e.Name)
			if e.Dir {
				if depth <= 0 {
					return errUnsure
				}
				if err := walk(p, depth-1); err != nil {
					return err
				}
				continue
			}
			out[strings.TrimSuffix(p, ".part")] = true
		}
		return nil
	}
	return out, walk("", 6)
}

// uploadOrder: Position jeder Zeile in hochgeladen.txt (erste Nennung).
func uploadOrder(sessionDir string) map[string]int {
	m := map[string]int{}
	if b, err := os.ReadFile(uploadedPath(sessionDir)); err == nil {
		for i, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				if _, ok := m[l]; !ok {
					m[l] = i
				}
			}
		}
	}
	return m
}

// securedRemote: Dateinamen (wie e.Flac), die beim Empfänger gesichert sind. err ≠ nil: nicht
// sicher feststellbar (dann nichts löschen); netErr: Cloud nicht erreichbar (Runde abbrechen).
// covered: Kandidaten, die auf diesem Weg überhaupt frei werden können (Quittung: alle;
// Kennung: die nach ihr hochgeladenen).
func securedRemote(ctx context.Context, fp, sessionDir, name string, cand []string) (sec map[string]bool, covered int, err error, netErr bool) {
	rm, err := openRemote(accessFor(stationOfDir(name)))
	if err != nil {
		return nil, 0, err, true
	}
	sec = map[string]bool{}
	var b bytes.Buffer
	if rm.Get(ctx, path.Join(name, "quittung.json"), &b) == nil {
		var q Receipt
		if json.Unmarshal(b.Bytes(), &q) == nil && receiptBothValid(&q, fp, sessionDir) {
			for _, f := range cand {
				sec[f] = true
			}
			return sec, len(cand), nil, false
		}
	}
	// Kennung muss in der Cloud liegen und zur lokalen passen
	local, lerr := os.ReadFile(filepath.Join(sessionDir, kennungFile))
	b.Reset()
	gerr := rm.Get(ctx, path.Join(name, kennungFile), &b)
	if gerr != nil && !errors.Is(gerr, errNotFound) && !os.IsNotExist(gerr) {
		return nil, 0, gerr, true
	}
	if lerr != nil || gerr != nil || !bytes.Equal(bytes.TrimSpace(local), bytes.TrimSpace(b.Bytes())) || len(bytes.TrimSpace(local)) == 0 {
		return nil, 0, errUnsure, false
	}
	inCloud, err := listAudio(ctx, rm, name)
	if err != nil {
		return nil, 0, err, !errors.Is(err, errNotFound) && !errors.Is(err, errUnsure) && !os.IsNotExist(err)
	}
	// die Kennung bürgt nur für Dateien, die nach ihr hochgeladen wurden (eine mit älterer
	// Version begonnene Übertragung: ihr Cloud-Ordner könnte vorher entfernt worden sein)
	order := uploadOrder(sessionDir)
	kpos, ok := order[kennungFile]
	if !ok {
		return nil, 0, errUnsure, false
	}
	for _, f := range cand {
		if p, ok := order["audio/"+f]; ok && p > kpos {
			covered++
			if !inCloud[f] {
				sec[f] = true
			}
		}
	}
	return sec, covered, nil, false
}

// makeRoom: Ist auf targetDir weniger als want frei, werden gesicherte FLAC-Dateien gelöscht –
// älteste Übertragung zuerst, innerhalb einer Übertragung in Namensreihenfolge (= Zeit).
// Rückgabe: freigegebene Bytes und wie viele FLAC-Dateien später noch frei werden können
// (0: es kann auch später nichts frei werden → „zu wenig Speicherplatz“). Noch nicht
// hochgeladene Dateien zählen nur für die laufende Übertragung curDir (alte, abgebrochene
// lädt niemand hoch); vor der Kennung hochgeladene nur, wenn die Übertragung fertig ist (dann
// kann die Quittung „beide Platten“ kommen).
func makeRoom(ctx context.Context, targetDir string, want uint64, curDir string) (freed int64, pending int) {
	roomMu.Lock()
	defer roomMu.Unlock()
	free, ok := freeSpaceFn(targetDir)
	if !ok || free >= want {
		return 0, 1
	}
	cfgMu.Lock()
	m := loadSessions()
	cfgMu.Unlock()
	type entry struct {
		fp string
		s  Session
	}
	var list []entry
	for fp, s := range m {
		if s.Dir == "" || !sameDir(filepath.Dir(s.Dir), targetDir) {
			continue
		}
		if _, cloud := cloudName(s.TrDir); !cloud {
			continue // ohne Cloud-Übertragung ist die Festplatte die Sicherung – nie löschen
		}
		list = append(list, entry{fp, s})
	}
	sort.Slice(list, func(a, b int) bool { return list[a].s.Started.Before(list[b].s.Started) })
	enough := false
	for _, fps := range list {
		s := fps.s
		name, _ := cloudName(s.TrDir)
		up := loadUploaded(s.Dir)
		gone := loadFreed(s.Dir)
		var cand []string
		size := map[string]int64{}
		local := map[string]string{} // Flac → Datei auf der Platte
		notUp := 0
		for _, e := range loadState(filepath.Join(s.Dir, "state.jsonl")) {
			if e.Flac == "" {
				continue
			}
			p := filepath.Join(s.Dir, "audio", filepath.FromSlash(e.localRel()))
			if fi, err := os.Stat(p); err != nil || fi.Size() != e.Bytes {
				continue // nicht (mehr) da
			}
			if up["audio/"+e.Flac] {
				cand = append(cand, e.Flac)
				size[e.Flac] = e.Bytes
				local[e.Flac] = p
			} else {
				notUp++ // wird noch hochgeladen → kann später frei werden
			}
		}
		if curDir != "" && sameDir(s.Dir, curDir) {
			pending += notUp
		}
		if len(cand) == 0 {
			continue
		}
		if enough || ctx.Err() != nil {
			pending += len(cand) // nicht geprüft: vorsichtshalber als „kann frei werden“
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		sec, covered, err, netErr := securedRemote(lctx, fps.fp, s.Dir, name, cand)
		cancel()
		if err != nil {
			if netErr {
				enough = true // Cloud nicht erreichbar: diese Runde nichts weiter versuchen
				pending += len(cand)
			}
			// sonst (Kennung/Ordner fehlt): diese Dateien werden nie über die Cloud frei
			continue
		}
		// über die Kennung gedeckte können frei werden; die übrigen nur per Quittung, die erst
		// nach Abschluss der Übertragung kommt
		pending += covered
		if s.Complete {
			pending += len(cand) - covered
		}
		if len(sec) == 0 {
			continue
		}
		sort.Strings(cand)
		f, err := os.OpenFile(freedPath(s.Dir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			continue
		}
		for i, fl := range cand {
			if !sec[fl] {
				continue
			}
			// zuerst vermerken, dann löschen: ein Abbruch dazwischen hinterlässt höchstens
			// eine vermerkte, aber noch vorhandene Datei (wird beim nächsten Mal gelöscht)
			if !gone["audio/"+fl] {
				if _, err := f.WriteString("audio/" + fl + "\n"); err != nil {
					break
				}
				f.Sync()
				gone["audio/"+fl] = true
			}
			if os.Remove(local[fl]) == nil {
				freed += size[fl]
				pending--
			}
			if i%20 == 19 {
				if fr, ok := freeSpaceFn(targetDir); ok && fr >= want {
					enough = true
					break
				}
			}
		}
		f.Close()
		if fr, ok := freeSpaceFn(targetDir); ok && fr >= want {
			enough = true
		}
	}
	if freed > 0 {
		logf("Platz geschaffen: %s gesicherte FLAC-Dateien auf %s gelöscht", human(freed), targetDir)
	}
	return freed, pending
}

func sameDir(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if os.PathSeparator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

var errNoRoom = errors.New("no room")

// waitForRoom: vor jeder neuen Datei. Bei knappem Platz gesicherte Altdaten löschen; reicht
// das nicht, warten, bis der Empfänger weitere Dateien gesichert hat (das Hochladen läuft
// weiter). Kann auch später nichts frei werden (nichts wartet auf Upload oder Sicherung):
// Fehler „zu wenig Speicherplatz“. ctx.Err() bei Anhalten.
func (j *Job) waitForRoom(ctx context.Context, targetDir, curDir string) error {
	waiting := false
	var oldMsg string
	defer func() {
		if waiting {
			j.set(func(s *JobStatus) { s.Message = oldMsg })
		}
	}()
	for {
		free, ok := freeSpaceFn(targetDir)
		if !ok || free >= spaceBuffer {
			return nil
		}
		n, pending := makeRoom(ctx, targetDir, 2*spaceBuffer, curDir)
		if n > 0 {
			j.note(tr("Festplatte fast voll: ", "Hard drive almost full: ") + human(n) +
				tr(" ältere, bei CoBiS gesicherte FLAC-Dateien gelöscht.", " of older FLAC files already backed up at CoBiS deleted."))
			continue
		}
		if pending == 0 {
			return fmt.Errorf(tr("zu wenig Speicherplatz im Zielordner: frei %s, mindestens %s nötig", "not enough space in the target folder: %s free, at least %s needed"),
				human(int64(free)), human(int64(spaceBuffer)))
		}
		if !waiting {
			waiting = true
			j.mu.Lock()
			oldMsg = j.st.Message
			j.mu.Unlock()
			j.set(func(s *JobStatus) {
				s.Message = tr("Festplatte fast voll – warte, bis CoBiS weitere Dateien gesichert hat. Diese werden dann hier gelöscht und es geht von selbst weiter.",
					"Hard drive almost full – waiting until CoBiS has backed up more files. They are then deleted here and it continues by itself.")
			})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(roomWait):
		}
	}
}

var roomWait = time.Minute
