package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Ralphs zweiter Rechner: nur Cloud-Zugang, findet die Platten über ihre Kennung und
// übernimmt Stand und Verlauf aus der Cloud.
func TestNewMachineOnlyCloudAccess(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.scan()
	if !e.sess().Complete {
		t.Fatalf("erster Rechner: %+v", e.sess())
	}
	releaseLock() // Programm auf Rechner 1 beendet

	// Rechner 2: eigener Einstellungsordner, nur der Cloud-Zugang
	appDir = filepath.Join(t.TempDir(), "app2")
	os.MkdirAll(appDir, 0o755)
	saveRecvConfig(RecvConfig{Cloud: e.cfg.Cloud})
	lock = lockState{}
	asHost("LAPTOP", "L1")
	r2 := &Receiver{sessions: map[string]*RecvSession{}}
	r2.loadVerlauf()
	r2.scanOnce()
	c := loadRecvConfig()
	if !samePath(c.Disk1, e.p1) || !samePath(c.Disk2, e.p2) || c.Disk1ID != "P1" || c.Disk2ID != "P2" {
		t.Fatalf("Platten nicht gefunden: %+v / inbox %q", c, r2.inbox)
	}
	if !lockActive() {
		t.Fatalf("Rechner 2 hat nicht übernommen: %q", r2.inbox)
	}
	r2.mu.Lock()
	s := r2.sessions[tKey]
	nev := len(r2.events)
	r2.mu.Unlock()
	if s == nil || !s.Complete {
		t.Fatalf("Stand nicht aus der Cloud übernommen: %+v", s)
	}
	if nev < 2 {
		t.Fatalf("Verlauf nicht übernommen: %d", nev)
	}
	// Platte steckt unter anderem Buchstaben: Kennung wird gefunden
	if !strings.Contains(r2.disk[0], "ok") {
		t.Fatalf("Platte 1: %q", r2.disk[0])
	}
}

// moveDisk1Away: alte Platte 1 aus Laufwerk A entfernen (Inhalt aufheben) und dort eine
// neue, leere Platte einsetzen.
func (e *r2Env) newDiskInA(serial string) string {
	old := e.a + "_alt_" + serial
	if err := os.Rename(e.a, old); err != nil {
		e.t.Fatal(err)
	}
	os.MkdirAll(e.p1, 0o755)
	e.serial[e.a] = serial
	return old
}

func TestNewDisk1SuccessorOfFull(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.scan()
	e.newDiskInA("NEU1")
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, ""); err == nil || !strings.HasPrefix(err.Error(), nachfolgePrefix) || !strings.Contains(err.Error(), "laut ihrer Liste 2 Dateien") {
		t.Fatalf("Rückfrage beim Plattenwechsel: %v", err)
	}
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "voll"); err != nil {
		t.Fatal(err)
	}
	rm, _ := openRemote(e.cfg.Cloud)
	g, _ := fetchRegistry(context.Background(), rm)
	if d := g.current(1); d == nil || d.Seriennummer != "NEU1" || !d.Erbt || d.Vorgaenger != "P1" || !g.bySerial("P1").Voll {
		t.Fatalf("Zuordnung: %+v", g)
	}
	e.scan()
	for i := range e.names {
		if _, err := os.Stat(filepath.Join(e.p1, e.rel(i))); err == nil {
			t.Fatal("Nachfolgerin einer vollen Platte wurde befüllt")
		}
	}
	if m, err := readDiskMeta(e.p1); err != nil || m.Vorgaenger == "" {
		t.Fatalf("Vorgängerin nicht in der Kennung: %+v %v", m, err)
	}
	s := e.sess()
	if s.Both != 2 || !s.Complete || e.r.singles.Nur1+e.r.singles.Nur2 != 0 {
		t.Fatalf("geerbte Liste nicht gezählt: %+v %+v", s, e.r.singles)
	}
	// neue Datei: auf die neue Platte 1, Abgleich mit Platte 2 wie gewohnt
	e.session(3)
	e.scan()
	if !sumMatches(filepath.Join(e.p1, e.rel(2)), e.shas[2]) || !sumMatches(filepath.Join(e.p2, e.rel(2)), e.shas[2]) {
		t.Fatal("neue Datei nicht auf beiden Platten")
	}
}

func TestNewDisk1ReplacementFilledFromDisk2AndFormer(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.serial[e.b] = "" // Datei 0 und 1 nur auf Platte 1
	e.scan()
	e.serial[e.b] = "P2"
	// Platte 2 bekommt per Abgleich beide – dann kommt Datei 2 nur noch auf Platte 1
	e.scan()
	e.session(3)
	e.serial[e.b] = ""
	e.scan()
	old := e.newDiskInA("NEU1")
	e.serial[e.b] = "P2"
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "ersatz"); err != nil {
		t.Fatal(err)
	}
	e.scan()
	for i := 0; i < 2; i++ {
		if !sumMatches(filepath.Join(e.p1, e.rel(i)), e.shas[i]) {
			t.Fatalf("Ersatzplatte nicht von Platte 2 befüllt: %d", i)
		}
	}
	if _, err := os.Stat(filepath.Join(e.p1, e.rel(2))); err == nil {
		t.Fatal("Datei 2 kann noch gar nicht da sein")
	}
	if e.r.singles.Nur1 != 0 || e.r.singles.Nur2 != 0 {
		// Datei 2 liegt nur auf der früheren Platte – sie zählt nicht als Einzelkopie einer Linie
		t.Logf("Einzelkopien: %+v", e.r.singles)
	}
	// alte Platte 1 wird an Stelle von Platte 2 angeschlossen → nur gelesen, Quelle
	os.Rename(e.b, e.b+"_p2")
	os.Rename(old, e.b)
	e.serial[e.b] = "P1"
	e.scan()
	if !sumMatches(filepath.Join(e.p1, e.rel(2)), e.shas[2]) {
		t.Fatal("Datei von der früheren Platte nicht übernommen")
	}
	if l := loadDiskLedger(e.p2, tKey); len(l) != 3 {
		t.Fatalf("frühere Platte wurde beschrieben: %+v", l)
	}
	if len(e.r.formers) != 1 {
		t.Fatalf("frühere Platte nicht angezeigt: %v", e.r.formers)
	}
}

func TestStrangerDiskIgnored(t *testing.T) {
	e := newR2(t)
	e.session(1)
	e.scan()
	// fremde Kennungsdatei auf Platte 2 (z. B. von Jonas' Testaufbau kopiert)
	m, _ := readDiskMeta(e.p2)
	m.PlattenID = "fremd"
	writeDiskMeta(e.p2, m)
	e.scan()
	if !strings.Contains(e.r.disk[1], "Platten-ID") {
		t.Fatalf("fremde Kennung nicht gesperrt: %q", e.r.disk[1])
	}
	found := false
	for _, ev := range e.r.events {
		if strings.Contains(ev.Text, "nicht bekannt") {
			found = true
		}
	}
	if !found {
		t.Fatal("fremde Platte nicht gemeldet")
	}
}

// Fable R3 #1: neu umgewandelte Fassung („beide behalten“) kommt auch auf die andere Platte.
func TestNewVersionReachesBothDisks(t *testing.T) {
	e := newR2(t)
	e.session(1)
	e.scan()
	old := e.shas[0]
	dir := filepath.Join(e.cloud, "S10", tKey)
	data := []byte(strings.Repeat("NEU", 100))
	h := sha256.Sum256(data)
	newSHA := hex.EncodeToString(h[:])
	os.WriteFile(filepath.Join(dir, "audio", e.names[0]), data, 0o644)
	st, _ := json.Marshal(FileEntry{Rel: "Data/x.wav", Status: "ok", Flac: e.names[0], Bytes: int64(len(data)), SHA256: newSHA})
	os.WriteFile(filepath.Join(dir, "state.jsonl"), append(st, '\n'), 0o644)
	e.scan()
	for id := range e.r.conflicts {
		setDecision(id, "keep2")
	}
	e.scan()
	e.scan()
	alt := strings.TrimSuffix(e.rel(0), ".flac") + "_2.flac"
	for _, p := range []string{e.p1, e.p2} {
		if !sumMatches(filepath.Join(p, alt), newSHA) || !sumMatches(filepath.Join(p, e.rel(0)), old) {
			t.Fatalf("beide Fassungen nicht auf %s", p)
		}
		l := loadDiskLedger(p, tKey)
		if l[e.names[0]].sha != newSHA || l[e.names[0]+"#"+shortSHA(old)].sha != old {
			t.Fatalf("Ledger %s: %+v", p, l)
		}
	}
	if !e.sess().Complete || e.r.singles.Nur1+e.r.singles.Nur2 != 0 {
		t.Fatalf("nicht komplett: %+v %+v", e.sess(), e.r.singles)
	}
}

// Fable R3 #5: Zusammenführen des Verlaufs – IDs werden nie kleiner, nichts doppelt.
func TestMergeVerlaufKeepsIDs(t *testing.T) {
	_, _, _ = fakeDrives(t)
	initLoggerForTest()
	r := &Receiver{sessions: map[string]*RecvSession{}}
	for i := 0; i < 3; i++ {
		r.event("info", "lokal "+string(rune('a'+i)))
	}
	r.mu.Lock()
	maxLocal := r.nextID
	r.mu.Unlock()
	cloud := []RecvEvent{{TS: "2026-01-01T10:00:00+01:00", Time: "01.01.26 10:00", Kind: "neu", Text: "aus der Cloud", ID: 1}}
	r.mergeVerlauf(cloud)
	r.mergeVerlauf(cloud) // zweimal: nichts doppelt
	r.event("info", "danach")
	b, _ := os.ReadFile(verlaufPath())
	ev := parseVerlauf(b)
	if len(ev) != 5 {
		t.Fatalf("Verlauf: %d Einträge: %+v", len(ev), ev)
	}
	seen := map[int64]bool{}
	for _, e := range ev {
		if seen[e.ID] {
			t.Fatalf("ID doppelt: %+v", ev)
		}
		seen[e.ID] = true
		if e.Text == "aus der Cloud" && e.ID <= maxLocal {
			t.Fatalf("übernommene ID nicht oberhalb der eigenen: %+v", e)
		}
	}
	if ev[0].Text != "aus der Cloud" {
		t.Fatal("nicht nach Zeit sortiert")
	}
}

// Fable R3 #7: Ersatz für eine Platte, die selbst Erbin war, behält die Kette.
func TestReplaceHeirKeepsChain(t *testing.T) {
	e := newR2(t)
	e.session(1)
	e.scan()
	e.newDiskInA("N1")
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "voll"); err != nil {
		t.Fatal(err)
	}
	e.scan()
	e.newDiskInA("N2")
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "ersatz"); err != nil {
		t.Fatal(err)
	}
	rm, _ := openRemote(e.cfg.Cloud)
	g, _ := fetchRegistry(context.Background(), rm)
	if d := g.current(1); d == nil || d.Seriennummer != "N2" || !d.Erbt || d.Vorgaenger != "P1" {
		t.Fatalf("Kette verloren: %+v", g.current(1))
	}
	e.scan()
	if _, err := os.Stat(filepath.Join(e.p1, e.rel(0))); err == nil {
		t.Fatal("Dateien der vollen Platte P1 auf die Ersatzplatte kopiert")
	}
}

func TestCheckDiskOnAttach(t *testing.T) {
	e := newR2(t)
	e.session(3)
	e.scan()
	// Reste: alte .laden (weg), frische .part (bleibt), .alt ohne Datei (zurück)
	dir := filepath.Join(e.p1, "2026", "2026_SPI", "10-12")
	old := time.Now().Add(-2 * time.Hour)
	os.WriteFile(filepath.Join(dir, "x.flac.laden"), []byte("halb"), 0o644)
	os.Chtimes(filepath.Join(dir, "x.flac.laden"), old, old)
	os.WriteFile(filepath.Join(dir, "y.flac.part"), []byte("halb"), 0o644)
	os.Rename(filepath.Join(e.p1, e.rel(0)), filepath.Join(e.p1, e.rel(0))+".alt")
	// Datei 1 fehlt auf Platte 1 ganz
	os.Remove(filepath.Join(e.p1, e.rel(1)))
	e.r.mu.Lock()
	e.r.attached = [2]string{} // Platten gelten als neu angeschlossen …
	e.r.mu.Unlock()
	if m, _ := filepath.Glob(filepath.Join(appDir, "gesichert", ".geprueft_*")); len(m) != 2 {
		t.Fatalf("Prüfung beim ersten Anschließen nicht vermerkt: %v", m)
	}
	for _, m := range must(filepath.Glob(filepath.Join(appDir, "gesichert", ".geprueft_*"))) {
		os.Remove(m) // … und die letzte Prüfung ist länger her
	}
	e.scan()
	if _, err := os.Stat(filepath.Join(dir, "x.flac.laden")); err == nil {
		t.Fatal("alter Rest nicht entfernt")
	}
	if _, err := os.Stat(filepath.Join(dir, "y.flac.part")); err != nil {
		t.Fatal("frischer Rest entfernt (könnte gerade kopiert werden)")
	}
	if !sumMatches(filepath.Join(e.p1, e.rel(0)), e.shas[0]) {
		t.Fatal(".alt nicht zurückgeholt")
	}
	if !sumMatches(filepath.Join(e.p1, e.rel(1)), e.shas[1]) {
		t.Fatal("fehlende Datei nicht aus der Liste genommen und vom Abgleich zurückgeholt")
	}
	// fast alles fehlt (falscher Ordner?) → nichts verändern
	l := e.lines(true, false)[0]
	for k := 0; k < 300; k++ {
		l.record("S9_viel", "f"+strconv.Itoa(k)+".flac", "sha", filepath.Join("nirgends", strconv.Itoa(k)))
	}
	e.r.checkDisk(l)
	if n := len(loadDiskLedger(e.p1, "S9_viel")); n != 300 {
		t.Fatalf("bei massenhaft fehlenden Dateien trotzdem verändert: %d", n)
	}
}

func TestNachfolgeJeLinieUndZuruecknehmen(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.scan()
	oldA := e.newDiskInA("N1")
	_ = oldA
	// Platte 2 ebenfalls neu
	os.Rename(e.b, e.b+"_alt")
	os.MkdirAll(e.p2, 0o755)
	e.serial[e.b] = "N2"
	err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "1:voll")
	if err == nil || !strings.Contains(err.Error(), "Linien=1,2") {
		t.Fatalf("fehlende Antwort für Platte 2 nicht erfragt: %v", err)
	}
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "1:voll,2:ersatz"); err != nil {
		t.Fatal(err)
	}
	rm, _ := openRemote(e.cfg.Cloud)
	g, _ := fetchRegistry(context.Background(), rm)
	if !g.current(1).Erbt || g.current(2).Erbt || !g.bySerial("P1").Voll || g.bySerial("P2").Voll {
		t.Fatalf("Antworten je Platte falsch übernommen: %+v", g.Platten)
	}
	e.scan()
	if _, err := os.Stat(filepath.Join(e.p2, e.rel(0))); err == nil {
		t.Fatal("Ersatzplatte 2 aus der Erbin 1 befüllt (die hat die Dateien gar nicht)")
	}
	if e.r.erbe[0] != "P1" {
		t.Fatalf("Erbe nicht angezeigt: %v", e.r.erbe)
	}
	// „voll“ zurücknehmen
	if err := undoInheritance(loadRecvConfig(), 1); err != nil {
		t.Fatal(err)
	}
	g, _ = fetchRegistry(context.Background(), rm)
	if g.current(1).Erbt || g.bySerial("P1").Voll {
		t.Fatalf("nicht zurückgenommen: %+v", g.current(1))
	}
	if err := undoInheritance(loadRecvConfig(), 1); err == nil {
		t.Fatal("zweimal zurücknehmen ohne Fehler")
	}
}

func TestBadCountOncePerFile(t *testing.T) {
	resetCaches()
	r := &Receiver{sessions: map[string]*RecvSession{}}
	initLoggerForTest()
	for i := 0; i < 5; i++ {
		r.noteBadDownload("S1_k", "a.flac", errFileBad)
	}
	for i := 0; i < 2; i++ {
		r.noteBadDownload("S1_k", "b.flac", errFileBad)
	}
	if n := badCountFor("S1_k"); n != 1 {
		t.Fatalf("Zählung je Datei: %d", n)
	}
	if !skipBadDownload("S1_k", "a.flac") || skipBadDownload("S1_k", "b.flac") {
		t.Fatal("Pause falsch")
	}
}

func must[T any](v T, _ error) T { return v }

// Letzte Prüfung #1: Abbruchpfad „Stand aus der Cloud nicht lesbar“ darf eine Erbin nicht befüllen.
func TestHeirNotFilledWhenSyncFails(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.scan()
	e.newDiskInA("NEU1")
	if err := saveRecvSettings(RecvConfig{Disk1: e.p1, Disk2: e.p2}, "", true, "voll"); err != nil {
		t.Fatal(err)
	}
	st := filepath.Join(e.cloud, ".cobis", "empfaenger.json")
	os.Remove(st)
	os.MkdirAll(st, 0o755)                               // nicht lesbar
	e.r = &Receiver{sessions: map[string]*RecvSession{}} // Neustart: Stand muss neu übernommen werden
	e.scan()
	if !strings.Contains(e.r.inbox, "nicht lesbar") {
		t.Fatalf("Abbruchpfad nicht erreicht: %q", e.r.inbox)
	}
	for i := range e.names {
		if _, err := os.Stat(filepath.Join(e.p1, e.rel(i))); err == nil {
			t.Fatal("Erbin im Abbruchpfad befüllt")
		}
	}
}

// Letzte Prüfung #3: nach einem späteren Erfolg zählt die Datei nicht mehr als „scheitert“.
func TestBadDownloadClearedOnSuccess(t *testing.T) {
	e := newR2(t)
	e.session(1)
	for i := 0; i < 3; i++ {
		e.r.noteBadDownload(tKey, e.names[0], errFileBad)
	}
	rm, _ := openRemote(e.cfg.Cloud)
	ctx := context.Background()
	lines := e.lines(true, false)
	cs := e.fetch(ctx, rm)
	si := readSessionInfo(cs.local, cs.key)
	var fe FileEntry
	for _, x := range loadState(filepath.Join(cs.local, "state.jsonl")) {
		fe = x
	}
	if err := e.r.fetchAudio(ctx, rm, cs, si, fe, lines[0]); err != nil {
		t.Fatal(err)
	}
	if badCountFor(tKey) != 0 || skipBadDownload(tKey, e.names[0]) {
		t.Fatal("Fehlerzähler nach Erfolg nicht zurückgesetzt")
	}
}
