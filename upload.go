package main

// Sender: Hochladen der fertigen FLAC-Dateien + Protokolle direkt in den Cloud-Speicher.
// Fortsetzbar über „hochgeladen.txt“ im Sitzungsordner (eine Zeile je fertiger Datei).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const cloudPrefix = "cloud:"

func cloudName(trDir string) (string, bool) {
	if strings.HasPrefix(trDir, cloudPrefix) {
		return strings.TrimPrefix(trDir, cloudPrefix), true
	}
	return "", false
}

func uploadedPath(sessionDir string) string { return filepath.Join(sessionDir, "hochgeladen.txt") }

func loadUploaded(sessionDir string) map[string]bool {
	m := map[string]bool{}
	if b, err := os.ReadFile(uploadedPath(sessionDir)); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				m[l] = true
			}
		}
	}
	return m
}

var (
	uploadMu   sync.Mutex
	smallMu    sync.Mutex
	smallSent  = map[string]string{} // Sitzung/Datei → zuletzt gesendeter Stand (Größe+mtime)
	statusSent = map[string]time.Time{}
	// statusRunning: laufende Status-Uploads – ein Update-Neustart wartet darauf, damit der
	// Schluss-Status „fertig“ sicher in der Cloud ankommt (ab 0.9.18)
	statusRunning atomic.Int32
)

// pushSmall lädt eine kleine Protokolldatei hoch, wenn sie sich geändert hat.
func pushSmall(ctx context.Context, rm Remote, sessionDir, name, file string) error {
	if file == "status.json" {
		// alle Status-PUTs einer Übertragung nacheinander und den Stand erst in der Sperre lesen:
		// ein älteres „convert“ kann so kein späteres „done“ überschreiben (ab 0.9.26)
		mu := statusPushLock(name)
		mu.Lock()
		defer mu.Unlock()
	}
	p := filepath.Join(sessionDir, filepath.FromSlash(file))
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	sig := fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
	k := name + "/" + file
	smallMu.Lock()
	same := smallSent[k] == sig
	smallMu.Unlock()
	if same {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if err := rm.PutBytes(ctx, path.Join(name, file), b); err != nil {
		return err
	}
	smallMu.Lock()
	smallSent[k] = sig
	smallMu.Unlock()
	return nil
}

// pushStatus: status.json als „Lebenszeichen“ für den Empfänger (höchstens alle 30 s).
func pushStatus(sessionDir, trDir, station string, force bool) {
	name, ok := cloudName(trDir)
	if !ok {
		return
	}
	smallMu.Lock()
	if !force && time.Since(statusSent[name]) < 30*time.Second {
		smallMu.Unlock()
		return
	}
	statusSent[name] = time.Now()
	smallMu.Unlock()
	statusRunning.Add(1)
	go func() {
		defer statusRunning.Add(-1)
		// Reihenfolge der PUTs sichert pushSmall (Sperre je Übertragung, ab 0.9.26)
		tries := 1
		if force {
			tries = 6 // Endstand: ohne ihn gibt es keine Quittung – mit Pausen wiederholen
		}
		for i := 0; i < tries; i++ {
			if i > 0 {
				time.Sleep(time.Duration(10*i) * time.Second)
			}
			rm, err := openRemote(accessFor(station))
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			err = pushSmall(ctx, rm, sessionDir, name, "status.json")
			if force { // Ende/Halt: Schlusszeile des Leistungsverlaufs mitschicken (Unverändertes wird übersprungen)
				pushSmall(ctx, rm, sessionDir, name, "leistung.jsonl")
			}
			cancel()
			if err == nil {
				return
			}
			logf("Status an die Cloud: %v", err)
		}
	}()
}

var (
	statusLocksMu sync.Mutex
	statusLocks   = map[string]*sync.Mutex{}
)

func statusPushLock(name string) *sync.Mutex {
	statusLocksMu.Lock()
	defer statusLocksMu.Unlock()
	m := statusLocks[name]
	if m == nil {
		m = &sync.Mutex{}
		statusLocks[name] = m
	}
	return m
}

// upload überträgt alles Fertige der Sitzung. final = nach der Umwandlung (dann auch
// Manifest und Bericht). Läuft schon ein Durchgang, wird ein Zwischen-Durchgang übersprungen.
func (j *Job) upload(ctx context.Context, sessionDir string, final bool) error {
	if final {
		uploadMu.Lock()
	} else if !uploadMu.TryLock() {
		return nil
	}
	defer uploadMu.Unlock()

	j.mu.Lock()
	station := j.meta.Station
	j.mu.Unlock()
	if station == "" {
		station = stationOfDir(sessionDir)
	}
	rm, err := openRemote(accessFor(station))
	if err != nil {
		return err
	}
	name := filepath.Base(sessionDir)
	// Protokoll zuerst, damit der Empfänger sofort weiß, was kommt.
	for _, f := range []string{"state.jsonl", "status.json", "leistung.jsonl"} {
		if err := pushSmall(ctx, rm, sessionDir, name, f); err != nil {
			if ctx.Err() == nil { // nach „Anhalten“ kein Hinweis „context canceled“
				j.note("Cloud: " + err.Error())
			}
			return err
		}
	}

	st := loadState(filepath.Join(sessionDir, "state.jsonl"))
	done := loadUploaded(sessionDir)
	type item struct {
		rel   string // relativ zum Sitzungsordner, mit / (= Pfad in der Cloud)
		bytes int64
		local string // Datei auf der Platte (ab 0.9.22 bei FAT32 in Tagesordnern)
	}
	var todo []item
	total, files := 0, 0
	var totalB, doneB int64
	for _, e := range st {
		if e.Flac == "" {
			continue
		}
		rel := "audio/" + e.Flac
		total++
		totalB += e.Bytes
		if done[rel] {
			files++
			doneB += e.Bytes
			continue
		}
		todo = append(todo, item{rel, e.Bytes, filepath.Join(sessionDir, "audio", filepath.FromSlash(e.localRel()))})
	}
	j.mu.Lock()
	j.upAudio = doneB // laut Upload-Protokoll schon oben
	j.mu.Unlock()
	// Logs und defekte Originale (klein, einmalig)
	for _, sub := range []string{"logs", "defekt"} {
		root := filepath.Join(sessionDir, sub)
		filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() {
				return nil
			}
			r, _ := filepath.Rel(sessionDir, p)
			r = filepath.ToSlash(r)
			if !done[r] {
				todo = append(todo, item{r, fi.Size(), p})
			}
			return nil
		})
	}
	j.set(func(s *JobStatus) { s.TrTotal, s.TrTotalB, s.TrFiles, s.TrBytes = total, totalB, files, doneB })

	ledger, err := os.OpenFile(uploadedPath(sessionDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(uploadedPath(sessionDir)); err == nil && len(b) > 0 && b[len(b)-1] != '\n' {
		ledger.Write([]byte{'\n'}) // abgerissene letzte Zeile nicht mit der nächsten verkleben (ab 0.9.26)
	}
	defer ledger.Close()
	// Kennung der Übertragung (einmalig, vor allen weiteren Dateien): Nur wenn sie in der Cloud
	// liegt, ist der Ordner dort noch der ursprüngliche. Sie bürgt nur für Dateien, die im
	// Upload-Protokoll NACH ihr stehen (Voraussetzung, damit der Sender lokal löscht).
	if !done[kennungFile] && ensureKennung(sessionDir) == nil {
		if err := rm.Put(ctx, path.Join(name, kennungFile), filepath.Join(sessionDir, kennungFile), func(int64) {}); err == nil {
			if _, err := ledger.WriteString(kennungFile + "\n"); err != nil || ledger.Sync() != nil {
				return fmt.Errorf("%s", tr("Upload-Protokoll kann nicht geschrieben werden (Festplatte voll oder getrennt?)", "upload log cannot be written (hard drive full or disconnected?)"))
			}
		}
	}
	var lmu sync.Mutex
	var firstErr error
	var errCount int

	work := make(chan item)
	var wg sync.WaitGroup
	for w := 0; w < 2; w++ { // Hetzner: max. 10 Verbindungen je Box insgesamt
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range work {
				var err error
				for try := 0; try < 3; try++ {
					if ctx.Err() != nil {
						return
					}
					j.upBegin()
					var sent int64
					audio := strings.HasPrefix(it.rel, "audio/") // Fortschritt nur für Aufnahmen (Gesamt zählt auch nur sie)
					err = rm.Put(ctx, path.Join(name, it.rel), it.local, func(n int64) {
						j.mu.Lock()
						sent += n
						if j.trStart.IsZero() {
							j.trStart = time.Now()
						}
						j.trCopied += n
						if audio {
							j.st.TrBytes += n
						}
						j.mu.Unlock()
					})
					j.upEnd()
					if err != nil {
						j.mu.Lock()
						if ctx.Err() == nil {
							j.upFails++
						}
						// abgebrochener Versuch: Bytes nicht als übertragen zählen (die Datei wird neu gesendet)
						j.trCopied -= sent
						if audio {
							j.st.TrBytes -= sent
						}
						j.mu.Unlock()
					}
					if err == nil || ctx.Err() != nil || try == 2 {
						break
					}
					select { // nur zwischen den Versuchen warten, „Anhalten“ sofort
					case <-ctx.Done():
					case <-time.After(time.Duration(5*(try+1)) * time.Second):
					}
				}
				lmu.Lock()
				if err != nil {
					if ctx.Err() == nil {
						errCount++
						if firstErr == nil {
							firstErr = err
						}
					}
				} else if _, werr := ledger.WriteString(it.rel + "\n"); werr != nil || ledger.Sync() != nil {
					errCount++ // nicht vermerkt: würde sonst unbemerkt in jedem Durchgang neu gesendet
					if firstErr == nil {
						firstErr = fmt.Errorf("%s", tr("Upload-Protokoll kann nicht geschrieben werden (Festplatte voll oder getrennt?)", "upload log cannot be written (hard drive full or disconnected?)"))
					}
				} else {
					if strings.HasPrefix(it.rel, "audio/") {
						j.mu.Lock()
						j.st.TrFiles++
						j.upAudio += it.bytes
						j.mu.Unlock()
					}
				}
				lmu.Unlock()
			}
		}()
	}
feed:
	for _, it := range todo {
		select {
		case <-ctx.Done():
			break feed
		case work <- it:
		}
	}
	close(work)
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if firstErr != nil {
		j.note(fmt.Sprintf(tr("Cloud: %d Datei(en) noch nicht hochgeladen – %v. Es wird später erneut versucht.", "Cloud: %d file(s) not uploaded yet – %v. Will try again later."), errCount, firstErr))
		return firstErr
	}
	names := []string{"state.jsonl", "status.json", "leistung.jsonl"}
	if final {
		names = append(names, "manifest.json", "bericht.json", "Bericht.txt")
	}
	for _, f := range names {
		if err := pushSmall(ctx, rm, sessionDir, name, f); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Quittung aus der Cloud ----------

var (
	rcMu    sync.Mutex
	rcCache = map[string]struct {
		r *Receipt
		t time.Time
	}{}
)

// cloudReceipt liest quittung.json (alle 3 Minuten je Sitzung, mit „beide Platten“ alle 30).
func cloudReceipt(name string) *Receipt {
	rcMu.Lock()
	c, ok := rcCache[name]
	rcMu.Unlock()
	// mit „beide Platten“ alle 30 Minuten nachsehen (Rücknahme möglich), sonst alle 3 Minuten
	if ok && ((c.r != nil && c.r.BeidePlatten && time.Since(c.t) < 30*time.Minute) || time.Since(c.t) < 3*time.Minute) {
		return c.r
	}
	// im Hintergrund nachsehen, damit die Oberfläche nicht wartet
	rcMu.Lock()
	rcCache[name] = struct {
		r *Receipt
		t time.Time
	}{c.r, time.Now()} // bisherige Quittung bleibt sichtbar, bis die neue gelesen ist
	rcMu.Unlock()
	go fetchReceipt(name, c.r)
	return c.r
}

func fetchReceipt(name string, old *Receipt) {
	r := old // nicht lesbar (Netz): bisherige behalten
	if rm, err := openRemote(accessFor(stationOfDir(name))); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		var b bytes.Buffer
		if err := rm.Get(ctx, path.Join(name, "quittung.json"), &b); err == nil {
			var q Receipt
			if json.Unmarshal(b.Bytes(), &q) == nil && q.Empfangen != "" {
				r = &q
			}
		} else if errors.Is(err, errNotFound) || os.IsNotExist(err) {
			r = nil
		}
		cancel()
	}
	rcMu.Lock()
	rcCache[name] = struct {
		r *Receipt
		t time.Time
	}{r, time.Now()}
	rcMu.Unlock()
}

// uploadUntilDone lädt die Sitzung vollständig hoch. Bei Netzproblemen wird nach einer
// Pause erneut versucht (der Helfer muss nichts tun). Rückgabe ≠ nil nur bei „Anhalten“.
func (j *Job) uploadUntilDone(ctx context.Context, sessionDir string) error {
	wait := 30 * time.Second
	for {
		err := j.upload(ctx, sessionDir, true)
		if err == nil {
			pushStatus(sessionDir, cloudPrefix+filepath.Base(sessionDir), stationOfDir(sessionDir), true)
			return nil
		}
		if ctx.Err() != nil {
			j.set(func(s *JobStatus) {
				s.Phase = "stopped"
				s.Message = tr("Angehalten. Mit „Weiter“ geht das Hochladen an dieser Stelle weiter.", "Paused. Click “Continue” to resume the upload here.")
			})
			return ctx.Err()
		}
		msg := err.Error()
		j.set(func(s *JobStatus) {
			s.Message = tr("Hochladen unterbrochen (", "Upload interrupted (") + msg + tr(") – neuer Versuch in ", ") – next try in ") + fmt.Sprint(int(wait.Seconds())) + tr(" s. Der Rechner muss eingeschaltet und online bleiben.", " s. The computer must stay switched on and online.")
		})
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		if wait < 10*time.Minute {
			wait *= 2
		}
	}
}
