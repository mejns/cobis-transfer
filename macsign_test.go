package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// macSkip: überspringen – außer im CI-Mac-Job (COBIS_CI_MAC=1), dort wäre das ein falsches Grün.
func macSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("COBIS_CI_MAC") == "1" {
		t.Fatal("Mac-Prüfung nicht ausführbar: " + why)
	}
	t.Skip(why)
}

// macTestBinary: Mac-Programmdatei (Apple-Chip) für die Tests – aus COBIS_MAC_BIN (CI: die
// echte Release-Datei) oder hier gebaut. Ohne Go-Werkzeug wird der Test übersprungen.
func macTestBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("COBIS_MAC_BIN"); p != "" {
		return p
	}
	goBin, err := exec.LookPath("go")
	if err != nil || testing.Short() {
		macSkip(t, "kein Go-Werkzeug – Mac-Programmdatei nicht baubar")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	os.WriteFile(src, []byte("package main\n\nfunc main() { println(\"ok\") }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module macprobe\n\ngo 1.21\n"), 0o644)
	out := filepath.Join(dir, "probe")
	cmd := exec.Command(goBin, "build", "-trimpath", "-ldflags", "-s -w", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0", "GOFLAGS=")
	if b, err := cmd.CombinedOutput(); err != nil {
		macSkip(t, fmt.Sprintf("Mac-Programmdatei nicht baubar: %v %s", err, b))
	}
	return out
}

func TestSignMacBundleStructure(t *testing.T) {
	bin, err := os.ReadFile(macTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	info := []byte(macInfoPlist("9.9.9"))
	res := map[string][]byte{"Resources/" + macPresetName: []byte(`{"rolle":"sender"}`)}
	out, codeRes, err := signMacBundle(bin, info, res, "de.cobis.sender")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := macho.NewFile(bytes.NewReader(out)); err != nil {
		t.Fatalf("Mach-O nicht lesbar: %v", err)
	}
	mi, err := parseMachoSig(out)
	if err != nil {
		t.Fatal(err)
	}
	le, be := binary.LittleEndian, binary.BigEndian
	dsz := le.Uint32(out[mi.sigCmdOff+12:])
	if int(mi.sigOff)+int(dsz) != len(out) {
		t.Fatalf("Signaturgröße %d passt nicht zur Datei", dsz)
	}
	if mi.linkOff+le.Uint64(out[mi.linkCmdOff+48:]) != uint64(len(out)) {
		t.Fatal("__LINKEDIT-Größe passt nicht")
	}
	sig := out[mi.sigOff:]
	if be.Uint32(sig) != csMagicEmbedded || be.Uint32(sig[8:]) != 3 {
		t.Fatal("SuperBlob ungültig")
	}
	blobs := map[uint32][]byte{}
	for i := 0; i < 3; i++ {
		typ, off := be.Uint32(sig[12+i*8:]), be.Uint32(sig[16+i*8:])
		blobs[typ] = sig[off:]
	}
	cd := blobs[csSlotCodeDir]
	if be.Uint32(cd) != csMagicCodeDir || be.Uint32(cd[12:]) != csAdhoc || cd[37] != 2 {
		t.Fatal("CodeDirectory ungültig")
	}
	hashOff, identOff := int(be.Uint32(cd[16:])), int(be.Uint32(cd[20:]))
	if id := string(cd[identOff : identOff+len("de.cobis.sender")]); id != "de.cobis.sender" {
		t.Fatalf("Bezeichner %q", id)
	}
	req := blobs[csSlotRequirements][:12]
	for slot, data := range map[int][]byte{1: info, 2: req, 3: codeRes} {
		h := sha256.Sum256(data)
		if !bytes.Equal(cd[hashOff-slot*32:hashOff-slot*32+32], h[:]) {
			t.Fatalf("Sonderslot -%d falsch", slot)
		}
	}
	n := int(be.Uint32(cd[28:]))
	for i := 0; i < n; i++ {
		end := (i + 1) * csPage
		if end > int(mi.sigOff) {
			end = int(mi.sigOff)
		}
		h := sha256.Sum256(out[i*csPage : end])
		if !bytes.Equal(cd[hashOff+i*32:hashOff+i*32+32], h[:]) {
			t.Fatalf("Seite %d falsch", i)
		}
	}
	if !strings.Contains(string(codeRes), "<key>Resources/"+macPresetName+"</key>") {
		t.Fatal("Einrichtung fehlt in CodeResources")
	}
	// zweimal signieren (Vorlage ist schon signiert) ergibt dasselbe
	out2, _, err := signMacBundle(out, info, res, "de.cobis.sender")
	if err != nil || !bytes.Equal(out, out2) {
		t.Fatal("erneutes Signieren nicht stabil")
	}
}

// TestMacBundleCodesign: nur auf einem Mac (CI-Job „mac-pruefen“) – Apples codesign prüft das
// fertige Paket so, wie es Programmdatei_erstellen erzeugt.
func TestMacBundleCodesign(t *testing.T) {
	if runtime.GOOS != "darwin" {
		macSkip(t, "nur auf macOS")
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		macSkip(t, "codesign fehlt")
	}
	tpl := macTestBinary(t)
	dir := t.TempDir()
	tplCopy := filepath.Join(dir, "vorlage")
	b, _ := os.ReadFile(tpl)
	os.WriteFile(tplCopy, b, 0o755)
	zipPath, err := writeMacPackage(tplCopy, filepath.Join(dir, "paket.zip"), Preset{Role: "sender", Code: "COBIS-test", StationCode: "S1", StationName: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	ex := filepath.Join(dir, "x")
	for _, f := range zr.File {
		p := filepath.Join(ex, f.Name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		rc, _ := f.Open()
		w, _ := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
		io.Copy(w, rc)
		w.Close()
		rc.Close()
	}
	zr.Close()
	app := filepath.Join(ex, "CoBiS-Sender.app")
	if o, err := exec.Command("codesign", "--verify", "--deep", "--strict", "--verbose=4", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign --verify: %v\n%s", err, o)
	}
	o, _ := exec.Command("codesign", "-dvvv", app).CombinedOutput()
	t.Logf("%s", o)
	for _, want := range []string{"Signature=adhoc", "Identifier=de.cobis.sender", "Sealed Resources version=2"} {
		if !strings.Contains(string(o), want) {
			t.Errorf("codesign -dvvv ohne %q", want)
		}
	}
	// startet die signierte Programmdatei (nur bei der kleinen Probe, nicht beim echten Sender)
	if os.Getenv("COBIS_MAC_BIN") == "" && runtime.GOARCH == "arm64" {
		if o, err := exec.Command(filepath.Join(app, "Contents", "MacOS", "CoBiS-Sender")).CombinedOutput(); err != nil {
			t.Fatalf("signierte Probe startet nicht: %v %s", err, o)
		}
	}
}
