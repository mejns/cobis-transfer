package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFatEntries(t *testing.T) {
	if n := fatEntries("SMMK842-S14_20261019_210000.flac"); n != 4 {
		t.Fatalf("32 Zeichen: %d Einträge, erwartet 4", n)
	}
	if n := fatEntries("SMMK842-S14_20261019_210000.flac.part"); n != 4 {
		t.Fatalf(".part: %d, erwartet 4", n)
	}
	for _, c := range []struct{ n, want int }{{1, 2}, {12, 2}, {13, 2}, {14, 3}, {26, 3}, {27, 4}} {
		if got := fatEntries(strings.Repeat("a", c.n)); got != c.want {
			t.Fatalf("%d Zeichen: %d, erwartet %d", c.n, got, c.want)
		}
	}
	if got := fatEntries("😀"); got != 2 { // 2 UTF-16-Einheiten
		t.Fatalf("Emoji: %d", got)
	}
	if !isFAT("FAT32") || !isFAT("msdos") || isFAT("exFAT") || isFAT("NTFS") || isFAT("") {
		t.Fatal("isFAT falsch")
	}
}

// Nachbau Nigehörn (16.12.2026): 18 845 Aufnahmen in einem Ordner, FAT32 → 2 462 passen nicht.
func TestFatOverflowNigehoern(t *testing.T) {
	old := fsTypeFn
	defer func() { fsTypeFn = old }()
	audio := t.TempDir()
	data := filepath.Join(audio, "Data")
	os.MkdirAll(data, 0o755)
	start := time.Date(2026, 5, 25, 12, 30, 0, 0, time.UTC)
	var todo []srcFile
	for i := 0; i < 18845; i++ {
		name := fmt.Sprintf("SMMK842-S14_%s", start.Add(time.Duration(i)*10*time.Minute).Format("20060102_150405"))
		todo = append(todo, srcFile{Rel: "Data/" + name + ".wav"})
	}
	fsTypeFn = func(string) string { return "NTFS" }
	if n := fatOverflow(audio, todo, 4, isFAT(fsTypeFn(audio))); n != 0 {
		t.Fatalf("NTFS: %d, erwartet 0", n)
	}
	fsTypeFn = func(string) string { return "FAT32" }
	// neu auf FAT: Tagesordner → alles passt
	if n := fatOverflow(audio, todo, 4, isFAT(fsTypeFn(audio))); n != 0 {
		t.Fatalf("FAT32 mit Tagesordnern: %d passen nicht", n)
	}
	// Nigehörn: 16 383 FLAC liegen flach in Data (voll), die übrigen kommen in Tagesordner
	for _, f := range todo[:16383] {
		os.WriteFile(filepath.Join(audio, filepath.FromSlash(f.Rel[:len(f.Rel)-4]+".flac")), nil, 0o644)
	}
	if n := fatOverflow(audio, todo[16383:], 4, isFAT(fsTypeFn(audio))); n != 0 {
		t.Fatalf("Rest neben vollem Data: %d", n)
	}
	// audio/ selbst voll (Ausnahmefall): dann warnt die Prüfung weiter
	full := t.TempDir()
	for i := 0; i < 16384; i++ { // 2 + 16 384 × 4 Einträge: kein Platz mehr für einen Tagesordner
		os.WriteFile(filepath.Join(full, fmt.Sprintf("SMMK842-S14_x%019d.flac", i)), nil, 0o644)
	}
	if n := fatOverflow(full, todo[:10], 4, isFAT(fsTypeFn(full))); n != 10 {
		t.Fatalf("audio voll: %d, erwartet 10", n)
	}
	// Großschreibung egal (FAT), zweiter Unterordner zählt getrennt
	os.Rename(filepath.Join(audio, "Data", "SMMK842-S14_20260525_123000.flac"), filepath.Join(audio, "Data", "smmk842-s14_20260525_123000.FLAC"))
	if n := fatOverflow(audio, todo[:1], 4, isFAT(fsTypeFn(audio))); n != 0 {
		t.Fatalf("Groß-/Kleinschreibung: %d", n)
	}
	if n := fatOverflow(audio, []srcFile{{Rel: "Data2/x.wav"}}, 4, isFAT(fsTypeFn(audio))); n != 0 {
		t.Fatalf("anderer Ordner: %d", n)
	}
	if w := fatWarning(`E:\backup`, 2462); w == "" {
		t.Fatal("Warnung leer")
	}
}
