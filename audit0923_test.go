package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInside(t *testing.T) {
	sep := string(filepath.Separator)
	root := filepath.Join(sep+"x", "CoBiS")
	if inside(filepath.Join(sep+"x", "CoBiS-Daten"), root) {
		t.Fatal("gleicher Namensanfang ist kein Unterordner")
	}
	if !inside(filepath.Join(root, "a"), root) || !inside(root, root) || !inside(strings.ToUpper(root), root) {
		t.Fatal("Unterordner nicht erkannt")
	}
	if runtime.GOOS != "windows" && !inside("/x/y", "/") {
		t.Fatal("Wurzel")
	}
}

func TestNoteKeepsOneCloudHint(t *testing.T) {
	j := &Job{current: map[string]bool{}}
	j.note("a.wav: repariert")
	for i := 0; i < 300; i++ {
		j.note("Cloud: Netz weg")
	}
	n := j.Status().Notes
	if len(n) != 2 || n[0] != "a.wav: repariert" {
		t.Fatalf("Hinweise: %v", n)
	}
}

func TestLedgerAppendAfterTornLine(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(metaDir(d), 0o755)
	os.WriteFile(filepath.Join(metaDir(d), diskMetaName), []byte("{}"), 0o644)
	os.MkdirAll(filepath.Dir(diskLedgerPath(d, "K")), 0o755)
	if err := appendDiskLedger(d, "K", "a.flac", "aaa", "2026/a.flac"); err != nil {
		t.Fatal(err)
	}
	lp := diskLedgerPath(d, "K")
	b, _ := os.ReadFile(lp)
	os.WriteFile(lp, append(b, []byte("b.flac\tbb")...), 0o644) // abgebrochene Zeile
	if err := appendDiskLedger(d, "K", "c.flac", "ccc", "2026/c.flac"); err != nil {
		t.Fatal(err)
	}
	m := loadDiskLedger(d, "K")
	if m["a.flac"].sha != "aaa" || m["c.flac"].sha != "ccc" {
		t.Fatalf("Ledger: %+v", m)
	}
}

func TestForgetDirs(t *testing.T) {
	d := &davRemote{made: map[string]bool{"S10": true, "S10/x": true, "S10/x/audio": true, "S11": true}}
	d.forgetDirs("S10/x/audio")
	if d.made["S10"] || d.made["S10/x"] || d.made["S10/x/audio"] || !d.made["S11"] {
		t.Fatalf("%v", d.made)
	}
}

func TestOnlyRecorderLogs(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "Data"), 0o755)
	os.MkdirAll(filepath.Join(d, "Privat", "Fotos"), 0o755)
	for p, n := range map[string]int{"Data/SMMK842-S14_Summary.txt": 10, "SMMK842.minidiags": 10, "Data/x.wav": 100,
		"Privat/Steuer.pdf": 10, "Privat/Fotos/a.jpg": 10, "Privat/Fotos/notiz.txt": 10, "gross.txt": 51 << 20} {
		os.WriteFile(filepath.Join(d, filepath.FromSlash(p)), make([]byte, n), 0o644)
	}
	wavs, others, err := scanSource(d)
	if err != nil || len(wavs) != 1 {
		t.Fatal(err, len(wavs))
	}
	got := map[string]bool{}
	for _, o := range others {
		got[o.Rel] = true
	}
	if len(got) != 2 || !got["Data/SMMK842-S14_Summary.txt"] || !got["SMMK842.minidiags"] {
		t.Fatalf("Protokolle: %v", got)
	}
}

func TestCleanSourcePathTrailingSpace(t *testing.T) {
	d := t.TempDir()
	card := filepath.Join(d, "SMMK6-S1 ") // Kartenname endet auf Leerzeichen
	os.MkdirAll(card, 0o755)
	if got := cleanSourcePath(card); got != card {
		t.Fatalf("Leerzeichen am Ende verloren: %q", got)
	}
	os.MkdirAll(filepath.Join(d, "x"), 0o755)
	if got := cleanSourcePath(" " + filepath.Join(d, "x") + "\n"); got != filepath.Join(d, "x") {
		t.Fatalf("Leerraum nicht entfernt: %q", got)
	}
	if got := cleanSourcePath("   "); got != "" {
		t.Fatalf("leer: %q", got)
	}
	if got := cleanSourcePath(`"` + card + `"`); got != card {
		t.Fatalf("Anführungszeichen: %q", got)
	}
}
