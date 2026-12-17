package main

// Vorkonfigurierte Programmdateien („Stationspaket“).
//
// Windows ab 0.9.2: ZIP mit unveränderter (signierter) exe + cobis-einrichtung.json,
// siehe zippreset.go. Der angehängte Block unten gilt nur noch für Linux und
// ältere Dateien (wird weiterhin gelesen).
//
// An das Ende der exe wird ein kleiner Block mit der Einrichtung angehängt
// (Station + Zugangscode bzw. beim Empfänger nur der Hauptzugang). Beim Start
// liest das Programm diesen Block, übernimmt die Einrichtung in seine
// Einstellungen und installiert sich unter Windows selbst nach
// %LOCALAPPDATA%\CoBiS (mit Desktop- und Startmenü-Verknüpfung). Die installierte
// Kopie enthält den Block nicht mehr – sie ist identisch mit der normalen
// Programmdatei, Auto-Updates funktionieren also wie gewohnt.
//
// Aufbau des Anhangs: base64(JSON) | 8 Byte Länge (little endian) | "COBISPRE"

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const presetMagic = "COBISPRE"

// presetApplied: Diese Programmdatei hat gerade eine Einrichtung übernommen → eine
// schon laufende Instanz (auch gleicher Version) wird abgelöst, damit sofort die
// neue Einrichtung und Oberfläche gilt.
var presetApplied bool

type Preset struct {
	Role        string `json:"rolle"` // "sender", "empfaenger" oder "beobachter"
	Code        string `json:"code"`  // COBIS-… Zugangscode
	StationCode string `json:"station,omitempty"`
	StationName string `json:"station_name,omitempty"`
	// Stationen: mehrere Stationen je Helfer (ab 0.8.5). Code/StationCode enthalten
	// dann zusätzlich die erste Station, damit der Block lesbar bleibt.
	Stationen []PresetStation `json:"stationen,omitempty"`
	// Lang: voreingestellte Sprache des Senders (ab 0.8.9); später in den Einstellungen änderbar.
	Lang string `json:"sprache,omitempty"`
}

// readPreset liest den angehängten Block. size = Länge der reinen Programmdatei.
func readPreset(exe string) (*Preset, int64, error) {
	f, err := os.Open(exe)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	n := st.Size()
	if n < 16 {
		return nil, n, nil
	}
	tail := make([]byte, 16)
	if _, err := f.ReadAt(tail, n-16); err != nil {
		return nil, n, err
	}
	if string(tail[8:]) != presetMagic {
		return nil, n, nil
	}
	l := int64(binary.LittleEndian.Uint64(tail[:8]))
	if l <= 0 || l > 64<<10 || l > n-16 {
		return nil, n, fmt.Errorf("Einrichtungsblock beschädigt")
	}
	raw := make([]byte, l)
	if _, err := f.ReadAt(raw, n-16-l); err != nil {
		return nil, n, err
	}
	js, err := base64.StdEncoding.DecodeString(string(raw))
	if err != nil {
		return nil, n, fmt.Errorf("Einrichtungsblock beschädigt")
	}
	var p Preset
	if err := json.Unmarshal(js, &p); err != nil {
		return nil, n, fmt.Errorf("Einrichtungsblock beschädigt")
	}
	return &p, n - 16 - l, nil
}

// writePresetExe schreibt die reine Programmdatei src (ohne evtl. vorhandenen Block)
// plus neuen Block nach dst.
func writePresetExe(src, dst string, p Preset) error {
	_, size, err := readPreset(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	js, _ := json.Marshal(p)
	enc := []byte(base64.StdEncoding.EncodeToString(js))
	var tail bytes.Buffer
	tail.Write(enc)
	binary.Write(&tail, binary.LittleEndian, uint64(len(enc)))
	tail.WriteString(presetMagic)

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(in, size)); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := out.Write(tail.Bytes()); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	os.Remove(dst)
	return os.Rename(tmp, dst)
}

// copyPlainExe kopiert nur die reine Programmdatei (ohne Block).
func copyPlainExe(src, dst string, size int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".inst" // nicht „.new“: das benutzt ein gleichzeitig laufendes Auto-Update
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(in, size)); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		os.Remove(dst + ".old")
		if err := os.Rename(dst, dst+".old"); err != nil { // läuft evtl. gerade
			os.Remove(tmp)
			return err
		}
	}
	return os.Rename(tmp, dst)
}

// applyPreset übernimmt die Einrichtung in die Einstellungen.
// Festplatte(n) und Name des Helfers bleiben erhalten.
func applyPreset(p *Preset, isRecv bool) error {
	a, err := parseCode(p.Code)
	if err != nil {
		return err
	}
	if isRecv {
		c := loadRecvConfig()
		c.Cloud = a
		return saveRecvConfig(c)
	}
	c := loadConfig()
	c.Cloud = a
	if p.StationCode != "" {
		c.StationCode, c.StationName = p.StationCode, p.StationName
	}
	c.Stations = nil
	if len(p.Stationen) > 1 {
		for _, ps := range p.Stationen {
			sa, err := parseCode(ps.Zug)
			if err != nil {
				return fmt.Errorf("Station %s: %v", ps.Code, err)
			}
			c.Stations = append(c.Stations, StationAccess{Code: ps.Code, Name: ps.Name, Cloud: sa})
		}
		// zuletzt benutzte Station behalten, wenn sie dazugehört
		keep := ""
		if old := loadConfig(); old.StationCode != "" {
			if _, ok := c.findStation(old.StationCode); ok {
				keep = old.StationCode
			}
		}
		if keep == "" {
			keep = p.Stationen[0].Code
		}
		c, _ = c.withStation(keep)
	}
	if p.Lang != "" && c.Lang == "" { // Vorgabe nur, solange noch keine Sprache gewählt ist
		c.Lang = p.Lang
	}
	c.Preset = true
	// Direkt schreiben – nicht saveConfig, das den (evtl. gerade nicht
	// angeschlossenen) Festplattenordner anlegen will und dann scheitern würde.
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return writeJSON(filepath.Join(appDir, "config.json"), c)
}

func installedName(isRecv bool) string {
	n := "CoBiS-Sender"
	if observer {
		n = "CoBiS-Beobachter"
	} else if isRecv {
		n = "CoBiS-Empfaenger"
	}
	if exeSuffix != "" {
		n += exeSuffix
	}
	return n
}

// handlePreset wird ganz am Anfang aufgerufen. Rückgabe true = Programm beenden
// (die installierte Kopie wurde gestartet).
func handlePreset(isRecv *bool) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	p, size, err := readPreset(exe)
	if err != nil {
		logf("Einrichtungsblock: %v", err)
		return false
	}
	if p == nil && runtime.GOOS == "darwin" { // Mac: Einrichtung liegt im App-Paket
		if p, err = readMacPreset(exe); err != nil {
			logf("Einrichtung (Mac): %v", err)
		}
	}
	if p == nil { // Windows-ZIP (ab 0.9.2): Datei daneben oder ZIP im Download-Ordner
		var from string
		if p, from = findExternalPreset(exe); p != nil {
			logf("Einrichtung aus %s", from)
		}
	}
	if p == nil {
		return false
	}
	switch p.Role {
	case "empfaenger":
		*isRecv, observer = true, false
	case "beobachter":
		*isRecv, observer = true, true
	case "sender":
		*isRecv, observer = false, false
	}
	if err := applyPreset(p, *isRecv); err != nil {
		logf("Einrichtung übernehmen: %v", err)
		fmt.Println(tr("Die eingebaute Einrichtung ist ungültig:", "The built-in setup is invalid:"), err)
		return false
	}
	logf("Eingebaute Einrichtung übernommen (%s %s)", p.Role, p.StationCode)
	presetApplied = true
	dir := installDir()
	if dir == "" {
		return false // nur Windows installiert sich selbst
	}
	target := filepath.Join(dir, installedName(*isRecv))
	if strings.EqualFold(filepath.Clean(target), filepath.Clean(exe)) {
		return false
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logf("Installation: %v", err)
		return false
	}
	// Installierte Kopie ist schon neuer (Auto-Update)? Dann nur die Einrichtung übernehmen und
	// die installierte Version starten – nicht mit dieser älteren überschreiben (ab 0.9.23)
	if b, err := os.ReadFile(target + ".version"); err == nil {
		if iv := strings.TrimSpace(string(b)); iv != "" && versionLess(appVersion, iv) {
			if _, err := os.Stat(target); err == nil {
				logf("Installierte Version %s ist neuer als %s – nur Einrichtung übernommen", iv, appVersion)
				fmt.Println(tr("Einrichtung übernommen. Die installierte Version ", "Setup applied. The installed version ") + iv + tr(" ist neuer und wird gestartet.", " is newer and will be started."))
				if err := startDetached(target); err != nil {
					logf("Start der installierten Kopie: %v", err)
					return false
				}
				return true
			}
		}
	}
	if err := copyPlainExe(exe, target, size); err != nil {
		logf("Installation nach %s: %v", target, err)
		fmt.Println(tr("Hinweis: Installation nicht möglich (", "Note: installation not possible (") + err.Error() + tr(") – Programm läuft von hier.", ") – the program runs from here."))
		return false
	}
	label := "CoBiS-Sender"
	if observer {
		label = "CoBiS-Beobachter"
	} else if *isRecv {
		label = "CoBiS-Empfänger"
	}
	if png, err := uiFS.ReadFile("ui/logo.png"); err == nil {
		os.WriteFile(filepath.Join(dir, icoName), icoFromPNG(png), 0o644)
	}
	if err := makeShortcuts(target, label); err != nil {
		logf("Verknüpfung: %v", err)
	}
	logf("Installiert nach %s", target)
	fmt.Println(tr("CoBiS wurde eingerichtet. Ab jetzt bitte über das Symbol „", "CoBiS has been set up. From now on please start it via the desktop icon “") + label + tr("“ auf dem Desktop starten.", "”."))
	if err := startDetached(target); err != nil {
		logf("Start der installierten Kopie: %v", err)
		return false
	}
	return true
}

// runPackageCLI: „--paket“ – erzeugt eine fertig eingerichtete Programmdatei aus
// dieser (reinen) Programmdatei. Aufruf durch Programmdatei_erstellen.cmd; die
// Angaben kommen über Umgebungsvariablen, damit das Passwort nicht in der
// Befehlszeile steht.
func runPackageCLI() int {
	role := strings.TrimSpace(os.Getenv("COBIS_P_ROLLE"))
	user := strings.TrimSpace(os.Getenv("COBIS_P_USER"))
	pass := os.Getenv("COBIS_P_PASS")
	station := strings.TrimSpace(os.Getenv("COBIS_P_STATION"))
	sname := strings.TrimSpace(os.Getenv("COBIS_P_NAME"))
	outDir := strings.TrimSpace(os.Getenv("COBIS_P_OUT"))
	u := strings.TrimSpace(os.Getenv("COBIS_P_URL"))
	if u == "" && user != "" {
		u = "https://" + user + ".your-storagebox.de"
	}
	if role != "sender" && role != "empfaenger" && role != "beobachter" {
		fmt.Println("Fehler: Rolle muss sender, empfaenger oder beobachter sein")
		return 2
	}
	if role == "sender" && strings.TrimSpace(os.Getenv("COBIS_P_ANZAHL")) != "" {
		return runPackageMulti(outDir)
	}
	if user == "" || pass == "" || outDir == "" || (role == "sender" && station == "") {
		fmt.Println("Fehler: Angaben unvollständig")
		return 2
	}
	label := "Hauptzugang"
	if role == "sender" {
		label = strings.TrimSpace(station + " " + sname)
	} else if role == "beobachter" {
		label = "Beobachter"
	}
	a := Access{URL: u, User: user, Pass: pass, Name: label}
	fmt.Println("Prüfe Verbindung zu", u, "als", user, "…")
	if err := testRemote(a); err != nil {
		fmt.Println("Fehler: Verbindung klappt nicht –", err)
		return 1
	}
	fmt.Println("Verbindung OK (Schreiben/Lesen/Löschen).")
	p := Preset{Role: role, Code: a.Code()}
	name := "CoBiS-Empfaenger" + exeSuffix
	switch role {
	case "sender":
		p.StationCode, p.StationName = station, sname
		p.Lang = pkgLang()
		name = safeName("CoBiS-Sender_"+station+"_"+sname+langSuffix(p.Lang)) + exeSuffix
	case "beobachter":
		name = "CoBiS-Beobachter" + exeSuffix
	}
	return deliverPackage(p, outDir, strings.TrimSuffix(name, exeSuffix))
}

// pkgLang: Sprache aus dem Erstell-Script (COBIS_P_SPRACHE = de|en).
func pkgLang() string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("COBIS_P_SPRACHE")), "en") {
		return "en"
	}
	return "de"
}

func langSuffix(l string) string {
	if l == "en" {
		return "_EN"
	}
	return ""
}

// runPackageMulti: Sender-Datei mit mehreren Stationen. Angaben je Station über
// COBIS_P_STATION_i, COBIS_P_NAME_i, COBIS_P_USER_i, COBIS_P_PASS_i (i = 1 … COBIS_P_ANZAHL).
func runPackageMulti(outDir string) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("COBIS_P_ANZAHL")))
	if err != nil || n < 1 || n > 20 {
		fmt.Println("Fehler: Anzahl der Stationen ungültig")
		return 2
	}
	if outDir == "" {
		fmt.Println("Fehler: Angaben unvollständig")
		return 2
	}
	var list []PresetStation
	seen := map[string]bool{}
	for i := 1; i <= n; i++ {
		k := strconv.Itoa(i)
		st := strings.ToUpper(strings.TrimSpace(os.Getenv("COBIS_P_STATION_" + k)))
		nm := strings.TrimSpace(os.Getenv("COBIS_P_NAME_" + k))
		user := strings.TrimSpace(os.Getenv("COBIS_P_USER_" + k))
		pass := os.Getenv("COBIS_P_PASS_" + k)
		if st == "" || user == "" || pass == "" {
			fmt.Printf("Fehler: Angaben für Station %d unvollständig\n", i)
			return 2
		}
		if seen[st] {
			fmt.Println("Fehler: Station doppelt angegeben:", st)
			return 2
		}
		seen[st] = true
		a := Access{URL: "https://" + user + ".your-storagebox.de", User: user, Pass: pass, Name: strings.TrimSpace(st + " " + nm)}
		fmt.Println("Prüfe", st, "–", a.URL, "als", user, "…")
		if err := testRemote(a); err != nil {
			fmt.Println("Fehler: Verbindung für", st, "klappt nicht –", err)
			return 1
		}
		fmt.Println("  Verbindung OK.")
		list = append(list, PresetStation{Code: st, Name: nm, Zug: a.Code()})
	}
	p := Preset{Role: "sender", Code: list[0].Zug, StationCode: list[0].Code, StationName: list[0].Name, Lang: pkgLang()}
	if len(list) > 1 {
		p.Stationen = list
	}
	parts := []string{}
	for _, s := range list {
		parts = append(parts, s.Code+"_"+s.Name)
	}
	name := safeName("CoBiS-Sender_"+strings.Join(parts, "_")+langSuffix(p.Lang)) + exeSuffix
	if len(list) == 1 {
		name = safeName("CoBiS-Sender_"+list[0].Code+"_"+list[0].Name+langSuffix(p.Lang)) + exeSuffix
	}
	return deliverPackage(p, outDir, strings.TrimSuffix(name, exeSuffix))
}

// ensureIcon: Läuft das Programm aus dem Installationsordner, wird einmalig je Rolle
// das mehrstufige Logo (icoName) abgelegt und die Verknüpfungen (Desktop, Startmenü)
// werden damit neu angelegt – auch für ältere Installationen nach einem Update.
func ensureIcon(isRecv bool) {
	dir := installDir()
	if dir == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if !strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(dir)) {
		return
	}
	label := "CoBiS-Sender"
	if observer {
		label = "CoBiS-Beobachter"
	} else if isRecv {
		label = "CoBiS-Empfänger"
	}
	// Merker je Rolle: Sender, Empfänger und Beobachter teilen sich den Ordner.
	mark := filepath.Join(dir, "logo2_"+strings.TrimPrefix(installedName(isRecv), "CoBiS-")+".ok")
	if _, err := os.Stat(mark); err == nil {
		return
	}
	ico := filepath.Join(dir, icoName)
	if _, err := os.Stat(ico); err != nil {
		png, err := uiFS.ReadFile("ui/logo.png")
		if err != nil {
			return
		}
		if err := os.WriteFile(ico, icoFromPNG(png), 0o644); err != nil {
			logf("Logo: %v", err)
			return
		}
	}
	if err := makeShortcuts(exe, label); err != nil {
		logf("Verknüpfung mit Logo: %v", err)
		return
	}
	os.WriteFile(mark, []byte(time.Now().Format(time.RFC3339)), 0o644)
}

// noteInstalledVersion: die installierte Kopie merkt sich ihre Version (für handlePreset: eine
// ältere ZIP überschreibt keine neuere Installation).
func noteInstalledVersion() {
	dir := installDir()
	if dir == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if !strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(dir)) {
		return
	}
	vf := exe + ".version"
	if b, err := os.ReadFile(vf); err == nil && strings.TrimSpace(string(b)) == appVersion {
		return
	}
	os.WriteFile(vf, []byte(appVersion+"\n"), 0o644)
}
