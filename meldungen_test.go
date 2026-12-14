package main

import (
	"strings"
	"testing"
)

func TestRepCode(t *testing.T) {
	cases := map[string]string{
		"Länge der Audiodaten fehlte im Kopf (typisch nach Stromausfall)":   "offen",
		"length of audio data missing in header (typical after power loss)": "offen",
		tr("Aufnahme war nicht sauber abgeschlossen (z. B. Karte entnommen oder Strom weg) – Audiodaten vollständig übernommen", "recording was not closed properly (e.g. card removed or power lost) – audio data fully kept"): "offen",
		"Datei ist abgeschnitten – vorhandener Teil wird übernommen": "abgeschnitten",
		"RIFF-Größe im Kopf passte nicht zur Dateigröße":             "groesse",
		"size entry in file header corrected":                        "groesse",
		"BlockAlign im Formatkopf korrigiert":                        "blockalign",
		"irgendwas":                                                  "sonst",
	}
	for in, want := range cases {
		if got := repCode(in); got != want {
			t.Errorf("%q → %q, erwartet %q", in, got, want)
		}
	}
}

func TestSummarizeState(t *testing.T) {
	off := "Länge der Audiodaten fehlte im Kopf (typisch nach Stromausfall)"
	st := map[string]FileEntry{
		"a": {Rel: "SMMK4_20261101_000000.wav", Status: "ok"},
		"b": {Rel: "SMMK4_20261102_000000.wav", Status: "repariert", Repairs: []string{off, "RIFF-Größe im Kopf passte nicht zur Dateigröße"}},
		"c": {Rel: "SMMK4_20261103_000000.wav", Status: "fehler", Error: `C:\Users\Max Muster\Karte\SMMK4_20261103_000000.wav: Lesefehler: EOF`},
		"d": {Rel: "SMMK4_20261210_120000.wav", Status: "repariert", Repairs: []string{off}}, // letzte Datei: normal
	}
	m := summarizeState(st)
	if m.Rep["offen"] != 2 || m.Rep["groesse"] != 0 || m.Mitte != 1 || m.Fehler != 1 {
		t.Fatalf("%+v", m)
	}
	if len(m.Beispiele) != 1 || strings.Contains(m.Beispiele[0], "Max Muster") || !strings.Contains(m.Beispiele[0], "Lesefehler") {
		t.Fatalf("Beispiel: %q", m.Beispiele)
	}
	m = applyStatusMeld(m, statusFile{Fehler: 2, Meldung: "Upload unterbrochen", Hinweise: []string{"Cloud: Zeitüberschreitung"}}, false)
	if m.Fehler != 1 || m.Meldung != "Upload unterbrochen" || len(m.Hinweise) != 1 {
		t.Fatalf("%+v", m)
	}
	if !(&SenderMeld{}).empty() || summarizeState(map[string]FileEntry{"x": {Rel: "x.wav", Status: "ok"}}).empty() == false {
		t.Fatal("empty")
	}
}

func TestSenderHinweise(t *testing.T) {
	notes := []string{"a.wav: repariert, vollständig nutzbar – x", "Fortsetzung: 3 von 9", "b.wav: repaired, fully usable – y", "Cloud: Fehler"}
	h := senderHinweise(notes, 5)
	if len(h) != 2 || h[0] != "Cloud: Fehler" || h[1] != "Fortsetzung: 3 von 9" {
		t.Fatalf("%q", h)
	}
}

func TestApplyStatusMeldObserver(t *testing.T) {
	m := applyStatusMeld(nil, statusFile{Fehler: 2}, true)
	if m == nil || m.Fehler != 2 {
		t.Fatalf("%+v", m)
	}
	// Sender meldet nichts mehr: alte Meldung/Hinweise verschwinden, Zähler bleiben
	old := &SenderMeld{Rep: map[string]int{"offen": 1}, Meldung: "Angehalten", Hinweise: []string{"x"}}
	m = applyStatusMeld(old, statusFile{}, false)
	if m.Meldung != "" || len(m.Hinweise) != 0 || m.Rep["offen"] != 1 {
		t.Fatalf("%+v", m)
	}
	if applyStatusMeld(nil, statusFile{}, true) != nil {
		t.Fatal("nil erwartet")
	}
}

func TestKurzText(t *testing.T) {
	cases := map[string]string{
		`Put "https://u1-sub4.your-storagebox.de/S4_x/a.flac.part": EOF`: `Put "…/a.flac.part": EOF`,
		"WAV/FLAC bleibt":                    "WAV/FLAC bleibt",
		`open /home/max/Karte/a.wav: denied`: `open a.wav: denied`,
	}
	for in, want := range cases {
		if got := kurzText(in, 160); got != want {
			t.Errorf("%q → %q, erwartet %q", in, got, want)
		}
	}
}
