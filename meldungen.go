package main

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SenderMeld: Meldungen des Senders für Empfänger/Beobachter (ab 0.9.18). Aus der Dateiliste
// (state.jsonl, gibt es auch bei alten Sendern) und aus status.json (fehler/meldung/hinweise).
// Nur Zähler und wenige Beispiele – die Sitzung steht dauerhaft in sitzungen.json.
type SenderMeld struct {
	Rep       map[string]int `json:"rep,omitempty"`       // Reparaturgrund (Code) → Zahl der Dateien
	Mitte     int            `json:"mitte,omitempty"`     // nicht abgeschlossene Aufnahmen mitten im Zeitraum
	Fehler    int            `json:"fehler,omitempty"`    // Dateien mit Fehler (nicht umgewandelt)
	Beispiele []string       `json:"beispiele,omitempty"` // bis zu 3 „Datei: Fehler“
	Meldung   string         `json:"meldung,omitempty"`   // Meldung des Senders bei Halt/Problem
	Hinweise  []string       `json:"hinweise,omitempty"`  // letzte Hinweise des Senders (ohne Reparaturzeilen)
}

func (m *SenderMeld) empty() bool {
	return m == nil || (len(m.Rep) == 0 && m.Mitte == 0 && m.Fehler == 0 && m.Meldung == "" && len(m.Hinweise) == 0)
}

// repCode ordnet einen Reparaturtext (deutsch/englisch, alte und neue Fassung) einem festen Code zu.
func repCode(t string) string {
	l := strings.ToLower(t)
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(l, strings.ToLower(x)) {
				return true
			}
		}
		return false
	}
	switch {
	case has("Länge der Audiodaten fehlte", "length of audio data missing", "nicht sauber abgeschlossen", "not closed properly"):
		return "offen"
	case has("abgeschnitten", "truncated"):
		return "abgeschnitten"
	case has("RIFF-Größe", "RIFF size", "Größenangabe im Dateikopf", "size entry in file header"):
		return "groesse"
	case has("RIFF/WAVE-Kennung", "RIFF/WAVE marker"):
		return "kennung"
	case has("ungültiger Chunk", "invalid chunk"):
		return "chunk"
	case has("BlockAlign"):
		return "blockalign"
	case has("Formatangaben fehlten", "format information was missing"):
		return "format"
	case has("letztes Sample", "last sample"):
		return "sample"
	}
	return "sonst"
}

// aufnahmeAbgebrochen: Reparatur zeigt eine nicht abgeschlossene/abgebrochene Aufnahme.
func aufnahmeAbgebrochen(code string) bool { return code == "offen" || code == "abgeschnitten" }

var urlRe = regexp.MustCompile(`https?://[^\s"']*/`) // Adresse bis zum letzten „/“ (Host/Ordner)

var pathRe = regexp.MustCompile(`(?:[A-Za-z]:)?[\\/][^:*?"<>|\r\n\t]*[\\/]`) // bis zum letzten Trenner (Pfade mit Leerzeichen)

// kurzText: Pfade auf den Dateinamen kürzen (kein Benutzername), höchstens n Zeichen.
func kurzText(s string, n int) string {
	s = urlRe.ReplaceAllString(s, "…/")
	s = strings.TrimSpace(pathRe.ReplaceAllString(s, ""))
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}

// summarizeState: Reparaturgründe, Abbrüche mitten im Zeitraum und Fehler aus der Dateiliste.
// „Mitten im Zeitraum“ = nicht die zeitlich letzte Datei ihres Rekorders (die letzte Datei
// einer Karte ist beim Kartenwechsel während der Aufnahme normal offen).
func summarizeState(state map[string]FileEntry) *SenderMeld {
	m := &SenderMeld{}
	last := map[string]time.Time{}
	for _, e := range state {
		if t, pre, ok := fileTime(e.Rel); ok && t.After(last[pre]) {
			last[pre] = t
		}
	}
	var errs []FileEntry
	for _, e := range state {
		switch e.Status {
		case "repariert":
			seen := map[string]bool{}
			abort := false
			for _, r := range e.Repairs {
				abort = abort || aufnahmeAbgebrochen(repCode(r))
			}
			for _, r := range e.Repairs {
				c := repCode(r)
				if abort && (c == "groesse" || c == "sample") {
					continue // Folge der abgebrochenen Aufnahme, kein eigener Grund
				}
				if !seen[c] {
					seen[c] = true
					if m.Rep == nil {
						m.Rep = map[string]int{}
					}
					m.Rep[c]++
				}
			}
			if abort {
				if t, pre, ok := fileTime(e.Rel); ok && t.Before(last[pre]) {
					m.Mitte++
				}
			}
		case "fehler":
			m.Fehler++
			errs = append(errs, e)
		}
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i].Rel < errs[j].Rel })
	for i := 0; i < len(errs) && i < 3; i++ {
		m.Beispiele = append(m.Beispiele, kurzText(filepath.Base(errs[i].Rel)+": "+errs[i].Error, 160))
	}
	return m
}

// applyStatusMeld: Angaben aus status.json (Sender ab 0.9.18) einarbeiten.
// useFehler: Fehlerzahl aus status.json übernehmen – nur, wenn keine Dateiliste ausgewertet ist
// (Beobachter ohne Ralphs Stand); sonst gilt die Dateiliste.
func applyStatusMeld(m *SenderMeld, st statusFile, useFehler bool) *SenderMeld {
	if m == nil && st.Fehler == 0 && st.Meldung == "" && len(st.Hinweise) == 0 {
		return m
	}
	if m == nil {
		m = &SenderMeld{}
	}
	if useFehler && st.Fehler > m.Fehler {
		m.Fehler = st.Fehler
	}
	m.Meldung = kurzText(st.Meldung, 200)
	m.Hinweise = nil
	for _, h := range st.Hinweise {
		if h = kurzText(h, 160); h != "" {
			m.Hinweise = append(m.Hinweise, h)
		}
	}
	return m
}

// senderHinweise: letzte Hinweise des Senders ohne Reparaturzeilen (die stehen in state.jsonl).
func senderHinweise(notes []string, n int) []string {
	var out []string
	for i := len(notes) - 1; i >= 0 && len(out) < n; i-- {
		t := notes[i]
		if strings.Contains(t, ": repariert") || strings.Contains(t, ": repaired") {
			continue
		}
		out = append(out, kurzText(t, 160))
	}
	return out
}
