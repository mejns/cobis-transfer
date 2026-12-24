package main

// CoBiS-Sender (Helfer-App) und CoBiS-Empfänger
// Startet einen kleinen Webserver nur auf diesem Rechner (127.0.0.1) und öffnet
// die Bedienoberfläche im Standardbrowser. Keine Installation nötig.

import (
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const appVersion = "0.9.26"
const (
	portHelper   = 47831
	portReceiver = 47832
	portObserver = 47833
)

// receiverMode: Empfänger (Ralph), wenn die Programmdatei „Empfaenger“ im Namen trägt
// oder mit --empfaenger gestartet wird.
func receiverMode() bool {
	for _, a := range os.Args[1:] {
		if strings.Contains(strings.ToLower(a), "empf") {
			return true
		}
	}
	n := strings.ToLower(filepath.Base(os.Args[0]))
	return strings.Contains(n, "empf")
}

//go:embed ui/*
var uiFS embed.FS

func main() {
	initAppDir()
	if len(os.Args) > 1 && os.Args[1] == "--paket" {
		os.Exit(runPackageCLI())
	}
	if macDetach() { // Mac: Programm abgekoppelt starten, damit ein zweiter Doppelklick geht
		return
	}
	isRecv := receiverMode()
	observer = observerByName()
	if observer {
		isRecv = true
	}
	noteInstalledVersion()
	if handlePreset(&isRecv) {
		return
	}
	ensureIcon(isRecv)
	port, page, title := portHelper, "ui/index.html", "CoBiS-Sender"
	if isRecv {
		port, page, title = portReceiver, "ui/empfaenger.html", "CoBiS-Empfänger"
	}
	if observer {
		port, title = portObserver, "CoBiS-Beobachter"
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	url := "http://" + addr + "/"

	ln, err := net.Listen("tcp", addr)
	updated := os.Getenv("COBIS_UPDATED") == "1"
	if err != nil && updated { // altes Programm beendet sich gerade nach dem Update
		for i := 0; i < 60 && err != nil; i++ {
			time.Sleep(250 * time.Millisecond)
			ln, err = net.Listen("tcp", addr)
		}
	}
	// Mac: die Einrichtung liegt im Paket und wird bei jedem Start gelesen – das ist kein Grund,
	// eine laufende gleiche Version abzulösen (sonst beendet ein zweiter Doppelklick den Sender)
	// (Linux liest den Block ebenfalls bei jedem Start – gleiches gilt dort)
	force := (presetApplied && runtime.GOOS == "windows") || os.Getenv("COBIS_INSTALLED") == "1"
	if err != nil && takeOver(addr, force) {
		// ältere Version wurde beendet – Port erneut versuchen
		for i := 0; i < 20 && err != nil; i++ {
			time.Sleep(250 * time.Millisecond)
			ln, err = net.Listen("tcp", addr)
		}
	}
	if err != nil {
		// Läuft schon – nur das Fenster öffnen.
		fmt.Println(title, tr("läuft bereits. Öffne", "is already running. Opening"), url)
		openURL(url)
		time.Sleep(time.Second)
		return
	}
	logf("Start %s Version %s", title, appVersion)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/logo-") {
			serveLogo(w, r)
			return
		}
		b, _ := uiFS.ReadFile(page)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	mux.HandleFunc("/logo.png", serveLogo)
	// Cloud-Animation und dunkles Design (ab 0.9.12) liegen im Programm (kein Internet nötig)
	for f, typ := range map[string]string{"cloudmap.js": "text/javascript; charset=utf-8", "dunkel.css": "text/css; charset=utf-8"} {
		f, typ := f, typ
		mux.HandleFunc("/"+f, func(w http.ResponseWriter, r *http.Request) {
			b, _ := uiFS.ReadFile("ui/" + f)
			w.Header().Set("Content-Type", typ)
			w.Header().Set("Cache-Control", "no-store")
			w.Write(b)
		})
	}
	if isRecv {
		mux.HandleFunc("/api/cloudmap", apiKarte)
	} else {
		mux.HandleFunc("/api/cloudmap", apiKarteSender)
	}
	mux.HandleFunc("/favicon.png", serveLogo)
	mux.HandleFunc("/api/pickdir", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Title, Start string }
		json.NewDecoder(r.Body).Decode(&req)
		p, err := pickDir(req.Title, req.Start)
		if err != nil {
			logf("Auswahlfenster: %v", err)
			errJSON(w, fmt.Errorf("%s", tr("Auswahlfenster nicht verfügbar", "selection window not available")))
			return
		}
		okJSON(w, map[string]string{"path": p})
	})
	mux.HandleFunc("/api/preview", apiPreview)
	mux.HandleFunc("/api/receipt/ack", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID string }
		json.NewDecoder(r.Body).Decode(&req)
		ackReceipt(req.ID)
		okJSON(w, nil)
	})
	mux.HandleFunc("/api/history", apiHistory)
	mux.HandleFunc("/api/history/hide", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID string }
		json.NewDecoder(r.Body).Decode(&req)
		if st := job.Status(); st.SessionID == req.ID && job.Running() {
			errJSON(w, fmt.Errorf("%s", tr("diese Übertragung läuft gerade", "this transfer is running right now")))
			return
		}
		hideSession(req.ID)
		okJSON(w, nil)
	})
	mux.HandleFunc("/api/resume-transfer", apiResumeTransfer)
	mux.HandleFunc("/api/state", apiState)
	mux.HandleFunc("/api/config", apiConfig)
	mux.HandleFunc("/api/lang", apiLang)
	mux.HandleFunc("/api/cloud/test", apiCloudTest)
	mux.HandleFunc("/api/ls", apiLs)
	mux.HandleFunc("/api/start", apiStart)
	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) { job.Stop(); okJSON(w, nil) })
	mux.HandleFunc("/api/open", func(w http.ResponseWriter, r *http.Request) {
		if d := job.Status().SessionDir; d != "" {
			openFolder(d)
		}
		okJSON(w, nil)
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		job.Stop()
		if isRecv && !observer {
			releaseLock() // Sperre freigeben, damit ein anderer Rechner sofort weitermachen kann
		}
		okJSON(w, nil)
		go func() { time.Sleep(1500 * time.Millisecond); os.Exit(0) }()
	})

	if isRecv {
		mux.HandleFunc("/api/recv/state", func(w http.ResponseWriter, r *http.Request) {
			snap := recv.Snapshot()
			rc := loadRecvConfig()
			snap["config"] = map[string]any{"platte1": rc.Disk1, "platte2": rc.Disk2, "cloud_ok": !rc.Cloud.Empty(), "cloud_host": hostOf(rc.Cloud.URL), "cloud_user": rc.Cloud.User, "ort": rc.Ort}
			snap["version"] = appVersion
			snap["update"] = updateStatus()
			okJSON(w, snap)
		})
		mux.HandleFunc("/api/recv/config", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				RecvConfig
				CloudCode string `json:"cloud_code"`
				Force     bool   `json:"platte_trotzdem"` // Rückfrage zur Plattenzuordnung bestätigt
				Nachfolge string `json:"nachfolge"`       // Plattenwechsel: voll | ersatz
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				errJSON(w, err)
				return
			}
			if err := saveRecvSettings(req.RecvConfig, req.CloudCode, req.Force, req.Nachfolge); err != nil {
				errJSON(w, err)
				return
			}
			recv.requestScan()
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/erbe-aufheben", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Linie int `json:"linie"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Linie != 1 && req.Linie != 2) {
				errJSON(w, fmt.Errorf("Platte 1 oder 2 angeben"))
				return
			}
			if err := undoInheritance(loadRecvConfig(), req.Linie); err != nil {
				errJSON(w, err)
				return
			}
			recv.event("info", fmt.Sprintf("Platte %d übernimmt die Liste der vorigen Platte nicht mehr – der Abgleich befüllt sie", req.Linie))
			recv.requestScan()
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/uebernehmen", func(w http.ResponseWriter, r *http.Request) {
			if observer {
				errJSON(w, fmt.Errorf("der Beobachter kann den Empfänger nicht übernehmen"))
				return
			}
			if active, msg, _ := recv.checkLock(loadRecvConfig(), true, true); !active {
				errJSON(w, fmt.Errorf("%s", msg))
				return
			}
			recv.requestScan()
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/ort", func(w http.ResponseWriter, r *http.Request) {
			if observer {
				errJSON(w, fmt.Errorf("der Beobachter hat keinen eigenen Ort auf der Karte"))
				return
			}
			var req Standort
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				errJSON(w, err)
				return
			}
			if err := setOrt(req); err != nil {
				errJSON(w, err)
				return
			}
			go recv.karteTick()
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/extern", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				errJSON(w, fmt.Errorf("nur POST"))
				return
			}
			var req struct {
				Key     string `json:"key"`
				Zurueck bool   `json:"zurueck"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				errJSON(w, err)
				return
			}
			if err := recv.markExtern(req.Key, req.Zurueck); err != nil {
				errJSON(w, err)
				return
			}
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/wartung", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Station string `json:"station"`
				Datum   string `json:"datum"` // JJJJ-MM-TT, leer = Eintrag entfernen
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				errJSON(w, err)
				return
			}
			if err := setWartung(req.Station, req.Datum); err != nil {
				errJSON(w, err)
				return
			}
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/decide", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     string `json:"id"`
				Action string `json:"action"`
				All    bool   `json:"all"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				errJSON(w, err)
				return
			}
			if req.Action != "keep2" && req.Action != "overwrite" && req.Action != "discard" {
				errJSON(w, fmt.Errorf("unbekannte Entscheidung"))
				return
			}
			recv.decide(req.ID, req.Action, req.All)
			okJSON(w, nil)
		})
		mux.HandleFunc("/api/recv/openfolder", func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Path string }
			json.NewDecoder(r.Body).Decode(&req)
			// nur vorhandene Ordner mit vollem Pfad: explorer/open führen sonst auch Programme aus (ab 0.9.26)
			if fi, err := os.Stat(req.Path); req.Path != "" && filepath.IsAbs(req.Path) && err == nil && fi.IsDir() {
				openFolder(req.Path)
			}
			okJSON(w, nil)
		})
		if !observer {
			onShutdown(releaseLock) // Fenster schließen: Sperre freigeben
		}
		go recv.Loop()
	}

	fmt.Println("==============================================")
	fmt.Println(" " + title + " " + appVersion)
	fmt.Println(tr(" Die Bedienung läuft im Browser:", " The program is operated in the browser:"))
	fmt.Println(" ", url)
	fmt.Println(tr(" Dieses Fenster bitte offen lassen, solange", " Please keep this window open while"))
	fmt.Println(tr(" umgewandelt wird. Zum Beenden: Fenster schließen.", " converting. To quit: close this window."))
	fmt.Println("==============================================")
	if !updated {
		go func() { time.Sleep(400 * time.Millisecond); openURL(url) }()
	}
	updRecvRole = isRecv
	go updateLoop()
	if err := http.Serve(ln, guard(mux)); err != nil {
		logf("Server beendet: %v", err)
	}
}

// Aktionen, die nur per POST (mit Kopfzeile X-CoBiS) ausgelöst werden dürfen.
var postOnly = map[string]bool{"/api/quit": true, "/api/stop": true, "/api/recv/uebernehmen": true,
	"/api/pickdir": true, "/api/cloud/test": true, "/api/recv/openfolder": true, "/api/open": true}

// guard: nur Zugriffe vom eigenen Rechner/Browserfenster zulassen.
func guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if !(strings.HasPrefix(host, "127.0.0.1:") || strings.HasPrefix(host, "localhost:")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// Aktionen ohne Body nur per POST (sonst per <img src=…> von fremden Seiten auslösbar)
		if r.Method != http.MethodPost && postOnly[r.URL.Path] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// Aufrufe von fremden Webseiten (eingebettete Bilder, Links, Formulare) abweisen: der
		// Browser meldet die Herkunft (ab 0.9.23). Das eigene Fenster ist „same-origin“, eine
		// eingetippte Adresse „none“; das Programm selbst (Ablösen) sendet keinen der Kopfzeilen.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+host {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Method != http.MethodGet && r.Header.Get("X-CoBiS") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func okJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": v})
}

func errJSON(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
}

func apiState(w http.ResponseWriter, r *http.Request) {
	js := job.Status()
	if js.TrDir != "" {
		js.Receipt = receiptFor(js.TrDir, js.SessionID, js.SessionDir)
	}
	okJSON(w, map[string]any{
		"version":        appVersion,
		"config":         publicConfig(loadConfig()),
		"job":            js,
		"open":           openSessions(),
		"receipts":       receipts(),
		"update":         updateStatus(),
		"preset_missing": presetMissing,
	})
}

func apiConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		okJSON(w, publicConfig(loadConfig()))
		return
	}
	var req struct {
		Config
		CloudCode string `json:"cloud_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errJSON(w, err)
		return
	}
	c := req.Config
	old := loadConfig()
	c.Cloud, c.Preset, c.Stations, c.Lang = old.Cloud, old.Preset, old.Stations, old.Lang
	if code := strings.TrimSpace(req.CloudCode); code != "" {
		a, err := parseCode(code)
		if err != nil {
			errJSON(w, err)
			return
		}
		c.Cloud = a
	}
	c.StationCode = strings.TrimSpace(c.StationCode)
	c.StationName = strings.TrimSpace(c.StationName)
	c.TargetDir = strings.TrimSpace(c.TargetDir)
	if c.multi() {
		if c.StationCode == "" {
			c.StationCode = old.StationCode
		}
		var err error
		if c, err = c.withStation(c.StationCode); err != nil {
			errJSON(w, err)
			return
		}
	}
	if c.StationCode == "" {
		errJSON(w, fmt.Errorf("%s", tr("bitte eine Station auswählen", "please choose a station")))
		return
	}
	if c.TargetDir == "" {
		errJSON(w, fmt.Errorf("%s", tr("bitte die externe Festplatte auswählen", "please choose the external hard drive")))
		return
	}
	if c.Cloud.Empty() {
		errJSON(w, fmt.Errorf("%s", tr("bitte den Zugangscode von CoBiS einfügen", "please paste the access code from CoBiS")))
		return
	}
	c.TransferDir = ""
	if filepath.Dir(filepath.Clean(c.TargetDir)) == filepath.Clean(c.TargetDir) {
		c.TargetDir = filepath.Join(c.TargetDir, "CoBiS-Daten") // Laufwerkswurzel → Unterordner
	}
	if err := saveConfig(c); err != nil {
		errJSON(w, err)
		return
	}
	okJSON(w, publicConfig(c))
}

func apiStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source  string `json:"source"`
		Station string `json:"station"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errJSON(w, err)
		return
	}
	src := normalizeSource(cleanSourcePath(req.Source))
	logf("Start: gewählt %q → %q", req.Source, src)
	if src == "" {
		errJSON(w, fmt.Errorf("%s", tr("bitte zuerst die Karte bzw. den Ordner mit den Aufnahmen wählen", "please choose the card or folder with the recordings first")))
		return
	}
	cfg := loadConfig()
	if cfg.multi() {
		// Station: ausdrücklich gewählt → begonnene Übertragung dieser Karte → Kürzel im Dateinamen
		code := strings.ToUpper(strings.TrimSpace(req.Station))
		if code == "" {
			code = sessionStationForSource(src)
		}
		if code == "" {
			if wavs, _, err := scanSource(src); err == nil {
				if ks := cardStations(recordersOf(wavs)); len(ks) == 1 {
					code = ks[0]
				}
			}
		}
		if code == "" {
			errJSON(w, fmt.Errorf("%s", tr("bitte wähle, von welcher Station die Karte ist", "please choose which station the card is from")))
			return
		}
		nc, err := cfg.withStation(code)
		if err != nil {
			errJSON(w, err)
			return
		}
		if nc.StationCode != cfg.StationCode { // als zuletzt benutzte Station merken
			cfgMu.Lock()
			writeJSON(filepath.Join(appDir, "config.json"), nc)
			cfgMu.Unlock()
		}
		cfg = nc
	}
	if tgt, err := filepath.Abs(cfg.TargetDir); err == nil {
		if s, err := filepath.Abs(src); err == nil && inside(tgt, s) {
			errJSON(w, fmt.Errorf(tr("der Zielordner „%s“ (unter „Einstellungen“) liegt in dem gewählten Ordner „%s“ – bitte einen anderen Ordner mit den Aufnahmen wählen oder den Zielordner ändern",
				"the target folder “%s” (see “Settings”) is inside the chosen folder “%s” – please choose a different folder with the recordings or change the target folder"), tgt, s))
			return
		}
	}
	if err := job.Start(src, cfg); err != nil {
		errJSON(w, err)
		return
	}
	okJSON(w, nil)
}

type dirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// apiLs: einfacher Ordner-Browser (der Browser selbst darf keine Pfade liefern).
func apiLs(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		var out []dirEntry
		for _, rt := range roots() {
			out = append(out, dirEntry{Name: rt, Path: rt})
		}
		okJSON(w, map[string]any{"path": "", "parent": "", "dirs": out, "wavs": 0})
		return
	}
	ents, err := os.ReadDir(p)
	if err != nil {
		errJSON(w, fmt.Errorf("%s", tr("Ordner kann nicht gelesen werden", "folder cannot be read")))
		return
	}
	var dirs []dirEntry
	wavs := 0
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "$") || skipDirs[strings.ToLower(n)] {
			continue
		}
		if e.IsDir() {
			dirs = append(dirs, dirEntry{Name: n, Path: filepath.Join(p, n)})
		} else if strings.EqualFold(filepath.Ext(n), ".wav") {
			wavs++
		}
	}
	sort.Slice(dirs, func(a, b int) bool { return strings.ToLower(dirs[a].Name) < strings.ToLower(dirs[b].Name) })
	parent := filepath.Dir(p)
	if parent == p {
		parent = "" // Laufwerkswurzel → zurück zur Laufwerksliste
	}
	okJSON(w, map[string]any{"path": p, "parent": parent, "dirs": dirs, "wavs": wavs})
}

// takeOver: Läuft bereits eine ÄLTERE Version, die gerade nichts umwandelt,
// wird sie beendet, damit die neue übernimmt (einfaches Update durch Austausch der Datei).
func takeOver(addr string, force bool) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://" + addr + "/api/state")
	if err != nil {
		resp, err = c.Get("http://" + addr + "/api/recv/state")
		if err != nil {
			return false
		}
	}
	defer resp.Body.Close()
	type stateResp struct {
		Data struct {
			Version string `json:"version"`
			Busy    string `json:"busy"` // Empfänger: lädt oder kopiert gerade
			Job     struct {
				Phase string `json:"phase"`
			} `json:"job"`
		} `json:"data"`
	}
	var st stateResp
	if json.NewDecoder(resp.Body).Decode(&st) != nil || (!force && !versionLess(st.Data.Version, appVersion)) {
		return false
	}
	// Empfänger mitten in der Arbeit: nicht abbrechen, sondern warten (höchstens 15 min, ab 0.9.23).
	// /api/state gibt es auf beiden Ports; „busy“ steht nur in /api/recv/state.
	cb := &http.Client{Timeout: 10 * time.Second} // der arbeitende Empfänger antwortet evtl. langsamer
	recvBusy := func() (string, bool) {
		r2, err := cb.Get("http://" + addr + "/api/recv/state")
		if err != nil {
			return "", false // nicht (mehr) erreichbar
		}
		defer r2.Body.Close()
		if r2.StatusCode != http.StatusOK {
			return "", true // Sender: kein Empfänger-Zustand
		}
		var s2 stateResp
		json.NewDecoder(r2.Body).Decode(&s2)
		return s2.Data.Busy, true
	}
	b0, up0 := recvBusy()
	if !up0 { // keine Antwort: nicht blind beenden – die Port-Schleife des Aufrufers klärt den Rest
		return true
	}
	if b := b0; b != "" {
		fmt.Println("Der laufende Empfänger arbeitet gerade (" + b + ") – es wird gewartet, bis er fertig ist …")
		done, fails := false, 0
		for end := time.Now().Add(15 * time.Minute); time.Now().Before(end); {
			time.Sleep(5 * time.Second)
			b, up := recvBusy()
			if !up {
				if fails++; fails >= 2 {
					return true // zweimal keine Antwort: wohl beendet, Port wird frei
				}
				continue
			}
			fails = 0
			if b == "" {
				done = true
				break
			}
		}
		if !done {
			fmt.Println("Der Empfänger arbeitet seit 15 Minuten – er wird jetzt trotzdem beendet (die Arbeit wird danach fortgesetzt).")
		}
	}
	if p := st.Data.Job.Phase; p == "scan" || p == "convert" {
		fmt.Println(tr("Die ältere Version wandelt gerade um – bitte dort erst „Anhalten“ klicken.", "The older version is converting right now – please click “Pause” there first."))
		return false
	}
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/quit", nil)
	req.Header.Set("X-CoBiS", "1")
	if r, err := c.Do(req); err == nil {
		r.Body.Close()
	}
	fmt.Println("Laufende Version", st.Data.Version, "beendet – starte", appVersion)
	time.Sleep(1800 * time.Millisecond)
	return true
}

func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			fmt.Sscan(pa[i], &x)
		}
		if i < len(pb) {
			fmt.Sscan(pb[i], &y)
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// publicConfig: Einstellungen für die Oberfläche – ohne Passwort.
func publicConfig(c Config) map[string]any {
	host := hostOf(c.Cloud.URL)
	return map[string]any{
		"station_code": c.StationCode, "station_name": c.StationName, "helper": c.Helper,
		"target_dir": c.TargetDir, "target_ok": dirExists(c.TargetDir), "preset": c.Preset, "cloud_ok": !c.Cloud.Empty(), "cloud_host": host, "cloud_user": c.Cloud.User,
		"stations": stationList(c), "stations_label": stationsLabel(c), "lang": map[bool]string{true: "en", false: "de"}[c.Lang == "en"],
	}
}

// apiCloudTest prüft einen eingefügten Zugangscode (oder den gespeicherten).
func apiCloudTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
		Recv bool   `json:"empfaenger"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	var a Access
	if strings.TrimSpace(req.Code) != "" {
		var err error
		if a, err = parseCode(req.Code); err != nil {
			errJSON(w, err)
			return
		}
	} else if req.Recv {
		a = loadRecvConfig().Cloud
	} else {
		a = loadConfig().Cloud
	}
	if err := testRemote(a); err != nil {
		errJSON(w, err)
		return
	}
	okJSON(w, map[string]any{"ok": true, "user": a.User})
}

// stationList: Stationen des Helfers für die Oberfläche (ohne Zugangsdaten).
func stationList(c Config) []map[string]string {
	out := []map[string]string{}
	for _, s := range c.Stations {
		out = append(out, map[string]string{"code": s.Code, "name": s.Name})
	}
	return out
}

func hostOf(s string) string {
	if u, err := url.Parse(s); err == nil {
		return u.Host
	}
	return ""
}

func dirExists(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// inside: liegt p im Ordner dir (oder ist es dir)? Groß-/Kleinschreibung egal, ganze Ordnernamen
// („D:\CoBiS-Daten“ liegt nicht in „D:\CoBiS“).
func inside(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	if p == dir {
		return true
	}
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(p, dir)
}

// cleanSourcePath: gewählten Pfad aufbereiten. Leerzeichen am Ende nur entfernen, wenn es den
// Pfad MIT ihnen nicht gibt – Kartennamen können auf ein Leerzeichen enden (z. B. exFAT-Label
// „SMMK6-S1 “); die Vorschau benutzte den Pfad unverändert, der Start kürzte ihn → „Ordner nicht
// gefunden“ (Greifswalder Oie, 19.–22.12.2026; ab 0.9.25).
func cleanSourcePath(raw string) string {
	if raw == "" {
		return ""
	}
	if c := filepath.Clean(strings.Trim(raw, `"`)); c != "." {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	raw0 := filepath.Clean(strings.Trim(raw, `"`))
	c := filepath.Clean(strings.Trim(strings.TrimSpace(raw), `"`))
	if c == "." {
		return ""
	}
	if _, err := os.Stat(c); err != nil && raw0 != "." && strings.TrimSpace(raw0) != "" {
		return raw0 // keiner existiert gerade (Karte kurz weg): ungekürzt lassen, der Start versucht es noch einmal
	}
	return c
}
