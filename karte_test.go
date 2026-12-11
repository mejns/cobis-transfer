package main

import (
	"testing"
	"time"
)

func TestNormStation(t *testing.T) {
	for in, want := range map[string]string{"S05": "S5", "s10": "S10", " S7 ": "S7", "TEST": "TEST", "S": "S"} {
		if got := normStation(in); got != want {
			t.Errorf("normStation(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

func TestUpFromStatus(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st := statusFile{Phase: "convert", Updated: now.Add(-time.Minute).Format(time.RFC3339),
		Leistung: &perfInfo{UpMBs: 2.4, UpLoad: 0.9}}
	if v, _ := upFromStatus(st, now); v != 2.4 {
		t.Errorf("frisch und lädt: %v", v)
	}
	st.Updated = now.Add(-10 * time.Minute).Format(time.RFC3339)
	if v, _ := upFromStatus(st, now); v != 0 {
		t.Errorf("veraltet muss 0 sein: %v", v)
	}
	st.Updated = now.Format(time.RFC3339)
	st.Phase = "done"
	if v, _ := upFromStatus(st, now); v != 0 {
		t.Errorf("fertig muss 0 sein: %v", v)
	}
	st.Phase = "convert"
	st.Leistung = nil
	if v, _ := upFromStatus(st, now); v != upUnknown {
		t.Errorf("ohne Leistung (alter Sender): lädt, Tempo unbekannt – %v", v)
	}
}

func TestRateMeter(t *testing.T) {
	m := &rateMeter{}
	t0 := time.Now()
	if r := m.rate(t0); r != 0 {
		t.Fatalf("leer: %v", r)
	}
	m.add(10_000_000)
	if r := m.rate(t0.Add(5 * time.Second)); r < 1.9 || r > 2.1 {
		t.Errorf("10 MB in 5 s: %v", r)
	}
	if r := m.rate(t0.Add(40 * time.Second)); r != 0 {
		t.Errorf("lange nichts: %v", r)
	}
}

func TestStandortValid(t *testing.T) {
	if !(&Standort{Name: "x", Lon: 8.1, Lat: 53.2}).valid() {
		t.Error("Petersfehn muss gültig sein")
	}
	if (&Standort{Lon: 120, Lat: 10}).valid() || (*Standort)(nil).valid() {
		t.Error("außerhalb/leer muss ungültig sein")
	}
}

func TestNoteKarteRels(t *testing.T) {
	karteMu.Lock()
	karteTops = nil
	karteMu.Unlock()
	noteKarteRels([]string{"S10/S10_Spiekeroog_x", "S4/S4_Helgoland_y", "alt_ohne_unterkonto"})
	karteMu.Lock()
	defer karteMu.Unlock()
	if len(karteTops) != 2 || karteTops[0] != "S10" || karteTops[1] != "S4" {
		t.Errorf("Unterkonten: %v", karteTops)
	}
}

func TestUpUnknownOldSender(t *testing.T) {
	now := time.Now()
	st := statusFile{Phase: "convert", Updated: now.Add(-4 * time.Minute).Format(time.RFC3339)}
	if mbs, _ := upFromStatus(st, now); mbs != upUnknown {
		t.Fatalf("alter Sender: %v", mbs)
	}
	st.Updated = now.Add(-20 * time.Minute).Format(time.RFC3339)
	if mbs, _ := upFromStatus(st, now); mbs != 0 {
		t.Fatalf("alter Stand: %v", mbs)
	}
	st.Phase, st.Updated = "done", now.Format(time.RFC3339)
	if mbs, _ := upFromStatus(st, now); mbs != 0 {
		t.Fatalf("fertig: %v", mbs)
	}
}

func TestMarkExtern(t *testing.T) {
	tmp := t.TempDir()
	appDir = tmp
	initLoggerForTest()
	r := &Receiver{sessions: map[string]*RecvSession{
		"S10_a": {Key: "S10_a", Station: "S10", HelperPhase: "done", TotalFiles: 6423, Secured1: 25},
		"S10_b": {Key: "S10_b", Station: "S10", HelperPhase: "convert"},
	}}
	lock.mu.Lock()
	lock.known, lock.active, lock.released = true, true, false
	lock.mu.Unlock()
	defer func() { lock.mu.Lock(); lock.known, lock.active = false, false; lock.mu.Unlock() }()
	if err := r.markExtern("S10_b", false); err == nil {
		t.Fatal("laufende Übertragung markiert")
	}
	if err := r.markExtern("S10_a", false); err != nil {
		t.Fatal(err)
	}
	if s := r.sessions["S10_a"]; !s.Extern || !s.Complete {
		t.Fatalf("nicht markiert: %+v", s)
	}
	if err := r.markExtern("S10_a", true); err != nil {
		t.Fatal(err)
	}
	if s := r.sessions["S10_a"]; s.Extern || s.Complete {
		t.Fatalf("nicht zurückgenommen: %+v", s)
	}
}
