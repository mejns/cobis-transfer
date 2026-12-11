package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type platzEnv struct {
	tmp, cloud, hdd string
	free            uint64
}

// platzSession: Übertragung beim Helfer mit n FLAC-Dateien (je 1000 Bytes), davon die
// ersten up hochgeladen; inCloud: welche davon noch in der Cloud liegen.
func (e *platzEnv) session(t *testing.T, fp, name string, started time.Time, n, up int, inCloud func(i int) bool) []string {
	t.Helper()
	dir := filepath.Join(e.hdd, name)
	os.MkdirAll(filepath.Join(dir, "audio"), 0o755)
	cdir := filepath.Join(e.cloud, "S10", name)
	os.MkdirAll(filepath.Join(cdir, "audio"), 0o755)
	var st, ul strings.Builder
	ul.WriteString(kennungFile + "\n") // Kennung vor den Audiodateien hochgeladen
	var names []string
	for i := 0; i < n; i++ {
		f := fmt.Sprintf("Data/SMMK10-S10_2026111%d_%02d1500.flac", i%10, i) // Kartenwurzel als Quelle
		os.MkdirAll(filepath.Join(dir, "audio", "Data"), 0o755)
		os.MkdirAll(filepath.Join(cdir, "audio", "Data"), 0o755)
		names = append(names, f)
		os.WriteFile(filepath.Join(dir, "audio", filepath.FromSlash(f)), make([]byte, 1000), 0o644)
		b, _ := json.Marshal(FileEntry{Rel: "Data/" + f, Status: "ok", Flac: f, Bytes: 1000, SHA256: "x"})
		st.Write(append(b, '\n'))
		if i < up {
			ul.WriteString("audio/" + f + "\n")
			if inCloud(i) {
				os.WriteFile(filepath.Join(cdir, "audio", filepath.FromSlash(f)), make([]byte, 1000), 0o644)
			}
		}
	}
	os.WriteFile(filepath.Join(dir, "state.jsonl"), []byte(st.String()), 0o644)
	os.WriteFile(filepath.Join(cdir, "state.jsonl"), []byte(st.String()), 0o644)
	os.WriteFile(uploadedPath(dir), []byte(ul.String()), 0o644)
	// Kennung lokal und (hochgeladen) in der Cloud; Status mit Fingerabdruck
	ensureKennung(dir)
	kb, _ := os.ReadFile(filepath.Join(dir, kennungFile))
	os.WriteFile(filepath.Join(cdir, kennungFile), kb, 0o644)
	sb, _ := json.Marshal(statusFile{statusMeta: statusMeta{Station: "S10", Fingerprint: fp}, Phase: "done", TotalFiles: n})
	os.WriteFile(filepath.Join(dir, "status.json"), sb, 0o644)
	cfgMu.Lock()
	m := loadSessions()
	m[fp] = Session{Dir: dir, Started: started, TrDir: cloudPrefix + name}
	writeJSON(filepath.Join(appDir, "sessions.json"), m)
	cfgMu.Unlock()
	return names
}

func newPlatz(t *testing.T) *platzEnv {
	e := &platzEnv{tmp: t.TempDir()}
	rcMu.Lock()
	rcCache = map[string]struct {
		r *Receipt
		t time.Time
	}{} // Quittungs-Cache ist global (gleiche Ordnernamen in mehreren Testläufen)
	rcMu.Unlock()
	e.cloud = filepath.Join(e.tmp, "cloud")
	e.hdd = filepath.Join(e.tmp, "hdd")
	os.MkdirAll(filepath.Join(e.cloud, "S10"), 0o755)
	os.MkdirAll(e.hdd, 0o755)
	appDir = filepath.Join(e.tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	saveConfig(Config{StationCode: "S10", TargetDir: e.hdd, Cloud: Access{URL: "file://" + filepath.ToSlash(e.cloud), Base: "S10"}})
	old := freeSpaceFn
	// freier Platz = Grundwert + was gelöscht wurde
	freeSpaceFn = func(string) (uint64, bool) {
		var gone uint64
		filepath.Walk(e.hdd, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() && strings.HasSuffix(p, ".flac") {
				gone++
			}
			return nil
		})
		return e.free - gone*1000, true
	}
	t.Cleanup(func() { freeSpaceFn = old })
	return e
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestMakeRoomOnlySecured(t *testing.T) {
	e := newPlatz(t)
	// alt: 6 Dateien, 5 hochgeladen, davon Nr. 1 noch in der Cloud (nicht gesichert)
	oldN := e.session(t, "fpA", "S10_Spiekeroog_2026-11-14_A", time.Now().Add(-48*time.Hour), 6, 5, func(i int) bool { return i == 1 })
	// neu: 4 Dateien, alle hochgeladen und gesichert
	newN := e.session(t, "fpB", "S10_Spiekeroog_2026-11-20_B", time.Now().Add(-time.Hour), 4, 4, func(int) bool { return false })
	e.free = 10*1000 + 100 // 10 FLAC liegen → frei 100
	n, _ := makeRoom(context.Background(), e.hdd, 3500, "")
	a := filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-14_A", "audio")
	// alte Übertragung zuerst: 0, 2, 3, 4 gesichert → gelöscht; 1 (noch in der Cloud) und 5
	// (nicht hochgeladen) bleiben; danach reicht es (4000 frei ≥ 3500)
	for i, want := range []bool{false, true, false, false, false, true} {
		if exists(filepath.Join(a, filepath.FromSlash(oldN[i]))) != want {
			t.Fatalf("alt Datei %d: vorhanden=%v", i, !want)
		}
	}
	for i := range newN {
		if !exists(filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-20_B", "audio", filepath.FromSlash(newN[i]))) {
			t.Fatalf("neue Übertragung angefasst, obwohl Platz reicht: %d", i)
		}
	}
	if n != 4000 {
		t.Fatalf("freigegeben %d", n)
	}
	if g := loadFreed(filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-14_A")); len(g) != 4 || !g["audio/"+oldN[0]] {
		t.Fatalf("Vermerk: %v", g)
	}
}

func TestMakeRoomNeedsCloudFolder(t *testing.T) {
	e := newPlatz(t)
	names := e.session(t, "fpA", "S10_Spiekeroog_2026-11-14_A", time.Now(), 3, 3, func(int) bool { return false })
	os.RemoveAll(filepath.Join(e.cloud, "S10", "S10_Spiekeroog_2026-11-14_A")) // ganzer Ordner weg
	e.free = 3000
	if n, _ := makeRoom(context.Background(), e.hdd, 1<<20, ""); n != 0 {
		t.Fatalf("ohne Cloud-Ordner gelöscht: %d", n)
	}
	// Ordner vom Sender neu angelegt (Protokoll), aber ohne Kennung und ohne audio/: nichts löschen
	cdir := filepath.Join(e.cloud, "S10", "S10_Spiekeroog_2026-11-14_A")
	os.MkdirAll(cdir, 0o755)
	os.WriteFile(filepath.Join(cdir, "state.jsonl"), []byte("{}\n"), 0o644)
	if n, _ := makeRoom(context.Background(), e.hdd, 1<<20, ""); n != 0 {
		t.Fatalf("neu angelegter Ordner gilt als gesichert: %d", n)
	}
	// Quittung „beide Platten“ einer anderen Karte: nichts löschen
	b, _ := json.Marshal(Receipt{Empfangen: "10.12.2026 10:00", BeidePlatten: true, Fingerabdruck: "fremd", Dateien: 3})
	os.WriteFile(filepath.Join(cdir, "quittung.json"), b, 0o644)
	if n, _ := makeRoom(context.Background(), e.hdd, 1<<20, ""); n != 0 {
		t.Fatalf("fremde Quittung: %d", n)
	}
	if r := receiptFor(cloudPrefix+"S10_Spiekeroog_2026-11-14_A", "fpA", filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-14_A")); r != nil && r.BeidePlatten {
		t.Fatal("fremde Quittung als Formatier-Freigabe angezeigt")
	}
	// passende Quittung „beide Platten“: alles Hochgeladene ist gesichert
	b, _ = json.Marshal(Receipt{Empfangen: "10.12.2026 10:00", BeidePlatten: true, Fingerabdruck: "fpA", Dateien: 3})
	os.WriteFile(filepath.Join(cdir, "quittung.json"), b, 0o644)
	if n, _ := makeRoom(context.Background(), e.hdd, 1<<20, ""); n != 3000 {
		t.Fatalf("mit Quittung beide Platten: %d", n)
	}
	_ = names
}

// Ohne Cloud-Übertragung (Festplatte ist die Sicherung) wird nie gelöscht.
func TestMakeRoomNeverWithoutCloud(t *testing.T) {
	e := newPlatz(t)
	e.session(t, "fpA", "S10_Spiekeroog_2026-11-14_A", time.Now(), 3, 3, func(int) bool { return false })
	cfgMu.Lock()
	m := loadSessions()
	s := m["fpA"]
	s.TrDir = ""
	m["fpA"] = s
	writeJSON(filepath.Join(appDir, "sessions.json"), m)
	cfgMu.Unlock()
	e.free = 3000
	if n, _ := makeRoom(context.Background(), e.hdd, 1<<20, ""); n != 0 {
		t.Fatalf("ohne Cloud gelöscht: %d", n)
	}
	// nichts kann je frei werden → Fehler statt endlos warten
	oldBuf := spaceBuffer
	spaceBuffer = 1 << 20
	t.Cleanup(func() { spaceBuffer = oldBuf })
	j := &Job{current: map[string]bool{}}
	if err := j.waitForRoom(context.Background(), e.hdd, ""); err == nil || !strings.Contains(err.Error(), "Speicherplatz") && !strings.Contains(err.Error(), "space") {
		t.Fatalf("kein Fehler bei dauerhaft zu wenig Platz: %v", err)
	}
}

// waitForRoom wartet, bis gesicherte Dateien gelöscht werden können, und läuft dann weiter.
func TestWaitForRoom(t *testing.T) {
	e := newPlatz(t)
	names := e.session(t, "fpA", "S10_Spiekeroog_2026-11-14_A", time.Now(), 3, 3, func(int) bool { return true })
	oldBuf, oldWait := spaceBuffer, roomWait
	spaceBuffer, roomWait = 1500, 20*time.Millisecond
	t.Cleanup(func() { spaceBuffer, roomWait = oldBuf, oldWait })
	e.free = 3000 + 1000 // frei 1000 < Puffer
	j := &Job{current: map[string]bool{}}
	go func() {
		time.Sleep(60 * time.Millisecond)
		// Empfänger sichert zwei Dateien → in der Cloud gelöscht
		os.Remove(filepath.Join(e.cloud, "S10", "S10_Spiekeroog_2026-11-14_A", "audio", filepath.FromSlash(names[0])))
		os.Remove(filepath.Join(e.cloud, "S10", "S10_Spiekeroog_2026-11-14_A", "audio", filepath.FromSlash(names[1])))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := j.waitForRoom(ctx, e.hdd, filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-14_A")); err != nil {
		t.Fatal("nicht weitergelaufen:", err)
	}
	if f, _ := freeSpaceFn(e.hdd); f < spaceBuffer {
		t.Fatalf("frei %d", f)
	}
	if !exists(filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-14_A", "audio", filepath.FromSlash(names[2]))) {
		t.Fatal("ungesicherte Datei gelöscht")
	}
}

// Mit älterer Version begonnen: Dateien, die vor der Kennung hochgeladen wurden, gibt nur die
// Quittung „beide Platten“ frei.
func TestKennungOnlyForLaterUploads(t *testing.T) {
	e := newPlatz(t)
	names := e.session(t, "fpA", "S10_Spiekeroog_2026-11-14_A", time.Now(), 4, 4, func(int) bool { return false })
	dir := filepath.Join(e.hdd, "S10_Spiekeroog_2026-11-14_A")
	// Protokoll: zwei Dateien vor der Kennung, zwei danach
	ul := "audio/" + names[0] + "\naudio/" + names[1] + "\n" + kennungFile + "\naudio/" + names[2] + "\naudio/" + names[3] + "\n"
	os.WriteFile(uploadedPath(dir), []byte(ul), 0o644)
	e.free = 4000
	if n, _ := makeRoom(context.Background(), e.hdd, 1<<20, ""); n != 2000 {
		t.Fatalf("freigegeben %d", n)
	}
	if !exists(filepath.Join(dir, "audio", filepath.FromSlash(names[0]))) || exists(filepath.Join(dir, "audio", filepath.FromSlash(names[2]))) {
		t.Fatal("falsche Dateien gelöscht")
	}
	// die alten werden nur per Quittung frei; die kommt erst nach Abschluss der Übertragung
	if _, pending := makeRoom(context.Background(), e.hdd, 1<<20, ""); pending != 0 {
		t.Fatalf("pending (läuft noch) %d", pending)
	}
	cfgMu.Lock()
	m := loadSessions()
	ss := m["fpA"]
	ss.Complete = true
	m["fpA"] = ss
	writeJSON(filepath.Join(appDir, "sessions.json"), m)
	cfgMu.Unlock()
	if _, pending := makeRoom(context.Background(), e.hdd, 1<<20, ""); pending != 2 {
		t.Fatalf("pending (fertig) %d", pending)
	}
}
