package main

// Windows-Paket als ZIP (ab 0.9.2, wegen der Code-Signatur).
//
// Eine signierte exe darf nicht mehr verändert werden – ein angehängter
// Einrichtungsblock würde die Signatur brechen. Deshalb liefert
// Programmdatei_erstellen für Windows eine ZIP-Datei:
//
//	CoBiS-Sender_S11_Norderney.zip
//	  CoBiS-Sender.exe          (unverändert, signiert)
//	  cobis-einrichtung.json    (Station + Zugang, wie bisher der Block)
//
// Beim Start sucht das Programm die Einrichtung in dieser Reihenfolge:
//  1. angehängter Block (ältere Dateien, Linux)
//  2. Mac: im App-Paket
//  3. cobis-einrichtung.json neben der exe (ZIP wurde entpackt)
//  4. exe läuft aus einem Temp-Ordner (Doppelklick direkt im geöffneten ZIP –
//     Windows entpackt dann nur die exe): passende ZIP-Datei im Download-Ordner,
//     auf dem Desktop oder in Dokumente suchen und die Einrichtung daraus lesen.
//     Der Temp-Ordner trägt oft den ZIP-Namen („Temp1_CoBiS-Sender_S11….zip“);
//     sonst wird die neueste CoBiS-*.zip genommen, die genau diese exe enthält.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const presetFileName = macPresetName // "cobis-einrichtung.json"

// zipExeName: Name der Programmdatei im ZIP – bestimmt auch die Rolle, falls die
// Einrichtung einmal nicht gefunden wird (…Empfaenger / …Beobachter).
func zipExeName(role string) string {
	switch role {
	case "empfaenger":
		return "CoBiS-Empfaenger.exe"
	case "beobachter":
		return "CoBiS-Beobachter.exe"
	}
	return "CoBiS-Sender.exe"
}

// writeWinPackage schreibt <dst>.zip mit der unveränderten exe, der Einrichtung
// und einer Kurzanleitung (LIESMICH.txt bzw. README.txt).
func writeWinPackage(tpl, dst string, p Preset) (string, error) {
	if q, _, err := readPreset(tpl); err != nil {
		return "", err
	} else if q != nil {
		return "", fmt.Errorf("Vorlage enthält schon eine Einrichtung")
	}
	bin, err := os.ReadFile(tpl)
	if err != nil {
		return "", err
	}
	js, _ := json.MarshalIndent(p, "", "  ")
	exeName := zipExeName(p.Role)
	rmName, rmText := readmeFor(p)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range []struct {
		name string
		data []byte
	}{{exeName, bin}, {presetFileName, js}, {rmName, rmText}} {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: time.Now()}
		h.SetMode(0o644)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return "", err
		}
		if _, err := w.Write(f.data); err != nil {
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	// Kontrolle: Einrichtung lesbar, exe bitgleich
	q, gotExe, err := presetFromZipBytes(buf.Bytes(), exeName)
	if err != nil || q == nil || !presetEqual(*q, p) || !bytes.Equal(gotExe, bin) {
		return "", fmt.Errorf("Kontrolle der erzeugten Datei fehlgeschlagen")
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	os.Remove(dst)
	return dst, os.Rename(tmp, dst)
}

func presetEqual(a, b Preset) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

func parsePresetJSON(b []byte) (*Preset, error) {
	var p Preset
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("Einrichtungsdatei beschädigt")
	}
	if p.Role == "" || p.Code == "" {
		return nil, fmt.Errorf("Einrichtungsdatei unvollständig")
	}
	return &p, nil
}

// presetFromZipBytes liest Einrichtung (und optional die exe) aus einem ZIP.
func presetFromZipBytes(b []byte, exeName string) (*Preset, []byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, nil, err
	}
	var p *Preset
	var exe []byte
	for _, f := range zr.File {
		switch {
		case strings.EqualFold(filepath.Base(f.Name), presetFileName):
			data, err := readZipEntry(f, 64<<10)
			if err != nil {
				return nil, nil, err
			}
			if p, err = parsePresetJSON(data); err != nil {
				return nil, nil, err
			}
		case exeName != "" && strings.EqualFold(filepath.Base(f.Name), exeName):
			if exe, err = readZipEntry(f, 512<<20); err != nil {
				return nil, nil, err
			}
		}
	}
	return p, exe, nil
}

func readZipEntry(f *zip.File, max int64) ([]byte, error) {
	if int64(f.UncompressedSize64) > max {
		return nil, fmt.Errorf("%s zu groß", f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, max))
}

// zipMatches: Enthält das ZIP eine Einrichtung und genau diese exe (Name + Größe)?
func zipMatches(zipPath, exeBase string, exeSize int64) (*Preset, bool) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, false
	}
	defer zr.Close()
	var p *Preset
	exeOK := false
	for _, f := range zr.File {
		base := filepath.Base(f.Name)
		if strings.EqualFold(base, presetFileName) {
			if data, err := readZipEntry(f, 64<<10); err == nil {
				p, _ = parsePresetJSON(data)
			}
		} else if strings.EqualFold(base, exeBase) && int64(f.UncompressedSize64) == exeSize {
			exeOK = true
		}
	}
	return p, p != nil && exeOK
}

// presetBesideExe: cobis-einrichtung.json im Ordner der exe (entpacktes ZIP).
func presetBesideExe(exe string) (*Preset, error) {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), presetFileName))
	if err != nil {
		return nil, nil
	}
	return parsePresetJSON(b)
}

// Windows 10: „Temp1_<zip>“, Windows 11: „<GUID>_<zip>.<Zahl>“
var tempZipDir = regexp.MustCompile(`(?i)^(?:temp\d*_|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}_)(.+?\.zip)(?:\.[0-9a-z]+)?$`)

// zipHintFromDir: ZIP-Name aus dem Temp-Ordner, in den Windows die exe entpackt hat.
func zipHintFromDir(dir string) string {
	if m := tempZipDir.FindStringSubmatch(filepath.Base(dir)); m != nil {
		return m[1]
	}
	return ""
}

// inTempDir: läuft die exe aus einem temporären Ordner (geöffnetes ZIP)?
func inTempDir(exe string) bool {
	l := strings.ToLower(filepath.ToSlash(exe))
	if t := strings.ToLower(filepath.ToSlash(os.TempDir())); t != "" && strings.HasPrefix(l, t+"/") {
		return true
	}
	return strings.Contains(l, "/appdata/local/temp/") || zipHintFromDir(filepath.Dir(exe)) != ""
}

// presetFromZipSearch sucht die ZIP-Datei, aus der die exe gestartet wurde.
// dirs = Ordner, in denen gesucht wird (Downloads, Desktop, Dokumente …),
// roots = Wurzeln für die begrenzte Tiefensuche (Benutzerordner, OneDrive).
func presetFromZipSearch(exe string, dirs, roots []string, limit time.Duration) (*Preset, string) {
	st, err := os.Stat(exe)
	if err != nil {
		return nil, ""
	}
	exeBase := filepath.Base(exe)
	match := func(z string) (*Preset, bool) { return zipMatches(z, exeBase, st.Size()) }
	hint := zipHintFromDir(filepath.Dir(exe))
	if hint != "" {
		// 1. ZIP-Name aus dem Temp-Ordner, zuerst in den üblichen Ordnern …
		for _, d := range dirs {
			if p, ok := match(filepath.Join(d, hint)); ok {
				return p, filepath.Join(d, hint)
			}
		}
		// … dann in Unterordnern (z. B. direkt aus einem Projektordner geöffnet),
		// begrenzt in Tiefe und Zeit; ein Ordner wird nur einmal durchsucht.
		var hit *Preset
		z := findFileBounded(roots, hint, 7, limit, func(path string) bool {
			if p, ok := match(path); ok {
				hit = p
				return true
			}
			return false
		})
		if hit != nil {
			return hit, z
		}
	}
	// 2. Rückfall: CoBiS-*.zip mit genau dieser exe – aber nur, wenn alle passenden
	//    ZIPs dieselbe Einrichtung enthalten (sonst wäre die Station geraten).
	var first *Preset
	var from string
	seen := map[string]bool{}
	for _, d := range dirs {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			n := strings.ToLower(e.Name())
			if e.IsDir() || !strings.HasPrefix(n, "cobis-") || !strings.HasSuffix(n, ".zip") {
				continue
			}
			z := filepath.Join(d, e.Name())
			if seen[strings.ToLower(z)] {
				continue
			}
			seen[strings.ToLower(z)] = true
			if fi, err := e.Info(); err != nil || fi.Size() > 1<<30 {
				continue
			}
			p, ok := match(z)
			if !ok {
				continue
			}
			if first == nil {
				first, from = p, z
			} else if !presetEqual(*first, *p) {
				logf("Mehrere passende ZIP-Dateien mit unterschiedlicher Einrichtung (%s, %s) – keine übernommen", from, z)
				return nil, ""
			}
		}
	}
	return first, from
}

// searchRoots: Benutzerordner und OneDrive (ohne doppelte bzw. ineinanderliegende Wurzeln).
func searchRoots() []string {
	home, _ := os.UserHomeDir()
	var out []string
	for _, r := range []string{os.Getenv("OneDrive"), os.Getenv("OneDriveConsumer"), os.Getenv("OneDriveCommercial"), home} {
		if r == "" {
			continue
		}
		r = filepath.Clean(r)
		dup := false
		for i, o := range out {
			switch {
			case strings.EqualFold(o, r), isUnder(r, o):
				dup = true
			case isUnder(o, r): // neue Wurzel enthält eine bisherige → ersetzen
				out[i], dup = r, true
			}
		}
		if !dup {
			out = append(out, r)
		}
	}
	return out
}

// isUnder: liegt p innerhalb von dir (ohne Groß/Klein)?
func isUnder(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	return strings.HasPrefix(p, dir+string(filepath.Separator))
}

// findFileBounded sucht unterhalb der Wurzeln eine Datei mit genau diesem Namen,
// für die ok() zutrifft (Breitensuche). Übersprungen: AppData, versteckte Ordner,
// Programmordner, Papierkorb/_to_delete. Abbruch nach Tiefe bzw. Zeit.
func findFileBounded(roots []string, name string, maxDepth int, limit time.Duration, ok func(string) bool) string {
	deadline := time.Now().Add(limit)
	type dirAt struct {
		path  string
		depth int
	}
	var queue []dirAt
	for _, r := range roots {
		queue = append(queue, dirAt{r, 0})
	}
	for len(queue) > 0 && time.Now().Before(deadline) {
		d := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(d.path)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := e.Name()
			if !e.IsDir() {
				if strings.EqualFold(n, name) {
					if p := filepath.Join(d.path, n); ok(p) {
						return p
					}
				}
				continue
			}
			if d.depth+1 > maxDepth || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "$") || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			switch strings.ToLower(n) {
			case "appdata", "node_modules", "windows", "program files", "program files (x86)", "programdata", "_to_delete":
				continue
			}
			queue = append(queue, dirAt{filepath.Join(d.path, n), d.depth + 1})
		}
	}
	return ""
}

// zipSearchDirs: typische Ablageorte für heruntergeladene Dateien.
func zipSearchDirs() []string {
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		for _, o := range out {
			if strings.EqualFold(o, p) {
				return
			}
		}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			out = append(out, p)
		}
	}
	add(downloadsDir())
	home, _ := os.UserHomeDir()
	for _, base := range []string{home, os.Getenv("OneDrive"), os.Getenv("OneDriveConsumer"), os.Getenv("OneDriveCommercial")} {
		if base == "" {
			continue
		}
		for _, sub := range []string{"Downloads", "Desktop", "Documents", "Dokumente", "Schreibtisch"} {
			add(filepath.Join(base, sub))
		}
	}
	add(home)
	return out
}

// findExternalPreset: Einrichtung neben der exe oder aus dem ZIP (Schritte 3 + 4).
func findExternalPreset(exe string) (*Preset, string) {
	if dir := installDir(); dir != "" && strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(dir)) {
		return nil, "" // installierte Kopie: Einrichtung ist schon übernommen
	}
	p, err := presetBesideExe(exe)
	if err != nil {
		logf("Einrichtungsdatei: %v", err)
	}
	if p != nil {
		return p, filepath.Join(filepath.Dir(exe), presetFileName)
	}
	if !inTempDir(exe) {
		return nil, ""
	}
	fmt.Println(tr("Suche die Einrichtung …", "Looking for the setup …"))
	dirs := zipSearchDirs()
	p, from := presetFromZipSearch(exe, dirs, searchRoots(), 12*time.Second)
	if p == nil {
		logf("Keine Einrichtung gefunden: exe in %s, ZIP-Name %q, gesucht in %s", filepath.Dir(exe), zipHintFromDir(filepath.Dir(exe)), strings.Join(dirs, "; "))
		fmt.Println(tr("Einrichtung nicht gefunden. Bitte die ZIP-Datei mit Rechtsklick → „Alle extrahieren“ entpacken und CoBiS-Sender.exe aus dem entpackten Ordner starten.",
			"Setup not found. Please right-click the ZIP file → “Extract all” and start CoBiS-Sender.exe from the extracted folder."))
		presetMissing = true
	}
	return p, from
}

// presetMissing: aus einem ZIP gestartet, aber keine Einrichtung gefunden (Hinweis in der Oberfläche).
var presetMissing bool
