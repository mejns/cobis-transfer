package main

import (
	"bytes"
	"encoding/binary"
	pngpkg "image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPresetRoundtrip(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "plain.exe")
	plain := bytes.Repeat([]byte("MZ-programm-"), 5000)
	os.WriteFile(src, plain, 0o755)
	if p, n, err := readPreset(src); p != nil || err != nil || n != int64(len(plain)) {
		t.Fatalf("reine Datei: %v %d %v", p, n, err)
	}
	a := Access{URL: "https://u1-sub1.your-storagebox.de", User: "u1-sub1", Pass: "geheim", Name: "S26 Husum"}
	want := Preset{Role: "sender", Code: a.Code(), StationCode: "S26", StationName: "Husum"}
	one := filepath.Join(d, "one.exe")
	if err := writePresetExe(src, one, want); err != nil {
		t.Fatal(err)
	}
	// aus einer schon vorkonfigurierten Datei erneut erzeugen → alter Block wird ersetzt
	two := filepath.Join(d, "two.exe")
	want2 := want
	want2.StationCode, want2.StationName = "S4", "Helgoland"
	if err := writePresetExe(one, two, want2); err != nil {
		t.Fatal(err)
	}
	p, n, err := readPreset(two)
	if err != nil || p == nil || !reflect.DeepEqual(*p, want2) || n != int64(len(plain)) {
		t.Fatalf("gelesen: %+v %d %v", p, n, err)
	}
	inst := filepath.Join(d, "inst", "CoBiS-Sender.exe")
	os.MkdirAll(filepath.Dir(inst), 0o755)
	if err := copyPlainExe(two, inst, n); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(inst)
	if !bytes.Equal(b, plain) {
		t.Fatal("installierte Kopie ist nicht die reine Programmdatei")
	}
	got, err := parseCode(p.Code)
	if err != nil || got != a {
		t.Fatalf("Code: %+v %v", got, err)
	}
}

func TestApplyPresetKeepsDisk(t *testing.T) {
	old := appDir
	appDir = t.TempDir()
	defer func() { appDir = old }()
	saveConfig(Config{StationCode: "S10", StationName: "Spiekeroog", TargetDir: filepath.Join(appDir, "E"), Helper: "Maria"})
	a := Access{URL: "https://x", User: "u", Pass: "p"}
	if err := applyPreset(&Preset{Role: "sender", Code: a.Code(), StationCode: "S26", StationName: "Husum"}, false); err != nil {
		t.Fatal(err)
	}
	c := loadConfig()
	if c.StationCode != "S26" || c.Helper != "Maria" || c.TargetDir == "" || !c.Preset || c.Cloud != a {
		t.Fatalf("%+v", c)
	}
	saveRecvConfig(RecvConfig{Disk1: "D1", Disk2: "D2"})
	if err := applyPreset(&Preset{Role: "empfaenger", Code: a.Code()}, true); err != nil {
		t.Fatal(err)
	}
	rc := loadRecvConfig()
	if rc.Disk1 != "D1" || rc.Disk2 != "D2" || rc.Cloud != a {
		t.Fatalf("%+v", rc)
	}
}

// Festplatte aus alter Einrichtung nicht angeschlossen → Einrichtung muss trotzdem greifen.
func TestApplyPresetMissingDisk(t *testing.T) {
	old := appDir
	appDir = t.TempDir()
	defer func() { appDir = old }()
	blocker := filepath.Join(appDir, "datei")
	os.WriteFile(blocker, []byte("x"), 0o644)
	writeJSON(filepath.Join(appDir, "config.json"), Config{StationCode: "S10", TargetDir: filepath.Join(blocker, "CoBiS-Daten")})
	a := Access{URL: "https://x", User: "u", Pass: "p"}
	if err := applyPreset(&Preset{Role: "sender", Code: a.Code(), StationCode: "S11", StationName: "Norderney"}, false); err != nil {
		t.Fatal(err)
	}
	if c := loadConfig(); c.StationCode != "S11" || !c.Preset {
		t.Fatalf("%+v", c)
	}
}

func TestIco(t *testing.T) {
	png, err := uiFS.ReadFile("ui/logo.png")
	if err != nil {
		t.Fatal(err)
	}
	ico := icoFromPNG(png)
	n := int(binary.LittleEndian.Uint16(ico[4:]))
	if ico[2] != 1 || n != len(icoSizes) {
		t.Fatalf("ICO-Kopf falsch: %d Bilder", n)
	}
	for i := 0; i < n; i++ {
		e := ico[6+16*i:]
		w := int(e[0])
		if w == 0 {
			w = 256
		}
		size := int(binary.LittleEndian.Uint32(e[8:]))
		off := int(binary.LittleEndian.Uint32(e[12:]))
		if w != icoSizes[i] || off+size > len(ico) || !bytes.Equal(ico[off:off+8], png[:8]) {
			t.Fatalf("Eintrag %d (%d px) falsch", i, w)
		}
		cfg, err := pngpkg.DecodeConfig(bytes.NewReader(ico[off : off+size]))
		if err != nil || cfg.Width != w || cfg.Height != w {
			t.Fatalf("Eintrag %d: Bild %dx%d, erwartet %d (%v)", i, cfg.Width, cfg.Height, w, err)
		}
	}
}
