package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWartungSeedAndSet(t *testing.T) {
	tmp := t.TempDir()
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	cloud := filepath.Join(tmp, "cloud")
	os.MkdirAll(filepath.Join(cloud, ".cobis"), 0o755)
	saveRecvConfig(RecvConfig{Cloud: Access{URL: "file://" + filepath.ToSlash(cloud)}})
	rm, _ := openRemote(loadRecvConfig().Cloud)
	wartungMu.Lock()
	wartungSeen, wartungCache = false, map[string]Wartung{}
	wartungMu.Unlock()
	refreshWartung(context.Background(), rm) // legt die Übernahme aus der Tabelle an
	if w := wartungSnapshot()["S4"]; w.Datum != "2026-11-26" {
		t.Fatalf("Übernahme: %+v", wartungSnapshot())
	}
	if err := setWartung("S4", "2026-12-01"); err == nil {
		t.Fatal("festgesetzten Wartungstag überschrieben")
	}
	if err := setWartung("S12", "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	if err := setWartung("S2", "2099-01-01"); err == nil {
		t.Fatal("Zukunftsdatum angenommen")
	}
	if err := setWartung("S5", ""); err == nil {
		t.Fatal("festgesetzten Wartungstag gelöscht")
	}
	var m map[string]Wartung
	b, _ := os.ReadFile(filepath.Join(cloud, ".cobis", "wartung.json"))
	json.Unmarshal(b, &m)
	if m["S4"].Datum != "2026-11-26" || m["S12"].Datum != "2026-12-01" || m["S1"].Datum != "2026-10-30" {
		t.Fatalf("Cloud: %+v", m)
	}
	if m["S5"].Datum == "" {
		t.Fatal("S5 entfernt")
	}
	// erneutes Lesen überschreibt nicht mit der Übernahme
	refreshWartung(context.Background(), rm)
	if wartungSnapshot()["S12"].Datum != "2026-12-01" {
		t.Fatal("Eintrag überschrieben")
	}
}

func TestReadAkku(t *testing.T) {
	dir := t.TempDir()
	b, _ := json.Marshal(map[string]any{"logs": []LogSummary{
		{Datei: "SMMK10_B_Summary.txt", SpannungV: []float64{3.2, 4.1, 3.3}},
		{Datei: "SMMK10_A_Summary.txt", SpannungV: []float64{3.9, 4.2, 4.0}},
	}})
	os.WriteFile(filepath.Join(dir, "bericht.json"), b, 0o644)
	if last, mx := readAkku(dir); last != 3.3 || mx != 4.2 {
		t.Fatalf("Akku %v %v", last, mx)
	}
}

// Eintrag, bevor die Übernahme in der Cloud liegt: die Tabellenwerte gehen nicht verloren.
func TestWartungSetBeforeSeed(t *testing.T) {
	tmp := t.TempDir()
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	cloud := filepath.Join(tmp, "cloud")
	os.MkdirAll(cloud, 0o755)
	saveRecvConfig(RecvConfig{Cloud: Access{URL: "file://" + filepath.ToSlash(cloud)}})
	wartungMu.Lock()
	wartungSeen, wartungCache = false, map[string]Wartung{}
	wartungMu.Unlock()
	if err := setWartung("S12", "2026-11-01"); err != nil {
		t.Fatal(err)
	}
	var m map[string]Wartung
	b, _ := os.ReadFile(filepath.Join(cloud, ".cobis", "wartung.json"))
	json.Unmarshal(b, &m)
	if m["S12"].Datum != "2026-11-01" || m["S4"].Datum != "2026-11-26" || len(m) != len(wartungStart)+1 {
		t.Fatalf("Cloud: %+v", m)
	}
}

func TestWartungKorrekturNorderney(t *testing.T) {
	tmp := t.TempDir()
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	cloud := filepath.Join(tmp, "cloud")
	os.MkdirAll(filepath.Join(cloud, ".cobis"), 0o755)
	saveRecvConfig(RecvConfig{Cloud: Access{URL: "file://" + filepath.ToSlash(cloud)}})
	rm, _ := openRemote(loadRecvConfig().Cloud)
	// Stand in der Cloud wie bis 0.9.15: Übernahme aus der Tabelle (S11 15.10.) + ein Eintrag
	old := wartungSeed()
	old["S11"] = Wartung{Datum: "2026-10-15", Von: "Tabelle (Übernahme 10.12.2026)", Zeit: "2026-12-10T15:00:00+01:00"}
	old["S12"] = Wartung{Datum: "2026-12-01", Von: "RALPH-PC", Zeit: "2026-12-12T10:00:00+01:00"}
	b, _ := json.MarshalIndent(old, "", "  ")
	os.WriteFile(filepath.Join(cloud, ".cobis", "wartung.json"), b, 0o644)
	wartungMu.Lock()
	wartungSeen, wartungCache = false, map[string]Wartung{}
	wartungMu.Unlock()
	refreshWartung(context.Background(), rm)
	if w := wartungSnapshot()["S11"]; w.Datum != "2026-10-17" {
		t.Fatalf("Anzeige S11: %+v", w)
	}
	var m map[string]Wartung
	b, _ = os.ReadFile(filepath.Join(cloud, ".cobis", "wartung.json"))
	json.Unmarshal(b, &m)
	if m["S11"].Datum != "2026-10-17" || m["S12"].Datum != "2026-12-01" || m["S4"].Datum != "2026-11-26" {
		t.Fatalf("Cloud: %+v", m)
	}
	// ein später von Hand eingetragener Tag wird nicht angefasst
	m["S11"] = Wartung{Datum: "2026-10-15", Von: "RALPH-PC", Zeit: "2026-12-14T10:00:00+01:00"}
	if applyWartungKorrektur(m) {
		t.Fatal("Handeintrag korrigiert")
	}
	// neue Übernahme enthält gleich den berichtigten Tag
	if wartungSeed()["S11"].Datum != "2026-10-17" {
		t.Fatal("Seed nicht berichtigt")
	}
}
