package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	if err := setWartung("S13", "2026-12-01"); err != nil {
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
	if m["S4"].Datum != "2026-11-26" || m["S13"].Datum != "2026-12-01" || m["S1"].Datum != "2026-10-30" {
		t.Fatalf("Cloud: %+v", m)
	}
	if m["S5"].Datum == "" {
		t.Fatal("S5 entfernt")
	}
	// erneutes Lesen überschreibt nicht mit der Übernahme
	refreshWartung(context.Background(), rm)
	if wartungSnapshot()["S13"].Datum != "2026-12-01" {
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
	if err := setWartung("S13", "2026-11-01"); err != nil {
		t.Fatal(err)
	}
	var m map[string]Wartung
	b, _ := os.ReadFile(filepath.Join(cloud, ".cobis", "wartung.json"))
	json.Unmarshal(b, &m)
	if m["S13"].Datum != "2026-11-01" || m["S4"].Datum != "2026-11-26" || len(m) != len(wartungStart)+len(wartungNachtrag) { // S13 gehört zu den Nachträgen, hier von Hand eingetragen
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
	old := map[string]Wartung{}
	for st, d := range wartungStart {
		old[st] = Wartung{Datum: d, Von: "Tabelle (Übernahme 10.12.2026)", Zeit: "2026-12-10T15:00:00+01:00"}
	}
	old["S11"] = Wartung{Datum: "2026-10-15", Von: "Tabelle (Übernahme 10.12.2026)", Zeit: "2026-12-10T15:00:00+01:00"}
	old["S12"] = Wartung{Datum: "2026-12-01", Von: "RALPH-PC", Zeit: "2026-12-12T10:00:00+01:00"}
	b, _ := json.MarshalIndent(old, "", "  ")
	os.WriteFile(filepath.Join(cloud, ".cobis", "wartung.json"), b, 0o644)
	wartungMu.Lock()
	wartungSeen, wartungCache = false, map[string]Wartung{}
	wartungMu.Unlock()
	refreshWartung(context.Background(), rm)
	if w := wartungSnapshot()["S11"]; w.Datum != "2026-10-15" {
		t.Fatalf("Anzeige S11: %+v", w)
	}
	var m map[string]Wartung
	b, _ = os.ReadFile(filepath.Join(cloud, ".cobis", "wartung.json"))
	json.Unmarshal(b, &m)
	if m["S11"].Datum != "2026-10-15" || m["S12"].Datum != "2026-12-01" || m["S4"].Datum != "2026-11-26" {
		t.Fatalf("Cloud: %+v", m)
	}
	// Saaremaa auf den Aufbau, vorläufige Nachträge nur für Stationen ohne Eintrag (S12 hat einen)
	if m["S14"].Datum != "2026-10-20" || m["S14"].Vorlaeufig {
		t.Fatalf("Nigehörn: %+v", m["S14"])
	}
	if m["S9"].Datum != "2026-12-01" || m["S9"].Vorlaeufig {
		t.Fatalf("Borkum: %+v", m["S9"])
	}
	// neue Tabellenwerte 15.12.: ersetzen vorläufige Tage (auch Aufnahmestart-Nachträge), bestätigte werden fest
	for st, d := range map[string]string{"S15": "2026-09-03", "S17": "2026-09-28", "S18": "2026-09-06", "S19": "2026-09-10", "S21": "2026-10-04"} {
		if m[st].Datum != d || m[st].Vorlaeufig {
			t.Fatalf("%s: %+v", st, m[st])
		}
	}
	if m["S20"].Datum != "2026-10-19" || m["S12"].Vorlaeufig || m["S16"].Datum != "2026-11-22" || m["S16"].Vorlaeufig || m["S32"].Datum != "2026-06-03" || m["S13"].Datum != "2026-10-01" || !m["S32"].Vorlaeufig || !m["S13"].Vorlaeufig || m["S13"].Von != wartungNachtragVon["S13"] {
		t.Fatalf("Nachtrag: %+v", m)
	}
	// zweites Lesen schreibt nichts mehr
	st0, _ := os.Stat(filepath.Join(cloud, ".cobis", "wartung.json"))
	refreshWartung(context.Background(), rm)
	if st1, _ := os.Stat(filepath.Join(cloud, ".cobis", "wartung.json")); !st1.ModTime().Equal(st0.ModTime()) {
		t.Fatal("ohne Änderung neu geschrieben")
	}
	// vorläufigen Tag einmal ersetzen, danach festgesetzt
	if err := setWartung("S13", "2026-10-05"); err != nil {
		t.Fatal(err)
	}
	if err := setWartung("S13", "2026-10-06"); err == nil {
		t.Fatal("ersetzter Tag nicht festgesetzt")
	}
	if w := wartungSnapshot()["S13"]; w.Datum != "2026-10-05" || w.Vorlaeufig {
		t.Fatalf("S13: %+v", w)
	}
	// eine schon angewandte Korrektur wird nicht erneut geschrieben (gleicher Tag, S12/S21)
	if applyWartungKorrektur(m) {
		t.Fatal("Korrektur erneut angewandt")
	}
	// Norderney: Stand von 0.9.16–0.9.20 (17.10.) wird auf den Tabellenwert 15.10. gesetzt
	m["S11"] = Wartung{Datum: "2026-10-17", Von: "Korrektur Jonas 13.12.2026 (Wartung Norderney am 17.10.)", Zeit: "2026-12-13T12:00:00+01:00"}
	if !applyWartungKorrektur(m) || m["S11"].Datum != "2026-10-15" || strings.HasPrefix(m["S11"].Von, "Tabelle") {
		t.Fatalf("Norderney: %+v", m["S11"])
	}
	// Saaremaa: Stand von 0.9.17–0.9.20 (Aufbau 15.10.) wird auf 19.10. gesetzt
	m["S20"] = Wartung{Datum: "2026-10-15", Von: "Aufbau (Aufnahmestart laut Tabelle; seitdem nicht gewartet, Jonas 13.12.2026)", Zeit: "2026-12-13T12:00:00+01:00"}
	if !applyWartungKorrektur(m) || m["S20"].Datum != "2026-10-19" || m["S20"].Vorlaeufig {
		t.Fatalf("Saaremaa: %+v", m["S20"])
	}
	// Handeintrag mit demselben Tag wie „alt“ (nicht vorläufig, nicht aus der Tabelle) bleibt
	m["S18"] = Wartung{Datum: "2026-04-19", Von: "RALPH-PC", Zeit: "2026-12-14T10:00:00+01:00"}
	if applyWartungKorrektur(m) || m["S18"].Von != "RALPH-PC" {
		t.Fatal("Handeintrag S18 korrigiert")
	}
	// ein später von Hand eingetragener Tag wird nicht angefasst
	m["S11"] = Wartung{Datum: "2026-10-15", Von: "RALPH-PC", Zeit: "2026-12-14T10:00:00+01:00"}
	if applyWartungKorrektur(m) {
		t.Fatal("Handeintrag korrigiert")
	}
	// neue Übernahme enthält gleich den berichtigten Tag
	if wartungSeed()["S11"].Datum != "2026-10-15" {
		t.Fatal("Seed nicht berichtigt")
	}
}
