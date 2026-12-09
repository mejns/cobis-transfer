package main

// Empfänger: holt die Übertragungen aus dem Cloud-Speicher in einen Zwischenspeicher
// neben dem Archiv (<Ordner über Platte 1>/_CoBiS_Zwischenspeicher), lässt sie wie bisher
// sichern und löscht danach in der Cloud jede Datei, die auf Platte 1 gesichert und
// geprüft ist. Protokolldateien (state/status/manifest/Bericht/Quittung) bleiben in der
// Cloud liegen (wenige KB), damit der Helfer seine Quittung lesen kann.

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cloudSession struct {
	rel    string           // Pfad in der Cloud (z. B. „S10/S10_Spiekeroog_…“)
	local  string           // Ordner im Zwischenspeicher
	remote map[string]int64 // vorhandene Dateien unter audio/ (rel → Größe)
}

func cacheRoot(cfg RecvConfig) string {
	return filepath.Join(filepath.Dir(filepath.Clean(cfg.Disk1)), "_CoBiS_Zwischenspeicher")
}

// findCloudSessions: Ordner mit state.jsonl auf Ebene 1 oder 2 (Ebene 1 = Unterkonto/Station).
func findCloudSessions(ctx context.Context, rm Remote) ([]string, error) {
	top, err := rm.List(ctx, "")
	if err != nil && err != errNotFound {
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
			continue
		}
		if has(es, "state.jsonl") {
			out = append(out, d.Name)
			continue
		}
		for _, s := range es {
			if !s.Dir || strings.HasPrefix(s.Name, ".") {
				continue
			}
			if ss, err := rm.List(ctx, path.Join(d.Name, s.Name)); err == nil && has(ss, "state.jsonl") {
				out = append(out, path.Join(d.Name, s.Name))
			}
		}
	}
	return out, nil
}

// listTree: alle Dateien unterhalb rel (bis 4 Ebenen), Schlüssel relativ zu rel.
func listTree(ctx context.Context, rm Remote, rel string, depth int) map[string]RemoteEntry {
	out := map[string]RemoteEntry{}
	var walk func(sub string, d int)
	walk = func(sub string, d int) {
		es, err := rm.List(ctx, path.Join(rel, sub))
		if err != nil {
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
	return out
}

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

// syncCloud lädt Protokolle und (mit Mengenbegrenzung je Runde) noch nicht gesicherte
// Audiodateien herunter. Rückgabe: Sitzungen + ob noch Arbeit übrig ist.
func (r *Receiver) syncCloud(cfg RecvConfig) ([]cloudSession, bool, error) {
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	rels, err := findCloudSessions(ctx, rm)
	if err != nil {
		return nil, false, err
	}
	cache := cacheRoot(cfg)
	more := false
	var out []cloudSession
	for _, rel := range rels {
		cs := cloudSession{rel: rel, local: filepath.Join(cache, path.Base(rel)), remote: map[string]int64{}}
		tree := listTree(ctx, rm, rel, 4)
		// Protokolle (nur wenn neu/geändert)
		for _, n := range smallFiles {
			e, ok := tree[n]
			if !ok {
				continue
			}
			lp := filepath.Join(cs.local, n)
			if fi, err := os.Stat(lp); err == nil && fi.Size() == e.Size && !e.MTime.After(fi.ModTime()) {
				continue
			}
			if err := cloudDownload(ctx, rm, path.Join(rel, n), lp); err != nil {
				r.event("fehler", path.Base(rel)+": "+n+" nicht ladbar – "+err.Error())
			}
		}
		// Logs, defekte Originale: einmalig holen
		for p, e := range tree {
			if !(strings.HasPrefix(p, "logs/") || strings.HasPrefix(p, "defekt/")) {
				continue
			}
			lp := filepath.Join(cs.local, filepath.FromSlash(p))
			if fi, err := os.Stat(lp); err == nil && fi.Size() == e.Size {
				continue
			}
			cloudDownload(ctx, rm, path.Join(rel, p), lp)
		}
		for p, e := range tree {
			if strings.HasPrefix(p, "audio/") {
				cs.remote[strings.TrimPrefix(p, "audio/")] = e.Size
			}
		}

		// Audiodateien: noch nicht auf Platte 1 gesicherte herunterladen
		key := filepath.Base(cs.local)
		led1, _ := loadLedgers(key)
		state := loadState(filepath.Join(cs.local, "state.jsonl"))
		type job struct {
			flac, sha string
			size      int64
		}
		var todo []job
		var budget int64 = 8e9 // je Runde höchstens ca. 8 GB, danach erst sichern
		for _, e := range state {
			if e.Flac == "" {
				continue
			}
			if l, ok := led1[e.Flac]; ok && l.sha == e.SHA256 {
				continue
			}
			sz, inCloud := cs.remote[e.Flac]
			if !inCloud || sz != e.Bytes {
				continue // noch nicht (vollständig) hochgeladen
			}
			lp := filepath.Join(cs.local, "audio", filepath.FromSlash(e.Flac))
			if fi, err := os.Stat(lp); err == nil && fi.Size() == e.Bytes {
				continue // liegt schon im Zwischenspeicher
			}
			if budget <= 0 {
				more = true
				break
			}
			budget -= e.Bytes
			todo = append(todo, job{e.Flac, e.SHA256, e.Bytes})
		}
		if len(todo) > 0 {
			if free, ok := freeSpace(cache); ok && int64(free) < 10e9 {
				r.event("fehler", "Zwischenspeicher fast voll ("+human(int64(free))+" frei) – Download pausiert")
				out = append(out, cs)
				continue
			}
			r.mu.Lock()
			r.busy = "Lade " + path.Base(rel) + " aus der Cloud (" + strconv.Itoa(len(todo)) + " Dateien)"
			r.mu.Unlock()
			ch := make(chan job)
			var wg sync.WaitGroup
			for w := 0; w < 2; w++ { // Hetzner: max. 10 Verbindungen je Box
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := range ch {
						lp := filepath.Join(cs.local, "audio", filepath.FromSlash(j.flac))
						if err := cloudDownload(ctx, rm, path.Join(rel, "audio", j.flac), lp); err != nil {
							logf("Download %s: %v", j.flac, err)
							continue
						}
						if _, sum, err := hashFile(lp); err != nil || sum != j.sha {
							os.Remove(lp) // beim nächsten Durchgang neu laden
							logf("Download %s: Prüfsumme falsch, wird neu geladen", j.flac)
						}
					}
				}()
			}
			for _, j := range todo {
				ch <- j
			}
			close(ch)
			wg.Wait()
			r.mu.Lock()
			r.busy = ""
			r.mu.Unlock()
		}
		out = append(out, cs)
	}
	return out, more, nil
}

// cleanupCloud: alles, was auf Platte 1 gesichert ist, in der Cloud und im
// Zwischenspeicher löschen; Quittung hochladen; Anzahl „hochgeladen“ setzen.
func (r *Receiver) cleanupCloud(cfg RecvConfig, sessions []cloudSession) {
	if !stillDisk(cfg.Disk1, cfg.Disk1ID) { // nur löschen, wenn wirklich Platte 1 steckt
		logf("Cloud nicht aufgeräumt: Platte 1 nicht (mehr) eindeutig erkannt")
		return
	}
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	for _, cs := range sessions {
		key := filepath.Base(cs.local)
		led1, _ := loadLedgers(key)
		state := loadState(filepath.Join(cs.local, "state.jsonl"))
		uploaded, deleted := 0, 0
		for _, e := range state {
			if e.Flac == "" {
				continue
			}
			l, secured := led1[e.Flac]
			secured = secured && l.sha == e.SHA256
			_, inCloud := cs.remote[e.Flac]
			if secured || inCloud {
				uploaded++
			}
			if !secured {
				continue
			}
			if inCloud {
				if rm.Delete(ctx, path.Join(cs.rel, "audio", e.Flac)) == nil {
					deleted++
				}
			}
			os.Remove(filepath.Join(cs.local, "audio", filepath.FromSlash(e.Flac)))
		}
		if deleted > 0 {
			logf("%s: %d gesicherte Dateien in der Cloud gelöscht", key, deleted)
		}
		r.mu.Lock()
		s := r.sessions[key]
		if s != nil {
			s.Uploaded = uploaded
		}
		r.mu.Unlock()
		// Quittung an den Helfer
		qp := filepath.Join(cs.local, "quittung.json")
		if b, err := os.ReadFile(qp); err == nil {
			mark := qp + ".gesendet"
			if _, err := os.Stat(mark); err != nil {
				if rm.PutBytes(ctx, path.Join(cs.rel, "quittung.json"), b) == nil {
					os.WriteFile(mark, []byte(time.Now().Format(time.RFC3339)), 0o644)
				}
			}
		}
	}
}
