package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMultiPreset(t *testing.T) {
	old := appDir
	appDir = t.TempDir()
	defer func() { appDir = old }()
	a1 := Access{URL: "https://u-sub5.your-storagebox.de", User: "u-sub5", Pass: "a", Name: "S15 Darß"}
	a2 := Access{URL: "https://u-sub6.your-storagebox.de", User: "u-sub6", Pass: "b", Name: "S17 Hiddensee"}
	p := Preset{Role: "sender", Code: a1.Code(), StationCode: "S15", StationName: "Darß",
		Stationen: []PresetStation{{"S15", "Darß", a1.Code()}, {"S17", "Hiddensee", a2.Code()}}}

	// Block schreiben/lesen
	src := filepath.Join(appDir, "plain.exe")
	os.WriteFile(src, []byte("MZ-programm"), 0o755)
	dst := filepath.Join(appDir, "multi.exe")
	if err := writePresetExe(src, dst, p); err != nil {
		t.Fatal(err)
	}
	q, _, err := readPreset(dst)
	if err != nil || q == nil || !reflect.DeepEqual(*q, p) {
		t.Fatalf("gelesen: %+v %v", q, err)
	}

	saveConfig(Config{TargetDir: filepath.Join(appDir, "E"), Helper: "Donner"})
	if err := applyPreset(&p, false); err != nil {
		t.Fatal(err)
	}
	c := loadConfig()
	if !c.multi() || c.StationCode != "S15" || c.Cloud != a1 || c.Helper != "Donner" {
		t.Fatalf("Config: %+v", c)
	}
	if accessFor("S17") != a2 || accessFor("s15") != a1 {
		t.Fatal("accessFor")
	}
	c2, err := c.withStation("S17")
	if err != nil || c2.Cloud != a2 || c2.StationName != "Hiddensee" {
		t.Fatalf("withStation: %+v %v", c2, err)
	}
	if _, err := c.withStation("S11"); err == nil {
		t.Fatal("fremde Station akzeptiert")
	}
	// erneut anwenden: zuletzt benutzte Station bleibt
	writeJSON(filepath.Join(appDir, "config.json"), c2)
	applyPreset(&p, false)
	if loadConfig().StationCode != "S17" {
		t.Fatal("zuletzt benutzte Station nicht behalten")
	}
	// Einzeldatei danach: Stationsliste wird entfernt
	applyPreset(&Preset{Role: "sender", Code: a1.Code(), StationCode: "S15", StationName: "Darß"}, false)
	if c := loadConfig(); c.multi() || c.StationCode != "S15" {
		t.Fatalf("Einzeldatei: %+v", c)
	}
}

func TestStationDetection(t *testing.T) {
	if k := stationOfDir(`E:\CoBiS-Daten\S17_Hiddensee_2026-11-01_SMMK10-S17`); k != "S17" {
		t.Fatal(k)
	}
	if ks := cardStations([]string{"SMMK10-S15", "SMMK10-S15"}); len(ks) != 1 || ks[0] != "S15" {
		t.Fatal(ks)
	}
	if ks := cardStations([]string{"SMMK10"}); len(ks) != 0 {
		t.Fatal(ks)
	}
	cfg := Config{Stations: []StationAccess{{Code: "S15", Name: "Darß"}, {Code: "S17", Name: "Hiddensee"}}}
	r := previewMulti(cfg, "x", map[string]bool{"SMMK10-S17": true})
	if r["station"] != "S17" || r["choose"] != false {
		t.Fatal(r)
	}
	r = previewMulti(cfg, "x", map[string]bool{"SMMK10": true})
	if r["choose"] != true {
		t.Fatal(r)
	}
	r = previewMulti(cfg, "x", map[string]bool{"SMMK10-S11": true})
	if r["choose"] != true || len(r["warnings"].([]string)) == 0 {
		t.Fatal(r)
	}
}
