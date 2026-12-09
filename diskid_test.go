package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Testaufbau: zwei „Laufwerke“ A und B (Ordner); die Seriennummer hängt davon ab,
// welche Platte gerade in welchem Laufwerk steckt.
func fakeDrives(t *testing.T) (a, b string, serial map[string]string) {
	t.Helper()
	base := t.TempDir()
	a, b = filepath.Join(base, "A"), filepath.Join(base, "B")
	for _, d := range []string{a, b} {
		os.MkdirAll(filepath.Join(d, "CoBiS_Audio"), 0o755)
	}
	serial = map[string]string{}
	oldS, oldR, oldV, oldApp, oldSD := volSerial, diskRoots, splitVol, appDir, sameDiskCheck
	sameDiskCheck = func(x, y string) bool {
		vx, _ := splitVol(x)
		vy, _ := splitVol(y)
		return vx != "" && vx == vy
	}
	appDir = filepath.Join(base, "app")
	os.MkdirAll(appDir, 0o755)
	t.Cleanup(func() { volSerial, diskRoots, splitVol, appDir, sameDiskCheck = oldS, oldR, oldV, oldApp, oldSD })
	splitVol = func(p string) (string, string) {
		for _, r := range []string{a, b} {
			if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
				return r, strings.TrimPrefix(p, r)
			}
		}
		return "", p
	}
	volSerial = func(p string) (string, error) {
		v, _ := splitVol(p)
		if s, ok := serial[v]; ok && s != "" {
			return s, nil
		}
		return "", errors.New("keine Platte")
	}
	diskRoots = func() []string { return []string{a, b} }
	return
}

func TestResolveDisk(t *testing.T) {
	a, b, serial := fakeDrives(t)
	p1, p2 := filepath.Join(a, "CoBiS_Audio"), filepath.Join(b, "CoBiS_Audio")
	known := map[string]string{"P1": "Platte 1 seit …", "P2": "Platte 2 seit …", "ALT": "Platte 1 seit …"}

	serial[a], serial[b] = "P1", "P2"
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); !s.OK || s.Moved || s.Learned {
		t.Fatalf("richtig: %+v", s)
	}
	// nur Platte 2 steckt, unter dem Buchstaben von Platte 1
	serial[a], serial[b] = "P2", ""
	os.RemoveAll(p2)
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); s.OK || !strings.Contains(s.Msg, "hier steckt Platte 2") {
		t.Fatalf("falsche Platte: %+v", s)
	}
	if s := resolveDisk(p2, "P2", "P1", "Platte 1", known); !s.OK || !s.Moved || s.Path != p1 {
		t.Fatalf("Platte 2 umgezogen: %+v", s)
	}
	// vertauschte Buchstaben
	os.MkdirAll(p2, 0o755)
	serial[a], serial[b] = "P2", "P1"
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); !s.OK || !s.Moved || s.Path != p2 {
		t.Fatalf("vertauscht: %+v", s)
	}
	// frühere Platte, fremde Platte
	serial[a], serial[b] = "ALT", ""
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); s.OK || !strings.Contains(s.Msg, "frühere Platte") {
		t.Fatalf("frühere: %+v", s)
	}
	serial[a] = "FREMD"
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); s.OK || !strings.Contains(s.Msg, "andere Festplatte") {
		t.Fatalf("fremd: %+v", s)
	}
	// A5: Nummer gespeichert, aber nicht lesbar → blockieren
	delete(serial, a)
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); s.OK {
		t.Fatalf("nicht lesbar: %+v", s)
	}
	// Platte steckt, Ordner fehlt
	serial[b] = "P1"
	os.RemoveAll(p2)
	if s := resolveDisk(p1, "P1", "P2", "Platte 2", known); s.OK || !strings.Contains(s.Msg, "Ordner") {
		t.Fatalf("Ordner fehlt: %+v", s)
	}
	os.MkdirAll(p2, 0o755)
	// A1: ohne gespeicherte Nummer, aber die andere bzw. eine bekannte Platte steckt → blockieren
	serial[a] = "P2"
	if s := resolveDisk(p1, "", "P2", "Platte 2", known); s.OK || s.Learned {
		t.Fatalf("A1 andere: %+v", s)
	}
	serial[a] = "ALT"
	if s := resolveDisk(p1, "", "", "Platte 2", known); s.OK || s.Learned {
		t.Fatalf("A1 bekannt: %+v", s)
	}
	serial[a] = "NEU"
	if s := resolveDisk(p1, "", "", "Platte 2", known); !s.OK || !s.Learned || s.ID != "NEU" {
		t.Fatalf("lernbar: %+v", s)
	}
	// leerer Pfad
	if s := resolveDisk("", "P2", "P1", "Platte 1", known); s.OK {
		t.Fatalf("leer: %+v", s)
	}
}

func writeLedger(t *testing.T, key string, lines ...string) {
	t.Helper()
	p := ledgerPath(key)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func TestApplyDiskSave(t *testing.T) {
	a, b, serial := fakeDrives(t)
	p1, p2 := filepath.Join(a, "CoBiS_Audio"), filepath.Join(b, "CoBiS_Audio")
	serial[a], serial[b] = "P1", "P2"
	c, err := applyDiskSave(RecvConfig{}, RecvConfig{Disk1: p1, Disk2: p2}, false)
	if err != nil || c.Disk1ID != "P1" || c.Disk2ID != "P2" || len(c.Known) != 2 {
		t.Fatalf("erst: %+v %v", c, err)
	}
	if c2, err := applyDiskSave(c, RecvConfig{Disk1: p1, Disk2: p2}, false); err != nil || c2.Disk1ID != "P1" {
		t.Fatalf("unverändert: %+v %v", c2, err)
	}
	// Tausch 1↔2 abgelehnt
	if _, err := applyDiskSave(c, RecvConfig{Disk1: p2, Disk2: p1}, false); err == nil {
		t.Fatal("Tausch hätte abgelehnt werden müssen")
	}
	// B4: falsche (bekannte) Platte steckt unter unverändertem Ordner → Speichern geht, Zuordnung bleibt
	serial[a], serial[b] = "P2", ""
	if c2, err := applyDiskSave(c, RecvConfig{Disk1: p1, Disk2: p2, CloudTB: 5}, false); err != nil || c2.Disk1ID != "P1" || c2.Disk2ID != "P2" {
		t.Fatalf("B4: %+v %v", c2, err)
	}
	// A2: Platte 2 leeren und wieder eintragen
	serial[a], serial[b] = "P1", "P2"
	c2, err := applyDiskSave(c, RecvConfig{Disk1: p1}, false)
	if err != nil || c2.Disk2ID != "P2" {
		t.Fatalf("leeren: %+v %v", c2, err)
	}
	if c3, err := applyDiskSave(c2, RecvConfig{Disk1: p1, Disk2: p2}, false); err != nil || c3.Disk2ID != "P2" {
		t.Fatalf("wieder eintragen: %+v %v", c3, err)
	}
	// A2: Ordner ändern, während die Platte nicht steckt → Nummer bleibt
	delete(serial, a)
	if c3, err := applyDiskSave(c, RecvConfig{Disk1: filepath.Join(a, "Neu"), Disk2: p2}, false); err != nil || c3.Disk1ID != "P1" {
		t.Fatalf("Ordner ohne Platte: %+v %v", c3, err)
	}
	// B2: neue Platte 1 unter gleichem Ordner → Rückfrage (Anzahl/Nachfolge fragt saveRecvSettings)
	serial[a] = "NEU1"
	writeLedger(t, "S1_x", "Data/a.flac\tsha1\t2026/x/a.flac")
	_, err = applyDiskSave(c, RecvConfig{Disk1: p1, Disk2: p2}, false)
	if err == nil || !strings.HasPrefix(err.Error(), askPrefix) || !strings.Contains(err.Error(), "neue Festplatte") {
		t.Fatalf("Rückfrage: %v", err)
	}
	// ohne eingerichtete Platte 2 keine Rückstand-Frage (keine Dauerblockade)
	if _, err := applyDiskSave(RecvConfig{Disk1: p1, Disk1ID: "P1", Known: c.Known}, RecvConfig{Disk1: p1}, false); err == nil || strings.Contains(err.Error(), "Platte 2 hat") {
		t.Fatalf("ohne Platte 2: %v", err)
	}
	// bestätigt → übernommen
	c4, err := applyDiskSave(c, RecvConfig{Disk1: p1, Disk2: p2}, true)
	if err != nil || c4.Disk1ID != "NEU1" || c4.Known["P1"] == "" || c4.Known["NEU1"] == "" {
		t.Fatalf("neue Platte: %+v %v", c4, err)
	}
	// Fehler 1: ältere Einrichtung ohne Nummer, Ordner gleich, Ledger vorhanden → Rückfrage
	if _, err := applyDiskSave(RecvConfig{Disk1: p1, Disk2: p2}, RecvConfig{Disk1: p1, Disk2: p2}, false); err == nil || !strings.HasPrefix(err.Error(), askPrefix) {
		t.Fatalf("Altinstallation: %v", err)
	}
	// alte Platte 1 zurück (als 1 oder 2) → abgelehnt
	serial[a] = "P1"
	os.MkdirAll(filepath.Join(a, "X"), 0o755)
	if _, err := applyDiskSave(c4, RecvConfig{Disk1: filepath.Join(a, "X"), Disk2: p2}, false); err == nil {
		t.Fatal("alte Platte hätte abgelehnt werden müssen")
	}
	// Klon: gleiche Nummer auf beiden neuen Platten
	serial[a], serial[b] = "KLON", "KLON"
	if _, err := applyDiskSave(RecvConfig{}, RecvConfig{Disk1: p1, Disk2: p2}, false); err == nil || !strings.Contains(err.Error(), "geklont") {
		t.Fatalf("Klon: %v", err)
	}
}

func TestCheckDisksLearning(t *testing.T) {
	a, b, serial := fakeDrives(t)
	p1, p2 := filepath.Join(a, "CoBiS_Audio"), filepath.Join(b, "CoBiS_Audio")
	initLoggerForTest()
	r := &Receiver{sessions: map[string]*RecvSession{}}
	old := RecvConfig{Disk1: p1, Disk2: p2} // Einrichtung vor dem Update
	saveRecvConfig(old)

	// A3: nur Platte 2 steckt unter dem Buchstaben von Platte 1 → nicht lernen, nicht sichern
	serial[a] = "P2"
	os.RemoveAll(p2)
	cfg, s1, s2 := r.checkDisks(old)
	if s1.OK || s2.OK || cfg.Disk1ID != "" || loadRecvConfig().Disk1ID != "" {
		t.Fatalf("A3: %+v %+v %+v", cfg, s1, s2)
	}
	// beide stecken, aber vertauscht: Ledger-Abgleich verhindert das Lernen
	os.MkdirAll(p2, 0o755)
	writeLedger(t, "S1_x", "Data/a.flac\tsha1\tY/a.flac", "Data/b.flac\tsha2\tY/b.flac")
	writeLedger(t, "S1_x.p2", "Data/a.flac\tsha1")
	os.MkdirAll(filepath.Join(p2, "Y"), 0o755)
	os.WriteFile(filepath.Join(p2, "Y", "a.flac"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(p2, "Y", "b.flac"), []byte("x"), 0o644) // echte Platte 1 steckt unter B
	os.MkdirAll(filepath.Join(p1, "Y"), 0o755)
	os.WriteFile(filepath.Join(p1, "Y", "a.flac"), []byte("x"), 0o644) // Platte 2 (nur a) unter A
	serial[a], serial[b] = "P2", "P1"
	_, s1, s2 = r.checkDisks(old)
	if s1.OK || s2.OK || loadRecvConfig().Disk1ID != "" {
		t.Fatalf("vertauscht gelernt: %+v %+v", s1, s2)
	}
	// richtig herum → gelernt und gespeichert
	serial[a], serial[b] = "P1", "P2"
	os.WriteFile(filepath.Join(p1, "Y", "b.flac"), []byte("x"), 0o644)
	cfg, s1, s2 = r.checkDisks(old)
	got := loadRecvConfig()
	if !s1.OK || !s2.OK || got.Disk1ID != "P1" || got.Disk2ID != "P2" || got.Known["P1"] == "" {
		t.Fatalf("lernen: %+v %+v %+v", got, s1, s2)
	}
	// danach: falsche Platte → blockiert, stillDisk erkennt Tausch mitten im Durchlauf
	serial[a] = "P2"
	if stillDisk(p1, "P1") {
		t.Fatal("stillDisk hätte den Tausch erkennen müssen")
	}
	if _, s1, _ = r.checkDisks(got); s1.OK {
		t.Fatalf("danach falsche Platte: %+v", s1)
	}
	_ = cfg
}

func TestSplitVolume(t *testing.T) {
	for in, want := range map[string][2]string{`E:\CoBiS_Audio`: {"E:", `\CoBiS_Audio`}, `e:\x\y`: {"e:", `\x\y`}} {
		if v, r := splitVolume(in); v != want[0] || (filepath.Separator == '\\' && r != want[1]) {
			t.Errorf("%s: %q %q", in, v, r)
		}
	}
	if v, _ := splitVolume(`\\server\share\x`); v != "" {
		t.Errorf("UNC: %q", v)
	}
}
