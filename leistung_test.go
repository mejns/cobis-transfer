package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPerfInStatusAndLog(t *testing.T) {
	dir := t.TempDir()
	j := &Job{current: map[string]bool{}}
	j.st = JobStatus{Phase: "convert", SessionDir: dir, Transfer: true, TrTotal: 10, TrFiles: 4, TrTotalB: 100e6, TrBytes: 40e6,
		TotalBytes: 1e9, DoneBytes: 5e8, DoneFiles: 12, FlacBytes: 120e6}
	j.upAudio = 40e6
	j.flacFiles, j.flacB = 12, 120e6
	j.started = time.Now().Add(-100 * time.Second)
	j.newBytes = 5e8
	j.trStart = time.Now().Add(-100 * time.Second)
	j.trCopied = 40e6
	j.upBusy = 20 * time.Second
	j.writeStatusFile()
	var st statusFile
	b, _ := os.ReadFile(filepath.Join(dir, "status.json"))
	json.Unmarshal(b, &st)
	p := st.Leistung
	if p == nil || p.LineMBs != 2 || p.ConvMBs < 4.9 || p.UpMBs < 0.39 || p.UpLoad < 0.19 || p.UpLoad > 0.21 || p.Engpass != "umwandeln" || p.CPUs < 1 {
		t.Fatalf("Leistung: %+v", p)
	}
	if p.Waiting != 8 || p.WaitBytes != 80e6 {
		t.Fatalf("Rückstand: %+v", p)
	}
	// Hochladen fast ständig aktiv und Rückstand wächst → bremst: Hochladen
	j.upBusy = 95 * time.Second
	j.perfLast = time.Now().Add(-11 * time.Minute)
	j.writeStatusFile()
	b, _ = os.ReadFile(filepath.Join(dir, "status.json"))
	json.Unmarshal(b, &st)
	if st.Leistung.Engpass != "hochladen" {
		t.Fatalf("Engpass: %+v", st.Leistung)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "leistung.jsonl")); err != nil || len(b) < 20 {
		t.Fatalf("leistung.jsonl: %v %q", err, b)
	}
	j.writeStatusFile() // innerhalb von 10 min keine zweite Zeile
	b, _ = os.ReadFile(filepath.Join(dir, "leistung.jsonl"))
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d Zeilen", n)
	}
	// Ende des Laufs: genau eine Schlusszeile
	j.st.Phase = "done"
	j.writeStatusFile()
	j.writeStatusFile()
	b, _ = os.ReadFile(filepath.Join(dir, "leistung.jsonl"))
	if c := strings.Count(string(b), "\n"); c != 3 {
		t.Fatalf("Schlusszeile: %d Zeilen", c)
	}
	// upEnd ohne upBegin darf den Zähler nicht negativ machen
	j.upActive = 0
	j.upEnd()
	if j.upActive != 0 {
		t.Fatalf("upActive %d", j.upActive)
	}
}

// Fortgesetzter Lauf: Rückstand zählt über die ganze Sitzung; Netz weg → hochladen; angehalten → kein Engpass.
func TestPerfResumedAndStates(t *testing.T) {
	j := &Job{}
	j.st = JobStatus{Phase: "convert", Transfer: true, Resumed: 100, TrTotal: 104, TrFiles: 104,
		TotalBytes: 1e9, DoneBytes: 5e8}
	j.flacFiles, j.flacB = 130, 1300e6 // 100 fortgesetzt + 30 neu
	j.upAudio = 1040e6
	p := j.perf(j.Status())
	if p.Waiting != 26 || p.WaitBytes != 260e6 {
		t.Fatalf("Rückstand fortgesetzt: %+v", p)
	}
	j.upFails = 3
	if p = j.perf(j.Status()); p.Engpass != "hochladen" {
		t.Fatalf("Netz weg: %+v", p)
	}
	j.st.Phase = "stopped"
	if p = j.perf(j.Status()); p.Engpass != "" {
		t.Fatalf("angehalten: %+v", p)
	}
}
