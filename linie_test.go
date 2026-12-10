package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

const tKey = "S10_Spiekeroog_2026-11-14_SMMK10-S10"

// r2Env: zwei Laufwerke (A = Platte 1, B = Platte 2), Cloud-Ordner, Empfänger.
type r2Env struct {
	t           *testing.T
	a, b        string // Laufwerke
	p1, p2      string // Hauptordner
	serial      map[string]string
	cloud       string // Cloud-Ordner (Wurzel)
	cfg         RecvConfig
	r           *Receiver
	names, shas []string
	sizes       []int64
}

func newR2(t *testing.T) *r2Env {
	t.Helper()
	a, b, serial := fakeDrives(t)
	lockTestSetup(t)
	oldRes, oldTmp := diskReserve, tempRoot
	diskReserve = 0
	tmpDir := t.TempDir()
	tempRoot = func() string { return tmpDir }
	t.Cleanup(func() { diskReserve, tempRoot = oldRes, oldTmp; decisions = nil })
	decisions = nil
	asHost("RALPH", "R1")
	steppingClock(t)
	resetCaches()
	e := &r2Env{t: t, a: a, b: b, serial: serial, p1: filepath.Join(a, "CoBiS_Audio"), p2: filepath.Join(b, "CoBiS_Audio")}
	e.cloud = t.TempDir()
	e.cfg = RecvConfig{Disk1: e.p1, Disk2: e.p2, Disk1ID: "P1", Disk2ID: "P2", Cloud: Access{URL: "file://" + filepath.ToSlash(e.cloud)}}
	saveRecvConfig(e.cfg)
	serial[a], serial[b] = "P1", "P2"
	e.r = &Receiver{sessions: map[string]*RecvSession{}}
	return e
}

// session legt eine fertige Übertragung mit n Dateien in der Cloud an.
func (e *r2Env) session(n int) {
	dir := filepath.Join(e.cloud, "S10", tKey)
	os.MkdirAll(filepath.Join(dir, "audio"), 0o755)
	os.MkdirAll(filepath.Join(dir, "logs"), 0o755)
	os.WriteFile(filepath.Join(dir, "logs", "SMMK10-S10_Summary.txt"), []byte("2026-11-14,x\n"), 0o644)
	var st strings.Builder
	e.names, e.shas, e.sizes = nil, nil, nil
	for i := 0; i < n; i++ {
		name := "SMMK10-S10_2026111" + string(rune('0'+i)) + "_001500.flac"
		data := []byte(strings.Repeat("flac"+name, 50))
		os.WriteFile(filepath.Join(dir, "audio", name), data, 0o644)
		h := sha256.Sum256(data)
		sum := hex.EncodeToString(h[:])
		b, _ := json.Marshal(FileEntry{Rel: "Data/" + strings.TrimSuffix(name, ".flac") + ".wav", Status: "ok", Flac: name, Bytes: int64(len(data)), SHA256: sum})
		st.Write(append(b, '\n'))
		e.names, e.shas, e.sizes = append(e.names, name), append(e.shas, sum), append(e.sizes, int64(len(data)))
	}
	os.WriteFile(filepath.Join(dir, "state.jsonl"), []byte(st.String()), 0o644)
	b, _ := json.Marshal(statusFile{statusMeta: statusMeta{Station: "S10", StationName: "Spiekeroog", Fingerprint: "fpTest"}, Phase: "done", TotalFiles: n, LastFile: "19.11.2026 00:15"})
	os.WriteFile(filepath.Join(dir, "status.json"), b, 0o644)
}

func (e *r2Env) cloudAudio(i int) string {
	return filepath.Join(e.cloud, "S10", tKey, "audio", e.names[i])
}

func (e *r2Env) rel(i int) string {
	return filepath.Join("2026", "2026_SPI", "10-12", e.names[i])
}

// scan: zwei Durchläufe – gelöscht wird in der Cloud erst im Durchlauf nach dem Sichern.
func (e *r2Env) scan() { e.t.Helper(); e.r.scanOnce(); e.r.scanOnce() }

// steppingClock: jede Abfrage der Uhr 2 s später (Ledger-Zeiten, Durchlaufbeginn).
func steppingClock(t *testing.T) {
	base := time.Now()
	var n int64
	old := timeNow
	timeNow = func() time.Time { return base.Add(time.Duration(atomic.AddInt64(&n, 1)) * 2 * time.Second) }
	t.Cleanup(func() { timeNow = old })
}

func (e *r2Env) sess() RecvSession {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	if s := e.r.sessions[tKey]; s != nil {
		return *s
	}
	return RecvSession{}
}

func noLaden(t *testing.T, roots ...string) {
	t.Helper()
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && (strings.HasSuffix(p, ".laden") || strings.HasSuffix(p, ".part")) {
				t.Errorf("Rest einer abgebrochenen Kopie: %s", p)
			}
			return nil
		})
	}
}

func TestDirectToDisk1BothAttached(t *testing.T) {
	e := newR2(t)
	e.session(3)
	e.scan()
	for i := range e.names {
		if !sumMatches(filepath.Join(e.p1, e.rel(i)), e.shas[i]) || !sumMatches(filepath.Join(e.p2, e.rel(i)), e.shas[i]) {
			t.Fatalf("Datei %d nicht auf beiden Platten", i)
		}
		if _, err := os.Stat(e.cloudAudio(i)); !os.IsNotExist(err) {
			t.Fatalf("Datei %d nicht in der Cloud gelöscht", i)
		}
	}
	for _, p := range []string{e.p1, e.p2} {
		if l := loadDiskLedger(p, tKey); len(l) != 3 || l[e.names[0]].rel != e.rel(0) {
			t.Fatalf("Ledger %s: %+v", p, l)
		}
	}
	s := e.sess()
	if s.Secured != 3 || s.Secured1 != 3 || s.Secured2 != 3 || s.Both != 3 || !s.Complete {
		t.Fatalf("Zählung: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(e.cloud, "S10", tKey, "quittung.json")); err != nil {
		t.Fatal("keine Quittung in der Cloud")
	}
	// Logs auf beiden Platten, kein Zwischenspeicher neben der Platte
	if m, _ := filepath.Glob(filepath.Join(e.p2, "2026", "2026_SPI", "*Summary.txt")); len(m) != 1 {
		t.Fatalf("Log nicht auf Platte 2: %v", m)
	}
	if _, err := os.Stat(filepath.Join(e.a, "_CoBiS_Zwischenspeicher")); err == nil {
		t.Fatal("Zwischenspeicher angelegt")
	}
	noLaden(t, e.p1, e.p2)
}

func TestOnlyDisk2(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.serial[e.a] = "" // Platte 1 steckt nicht
	os.RemoveAll(e.p1)
	e.scan()
	for i := range e.names {
		if !sumMatches(filepath.Join(e.p2, e.rel(i)), e.shas[i]) {
			t.Fatalf("Datei %d nicht auf Platte 2", i)
		}
		if _, err := os.Stat(e.cloudAudio(i)); !os.IsNotExist(err) {
			t.Fatalf("Datei %d nicht gelöscht (eine Platte genügt)", i)
		}
	}
	s := e.sess()
	if s.Secured != 2 || s.Secured2 != 2 || s.Secured1 != 0 || s.Both != 0 || s.Complete {
		t.Fatalf("Zählung: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(e.cloud, "S10", tKey, "quittung.json")); err != nil {
		t.Fatal("Quittung fehlt, obwohl alles auf einer Platte liegt")
	}
	// Platte 1 war seit dem Update nie angeschlossen → ihr Stand ist unbekannt (keine Warnflut)
	if e.r.singles.Bekannt {
		t.Fatalf("Einzelkopien trotz unbekannter Platte 1: %+v", e.r.singles)
	}
	// Platte 1 kommt wieder → Abgleich, auch ohne Internet
	os.MkdirAll(e.p1, 0o755)
	e.serial[e.a] = "P1"
	cfg := loadRecvConfig()
	f := filepath.Join(t.TempDir(), "keinordner")
	os.WriteFile(f, []byte("x"), 0o644)
	cfg.Cloud = Access{URL: "file://" + filepath.ToSlash(f)}
	saveRecvConfig(cfg)
	lock = lockState{} // Neustart ohne Internet: Sperre unklar
	e.scan()
	for i := range e.names {
		if !sumMatches(filepath.Join(e.p1, e.rel(i)), e.shas[i]) {
			t.Fatalf("Abgleich ohne Internet: Datei %d fehlt auf Platte 1", i)
		}
	}
	if l := loadDiskLedger(e.p1, tKey); len(l) != 2 {
		t.Fatalf("Ledger Platte 1 nach Abgleich: %+v", l)
	}
	if !e.r.singles.Bekannt || e.r.singles.Nur1+e.r.singles.Nur2 != 0 {
		t.Fatalf("Einzelkopien nach Abgleich: %+v", e.r.singles)
	}
	// Platte 2 fehlt jetzt, Spiegel ist bekannt → neue Datei zählt als Einzelkopie
	cfg.Cloud = e.cfg.Cloud
	saveRecvConfig(cfg)
	e.serial[e.b] = ""
	e.session(3)
	e.scan()
	if !e.r.singles.Bekannt || e.r.singles.Nur1 != 1 || e.r.singles.Aelteste == "" {
		t.Fatalf("Einzelkopie nicht gezählt: %+v", e.r.singles)
	}
}

func TestWrongShaNoEntryNoDelete(t *testing.T) {
	e := newR2(t)
	e.session(1)
	os.WriteFile(e.cloudAudio(0), []byte(strings.Repeat("x", int(e.sizes[0]))), 0o644) // gleiche Größe, falscher Inhalt
	e.scan()
	if _, err := os.Stat(filepath.Join(e.p1, e.rel(0))); err == nil {
		t.Fatal("falsche Datei auf die Platte gelegt")
	}
	if l := loadDiskLedger(e.p1, tKey); len(l) != 0 {
		t.Fatalf("Ledger-Eintrag trotz falscher Prüfsumme: %+v", l)
	}
	if _, err := os.Stat(e.cloudAudio(0)); err != nil {
		t.Fatal("Cloud-Datei trotz falscher Prüfsumme gelöscht")
	}
	if _, err := os.Stat(filepath.Join(e.cloud, "S10", tKey, "quittung.json")); err == nil {
		t.Fatal("Quittung trotz fehlender Datei")
	}
	noLaden(t, e.p1, e.p2)
}

// failRemote: Download bricht nach ein paar Bytes ab.
type failRemote struct{ Remote }

func (f failRemote) Get(ctx context.Context, rel string, w io.Writer) error {
	if strings.Contains(rel, "/audio/") {
		w.Write([]byte("halb"))
		return errors.New("Verbindung abgebrochen")
	}
	return f.Remote.Get(ctx, rel, w)
}

func TestAbortedDownload(t *testing.T) {
	e := newR2(t)
	e.session(1)
	rm, _ := openRemote(e.cfg.Cloud)
	ctx := context.Background()
	lines := e.lines(true, true)
	cs := e.fetch(ctx, rm)
	si := readSessionInfo(cs.local, cs.key)
	st := loadState(filepath.Join(cs.local, "state.jsonl"))
	var fe FileEntry
	for _, x := range st {
		fe = x
	}
	if err := e.r.fetchAudio(ctx, failRemote{rm}, cs, si, fe, lines[0]); err == nil {
		t.Fatal("Abbruch nicht gemeldet")
	}
	if _, err := os.Stat(filepath.Join(e.p1, e.rel(0))); err == nil {
		t.Fatal("abgebrochene Datei liegt unter dem endgültigen Namen")
	}
	if lines[0].has(tKey, fe.Flac, fe.SHA256) {
		t.Fatal("Ledger-Eintrag nach Abbruch")
	}
	if _, err := os.Stat(e.cloudAudio(0)); err != nil {
		t.Fatal("Cloud-Datei nach Abbruch weg")
	}
}

// lines: Linien wie im Durchlauf (Kennungsdateien anlegen).
func (e *r2Env) lines(ok1, ok2 bool) [2]*archLine {
	ok, msg := [2]bool{ok1, ok2}, [2]string{}
	metas := e.r.prepareDisks(e.cfg, &ok, &msg, nil)
	return e.r.buildLines(e.cfg, ok, metas)
}

func (e *r2Env) fetch(ctx context.Context, rm Remote) *cloudSession {
	ss, err := e.r.fetchSessions(ctx, rm)
	if err != nil || len(ss) != 1 {
		e.t.Fatalf("Sitzungen: %v %v", ss, err)
	}
	return ss[0]
}

func TestNoDeleteWithoutFileOrAfterSwap(t *testing.T) {
	e := newR2(t)
	e.session(2)
	rm, _ := openRemote(e.cfg.Cloud)
	ctx := context.Background()
	lines := e.lines(true, false)
	lines[1].ok = false
	cs := e.fetch(ctx, rm)
	e.r.checkLock(e.cfg, false, true)
	// Ledger sagt „liegt da“, die Datei fehlt aber → nicht löschen
	lines[0].record(tKey, e.names[0], e.shas[0], e.rel(0))
	e.r.cleanupCloud(ctx, rm, []*cloudSession{cs}, lines, timeNow())
	if _, err := os.Stat(e.cloudAudio(0)); err != nil {
		t.Fatal("gelöscht, obwohl die Datei auf der Platte fehlt")
	}
	// … und wird erneut geladen
	if e.r.downloadAudio(ctx, rm, cs, lines, 1e12); !sumMatches(filepath.Join(e.p1, e.rel(0)), e.shas[0]) {
		t.Fatal("fehlende Datei nicht neu geladen")
	}
	// Platte mitten im Durchlauf getauscht → nichts löschen
	e.serial[e.a] = "FREMD"
	e.r.cleanupCloud(ctx, rm, []*cloudSession{cs}, lines, timeNow())
	for i := range e.names {
		if _, err := os.Stat(e.cloudAudio(i)); err != nil {
			t.Fatalf("nach Plattentausch gelöscht: %d", i)
		}
	}
	if lines[0].ok {
		t.Fatal("getauschte Platte nicht als weg markiert")
	}
	// Spiegel einer abwesenden Platte ist nie Grundlage zum Löschen
	mir := &archLine{n: 2, mirror: map[string]map[string]ledgerEntry{safeName(tKey): {e.names[1]: {sha: e.shas[1], rel: e.rel(1)}}}}
	e.r.cleanupCloud(ctx, rm, []*cloudSession{cs}, [2]*archLine{lines[0], mir}, timeNow())
	if _, err := os.Stat(e.cloudAudio(1)); err != nil {
		t.Fatal("aufgrund eines Spiegels gelöscht")
	}
}

func TestConflictKeep2AndSamePathOnDisk2(t *testing.T) {
	e := newR2(t)
	e.session(1)
	// auf Platte 1 liegt unter gleichem Namen schon eine andere Datei
	dst := filepath.Join(e.p1, e.rel(0))
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(dst, []byte("andere Aufnahme"), 0o644)
	e.serial[e.b] = "" // nur Platte 1
	e.scan()
	if len(e.r.conflicts) != 1 {
		t.Fatalf("Konflikt nicht gemeldet: %+v", e.r.conflicts)
	}
	if _, err := os.Stat(e.cloudAudio(0)); err != nil {
		t.Fatal("Cloud-Datei trotz offenem Konflikt gelöscht")
	}
	for id := range e.r.conflicts {
		setDecision(id, "keep2")
	}
	e.scan()
	alt := strings.TrimSuffix(e.rel(0), ".flac") + "_2.flac"
	if !sumMatches(filepath.Join(e.p1, alt), e.shas[0]) || loadDiskLedger(e.p1, tKey)[e.names[0]].rel != alt {
		t.Fatal("nicht als _2 gesichert")
	}
	if _, err := os.Stat(e.cloudAudio(0)); !os.IsNotExist(err) {
		t.Fatal("nach Entscheidung nicht gelöscht")
	}
	if len(e.r.conflicts) != 0 {
		t.Fatalf("Konflikt nach Entscheidung noch offen: %+v", e.r.conflicts)
	}
	// Platte 2 kommt dazu → gleicher Pfad (_2) auch dort
	e.serial[e.b] = "P2"
	e.scan()
	if !sumMatches(filepath.Join(e.p2, alt), e.shas[0]) || loadDiskLedger(e.p2, tKey)[e.names[0]].rel != alt {
		t.Fatal("Abgleich nicht unter demselben Pfad (_2)")
	}
	if _, err := os.Stat(filepath.Join(e.p2, e.rel(0))); err == nil {
		t.Fatal("auf Platte 2 unter dem ursprünglichen Namen abgelegt")
	}
}

func TestReconcileBadSourceNotCopied(t *testing.T) {
	e := newR2(t)
	lines := e.lines(true, true)
	rel := filepath.Join("2026", "x.flac")
	os.MkdirAll(filepath.Join(e.p1, "2026"), 0o755)
	os.WriteFile(filepath.Join(e.p1, rel), []byte("kaputt"), 0o644)
	lines[0].record("S1_k", "x.flac", "0000", rel)
	if more := e.r.reconcile(lines, nil); more {
		t.Fatal("Abgleich meldet Rest")
	}
	if _, err := os.Stat(filepath.Join(e.p2, rel)); err == nil {
		t.Fatal("Datei mit falscher Prüfsumme kopiert")
	}
	if lines[1].has("S1_k", "x.flac", "0000") {
		t.Fatal("eingetragen trotz falscher Quelle")
	}
}

func TestDefektOriginals(t *testing.T) {
	e := newR2(t)
	e.session(1)
	d := filepath.Join(e.cloud, "S10", tKey, "defekt")
	os.MkdirAll(d, 0o755)
	os.WriteFile(filepath.Join(d, "SMMK10-S10_20261110_001500.wav"), []byte("RIFFkaputt"), 0o644)
	e.serial[e.b] = ""
	e.scan()
	want := filepath.Join(e.a, "defekte Files", "2026", "2026_SPI", "10-12", "SMMK10-S10_20261110_001500.wav")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("defektes Original nicht auf Platte 1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d, "SMMK10-S10_20261110_001500.wav")); !os.IsNotExist(err) {
		t.Fatal("defektes Original nicht in der Cloud gelöscht")
	}
	e.serial[e.b] = "P2"
	e.scan()
	if _, err := os.Stat(filepath.Join(e.b, "defekte Files", "2026", "2026_SPI", "10-12", "SMMK10-S10_20261110_001500.wav")); err != nil {
		t.Fatalf("defektes Original nicht per Abgleich auf Platte 2: %v", err)
	}
}

func TestValidRel(t *testing.T) {
	for rel, ok := range map[string]bool{
		filepath.Join("2026", "a.flac"):               true,
		filepath.Join("..", "defekte Files", "a.wav"): true,
		filepath.Join("..", "..", "x"):                false,
		"":                                            false,
		string(filepath.Separator) + "abs":            false,
	} {
		if validRel(rel) != ok {
			t.Errorf("validRel(%q) = %v", rel, !ok)
		}
	}
}

func TestComputeSingles(t *testing.T) {
	l1 := &archLine{n: 1, mirror: map[string]map[string]ledgerEntry{"k": {
		"a": {sha: "1", rel: "a", zeit: "2026-11-01T00:00:00Z"},
		"b": {sha: "2", rel: "b", zeit: "2026-12-01T00:00:00Z"},
		"v": {sha: "3"}, // verworfen
	}}}
	l2 := &archLine{n: 2, mirror: map[string]map[string]ledgerEntry{"k": {
		"b": {sha: "2", rel: "b"},
		"c": {sha: "4", rel: "c", zeit: "2026-10-01T00:00:00Z"},
	}}}
	st := computeSingles([2]*archLine{l1, l2})
	if !st.Bekannt || st.Nur1 != 1 || st.Nur2 != 1 || st.Aelteste != "2026-10-01T00:00:00Z" {
		t.Fatalf("%+v", st)
	}
	if st := computeSingles([2]*archLine{l1, {n: 2}}); st.Bekannt {
		t.Fatal("unbekannte Platte 2 als bekannt gezählt")
	}
	_ = time.Now
}

func TestDirectDownloadWebDAV(t *testing.T) {
	e := newR2(t)
	srv := httptest.NewServer(&webdav.Handler{FileSystem: webdav.Dir(e.cloud), LockSystem: webdav.NewMemLS()})
	t.Cleanup(srv.Close)
	e.cfg.Cloud = Access{URL: srv.URL}
	saveRecvConfig(e.cfg)
	e.session(2)
	e.serial[e.b] = ""
	e.scan()
	for i := range e.names {
		if !sumMatches(filepath.Join(e.p1, e.rel(i)), e.shas[i]) {
			t.Fatalf("Datei %d fehlt", i)
		}
		if _, err := os.Stat(e.cloudAudio(i)); !os.IsNotExist(err) {
			t.Fatalf("Datei %d nicht gelöscht", i)
		}
	}
	if _, err := os.Stat(filepath.Join(e.cloud, ".cobis", "empfaenger", "platten.json")); err != nil {
		t.Fatal("platten.json fehlt")
	}
	if _, err := os.Stat(filepath.Join(e.cloud, ".cobis", "empfaenger", "sperre.json")); err != nil {
		t.Fatal("sperre.json fehlt")
	}
	// verwaiste Sperre über WebDAV (Zeit laut Server)
	asHost("PC-B", "B1")
	rm, _ := openRemote(e.cfg.Cloud)
	old := time.Now().Add(-11 * time.Minute)
	os.Chtimes(filepath.Join(e.cloud, ".cobis", "empfaenger", "sperre.json"), old, old)
	if ok, _, _, _ := acquireLock(context.Background(), rm, false, true); !ok {
		t.Fatal("verwaiste Sperre über WebDAV nicht übernommen")
	}
}

func TestDeleteOnlyInNextRun(t *testing.T) {
	e := newR2(t)
	e.session(1)
	e.r.scanOnce()
	if !sumMatches(filepath.Join(e.p1, e.rel(0)), e.shas[0]) {
		t.Fatal("nicht gesichert")
	}
	if _, err := os.Stat(e.cloudAudio(0)); err != nil {
		t.Fatal("im selben Durchlauf gelöscht, in dem gesichert wurde")
	}
	e.r.scanOnce()
	if _, err := os.Stat(e.cloudAudio(0)); !os.IsNotExist(err) {
		t.Fatal("im nächsten Durchlauf nicht gelöscht")
	}
}

// Fable R2 #1: „Überschreiben“ darf eine schon gesicherte Datei (andere Übertragung, gleicher
// Name) nie zerstören – weder beim Laden noch im Abgleich.
func TestOverwriteNeverDestroysSecuredFile(t *testing.T) {
	e := newR2(t)
	lines := e.lines(true, true)
	rel := filepath.Join("2026", "x.flac")
	a, b := []byte("Aufnahme A"), []byte("Aufnahme B")
	ha, hb := sha256.Sum256(a), sha256.Sum256(b)
	sa, sb := hex.EncodeToString(ha[:]), hex.EncodeToString(hb[:])
	os.MkdirAll(filepath.Join(e.p1, "2026"), 0o755)
	os.MkdirAll(filepath.Join(e.p2, "2026"), 0o755)
	os.WriteFile(filepath.Join(e.p1, rel), a, 0o644)
	os.WriteFile(filepath.Join(e.p2, rel), b, 0o644)
	lines[0].record("S1_a", "x.flac", sa, rel)
	lines[1].record("S2_b", "x.flac", sb, rel)
	e.r.beginConflicts()
	e.r.reconcile(lines, nil)
	e.r.endConflicts()
	if len(e.r.conflicts) != 2 {
		t.Fatalf("Konflikte: %+v", e.r.conflicts)
	}
	for id := range e.r.conflicts {
		setDecision(id, "overwrite")
	}
	e.r.beginConflicts()
	e.r.reconcile(lines, nil)
	e.r.endConflicts()
	if got, _ := os.ReadFile(filepath.Join(e.p2, rel)); string(got) != string(b) {
		t.Fatal("gesicherte Datei auf Platte 2 überschrieben")
	}
	if got, _ := os.ReadFile(filepath.Join(e.p1, rel)); string(got) != string(a) {
		t.Fatal("gesicherte Datei auf Platte 1 überschrieben")
	}
	alt := strings.TrimSuffix(rel, ".flac") + "_2.flac"
	if !sumMatches(filepath.Join(e.p2, alt), sa) || !sumMatches(filepath.Join(e.p1, alt), sb) {
		t.Fatal("statt Überschreiben nicht als _2 abgelegt")
	}
}

// Fable R2 #2/#3: Entscheidung gilt nur für genau diesen Inhalt; ältere Fassung bleibt im Ledger.
func TestDecisionBoundToContentAndOldVersionKept(t *testing.T) {
	e := newR2(t)
	e.session(1)
	e.serial[e.b] = ""
	e.scan()
	old := e.shas[0]
	// Helfer wandelt neu um: gleicher Name, anderer Inhalt
	dir := filepath.Join(e.cloud, "S10", tKey)
	data := []byte(strings.Repeat("NEU", 100))
	h := sha256.Sum256(data)
	newSHA := hex.EncodeToString(h[:])
	os.WriteFile(filepath.Join(dir, "audio", e.names[0]), data, 0o644)
	st, _ := json.Marshal(FileEntry{Rel: "Data/x.wav", Status: "ok", Flac: e.names[0], Bytes: int64(len(data)), SHA256: newSHA})
	os.WriteFile(filepath.Join(dir, "state.jsonl"), append(st, '\n'), 0o644)
	setDecision(e.names[0], "discard") // irgendeine alte Entscheidung ohne Prüfsumme
	setDecision(tKey+"|"+e.names[0], "discard")
	e.scan()
	if len(e.r.conflicts) != 1 {
		t.Fatalf("alte Entscheidung hat still gegriffen: %+v", e.r.conflicts)
	}
	if _, err := os.Stat(filepath.Join(dir, "audio", e.names[0])); err != nil {
		t.Fatal("neue Fassung ohne Entscheidung gelöscht")
	}
	for id := range e.r.conflicts {
		setDecision(id, "keep2")
	}
	e.scan()
	l := loadDiskLedger(e.p1, tKey)
	if l[e.names[0]].sha != newSHA || l[e.names[0]+"#"+shortSHA(old)].rel != e.rel(0) {
		t.Fatalf("alte Fassung nicht im Ledger behalten: %+v", l)
	}
	e.serial[e.b] = "P2"
	e.scan()
	if !sumMatches(filepath.Join(e.p2, e.rel(0)), old) {
		t.Fatal("alte Fassung nicht auf Platte 2 abgeglichen")
	}
}

// Fable R2 #6: unbekannte Platte → Zählung bleibt, „komplett“ kippt nicht, keine Meldungsflut.
func TestCompleteStableWhenLineUnknown(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.scan()
	if !e.sess().Complete {
		t.Fatal("nicht komplett")
	}
	n := len(e.r.events)
	// Platte 2 ab, Spiegel in der Cloud nicht lesbar
	e.serial[e.b] = ""
	os.RemoveAll(filepath.Join(e.cloud, ".cobis", "empfaenger", "ledger"))
	os.WriteFile(filepath.Join(e.cloud, ".cobis", "empfaenger", "ledger"), []byte("x"), 0o644)
	mirrorCache = map[string]map[string]mirrorFile{}
	e.scan()
	if s := e.sess(); !s.Complete || s.Both != 2 {
		t.Fatalf("Stand gekippt: %+v", s)
	}
	for _, ev := range e.r.events[n:] {
		if ev.Kind == "komplett" || ev.Kind == "backup" {
			t.Fatalf("Meldung trotz unbekannter Platte: %+v", ev)
		}
	}
}

// Fable R2 #9: gleichnamige Dateien in Unterordnern einer Übertragung.
func TestSameBaseNameInSubfolders(t *testing.T) {
	e := newR2(t)
	dir := filepath.Join(e.cloud, "S10", tKey)
	var st strings.Builder
	for i, sub := range []string{"A", "B"} {
		data := []byte(strings.Repeat(sub, 300+i))
		h := sha256.Sum256(data)
		os.MkdirAll(filepath.Join(dir, "audio", sub), 0o755)
		os.WriteFile(filepath.Join(dir, "audio", sub, "SMMK10-S10_20261110_001500.flac"), data, 0o644)
		b, _ := json.Marshal(FileEntry{Rel: sub + "/x.wav", Status: "ok", Flac: sub + "/SMMK10-S10_20261110_001500.flac", Bytes: int64(len(data)), SHA256: hex.EncodeToString(h[:])})
		st.Write(append(b, '\n'))
	}
	os.WriteFile(filepath.Join(dir, "state.jsonl"), []byte(st.String()), 0o644)
	sb, _ := json.Marshal(statusFile{statusMeta: statusMeta{Station: "S10"}, Phase: "done", TotalFiles: 2})
	os.WriteFile(filepath.Join(dir, "status.json"), sb, 0o644)
	e.scan()
	if len(e.r.conflicts) != 1 {
		t.Fatalf("zweite gleichnamige Datei: %+v", e.r.conflicts)
	}
	noLaden(t, e.p1, e.p2)
}

// resetCaches: Zwischenspeicher im Programm zwischen Tests leeren.
func resetCaches() {
	badMu.Lock()
	badDown = map[string]*badDownload{}
	badMu.Unlock()
	confMu.Lock()
	confCache = map[string]knownConflict{}
	confMu.Unlock()
	mirrorMu.Lock()
	mirrorCache = map[string]map[string]mirrorFile{}
	mirrorMu.Unlock()
}

// Schlussprüfung #1: auch nach über 10 min Durchlauf wird erst im nächsten Durchlauf gelöscht.
func TestNoDeleteInSameLongRun(t *testing.T) {
	e := newR2(t)
	lines := e.lines(true, false)
	rel := filepath.Join("2026", "y.flac")
	os.MkdirAll(filepath.Join(e.p1, "2026"), 0o755)
	os.WriteFile(filepath.Join(e.p1, rel), []byte("abc"), 0o644)
	start := time.Now()
	old := timeNow
	t.Cleanup(func() { timeNow = old })
	timeNow = func() time.Time { return start.Add(20 * time.Minute) }
	lines[0].record("S1_k", "y.flac", "sha", rel) // 20 min nach Durchlaufbeginn gesichert
	timeNow = func() time.Time { return start.Add(21 * time.Minute) }
	if securedOnDisk(lines, "S1_k", "y.flac", "sha", 3, start.Truncate(time.Second)) != nil {
		t.Fatal("im selben (langen) Durchlauf als löschbar gewertet")
	}
	if securedOnDisk(lines, "S1_k", "y.flac", "sha", 3, start.Add(22*time.Minute)) == nil {
		t.Fatal("im nächsten Durchlauf nicht löschbar")
	}
}

// Übertragung ist schon aus der Cloud gelöscht (nur auf Platte 1), dann kommt Platte 2:
// der Abgleich kopiert, und die Anzeige zieht nach (P2, komplett, alter Hinweis weg).
func TestGoneSessionRecountedAfterReconcile(t *testing.T) {
	e := newR2(t)
	e.session(3)
	e.serial[e.b] = "" // Platte 2 steckt nicht
	os.RemoveAll(e.p2)
	e.scan()
	if _, err := os.Stat(e.cloudAudio(0)); !os.IsNotExist(err) {
		t.Fatal("nicht aus der Cloud gelöscht")
	}
	// Übertragung ganz aus der Cloud entfernt (wie nach dem Aufräumen), alter Hinweis aus 0.9.7
	os.RemoveAll(filepath.Join(e.cloud, "S10", tKey))
	e.r.mu.Lock()
	e.r.sessions[tKey].Note = "Platte 2 nicht angeschlossen – Backup wird nachgeholt, sobald sie da ist"
	e.r.mu.Unlock()
	os.MkdirAll(e.p2, 0o755)
	e.serial[e.b] = "P2"
	e.scan()
	for i := range e.names {
		if !sumMatches(filepath.Join(e.p2, e.rel(i)), e.shas[i]) {
			t.Fatalf("Datei %d nicht auf Platte 2 abgeglichen", i)
		}
	}
	s := e.sess()
	if s.Secured1 != 3 || s.Secured2 != 3 || s.Both != 3 || !s.Complete || s.Note != "" {
		t.Fatalf("Anzeige nicht nachgezogen: %+v", s)
	}
}

// Ohne Arbeitsstand: Zählung aus den Plattenlisten, mit Prüfsumme – andere Fassung auf
// Platte 2 zählt nicht als „auf beiden“.
func TestGoneSessionLedgerCountWithSHA(t *testing.T) {
	e := newR2(t)
	e.session(3)
	e.scan()
	os.RemoveAll(filepath.Join(e.cloud, "S10", tKey))
	os.RemoveAll(filepath.Join(tempRoot(), safeName(tKey)))
	resetCaches()
	lines := e.lines(true, true)
	if err := lines[1].record(tKey, e.names[0], strings.Repeat("0", 64), e.rel(0)); err != nil {
		t.Fatal(err)
	}
	e.r.mu.Lock()
	e.r.sessions[tKey].Complete, e.r.sessions[tKey].Note = false, "alt"
	e.r.mu.Unlock()
	e.r.recountGone(nil, lines)
	s := e.sess()
	if s.Secured1 != 3 || s.Secured2 != 3 || s.Both != 2 || s.Complete || s.Note != "" {
		t.Fatalf("Zählung aus Listen: %+v", s)
	}
}

// Quittung: erst „angekommen“ (eine Platte), nach dem Abgleich „beide Platten“.
func TestReceiptBothDisks(t *testing.T) {
	e := newR2(t)
	e.session(2)
	e.serial[e.b] = "" // Platte 2 steckt nicht
	os.RemoveAll(e.p2)
	e.scan()
	read := func() Receipt {
		var q Receipt
		b, err := os.ReadFile(filepath.Join(e.cloud, "S10", tKey, "quittung.json"))
		if err != nil {
			t.Fatal("keine Quittung")
		}
		json.Unmarshal(b, &q)
		return q
	}
	if q := read(); q.Empfangen == "" || q.BeidePlatten {
		t.Fatalf("erste Quittung: %+v", q)
	}
	os.MkdirAll(e.p2, 0o755)
	e.serial[e.b] = "P2"
	e.scan()
	if q := read(); !q.BeidePlatten || q.Komplett == "" || q.Dateien != 2 || q.Fingerabdruck != "fpTest" {
		t.Fatalf("zweite Quittung: %+v", q)
	}
	if s := e.sess(); !s.ReceiptBoth || !s.Complete {
		t.Fatalf("Sitzung: %+v", s)
	}
}
