package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestShouldCheckUpdate(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	idle := now.Add(-2 * time.Minute) // lange genug im Leerlauf
	var zero time.Time
	cases := []struct {
		last, idleSince time.Time
		pending         bool
		retryAt         time.Time
		want            bool
	}{
		{zero, idle, false, zero, true},                        // erster Leerlauf nach dem Start
		{zero, zero, false, zero, false},                       // beschäftigt: warten, nicht 6 h
		{zero, now.Add(-30 * time.Second), false, zero, false}, // erst kurz im Leerlauf (Schluss-Status)
		{now.Add(-time.Minute), idle, true, zero, true},        // Version wartet, jetzt Leerlauf: sofort
		{now.Add(-time.Minute), zero, true, zero, false},       // noch beschäftigt
		{now.Add(-5 * time.Hour), idle, false, zero, false},    // regulär erst nach 6 h
		{now.Add(-6 * time.Hour), idle, false, zero, true},
		{now.Add(-20 * time.Minute), idle, false, now.Add(-time.Minute), true},     // Netzfehler: Wiederholung fällig
		{now.Add(-5 * time.Minute), idle, false, now.Add(10 * time.Minute), false}, // noch nicht fällig
	}
	for i, c := range cases {
		if got := shouldCheckUpdate(c.last, now, c.idleSince, c.pending, c.retryAt); got != c.want {
			t.Errorf("Fall %d: %v, erwartet %v", i, got, c.want)
		}
	}
}

func TestUpdStatusFileAndReport(t *testing.T) {
	oldDir := appDir
	t.Cleanup(func() {
		appDir = oldDir
		updMu.Lock()
		updStatus, updPrev = "", ""
		updMu.Unlock()
	})
	appDir = t.TempDir()
	initLoggerForTest()
	setUpdStatus("prüfe auf neue Version …") // Zwischenstand: nicht gemerkt
	if _, err := os.Stat(filepath.Join(appDir, "update_status.txt")); err == nil {
		t.Fatal("Zwischenstand gespeichert")
	}
	setUpdStatus("Update nicht möglich (Datei gesperrt): x")
	b, _ := os.ReadFile(filepath.Join(appDir, "update_status.txt"))
	if !strings.Contains(string(b), "Update nicht möglich") {
		t.Fatalf("Datei: %q", b)
	}
	cur, _ := updateReport()
	if cur != "Update nicht möglich (Datei gesperrt): x" {
		t.Fatalf("aktuell: %q", cur)
	}
	// Anzeige beim Empfänger
	if got := helperUpdText(statusFile{Update: "aktuell (0.9.18)", UpdateVorher: "13.12.2026 11:00 Update nicht möglich: y"}); got != "aktuell (0.9.18) · vorher: 13.12.2026 11:00 Update nicht möglich: y" {
		t.Fatalf("beide: %q", got)
	}
	if got := helperUpdText(statusFile{UpdateVorher: "13.12.2026 11:00 aktuell (0.9.18)"}); got != "vorher: 13.12.2026 11:00 aktuell (0.9.18)" {
		t.Fatalf("nur vorher: %q", got)
	}
	if got := helperUpdText(statusFile{Update: "aktuell (0.9.18)", UpdateVorher: "13.12.2026 11:00 aktuell (0.9.18)"}); got != "aktuell (0.9.18)" {
		t.Fatalf("doppelt: %q", got)
	}
}

func TestWaitStatusUploads(t *testing.T) {
	statusRunning.Add(1)
	go func() { time.Sleep(50 * time.Millisecond); statusRunning.Add(-1) }()
	start := time.Now()
	waitStatusUploads(5 * time.Second)
	if d := time.Since(start); d < 40*time.Millisecond || d > 2*time.Second {
		t.Fatalf("Wartezeit %v", d)
	}
}

func TestDlRetryDelay(t *testing.T) {
	want := []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour}
	for i, w := range want {
		if got := dlRetryDelay(i + 1); got != w {
			t.Errorf("%d. Fehlschlag: %v, erwartet %v", i+1, got, w)
		}
	}
}

func TestBusyCountsReceiverScan(t *testing.T) {
	old := updRecvRole
	t.Cleanup(func() { updRecvRole = old })
	updRecvRole = true
	if busy() {
		t.Fatal("ohne Durchlauf beschäftigt")
	}
	scanMu.Lock()
	b := busy()
	scanMu.Unlock()
	if !b {
		t.Fatal("laufender Durchlauf nicht als beschäftigt gezählt")
	}
	updRecvRole = false
	scanMu.Lock()
	b = busy()
	scanMu.Unlock()
	if b {
		t.Fatal("Sender: Durchlaufsperre darf nicht zählen")
	}
}
