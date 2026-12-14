package main

// Programmdateien für Linux und Mac erzeugen (ab 0.9.0).
//
// Programmdatei_erstellen fragt das Betriebssystem ab (COBIS_P_OS) und übergibt die
// passende Vorlage aus dist\ (COBIS_P_VORLAGE). Ergebnis:
//   windows        → …​.zip (exe unverändert + cobis-einrichtung.json, ab 0.9.2)
//   linux          → …_Linux.tar.gz (Programm ausführbar + LIESMICH)
//   darwin-arm64/
//   darwin-amd64   → …_Mac.zip mit CoBiS-Sender.app; die Einrichtung liegt als Datei in
//                    Contents/Resources/cobis-einrichtung.json. Apple-Chip: das Paket wird
//                    dabei ad-hoc signiert (macsign.go, ab 0.9.19); Intel bleibt unsigniert.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

const macPresetName = "cobis-einrichtung.json"

func pkgOS() string {
	switch v := strings.ToLower(strings.TrimSpace(os.Getenv("COBIS_P_OS"))); v {
	case "linux", "darwin-arm64", "darwin-amd64":
		return v
	}
	return "windows"
}

// deliverPackage schreibt die fertige Datei für das gewählte System. base = Name ohne Endung.
func deliverPackage(p Preset, outDir, base string) int {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Println("Fehler:", err)
		return 1
	}
	tpl := strings.TrimSpace(os.Getenv("COBIS_P_VORLAGE"))
	if tpl == "" {
		exe, err := os.Executable()
		if err != nil {
			fmt.Println("Fehler:", err)
			return 1
		}
		tpl = exe
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			tpl = r
		}
	}
	osSel := pkgOS()
	if osSel != "windows" && os.Getenv("COBIS_P_VORLAGE") == "" {
		fmt.Println("Fehler: Vorlage für", osSel, "fehlt (dist-Ordner)")
		return 1
	}
	var dst string
	var err error
	switch osSel {
	case "linux":
		dst, err = writeLinuxPackage(tpl, filepath.Join(outDir, base+"_Linux.tar.gz"), base, p)
	case "darwin-arm64", "darwin-amd64":
		chip := map[string]string{"darwin-arm64": "Mac", "darwin-amd64": "Mac-Intel"}[osSel]
		dst, err = writeMacPackage(tpl, filepath.Join(outDir, base+"_"+chip+".zip"), p)
	default: // Windows: ZIP mit unveränderter (signierter) exe + Einrichtung
		dst, err = writeWinPackage(tpl, filepath.Join(outDir, base+".zip"), p)
	}
	if err != nil {
		fmt.Println("Fehler beim Schreiben:", err)
		return 1
	}
	fmt.Println("Erstellt:", dst)
	return 0
}

func writeLinuxPackage(tpl, dst, base string, p Preset) (string, error) {
	tmp := dst + ".bin"
	defer os.Remove(tmp)
	if err := writePresetExe(tpl, tmp, p); err != nil {
		return "", err
	}
	if q, _, e := readPreset(tmp); e != nil || q == nil || !reflect.DeepEqual(*q, p) {
		return "", fmt.Errorf("Kontrolle der erzeugten Datei fehlgeschlagen")
	}
	bin, err := os.ReadFile(tmp)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	now := time.Now()
	add := func(name string, mode int64, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := add(base, 0o755, bin); err != nil {
		return "", err
	}
	if err := add("LIESMICH_README.txt", 0o644, []byte(readmeLinux(base))); err != nil {
		return "", err
	}
	tw.Close()
	gz.Close()
	return dst, os.WriteFile(dst, buf.Bytes(), 0o644)
}

func writeMacPackage(tpl, dst string, p Preset) (string, error) {
	bin, err := os.ReadFile(tpl)
	if err != nil {
		return "", err
	}
	if q, _, _ := readPreset(tpl); q != nil {
		return "", fmt.Errorf("Vorlage enthält schon eine Einrichtung")
	}
	js, _ := json.MarshalIndent(p, "", "  ")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, mode os.FileMode, data []byte) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	app := "CoBiS-Sender.app/Contents/"
	info := []byte(macInfoPlist(appVersion))
	// Vollständige Ad-hoc-Signatur des Pakets (Programm + Info.plist + Einrichtung), sonst hält
	// macOS auf Macs mit Apple-Chip das Paket für beschädigt (ab 0.9.19, macsign.go)
	signed, codeRes, err := signMacBundle(bin, info, map[string][]byte{"Resources/" + macPresetName: js}, "de.cobis.sender")
	if errors.Is(err, errNoMacSig) { // Intel: unsigniert wie bisher
		signed, codeRes, err = bin, nil, nil
	}
	if err != nil {
		return "", fmt.Errorf("Mac-Paket signieren: %w", err)
	}
	files := []struct {
		name string
		mode os.FileMode
		data []byte
	}{
		{app + "Info.plist", 0o644, info},
		{app + "MacOS/CoBiS-Sender", 0o755, signed},
		{app + "Resources/" + macPresetName, 0o644, js},
		{"LIESMICH_README.txt", 0o644, []byte(readmeMac())},
	}
	if codeRes != nil {
		files = append(files, struct {
			name string
			mode os.FileMode
			data []byte
		}{app + "_CodeSignature/CodeResources", 0o644, codeRes})
	}
	for _, f := range files {
		if err := add(f.name, f.mode, f.data); err != nil {
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return dst, os.WriteFile(dst, buf.Bytes(), 0o644)
}

// readMacPreset: Einrichtung aus dem App-Paket (Contents/Resources) neben Contents/MacOS/<exe>.
func readMacPreset(exe string) (*Preset, error) {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "..", "Resources", macPresetName))
	if err != nil {
		return nil, nil
	}
	var p Preset
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func macInfoPlist(ver string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>CoBiS-Sender</string>
  <key>CFBundleIdentifier</key><string>de.cobis.sender</string>
  <key>CFBundleName</key><string>CoBiS-Sender</string>
  <key>CFBundleDisplayName</key><string>CoBiS-Sender</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>` + ver + `</string>
  <key>CFBundleVersion</key><string>` + ver + `</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>LSUIElement</key><true/>
</dict></plist>
`
}

func readmeLinux(base string) string {
	return "CoBiS-Sender (Linux)\r\n\r\n" +
		"DE: Archiv entpacken, dann im Ordner die Datei " + base + " starten (Doppelklick oder im Terminal ./" + base + ").\r\n" +
		"    Es öffnet sich der Browser mit dem CoBiS-Sender. Fenster/Terminal offen lassen, solange übertragen wird.\r\n\r\n" +
		"EN: Unpack the archive, then start the file " + base + " in the folder (double-click or ./" + base + " in a terminal).\r\n" +
		"    Your browser opens with the CoBiS sender. Keep the window/terminal open while transferring.\r\n"
}

func readmeMac() string {
	return "CoBiS-Sender (Mac)\r\n\r\n" +
		"DE: 1. CoBiS-Sender.app in den Ordner „Programme“ ziehen und von dort starten.\r\n" +
		"    2. Beim ersten Start meldet macOS, dass es den Entwickler nicht prüfen kann: mit „Fertig“\r\n" +
		"       schließen, dann Systemeinstellungen → Datenschutz & Sicherheit → unten „Dennoch öffnen“,\r\n" +
		"       Passwort des Macs eingeben (ältere macOS: Rechtsklick auf CoBiS-Sender → „Öffnen“).\r\n" +
		"       Danach startet er normal per Doppelklick.\r\n" +
		"       Klappt beides nicht, im Terminal eingeben:\r\n" +
		"       xattr -dr com.apple.quarantine /Applications/CoBiS-Sender.app\r\n" +
		"    3. Es öffnet sich der Browser mit dem CoBiS-Sender.\r\n\r\n" +
		"EN: 1. Drag CoBiS-Sender.app into the “Applications” folder and start it from there.\r\n" +
		"    2. On first start macOS says it cannot verify the developer: close it with “Done”, then\r\n" +
		"       System Settings → Privacy & Security → “Open Anyway” at the bottom, enter the Mac's\r\n" +
		"       password (older macOS: right-click CoBiS-Sender → “Open”).\r\n" +
		"       After that it starts normally by double-click.\r\n" +
		"       If neither works, enter in Terminal:\r\n" +
		"       xattr -dr com.apple.quarantine /Applications/CoBiS-Sender.app\r\n" +
		"    3. Your browser opens with the CoBiS sender.\r\n"
}
