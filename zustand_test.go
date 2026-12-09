package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

func TestDiskMetaAndBackfill(t *testing.T) {
	a, _, serial := fakeDrives(t)
	initLoggerForTest()
	p1 := filepath.Join(a, "CoBiS_Audio")
	serial[a] = "P1"
	decisions = nil
	t.Cleanup(func() { decisions = nil })
	// lokales Ledger: a liegt auf der Platte, b fehlt, c ohne Pfad (alt, erratbar), d verworfen
	writeLedger(t, "S11_x",
		"Data/a.flac\tsha1\t"+filepath.Join("2026", "2026_NEY", "10-12", "a.flac"),
		"Data/b.flac\tsha2\t"+filepath.Join("2026", "2026_NEY", "10-12", "b.flac"),
		"SMMK-S11_20261101_001500.flac\tsha3",
		"Data/d.flac\tsha4\t")
	setDecision("S11_x|Data/d.flac", "discard")
	for _, n := range []string{"a.flac", "SMMK-S11_20261101_001500.flac"} {
		os.MkdirAll(filepath.Join(p1, "2026", "2026_NEY", "10-12"), 0o755)
		os.WriteFile(filepath.Join(p1, "2026", "2026_NEY", "10-12", n), []byte("x"), 0o644)
	}
	// auf der Platte gibt es schon einen Eintrag (darf nicht verloren gehen)
	m0, created, err := ensureDiskMeta(p1, "P1", 1, "")
	if err != nil || !created {
		t.Fatal(err)
	}
	if err := appendDiskLedger(p1, "S11_x", "Data/z.flac", "shaZ", filepath.Join("2026", "z.flac")); err != nil {
		t.Fatal(err)
	}
	m0.LedgerVoll = false
	writeDiskMeta(p1, m0)

	r := &Receiver{sessions: map[string]*RecvSession{}}
	ok, msg := [2]bool{true, false}, [2]string{}
	metas := r.prepareDisks(RecvConfig{Disk1: p1, Disk1ID: "P1"}, &ok, &msg, nil)
	m := metas[0]
	if m == nil || !ok[0] || m.Linie != 1 || !m.LedgerVoll || m.Ausgelassen != 1 || m.PlattenID != m0.PlattenID {
		t.Fatalf("meta: %+v ok=%v %q", m, ok, msg)
	}
	led := loadDiskLedger(p1, "S11_x")
	if len(led) != 4 || led["Data/a.flac"].sha != "sha1" || led["Data/z.flac"].sha != "shaZ" || led["Data/d.flac"].rel != "" || led["Data/b.flac"].sha != "" {
		t.Fatalf("Ledger: %+v", led)
	}
	if led["SMMK-S11_20261101_001500.flac"].rel != filepath.Join("2026", "2026_NEY", "10-12", "SMMK-S11_20261101_001500.flac") {
		t.Fatalf("erratener Pfad: %+v", led)
	}
	raw, _ := os.ReadFile(diskLedgerPath(p1, "S11_x"))
	if strings.Contains(string(raw), `\`) || !strings.Contains(string(raw), "2026/2026_NEY/10-12/a.flac") {
		t.Fatalf("rel nicht mit / geschrieben: %s", raw)
	}
	// zweiter Lauf: gleiche ID, kein neuer Aufbau
	if m2 := r.prepareDisks(RecvConfig{Disk1: p1, Disk1ID: "P1"}, &ok, &msg, nil); m2[0] == nil || m2[0].PlattenID != m.PlattenID {
		t.Fatalf("ID geändert: %+v", m2[0])
	}
	// Prüfungen der Kennungsdatei
	if _, _, err := ensureDiskMeta(p1, "P1", 2, ""); err == nil {
		t.Fatal("falsche Linie nicht erkannt")
	}
	if _, _, err := ensureDiskMeta(p1, "ANDERE", 1, ""); err == nil {
		t.Fatal("falsche Seriennummer nicht erkannt")
	}
	if _, _, err := ensureDiskMeta(p1, "P1", 1, "fremde-id"); err == nil {
		t.Fatal("andere Platten-ID als in der Cloud nicht erkannt")
	}
	other := filepath.Join(a, "Zweiter_Hauptordner")
	os.MkdirAll(other, 0o755)
	if _, _, err := ensureDiskMeta(other, "P1", 1, ""); err == nil || !strings.Contains(err.Error(), "Hauptordner") {
		t.Fatalf("zweiter Hauptordner auf derselben Platte nicht erkannt: %v", err)
	}
	ok = [2]bool{true, false}
	if mm := r.prepareDisks(RecvConfig{Disk1: other, Disk1ID: "P1"}, &ok, &msg, nil); mm[0] != nil || ok[0] {
		t.Fatal("Platte mit unpassender Kennung hätte gesperrt werden müssen")
	}
	// halb geschriebene Kennungsdatei → mit der ID aus der Cloud repariert
	os.WriteFile(filepath.Join(metaDir(p1), diskMetaName), []byte(`{"format":1,"lin`), 0o644)
	m3, created, err := ensureDiskMeta(p1, "P1", 1, m.PlattenID)
	if err != nil || !created || m3.PlattenID != m.PlattenID {
		t.Fatalf("Reparatur: %+v %v", m3, err)
	}
	// Platte ohne Kennungsdatei: nichts anhängen
	bare := filepath.Join(t.TempDir(), "X", "CoBiS_Audio")
	os.MkdirAll(bare, 0o755)
	if err := appendDiskLedger(bare, "S11_x", "f", "s", "r"); err == nil {
		t.Fatal("Ledger ohne Kennungsdatei geschrieben")
	}
}

func stateRemote(t *testing.T) (Remote, RecvConfig) {
	t.Helper()
	dir := t.TempDir()
	acc := Access{URL: "file://" + filepath.ToSlash(dir)}
	rm, err := openRemote(acc)
	if err != nil {
		t.Fatal(err)
	}
	return rm, RecvConfig{Cloud: acc}
}

func davRemoteForTest(t *testing.T) (Remote, RecvConfig) {
	t.Helper()
	dir := t.TempDir()
	srv := httptest.NewServer(&webdav.Handler{FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()})
	t.Cleanup(srv.Close)
	acc := Access{URL: srv.URL}
	rm, err := openRemote(acc)
	if err != nil {
		t.Fatal(err)
	}
	return rm, RecvConfig{Cloud: acc}
}

// asHost: Rechnername und Start-ID für den Test umstellen.
func asHost(name, id string) {
	hostName = func() string { return name }
	myStartID = id
}

func lockTestSetup(t *testing.T) {
	t.Helper()
	initLoggerForTest()
	oldW, oldID, oldH := lockWait, myStartID, hostName
	lockWait = time.Millisecond
	t.Cleanup(func() { lockWait, myStartID, hostName = oldW, oldID, oldH; lock = lockState{} })
	lock = lockState{}
}

func ageLock(t *testing.T, rm Remote, d time.Duration) {
	t.Helper()
	dr, ok := rm.(*dirRemote)
	if !ok {
		t.Skip("nur mit Ordner-Cloud")
	}
	p := filepath.Join(dr.root, filepath.FromSlash(lockPath()))
	os.Chtimes(p, time.Now().Add(-d), time.Now().Add(-d))
}

func TestCloudLockDir(t *testing.T) { lockTestSetup(t); rm, _ := stateRemote(t); testLock(t, rm) }
func TestCloudLockDav(t *testing.T) { lockTestSetup(t); rm, _ := davRemoteForTest(t); testLock(t, rm) }

func testLock(t *testing.T, rm Remote) {
	ctx := context.Background()
	asHost("PC-A", "A1")
	if ok, _, _, err := acquireLock(ctx, rm, false, false); ok || err != nil {
		t.Fatalf("erste Sperre ohne Platte genommen: %v %v", ok, err)
	}
	if ok, _, _, err := acquireLock(ctx, rm, false, true); !ok || err != nil {
		t.Fatalf("erste Sperre mit Platte: %v %v", ok, err)
	}
	if ok, _, _, _ := acquireLock(ctx, rm, false, false); !ok {
		t.Fatal("eigene Sperre nicht mehr aktiv")
	}
	asHost("PC-B", "B1")
	if ok, li, _, err := acquireLock(ctx, rm, false, true); ok || err != nil || li.Rechner != "PC-A" {
		t.Fatalf("B hätte passiv sein müssen: %v %+v %v", ok, li, err)
	}
	// Neustart auf PC-A (neue Start-ID): eigener Rechner → sofort wieder aktiv
	asHost("PC-A", "A2")
	if ok, _, _, _ := acquireLock(ctx, rm, false, false); !ok {
		t.Fatal("Neustart sperrt den eigenen Rechner aus")
	}
	// freigegeben (Programm beendet): nur ein Rechner mit Platte übernimmt
	writeLock(ctx, rm, true)
	asHost("PC-B", "B1")
	if ok, _, _, _ := acquireLock(ctx, rm, false, false); ok {
		t.Fatal("Rechner ohne Platte hat die freigegebene Sperre genommen")
	}
	if ok, _, _, _ := acquireLock(ctx, rm, false, true); !ok {
		t.Fatal("Rechner mit Platte hat die freigegebene Sperre nicht genommen")
	}
	// kaputte Sperre → überschrieben
	rm.PutBytes(ctx, lockPath(), []byte(`{"rech`))
	asHost("PC-C", "C1")
	if ok, _, _, _ := acquireLock(ctx, rm, false, false); ok {
		t.Fatal("kaputte Sperre von Rechner ohne Platte genommen")
	}
	if ok, _, _, err := acquireLock(ctx, rm, false, true); !ok || err != nil {
		t.Fatalf("kaputte Sperre nicht repariert: %v %v", ok, err)
	}
	// Knopf „Hier übernehmen“
	asHost("PC-B", "B1")
	if ok, _, _, _ := acquireLock(ctx, rm, true, false); !ok {
		t.Fatal("Übernehmen per Knopf")
	}
	if _, ok := rm.(*dirRemote); !ok {
		return
	}
	// verwaist (11 min ohne Lebenszeichen laut Server): nur mit Platte übernehmen
	ageLock(t, rm, 11*time.Minute)
	asHost("PC-C", "C2")
	if ok, _, _, _ := acquireLock(ctx, rm, false, false); ok {
		t.Fatal("verwaiste Sperre ohne Platte genommen")
	}
	if ok, _, _, _ := acquireLock(ctx, rm, false, true); !ok {
		t.Fatal("verwaiste Sperre mit Platte nicht genommen")
	}
	// frisch: nicht übernehmen
	asHost("PC-B", "B2")
	if ok, _, _, _ := acquireLock(ctx, rm, false, true); ok {
		t.Fatal("frische Sperre übernommen")
	}
}

// noClockRemote: Server ohne Änderungszeiten → nichts gilt als verwaist.
type noClockRemote struct{ Remote }

func (n noClockRemote) List(ctx context.Context, rel string) ([]RemoteEntry, error) {
	es, err := n.Remote.List(ctx, rel)
	for i := range es {
		if es[i].Name == "uhr.txt" {
			es[i].MTime = time.Time{}
		}
	}
	return es, err
}

func TestLockNoServerClock(t *testing.T) {
	lockTestSetup(t)
	rm0, _ := stateRemote(t)
	ctx := context.Background()
	asHost("PC-A", "A1")
	acquireLock(ctx, rm0, false, true)
	ageLock(t, rm0, time.Hour)
	asHost("PC-B", "B1")
	if ok, _, _, _ := acquireLock(ctx, noClockRemote{rm0}, false, true); ok {
		t.Fatal("ohne Serverzeit übernommen (Rückfall auf die Rechneruhr)")
	}
}

func TestHeartbeatAndKeepState(t *testing.T) {
	lockTestSetup(t)
	_, _, _ = fakeDrives(t)
	rm, cfg := stateRemote(t)
	saveRecvConfig(cfg)
	r := &Receiver{sessions: map[string]*RecvSession{}}
	lock.started = true // keine Lebenszeichen-Schleife im Test
	asHost("PC-A", "A1")
	if ok, m, _ := r.checkLock(cfg, false, true); !ok {
		t.Fatalf("A: %s", m)
	}
	// B übernimmt per Knopf; A merkt es beim nächsten Lebenszeichen und schreibt nichts mehr
	asHost("PC-B", "B1")
	acquireLock(context.Background(), rm, true, true)
	asHost("PC-A", "A1")
	r.heartbeatOnce()
	if lockActive() || lockForeign() != "PC-B" {
		t.Fatalf("A ist nicht passiv geworden: aktiv=%v fremd=%q", lockActive(), lockForeign())
	}
	var li lockInfo
	b, _ := os.ReadFile(filepath.Join(rm.(*dirRemote).root, filepath.FromSlash(lockPath())))
	json.Unmarshal(b, &li)
	if li.StartID != "B1" {
		t.Fatalf("Lebenszeichen hat die Übernahme überschrieben: %+v", li)
	}
	// Cloud-Aussetzer: passiver Rechner bleibt passiv, aktiver bleibt aktiv
	broken := cfg
	f := filepath.Join(t.TempDir(), "keinordner")
	os.WriteFile(f, []byte("x"), 0o644)
	broken.Cloud = Access{URL: "file://" + filepath.ToSlash(f)}
	if ok, _, _ := r.checkLock(broken, false, true); ok {
		t.Fatal("passiver Rechner wird bei Cloud-Aussetzer aktiv")
	}
	asHost("PC-B", "B1")
	if ok, _, _ := r.checkLock(cfg, false, true); !ok {
		t.Fatal("B nicht aktiv")
	}
	if ok, _, _ := r.checkLock(broken, false, true); !ok {
		t.Fatal("aktiver Rechner verliert bei Cloud-Aussetzer seinen Zustand")
	}
	// Beenden: Sperre freigeben
	saveRecvConfig(cfg)
	releaseLock()
	b, _ = os.ReadFile(filepath.Join(rm.(*dirRemote).root, filepath.FromSlash(lockPath())))
	json.Unmarshal(b, &li)
	if !li.Frei || li.Rechner != "PC-B" {
		t.Fatalf("nicht freigegeben: %+v", li)
	}
}

func TestObserverNeverTouchesLock(t *testing.T) {
	lockTestSetup(t)
	rm, cfg := stateRemote(t)
	observer = true
	t.Cleanup(func() { observer = false })
	r := &Receiver{sessions: map[string]*RecvSession{}}
	if ok, _, _ := r.checkLock(cfg, true, true); ok {
		t.Fatal("Beobachter aktiv")
	}
	if es, _ := rm.List(context.Background(), cloudStateDir); len(es) != 0 {
		t.Fatalf("Beobachter hat in die Cloud geschrieben: %+v", es)
	}
}

func TestPassiveReceiverDoesNothing(t *testing.T) {
	a, _, serial := fakeDrives(t)
	lockTestSetup(t)
	rm, cfg := stateRemote(t)
	p1 := filepath.Join(a, "CoBiS_Audio")
	serial[a] = "P1"
	cfg.Disk1, cfg.Disk1ID = p1, "P1"
	saveRecvConfig(cfg)
	asHost("ANDERER", "X1")
	writeLock(context.Background(), rm, false)
	asHost("ICH", "I1")
	r := &Receiver{sessions: map[string]*RecvSession{}}
	r.scanOnce()
	if !strings.Contains(r.inbox, "läuft auf Rechner ANDERER") || lockForeign() != "ANDERER" {
		t.Fatalf("nicht passiv: %q", r.inbox)
	}
	if _, err := os.Stat(filepath.Join(a, "_CoBiS")); err == nil {
		t.Fatal("passiver Rechner hat auf die Platte geschrieben")
	}
	if es, _ := rm.List(context.Background(), cloudStateDir); len(es) != 1 {
		t.Fatalf("passiver Rechner hat in die Cloud geschrieben: %+v", es)
	}
}

func TestRegistryMigrationAndCloudWins(t *testing.T) {
	a, b, serial := fakeDrives(t)
	lockTestSetup(t)
	rm, cfg := stateRemote(t)
	ctx := context.Background()
	p1, p2 := filepath.Join(a, "CoBiS_Audio"), filepath.Join(b, "CoBiS_Audio")
	serial[a] = "P1" // Platte 2 steckt nicht – Migration trotzdem
	cfg.Disk1, cfg.Disk2, cfg.Disk1ID, cfg.Disk2ID = p1, p2, "P1", "P2"
	cfg.Known = map[string]string{"P1": "Platte 1 seit 01.12.2026", "P2": "Platte 2 seit 01.12.2026", "ALT": "Platte 1 seit 01.01.2025"}
	saveRecvConfig(cfg)
	asHost("RALPH", "R1")
	r := &Receiver{sessions: map[string]*RecvSession{}}
	r.scanOnce()
	g, err := fetchRegistry(ctx, rm)
	if err != nil || g.current(1) == nil || g.current(1).Seriennummer != "P1" || g.current(2).Seriennummer != "P2" || g.bySerial("ALT") == nil || g.bySerial("ALT").Aktuell {
		t.Fatalf("Migration: %+v %v", g, err)
	}
	m, err := readDiskMeta(p1)
	if err != nil || g.current(1).PlattenID != m.PlattenID || g.current(1).Hauptordner != "/CoBiS_Audio" && !strings.HasSuffix(g.current(1).Hauptordner, "CoBiS_Audio") {
		t.Fatalf("Platten-ID nicht eingetragen: %+v %v", g.current(1), err)
	}
	if g.current(2).PlattenID != "" {
		t.Fatal("Platte 2 steckt nicht und hat trotzdem eine ID")
	}
	// Ein anderer Rechner hat Platte 2 neu zugeordnet → die Cloud gilt
	g.current(2).Aktuell = false
	g.Platten = append(g.Platten, regDisk{Seriennummer: "P2NEU", Linie: 2, Aktuell: true, Seit: "Platte 2 seit 05.12.2026"})
	putRegistry(ctx, rm, g)
	r.scanOnce()
	if c := loadRecvConfig(); c.Disk2ID != "P2NEU" || c.Known["P2"] == "" {
		t.Fatalf("Cloud-Zuordnung nicht übernommen: %+v", c)
	}
}

func TestPublishStateNoReupload(t *testing.T) {
	a, _, serial := fakeDrives(t)
	lockTestSetup(t)
	rm, _ := stateRemote(t)
	ctx := context.Background()
	p1 := filepath.Join(a, "CoBiS_Audio")
	serial[a] = "P1"
	writeLedger(t, "S11_x", "Data/a.flac\tsha1\tY/a.flac")
	os.MkdirAll(filepath.Join(p1, "Y"), 0o755)
	os.WriteFile(filepath.Join(p1, "Y", "a.flac"), []byte("x"), 0o644)
	decisions = nil
	t.Cleanup(func() { decisions = nil })
	setDecision("k|lokal", "keep2")
	rm.PutBytes(ctx, cloudStateDir+"/entscheidungen.json", []byte(`{"k|cloud":"discard"}`))
	r := &Receiver{sessions: map[string]*RecvSession{}}
	ok, msg := [2]bool{true, false}, [2]string{}
	metas := r.prepareDisks(RecvConfig{Disk1: p1, Disk1ID: "P1"}, &ok, &msg, nil)
	publishState(ctx, rm, metas, [2]string{p1, ""})
	root := filepath.Join(rm.(*dirRemote).root, filepath.FromSlash(cloudStateDir))
	mir := filepath.Join(root, "ledger", metas[0].PlattenID, safeName("S11_x")+diskLedgerExt)
	loc := filepath.Join(root, "lokal", hostName(), safeName("S11_x")+".jsonl")
	stamp := map[string]time.Time{}
	for _, p := range []string{mir, loc} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("fehlt in der Cloud: %v", err)
		}
		stamp[p] = fi.ModTime()
	}
	time.Sleep(20 * time.Millisecond)
	if getDecision("k|cloud") != "discard" {
		t.Fatal("Entscheidung aus der Cloud nicht übernommen")
	}
	var dc map[string]string
	b, _ := os.ReadFile(filepath.Join(root, "entscheidungen.json"))
	json.Unmarshal(b, &dc)
	if dc["k|lokal"] != "keep2" || dc["k|cloud"] != "discard" {
		t.Fatalf("Entscheidungen nicht zusammengeführt: %v", dc)
	}
	// „Neustart“: nichts Unverändertes wird erneut hochgeladen
	publishState(ctx, rm, metas, [2]string{p1, ""})
	for _, p := range []string{mir, loc} {
		if fi, _ := os.Stat(p); !fi.ModTime().Equal(stamp[p]) {
			t.Fatalf("unverändert, aber erneut hochgeladen: %s", p)
		}
	}
	// neuer Eintrag → Spiegel wird aktualisiert
	appendDiskLedger(p1, "S11_x", "Data/b.flac", "sha2", "Y/b.flac")
	publishState(ctx, rm, metas, [2]string{p1, ""})
	if fi, _ := os.Stat(mir); fi.ModTime().Equal(stamp[mir]) {
		t.Fatal("geänderter Spiegel nicht hochgeladen")
	}
	mm, err := loadMirrors(ctx, rm, metas[0].PlattenID)
	if err != nil || mm[safeName("S11_x")]["Data/b.flac"].sha != "sha2" {
		t.Fatalf("Spiegel lesen: %v %v", mm, err)
	}
}

func TestSettingsOnSecondMachineKeepCloudAssignment(t *testing.T) {
	a, b, serial := fakeDrives(t)
	lockTestSetup(t)
	rm, cfg := stateRemote(t)
	ctx := context.Background()
	p1, p2 := filepath.Join(a, "CoBiS_Audio"), filepath.Join(b, "CoBiS_Audio")
	g := &registry{Format: registryFormat, Platten: []regDisk{
		{Seriennummer: "P1", Linie: 1, Aktuell: true, PlattenID: "id1"},
		{Seriennummer: "P2", Linie: 2, Aktuell: true, PlattenID: "id2"},
		{Seriennummer: "ALT", Linie: 1}}}
	putRegistry(ctx, rm, g)
	// neuer Rechner: nur Cloud-Zugang, Ralph wählt nur Platte 1
	saveRecvConfig(RecvConfig{Cloud: cfg.Cloud})
	serial[a] = "P1"
	if err := saveRecvSettings(RecvConfig{Disk1: p1}, "", false, ""); err != nil {
		t.Fatal(err)
	}
	g2, _ := fetchRegistry(ctx, rm)
	if g2.current(2) == nil || g2.current(2).Seriennummer != "P2" || g2.current(1).PlattenID != "id1" {
		t.Fatalf("Cloud-Zuordnung verändert: %+v", g2)
	}
	if c := loadRecvConfig(); c.Disk1ID != "P1" || c.Disk2ID != "P2" || c.Known["ALT"] == "" {
		t.Fatalf("lokal: %+v", c)
	}
	// vertauscht gewählt → abgelehnt
	serial[b] = "P2"
	if err := saveRecvSettings(RecvConfig{Disk1: p2, Disk2: p1}, "", false, ""); err == nil {
		t.Fatal("vertauschte Platten auf dem Zweitrechner angenommen")
	}
	// Beobachter speichert nur den Cloud-Zugang
	observer = true
	t.Cleanup(func() { observer = false })
	if err := saveRecvSettings(RecvConfig{Disk1: p2}, "", false, ""); err != nil {
		t.Fatal(err)
	}
	g3, _ := fetchRegistry(ctx, rm)
	if !g3.sameContent(g2) {
		t.Fatal("Beobachter hat die Zuordnung verändert")
	}
}

func TestNoMigrationWithoutDisk(t *testing.T) {
	_, _, _ = fakeDrives(t)
	lockTestSetup(t)
	rm, cfg := stateRemote(t)
	cfg.Disk1ID = "TEST1" // Testrechner mit eigener (nicht angeschlossener) Platte
	saveRecvConfig(cfg)
	asHost("TESTPC", "T1")
	r := &Receiver{sessions: map[string]*RecvSession{}}
	r.scanOnce()
	if _, err := fetchRegistry(context.Background(), rm); !errors.Is(err, errNotFound) {
		t.Fatalf("Rechner ohne Platte hat platten.json angelegt: %v", err)
	}
	if lockActive() {
		t.Fatal("Rechner ohne Platte hat die Sperre genommen")
	}
}
