package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFatLocalRel(t *testing.T) {
	if got := fatLocalRel("Data/SMMK842-S14_20261019_210000.flac", false); got != "Data/SMMK842-S14_20261019_210000.flac" {
		t.Fatal("ohne FAT unverändert:", got)
	}
	if got := fatLocalRel("Data/SMMK842-S14_20261019_210000.flac", true); got != "_2026-10-19/Data/SMMK842-S14_20261019_210000.flac" {
		t.Fatal(got)
	}
	a, b := fatLocalRel("x/ohne_datum.flac", true), fatLocalRel("x/ohne_datum.flac", true)
	if a != b || !strings.HasPrefix(a, "_ohne-datum-") || !strings.HasSuffix(a, "/x/ohne_datum.flac") {
		t.Fatal("ohne Datum:", a)
	}
}

func TestLocalRelSafe(t *testing.T) {
	for _, bad := range []string{"../../x.flac", "/etc/x.flac", "a/../../x.flac"} {
		if got := (FileEntry{Flac: "Data/x.flac", Lokal: bad}).localRel(); got != "Data/x.flac" {
			t.Fatalf("%q → %q", bad, got)
		}
	}
	if got := (FileEntry{Flac: "Data/x.flac", Lokal: "_2026-10-19/Data/x.flac"}).localRel(); got != "_2026-10-19/Data/x.flac" {
		t.Fatal(got)
	}
	for in, want := range map[string]string{
		"_2026-10-19/Data/x.flac": "Data/x.flac", "_ohne-datum-07/x.flac": "x.flac",
		"Data/x.flac": "Data/x.flac", "_2026-10-19": "_2026-10-19", "_foo/x.flac": "_foo/x.flac",
	} {
		if got := stripFatDay(in); got != want {
			t.Fatalf("stripFatDay(%q) = %q", in, got)
		}
	}
}

// Umwandeln auf FAT: lokal im Tagesordner, Flac (= Pfad in der Cloud) wie gewohnt; Fortsetzen
// erkennt die Datei am Ablageort.
func TestProcessFileFatLokal(t *testing.T) {
	tmp := t.TempDir()
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	src := filepath.Join(tmp, "karte", "Data")
	os.MkdirAll(src, 0o755)
	wav, _ := testWavWithMeta(4000)
	p := filepath.Join(src, "SMMK842-S14_20261019_210000.wav")
	os.WriteFile(p, wav, 0o644)
	sess := filepath.Join(tmp, "hdd", "S14")
	audio := filepath.Join(sess, "audio")
	os.MkdirAll(audio, 0o755)
	j := &Job{current: map[string]bool{}}
	e := j.processFile(srcFile{Rel: "Data/SMMK842-S14_20261019_210000.wav", Abs: p, Size: int64(len(wav))}, audio, sess, nil, true)
	if e.Status != "ok" && e.Status != "repariert" {
		t.Fatalf("Status %s: %s", e.Status, e.Error)
	}
	if e.Flac != "Data/SMMK842-S14_20261019_210000.flac" || e.Lokal != "_2026-10-19/Data/SMMK842-S14_20261019_210000.flac" {
		t.Fatalf("Flac %q Lokal %q", e.Flac, e.Lokal)
	}
	if !exists(filepath.Join(audio, "_2026-10-19", "Data", "SMMK842-S14_20261019_210000.flac")) || exists(filepath.Join(audio, "Data")) {
		t.Fatal("falscher Ablageort")
	}
	if !entryStillValid(e, audio) {
		t.Fatal("Fortsetzen findet die Datei nicht")
	}
	b, _ := json.Marshal(e)
	var back FileEntry
	json.Unmarshal(b, &back)
	if back.Lokal != e.Lokal {
		t.Fatal("Lokal nicht in state.jsonl")
	}
	// Quelle ist der audio-Ordner einer früheren FAT-Sitzung (FLAC übernehmen): Cloud-Name ohne Tagesordner
	fl := filepath.Join(tmp, "alt", "_2026-10-19", "Data", "SMMK842-S14_20261019_210000.flac")
	os.MkdirAll(filepath.Dir(fl), 0o755)
	fb, _ := os.ReadFile(filepath.Join(audio, "_2026-10-19", "Data", "SMMK842-S14_20261019_210000.flac"))
	os.WriteFile(fl, fb, 0o644)
	e3 := j.processFile(srcFile{Rel: "_2026-10-19/Data/SMMK842-S14_20261019_210000.flac", Abs: fl, Size: int64(len(fb))}, filepath.Join(tmp, "c"), sess, nil, true)
	if e3.Status != "ok" || e3.Flac != "Data/SMMK842-S14_20261019_210000.flac" || e3.Lokal != "_2026-10-19/Data/SMMK842-S14_20261019_210000.flac" {
		t.Fatalf("FLAC-Übernahme: %s %q %q %s", e3.Status, e3.Flac, e3.Lokal, e3.Error)
	}
	// ohne FAT: wie bisher, kein Lokal
	e2 := j.processFile(srcFile{Rel: "Data/SMMK842-S14_20261019_210000.wav", Abs: p, Size: int64(len(wav))}, filepath.Join(tmp, "b"), sess, nil, false)
	if e2.Lokal != "" || !exists(filepath.Join(tmp, "b", "Data", "SMMK842-S14_20261019_210000.flac")) {
		t.Fatal("ohne FAT verändert:", e2.Lokal)
	}
}

// Platz schaffen löscht die Datei am lokalen Ablageort, vermerkt aber den Cloud-Namen.
func TestMakeRoomFatLokal(t *testing.T) {
	e := newPlatz(t)
	name := "S10_Spiekeroog_2026-11-14_L"
	names := e.session(t, "fpL", name, time.Now().Add(-48*time.Hour), 3, 3, func(int) bool { return false })
	dir := filepath.Join(e.hdd, name)
	var st strings.Builder
	for _, f := range names {
		fe := FileEntry{Rel: "Data/" + f, Status: "ok", Flac: f, Bytes: 1000, SHA256: "x", Lokal: fatLocalRel(f, true)}
		dst := filepath.Join(dir, "audio", filepath.FromSlash(fe.Lokal))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		os.Rename(filepath.Join(dir, "audio", filepath.FromSlash(f)), dst)
		b, _ := json.Marshal(fe)
		st.Write(append(b, '\n'))
	}
	os.WriteFile(filepath.Join(dir, "state.jsonl"), []byte(st.String()), 0o644)
	e.free = 3*1000 + 100
	if n, _ := makeRoom(context.Background(), e.hdd, 3000, ""); n != 3000 {
		t.Fatalf("freigegeben %d", n)
	}
	for _, f := range names {
		if exists(filepath.Join(dir, "audio", filepath.FromSlash(fatLocalRel(f, true)))) {
			t.Fatal("lokal nicht gelöscht:", f)
		}
	}
	if g := loadFreed(dir); len(g) != 3 || !g["audio/"+names[0]] {
		t.Fatalf("Vermerk: %v", g)
	}
}

// Ganzer Lauf wie bei Nigehörn: erst flach (kein FAT erkannt), eine Datei scheitert; zweiter Lauf
// auf FAT legt nur diese neu im Tagesordner ab, die übrigen bleiben, wo sie sind.
func TestRunFatResumeMixed(t *testing.T) {
	tmp := t.TempDir()
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	old := fsTypeFn
	defer func() { fsTypeFn = old }()
	src := filepath.Join(tmp, "karte")
	os.MkdirAll(filepath.Join(src, "Data"), 0o755)
	names := []string{"SMMK842-S14_20261018_210000", "SMMK842-S14_20261019_200000", "SMMK842-S14_20261019_210000"}
	for i, n := range names {
		wav, _ := testWavWithMeta(4000 + i)
		os.WriteFile(filepath.Join(src, "Data", n+".wav"), wav, 0o644)
	}
	hdd := filepath.Join(tmp, "hdd")
	os.MkdirAll(hdd, 0o755)
	cfg := Config{StationCode: "S14", StationName: "Nigehoern", TargetDir: hdd}
	fsTypeFn = func(string) string { return "NTFS" }
	j := &Job{current: map[string]bool{}}
	if err := j.run(context.Background(), src, cfg); err != nil {
		t.Fatal(err)
	}
	sess := j.Status().SessionDir
	audio := filepath.Join(sess, "audio")
	for _, n := range names {
		if !exists(filepath.Join(audio, "Data", n+".flac")) {
			t.Fatal("Lauf 1 nicht flach:", n)
		}
	}
	// Datei 3 „gescheitert“ (wie die FAT-Grenze): FLAC weg, Eintrag fehler
	os.Remove(filepath.Join(audio, "Data", names[2]+".flac"))
	f, _ := os.OpenFile(filepath.Join(sess, "state.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	b, _ := json.Marshal(FileEntry{Rel: "Data/" + names[2] + ".wav", Status: "fehler", Error: "The directory or file cannot be created."})
	f.Write(append(b, '\n'))
	f.Close()

	fsTypeFn = func(string) string { return "FAT32" }
	j2 := &Job{current: map[string]bool{}}
	if err := j2.run(context.Background(), src, cfg); err != nil {
		t.Fatal(err)
	}
	if j2.Status().SessionDir != sess || j2.Status().Resumed != 2 || j2.Status().Errors != 0 || j2.Status().Warnung != "" {
		t.Fatalf("Lauf 2: %+v", j2.Status())
	}
	if !exists(filepath.Join(audio, "_2026-10-19", "Data", names[2]+".flac")) || exists(filepath.Join(audio, "Data", names[2]+".flac")) {
		t.Fatal("Datei 3 nicht im Tagesordner")
	}
	if !exists(filepath.Join(audio, "Data", names[0]+".flac")) || exists(filepath.Join(audio, "_2026-10-18")) {
		t.Fatal("fertige Dateien verschoben")
	}
	st := loadState(filepath.Join(sess, "state.jsonl"))
	e := st["Data/"+names[2]+".wav"]
	if e.Flac != "Data/"+names[2]+".flac" || e.Lokal != "_2026-10-19/Data/"+names[2]+".flac" {
		t.Fatalf("Eintrag: %+v", e)
	}
	mb, _ := os.ReadFile(filepath.Join(sess, "manifest.json"))
	if strings.Contains(string(mb), "_2026-10-19") {
		t.Fatal("Tagesordner im Manifest")
	}
}
