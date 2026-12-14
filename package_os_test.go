package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPackageLinuxMac(t *testing.T) {
	dir := t.TempDir()
	tpl := filepath.Join(dir, "vorlage")
	os.WriteFile(tpl, []byte("\x7fELF-programm"), 0o755)
	p := Preset{Role: "sender", Code: "COBIS-x", StationCode: "S11", StationName: "Norderney", Lang: "en"}
	out := filepath.Join(dir, "Versand")

	t.Setenv("COBIS_P_VORLAGE", tpl)
	t.Setenv("COBIS_P_OS", "linux")
	if rc := deliverPackage(p, out, "CoBiS-Sender_S11_Norderney_EN"); rc != 0 {
		t.Fatal("linux rc", rc)
	}
	f, err := os.Open(filepath.Join(out, "CoBiS-Sender_S11_Norderney_EN_Linux.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	gz, _ := gzip.NewReader(f)
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil || h.Name != "CoBiS-Sender_S11_Norderney_EN" || h.Mode&0o111 == 0 {
		t.Fatalf("tar: %+v %v", h, err)
	}
	bin, _ := io.ReadAll(tr)
	f.Close()
	x := filepath.Join(dir, "x")
	os.WriteFile(x, bin, 0o755)
	if q, _, err := readPreset(x); err != nil || q == nil || !reflect.DeepEqual(*q, p) {
		t.Fatalf("linux preset: %+v %v", q, err)
	}

	// Mac: echte Mac-Programmdatei nötig (ab 0.9.19 wird das Paket signiert)
	macBin, err := os.ReadFile(macTestBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	macTpl := filepath.Join(dir, "vorlage_mac")
	os.WriteFile(macTpl, macBin, 0o755)
	t.Setenv("COBIS_P_VORLAGE", macTpl)
	t.Setenv("COBIS_P_OS", "darwin-arm64")
	if rc := deliverPackage(p, out, "CoBiS-Sender_S11_Norderney_EN"); rc != 0 {
		t.Fatal("mac rc", rc)
	}
	zr, err := zip.OpenReader(filepath.Join(out, "CoBiS-Sender_S11_Norderney_EN_Mac.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	ex := filepath.Join(dir, "unz")
	for _, zf := range zr.File {
		dst := filepath.Join(ex, filepath.FromSlash(zf.Name))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		rc, _ := zf.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		os.WriteFile(dst, b, zf.Mode())
		if zf.Name == "CoBiS-Sender.app/Contents/MacOS/CoBiS-Sender" {
			if _, perr := parseMachoSig(b); zf.Mode()&0o111 == 0 || perr != nil {
				t.Fatal("Mac-Programm ungültig oder nicht ausführbar", perr)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(ex, "CoBiS-Sender.app", "Contents", "_CodeSignature", "CodeResources")); err != nil {
		t.Fatal("Signatur (CodeResources) fehlt im Paket")
	}
	q, err := readMacPreset(filepath.Join(ex, "CoBiS-Sender.app", "Contents", "MacOS", "CoBiS-Sender"))
	if err != nil || q == nil || !reflect.DeepEqual(*q, p) {
		t.Fatalf("mac preset: %+v %v", q, err)
	}
}
