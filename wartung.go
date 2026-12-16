package main

// Wartung der Stationen (alle 6 Monate): von Hand eingetragene Wartungstage, gemeinsam für
// Empfänger und Beobachter in der Cloud (.cobis/wartung.json). Ein eingetragener Tag geht in
// der Anzeige vor die Schätzung aus den Daten (letzte Aufnahme / Einlesen der Karte).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Wartung struct {
	Datum string `json:"datum"` // JJJJ-MM-TT
	Von   string `json:"von"`   // Rechner
	Zeit  string `json:"zeit"`  // eingetragen am (RFC3339)
	// vorläufig: nur ungefähr bekannt (Tabelle, grober Aufbautag, Angabe von Jonas) – darf einmal durch
	// den richtigen Tag ersetzt werden, danach festgesetzt (ab 0.9.16)
	Vorlaeufig bool `json:"vorlaeufig,omitempty"`
}

const wartungPath = ".cobis/wartung.json"

var (
	wartungMu    sync.Mutex
	wartungSetMu sync.Mutex
	wartungCache = map[string]Wartung{}
	wartungSeen  bool // wartung.json schon einmal aus der Cloud gelesen
)

func wartungSnapshot() map[string]Wartung {
	wartungMu.Lock()
	defer wartungMu.Unlock()
	out := make(map[string]Wartung, len(wartungCache))
	for k, v := range wartungCache {
		out[k] = v
	}
	return out
}

// wartungStart: einmalige Übernahme der Spalte „Datum letzte Wartung“ aus der Tabelle
// „CoBiS_Standorte_potentielle Standorte_Kontaktpersonen“ (Stand 10.12.2026). Wird nur
// verwendet, solange es in der Cloud noch keine wartung.json gibt.
var wartungStart = map[string]string{
	"S1": "2026-10-30", "S2": "2026-10-13", "S3": "2026-07-18", "S4": "2026-11-26",
	"S5": "2026-12-08", "S7": "2026-06-18", "S9": "2026-06-16", "S10": "2026-11-14",
	"S11": "2026-10-15", "S20": "2026-10-19", "S23": "2026-10-15",
}

// wartungKorrektur: von Jonas berichtigte oder neu aus der Tabelle übernommene Wartungstage
// (gleicher Tag = vorläufigen Wert bestätigen). Je Station ein Eintrag; „alt“ = der zu ersetzende Wert.
// Ersetzt wird nur, solange der Eintrag noch genau der alte Wert aus der Tabelle oder ein
// vorläufiger Tag ist – ein später von Hand eingetragener Tag bleibt unberührt.
var wartungKorrektur = map[string]struct{ alt, neu, von, altVon string }{
	// Norderney: 0.9.16 setzte 17.10.; laut Jonas (15.12.) gilt der Tabellenwert 15.10. Herkunft
	// bewusst nicht „Tabelle…“, sonst setzte ein Empfänger mit 0.9.16–0.9.20 wieder 17.10.
	"S11": {"2026-10-17", "2026-10-15", "Jonas 15.12.2026 (laut Tabelle: Wartung Norderney am 15.10.)", "Korrektur Jonas 13.12.2026 (Wartung Norderney am 17.10.)"},
	// Saaremaa: 0.9.17 setzte den Aufbau (15.10.) – laut Jonas (15.12.) war am 19.10. doch Wartung.
	// altVon: auch diesen früheren Korrektur-Eintrag ersetzen (er beginnt nicht mit „Tabelle“).
	"S20": {"2026-10-15", "2026-10-19", "Jonas 15.12.2026 (Wartung Saaremaa am 19.10.)", "Aufbau (Aufnahmestart laut Tabelle; seitdem nicht gewartet, Jonas 13.12.2026)"},
	"S9":  {"2026-06-16", "2026-12-01", "Jonas 15.12.2026 (Wartung Borkum am 01.12., Daten per Post)", ""},
	"S14": {"2025-10-29", "2026-10-20", "Jonas 15.12.2026 (Wartung Nigehörn am 20.10.)", ""}, // ersetzt den vorläufigen Tabellenwert
	// Neue Wartungstage aus der Tabelle (Spalte „Datum letzte Wartung“, Stand 15.12.2026) – ersetzen
	// die vorläufigen Werte; gleicher Tag = bestätigt (dann fest)
	"S12": {"2026-07-01", "2026-07-01", "Tabelle 15.12.2026 (Datum letzte Wartung)", ""},
	"S15": {"2026-03-23", "2026-09-03", "Tabelle 15.12.2026 (Datum letzte Wartung)", ""},
	"S17": {"2026-04-29", "2026-09-28", "Tabelle 15.12.2026 (Datum letzte Wartung)", ""},
	"S18": {"2026-04-19", "2026-09-06", "Tabelle 15.12.2026 (Datum letzte Wartung)", ""},
	"S19": {"2026-04-10", "2026-09-10", "Tabelle 15.12.2026 (Datum letzte Wartung)", ""},
	"S21": {"2026-10-04", "2026-10-04", "Tabelle 15.12.2026 (Datum letzte Wartung)", ""},
	"S16": {"2026-11-22", "2026-11-22", "Jonas 15.12.2026 (laut Tabelle: Wartung Kap Arkona am 22.11.)", ""}, // vorläufig → fest
}

// wartungNachtrag: Stationen ohne Wartungstag bekommen vorläufig einen ungefähren Tag (Stand
// 13.12.2026, mit Jonas): „Datum des letzten Files“ oder Aufnahmestart aus der Tabelle bzw.
// Jonas' Angabe (Herkunft in wartungNachtragVon) – nur, wenn noch kein Eintrag da ist.
var wartungNachtrag = map[string]string{
	"S12": "2026-07-01", "S14": "2025-10-29", "S15": "2026-03-23", "S17": "2026-04-29", "S21": "2026-10-04",
	"S16": "2026-11-22", // Kap Arkona: laut Jonas „ca. 22.11.“
	"S13": "2026-10-01", // Skagen: Aufbau laut Jonas „ganz grob 01.10.“, seitdem nicht gewartet
	"S18": "2026-04-19", // Kieler Ort: Aufnahmestart laut Tabelle, vermutlich noch keine Wartung (Jonas)
	"S19": "2026-04-10", // Spülfelder Markgrafenheide: dito
	"S32": "2026-06-03", // Alfsee: Aufbau, seitdem keine Wartung bekannt (Wartung wird intern abgestimmt)
}

// wartungNachtragVon: Herkunft eines Nachtrags (Standard: Tabelle, Datum des letzten Files).
var wartungNachtragVon = map[string]string{
	"S16": "Jonas 13.12.2026 (ungefähr)",
	"S13": "Aufbau, ungefähr (Jonas 13.12.2026)",
	"S32": "Aufbau laut Tabelle; Wartung in Abstimmung",
	"S18": "Aufnahmestart laut Tabelle; vermutlich noch keine Wartung",
	"S19": "Aufnahmestart laut Tabelle; vermutlich noch keine Wartung",
}

// applyWartungKorrektur: berichtigt und ergänzt m an Ort und Stelle; true, wenn sich etwas geändert hat.
func applyWartungKorrektur(m map[string]Wartung) bool {
	changed := false
	for st, d := range wartungNachtrag {
		if _, ok := m[st]; !ok {
			von := wartungNachtragVon[st]
			if von == "" {
				von = "Tabelle, Datum des letzten Files (Übernahme 13.12.2026)"
			}
			m[st] = Wartung{Datum: d, Von: von, Zeit: "2026-12-13T12:00:00+01:00", Vorlaeufig: true}
			changed = true
		}
	}
	for st, k := range wartungKorrektur {
		if w, ok := m[st]; ok && w.Datum == k.alt && w.Von != k.von && (strings.HasPrefix(w.Von, "Tabelle") || w.Vorlaeufig || (k.altVon != "" && w.Von == k.altVon)) {
			m[st] = Wartung{Datum: k.neu, Von: k.von, Zeit: "2026-12-13T12:00:00+01:00"}
			changed = true
		}
	}
	return changed
}

// refreshWartung: eingetragene Wartungstage aus der Cloud lesen (in jeder Runde). Gibt es
// noch keine, wird die Übernahme aus der Tabelle angelegt.
func refreshWartung(ctx context.Context, rm Remote) {
	var b bytes.Buffer
	err := rm.Get(ctx, wartungPath, &b)
	var m map[string]Wartung
	switch {
	case errors.Is(err, errNotFound) || os.IsNotExist(err):
		// nur anlegen, wenn sicher keine Datei da ist (Ordner lesbar, ohne wartung.json) und
		// dieser Rechner noch nie eine gelesen hat – ein einzelnes 404 überschreibt nichts
		wartungMu.Lock()
		seen := wartungSeen
		wartungMu.Unlock()
		if seen || !wartungAbsent(ctx, rm) {
			return
		}
		m = wartungSeed()
		if out, err := json.MarshalIndent(m, "", "  "); err == nil {
			putAtomic(ctx, rm, wartungPath, out) // best effort; sonst nächste Runde
		}
	case err != nil:
		return // Netz: alten Stand behalten
	default:
		if json.Unmarshal(b.Bytes(), &m) != nil {
			return
		}
		if m == nil {
			m = map[string]Wartung{}
		}
		wartungMu.Lock()
		wartungSeen = true
		wartungMu.Unlock()
		if applyWartungKorrektur(m) {
			// unter derselben Sperre wie setWartung, frisch gelesen, damit kein gleichzeitiger
			// Eintrag verloren geht; scheitert es, gilt die Korrektur hier trotzdem (nächste Runde)
			wartungSetMu.Lock()
			var fb bytes.Buffer
			if rm.Get(ctx, wartungPath, &fb) == nil {
				var fm map[string]Wartung
				if json.Unmarshal(fb.Bytes(), &fm) == nil && fm != nil {
					if applyWartungKorrektur(fm) {
						if out, err := json.MarshalIndent(fm, "", "  "); err == nil {
							if err := putAtomic(ctx, rm, wartungPath, out); err != nil {
								logf("Wartung: Korrektur nicht gespeichert (%v) – nächste Runde", err)
							} else {
								logf("Wartung: Tabellenwerte berichtigt/ergänzt (Übernahme 13.12.2026)")
							}
						}
					}
					m = fm
				}
			}
			wartungSetMu.Unlock()
		}
	}
	wartungMu.Lock()
	wartungCache = m
	wartungMu.Unlock()
}

// wartungSeed: Übernahme aus der Tabelle als Startstand.
func wartungSeed() map[string]Wartung {
	m := map[string]Wartung{}
	for st, d := range wartungStart {
		m[st] = Wartung{Datum: d, Von: "Tabelle (Übernahme 10.12.2026)", Zeit: "2026-12-10T15:00:00+01:00"}
	}
	applyWartungKorrektur(m)
	return m
}

// wartungAbsent: .cobis ist lesbar und enthält keine wartung.json.
func wartungAbsent(ctx context.Context, rm Remote) bool {
	es, err := rm.List(ctx, path.Dir(wartungPath))
	if err != nil {
		return errors.Is(err, errNotFound) || os.IsNotExist(err) // Ordner gibt es noch gar nicht
	}
	for _, e := range es {
		if !e.Dir && e.Name == path.Base(wartungPath) {
			return false
		}
	}
	return true
}

var reDatum = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
var reStation = regexp.MustCompile(`^S\d{1,3}$`)

// setWartung: Wartungstag einer Station eintragen (datum leer: Eintrag entfernen).
func setWartung(station, datum string) error {
	if !reStation.MatchString(station) {
		return fmt.Errorf("unbekannte Station")
	}
	if datum == "" { // eingetragene Wartungstage sind festgesetzt (11.12. mit Jonas): kein Löschen
		return fmt.Errorf("Eingetragene Wartungstage sind festgesetzt")
	}
	{
		if _, err := time.Parse("2006-01-02", datum); !reDatum.MatchString(datum) || err != nil {
			return fmt.Errorf("Datum bitte als TT.MM.JJJJ")
		}
		if datum > time.Now().Format("2006-01-02") {
			return fmt.Errorf("Wartungstag liegt in der Zukunft")
		}
	}
	cfg := loadRecvConfig()
	if cfg.Cloud.Empty() {
		return fmt.Errorf("Cloud nicht eingerichtet")
	}
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return err
	}
	wartungSetMu.Lock() // nur das Eintragen serialisieren – die Anzeige wartet nicht aufs Netz
	defer wartungSetMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// frisch lesen, ändern, schreiben (Ralph und Jonas können eintragen)
	var m map[string]Wartung
	var b bytes.Buffer
	if err := rm.Get(ctx, wartungPath, &b); err == nil {
		if json.Unmarshal(b.Bytes(), &m) != nil {
			return fmt.Errorf("wartung.json in der Cloud unlesbar")
		}
	} else if errors.Is(err, errNotFound) || os.IsNotExist(err) {
		if wartungAbsent(ctx, rm) {
			m = wartungSeed() // noch keine Datei: mit der Übernahme aus der Tabelle beginnen
		} else {
			return fmt.Errorf("Wartungstage in der Cloud gerade nicht lesbar – bitte später nochmal")
		}
	} else {
		return err
	}
	if m == nil {
		m = map[string]Wartung{}
	}
	if old, ok := m[station]; ok && old.Datum != "" && !old.Vorlaeufig { // nur einmal eintragen: festgesetzte Tage bleiben (vorläufige darf man einmal ersetzen)
		return fmt.Errorf("Für %s ist schon ein Wartungstag eingetragen (%s)", station, old.Datum)
	}
	m[station] = Wartung{Datum: datum, Von: hostName(), Zeit: time.Now().Format(time.RFC3339)}
	out, _ := json.MarshalIndent(m, "", "  ")
	if err := putAtomic(ctx, rm, wartungPath, out); err != nil {
		return err
	}
	wartungMu.Lock()
	wartungCache, wartungSeen = m, true
	wartungMu.Unlock()
	return nil
}
