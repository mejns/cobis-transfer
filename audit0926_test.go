package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Platte mit gleicher Seriennummer, aber ohne Kennungsdatei: nur übernehmen, wenn die Dateien
// laut Cloud-Spiegel wirklich darauf liegen.
func TestMirrorPlausible(t *testing.T) {
	initLoggerForTest()
	disk := t.TempDir()
	mirrorMu.Lock()
	mirrorCache["pidX"] = map[string]mirrorFile{"k": {entries: map[string]ledgerEntry{
		"a.flac": {sha: "1", rel: filepath.Join("S1", "a.flac")},
		"b.flac": {sha: "2", rel: filepath.Join("S1", "b.flac")},
	}}}
	delete(mirrorCache, "pidUnbekannt")
	mirrorMu.Unlock()
	if mirrorPlausible("pidUnbekannt", disk) == "" {
		t.Fatal("ohne geladenen Spiegel darf nicht übernommen werden")
	}
	if mirrorPlausible("pidX", disk) == "" {
		t.Fatal("leere Platte darf nicht als bekannte Platte gelten")
	}
	os.MkdirAll(filepath.Join(disk, "S1"), 0o755)
	os.WriteFile(filepath.Join(disk, "S1", "a.flac"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(disk, "S1", "b.flac"), []byte("x"), 0o644)
	if why := mirrorPlausible("pidX", disk); why != "" {
		t.Fatal("echte Platte abgelehnt:", why)
	}
}

func TestWriteJSONDurable(t *testing.T) {
	initLoggerForTest()
	p := filepath.Join(t.TempDir(), "x.json")
	if err := writeJSON(p, map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p + ".tmp"); err == nil {
		t.Fatal(".tmp liegen geblieben")
	}
}
