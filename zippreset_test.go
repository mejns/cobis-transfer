package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWinZipPackageAndSearch(t *testing.T) {
	dir := t.TempDir()
	tpl := filepath.Join(dir, "vorlage.exe")
	bin := bytes.Repeat([]byte("MZ-signiert-"), 3000)
	os.WriteFile(tpl, bin, 0o755)
	p := Preset{Role: "sender", Code: "COBIS-abc", StationCode: "S11", StationName: "Norderney", Lang: "en"}
	out := filepath.Join(dir, "Versand")
	t.Setenv("COBIS_P_VORLAGE", tpl)
	t.Setenv("COBIS_P_OS", "windows")
	if rc := deliverPackage(p, out, "CoBiS-Sender_S11_Norderney_EN"); rc != 0 {
		t.Fatal("rc", rc)
	}
	zipPath := filepath.Join(out, "CoBiS-Sender_S11_Norderney_EN.zip")
	zb, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	q, exe, err := presetFromZipBytes(zb, "CoBiS-Sender.exe")
	if err != nil || q == nil || !presetEqual(*q, p) || !bytes.Equal(exe, bin) {
		t.Fatalf("zip: %+v %v exeOK=%v", q, err, bytes.Equal(exe, bin))
	}

	// Vorlage mit angehängtem Block wird abgelehnt
	withBlock := filepath.Join(dir, "alt.exe")
	writePresetExe(tpl, withBlock, p)
	if _, err := writeWinPackage(withBlock, filepath.Join(dir, "x.zip"), p); err == nil {
		t.Fatal("Vorlage mit Block hätte abgelehnt werden müssen")
	}

	// a) entpackt: json neben der exe
	unz := filepath.Join(dir, "entpackt")
	os.MkdirAll(unz, 0o755)
	os.WriteFile(filepath.Join(unz, "CoBiS-Sender.exe"), bin, 0o755)
	q, _, _ = presetFromZipBytes(zb, "")
	jb := mustJSON(t, *q)
	os.WriteFile(filepath.Join(unz, presetFileName), jb, 0o644)
	if got, err := presetBesideExe(filepath.Join(unz, "CoBiS-Sender.exe")); err != nil || got == nil || !presetEqual(*got, p) {
		t.Fatalf("daneben: %+v %v", got, err)
	}

	// b) Doppelklick im ZIP: Temp-Ordner mit ZIP-Namen → ZIP im Download-Ordner
	dl := filepath.Join(dir, "Downloads")
	os.MkdirAll(dl, 0o755)
	os.WriteFile(filepath.Join(dl, "CoBiS-Sender_S11_Norderney_EN.zip"), zb, 0o644)
	tmp := filepath.Join(dir, "Temp", "Temp1_CoBiS-Sender_S11_Norderney_EN.zip")
	os.MkdirAll(tmp, 0o755)
	tmpExe := filepath.Join(tmp, "CoBiS-Sender.exe")
	os.WriteFile(tmpExe, bin, 0o755)
	if zipHintFromDir(tmp) != "CoBiS-Sender_S11_Norderney_EN.zip" {
		t.Fatal("Hinweis aus Temp-Ordner nicht erkannt")
	}
	if !inTempDir(tmpExe) {
		t.Fatal("Temp-Ordner nicht erkannt")
	}
	got, from := presetFromZipSearch(tmpExe, []string{dl})
	if got == nil || !presetEqual(*got, p) || filepath.Base(from) != "CoBiS-Sender_S11_Norderney_EN.zip" {
		t.Fatalf("Suche mit Hinweis: %+v %s", got, from)
	}

	// c) Temp-Ordner ohne ZIP-Namen (7-Zip o. ä.): neueste passende CoBiS-*.zip;
	//    ein ZIP mit anderer exe (andere Größe) wird übergangen.
	other := Preset{Role: "sender", Code: "COBIS-x", StationCode: "S4", StationName: "Helgoland"}
	tpl2 := filepath.Join(dir, "v2.exe")
	os.WriteFile(tpl2, append(bin, 'x'), 0o755)
	z2, err := writeWinPackage(tpl2, filepath.Join(dl, "CoBiS-Sender_S4_Helgoland.zip"), other)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	os.Chtimes(z2, future, future) // neuer, passt aber nicht zur exe
	tmp2 := filepath.Join(dir, "Temp", "7zO1234")
	os.MkdirAll(tmp2, 0o755)
	exe2 := filepath.Join(tmp2, "CoBiS-Sender.exe")
	os.WriteFile(exe2, bin, 0o755)
	got, from = presetFromZipSearch(exe2, []string{dl})
	if got == nil || got.StationCode != "S11" {
		t.Fatalf("Suche ohne Hinweis: %+v %s", got, from)
	}

	// d) keine passende ZIP → nichts
	if got, _ := presetFromZipSearch(exe2, []string{unz}); got != nil {
		t.Fatalf("hätte nichts finden dürfen: %+v", got)
	}

	// Empfänger: Name der exe im ZIP
	if zipExeName("empfaenger") != "CoBiS-Empfaenger.exe" || zipExeName("beobachter") != "CoBiS-Beobachter.exe" {
		t.Fatal("exe-Namen")
	}
}

func mustJSON(t *testing.T, p Preset) []byte {
	t.Helper()
	js, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return js
}
