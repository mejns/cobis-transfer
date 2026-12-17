package main

// Übersicht „Bisherige Übertragungen“ im Sender + Hochladen fortsetzen ohne SD-Karte.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type HistoryItem struct {
	ID          string   `json:"id"`
	StationCode string   `json:"station_code"`
	Name        string   `json:"name"`
	Station     string   `json:"station"`
	Zeitraum    string   `json:"zeitraum"`
	Started     string   `json:"gestartet"`
	Source      string   `json:"quelle"`
	SourceOK    bool     `json:"quelle_da"`
	ConvDone    bool     `json:"umgewandelt"`
	ConvFiles   int      `json:"dateien_fertig"`
	TotalFiles  int      `json:"dateien_gesamt"`
	Transfer    bool     `json:"uebertragung"`
	TrFiles     int      `json:"hochgeladen"`
	TrTotal     int      `json:"hochzuladen"`
	Receipt     *Receipt `json:"quittung,omitempty"`
	Active      bool     `json:"aktiv"`
	DiskMissing bool     `json:"festplatte_fehlt"`
	started     time.Time
}

func history() []HistoryItem {
	relocateSessions() // neuer Laufwerksbuchstabe: ältere Übertragungen mitnehmen
	cfgMu.Lock()
	m := loadSessions()
	cfgMu.Unlock()
	active := job.Status()
	codes := map[string]bool{}
	for _, k := range loadConfig().stationCodes() {
		codes[k] = true
	}
	var out []HistoryItem
	for fp, s := range m {
		if s.Dir == "" || s.Hidden {
			continue
		}
		// nur Übertragungen der eigenen Station(en) (Ordner „S11_Norderney_…“)
		if len(codes) > 0 && !codes[stationOfDir(s.Dir)] {
			continue
		}
		h := HistoryItem{ID: fp, StationCode: stationOfDir(s.Dir), Name: filepath.Base(s.Dir), Source: s.Source, Started: s.Started.Format("02.01.2006"), started: s.Started,
			ConvDone: s.Complete, Transfer: s.TrDir != "", Active: active.SessionDir == s.Dir && (active.Phase == "scan" || active.Phase == "convert")}
		if st, err := os.Stat(s.Source); err == nil && st.IsDir() {
			h.SourceOK = true
		}
		if _, err := os.Stat(s.Dir); err != nil {
			h.DiskMissing = true
		}
		var sf statusFile
		if b, err := os.ReadFile(filepath.Join(s.Dir, "status.json")); err == nil {
			json.Unmarshal(b, &sf)
		}
		h.Station = strings.TrimSpace(sf.Station + " " + sf.StationName)
		if len(sf.FirstFile) >= 10 && len(sf.LastFile) >= 10 {
			h.Zeitraum = sf.FirstFile[:10] + " – " + sf.LastFile[:10]
		}
		h.TotalFiles = sf.TotalFiles
		state := loadState(filepath.Join(s.Dir, "state.jsonl"))
		h.ConvFiles = len(state)
		if h.Transfer {
			_, cloud := cloudName(s.TrDir)
			up := map[string]bool{}
			if cloud {
				up = loadUploaded(s.Dir)
			}
			for _, e := range state {
				if e.Flac == "" {
					continue
				}
				h.TrTotal++
				if cloud {
					if up["audio/"+e.Flac] {
						h.TrFiles++
					}
				} else if fi, err := os.Stat(filepath.Join(s.TrDir, "audio", filepath.FromSlash(e.Flac))); err == nil && fi.Size() == e.Bytes {
					h.TrFiles++
				}
			}
			h.Receipt = receiptFor(s.TrDir, fp, s.Dir)
		}
		out = append(out, h)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].started.After(out[b].started) })
	return out
}

// StartTransferOnly: Umwandlung ist fertig, nur das Hochladen (Kopieren in den Cloud-Ordner)
// wird fortgesetzt – dafür wird die SD-Karte nicht gebraucht.
func (j *Job) StartTransferOnly(fp string, cfg Config) error {
	if j.Running() {
		return fmt.Errorf("%s", msgBusy())
	}
	relocateSessions() // neuer Laufwerksbuchstabe
	cfgMu.Lock()
	s, ok := loadSessions()[fp]
	cfgMu.Unlock()
	if !ok || s.Dir == "" {
		return fmt.Errorf("%s", tr("Übertragung nicht gefunden", "transfer not found"))
	}
	if _, err := os.Stat(s.Dir); err != nil {
		return fmt.Errorf(tr("die externe Festplatte mit den umgewandelten Dateien ist nicht angeschlossen (%s)", "the external hard drive with the converted files is not connected (%s)"), s.Dir)
	}
	trDir := cloudPrefix + filepath.Base(s.Dir)
	var sf statusFile
	if b, err := os.ReadFile(filepath.Join(s.Dir, "status.json")); err == nil {
		json.Unmarshal(b, &sf)
	}
	st := sf.Station
	if st == "" {
		st = stationOfDir(s.Dir)
	}
	if cfg.multi() {
		if _, ok := cfg.findStation(st); !ok {
			return fmt.Errorf(tr("für Station %s ist in diesem Programm kein Zugang eingerichtet", "this program has no access set up for station %s"), st)
		}
	} else if cfg.Cloud.Empty() {
		return fmt.Errorf("%s", tr("kein Cloud-Zugang eingerichtet (Einstellungen → Zugangscode)", "no cloud access set up (Settings → access code)"))
	}
	if sf.Station == "" {
		sf.Station = st
	}
	if sf.Fehler == 0 { // status.json fehlt oder ist alt: Fehlerzahl aus der Dateiliste
		sf.Fehler = summarizeState(loadState(filepath.Join(s.Dir, "state.jsonl"))).Fehler
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.mu.Lock()
	if j.st.Phase == "scan" || j.st.Phase == "convert" { // zweiter Klick
		j.mu.Unlock()
		cancel()
		return fmt.Errorf("%s", msgBusy())
	}
	tb := sf.TotalBytes // Umfang und Fehlerzahl aus der Umwandlung übernehmen (sonst stünde 1 Byte / 0 Fehler in der Cloud)
	if tb <= 0 {
		tb = 1
	}
	j.st = JobStatus{SessionID: fp, Phase: "convert", Mode: "flac", Message: tr("Hochladen wird fortgesetzt …", "Resuming upload …"), Source: s.Source, SessionDir: s.Dir,
		TotalFiles: sf.TotalFiles, DoneFiles: sf.TotalFiles, TotalBytes: tb, DoneBytes: tb, Transfer: true, Stage: "transfer",
		FlacBytes: sf.FlacBytes, Repaired: sf.Repaired, Unusable: sf.Unusable, Errors: sf.Fehler,
		TrDir: trDir, FirstFile: sf.FirstFile, LastFile: sf.LastFile}
	j.meta = sf.statusMeta
	if j.meta.Fingerprint == "" {
		j.meta.Fingerprint = fp // sonst ginge status.json ohne Fingerabdruck in die Cloud
	}
	if j.meta.Eingelesen == "" && !s.Started.IsZero() {
		j.meta.Eingelesen = s.Started.Format(time.RFC3339)
	}
	j.cancel = cancel
	j.current = map[string]bool{}
	j.started = time.Now()
	j.trStart, j.trCopied = time.Time{}, 0
	j.newBytes = 0 // Messwerte des vorigen Laufs nicht mitnehmen
	j.upBusy, j.upAudio, j.upFails, j.convLast, j.perfFinal = 0, 0, 0, 0, false
	j.flacFiles, j.flacB = 0, 0
	j.perfLast = time.Now()
	if j.upActive > 0 {
		j.upSince = time.Now()
	}
	j.mu.Unlock()
	setSessionTransfer(fp, trDir)
	go func() {
		keepAwake(true)
		defer keepAwake(false)
		stopTick := j.statusTicker() // Lebenszeichen für den Empfänger wie beim normalen Lauf
		err := j.uploadUntilDone(ctx, s.Dir)
		stopTick()
		if err != nil {
			j.writeStatusFile()
			return
		}
		j.set(func(st *JobStatus) {
			st.Phase = "done"
			st.Message = tr("Fertig! Alle Dateien sind zu CoBiS hochgeladen.", "Done! All files have been uploaded to CoBiS.")
			if st.Errors > 0 {
				st.Message = fmt.Sprintf(tr("Hochgeladen – aber %d Datei(en) konnten nicht umgewandelt werden und fehlen bei CoBiS. Bitte die Karte noch nicht formatieren: Karte noch einmal wählen und starten. Klappt es wieder nicht, CoBiS Bescheid geben.",
					"Uploaded – but %d file(s) could not be converted and are missing at CoBiS. Please do not format the card yet: select the card again and start. If it fails again, let CoBiS know."), st.Errors)
			}
		})
		j.writeStatusFile()
	}()
	return nil
}

func apiHistory(w http.ResponseWriter, r *http.Request) { okJSON(w, history()) }

func apiResumeTransfer(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID string }
	json.NewDecoder(r.Body).Decode(&req)
	if err := job.StartTransferOnly(req.ID, loadConfig()); err != nil {
		errJSON(w, err)
		return
	}
	okJSON(w, nil)
}
