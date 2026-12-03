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
	"sort"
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

// writeWinPackage schreibt <dst>.zip mit der unveränderten exe und der Einrichtung.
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
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range []struct {
		name string
		data []byte
	}{{exeName, bin}, {presetFileName, js}} {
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

var tempZipDir = regexp.MustCompile(`(?i)^temp\d*_(.+\.zip)$`)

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
// dirs = Ordner, in denen gesucht wird (Downloads, Desktop, Dokumente …).
func presetFromZipSearch(exe string, dirs []string) (*Preset, string) {
	st, err := os.Stat(exe)
	if err != nil {
		return nil, ""
	}
	exeBase := filepath.Base(exe)
	// 1. ZIP-Name aus dem Temp-Ordner
	if hint := zipHintFromDir(filepath.Dir(exe)); hint != "" {
		for _, d := range dirs {
			z := filepath.Join(d, hint)
			if p, ok := zipMatches(z, exeBase, st.Size()); ok {
				return p, z
			}
		}
	}
	// 2. neueste CoBiS-*.zip, die genau diese exe enthält
	type cand struct {
		path string
		mod  time.Time
	}
	var list []cand
	seen := map[string]bool{}
	for _, d := range dirs {
		m, _ := filepath.Glob(filepath.Join(d, "[Cc][Oo][Bb][Ii][Ss]-*.zip"))
		for _, z := range m {
			k := strings.ToLower(z)
			if seen[k] {
				continue
			}
			seen[k] = true
			if fi, err := os.Stat(z); err == nil && fi.Size() < 1<<30 {
				list = append(list, cand{z, fi.ModTime()})
			}
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	for _, c := range list {
		if p, ok := zipMatches(c.path, exeBase, st.Size()); ok {
			return p, c.path
		}
	}
	return nil, ""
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
	for _, base := range []string{home, os.Getenv("OneDrive"), os.Getenv("OneDriveConsumer")} {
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
	return presetFromZipSearch(exe, zipSearchDirs())
}
