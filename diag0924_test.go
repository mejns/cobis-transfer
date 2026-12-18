package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagnoseSample(t *testing.T) {
	tmp := t.TempDir()
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()
	wav, _ := testWavWithMeta(4000)
	src := filepath.Join(tmp, "a.wav")
	os.WriteFile(src, wav, 0o644)
	j := &Job{current: map[string]bool{}}
	e := j.processFile(srcFile{Rel: "a.wav", Abs: src, Size: int64(len(wav))}, filepath.Join(tmp, "audio"), tmp, nil, false)
	p := filepath.Join(tmp, "audio", "a.flac")
	if d := diagnoseSample(p, "0000"); !strings.Contains(d, "Ton vollständig und unbeschädigt") {
		t.Fatal("falsche Prüfsumme:", d)
	}
	b, _ := os.ReadFile(p)
	b[len(b)-20] ^= 0xff // Ton beschädigen
	os.WriteFile(p, b, 0o644)
	if d := diagnoseSample(p, e.SHA256); !strings.Contains(d, "Ton beschädigt") {
		t.Fatal("Schaden:", d)
	}
	os.WriteFile(p, nil, 0o644)
	if d := diagnoseSample(p, e.SHA256); !strings.Contains(d, "leer") {
		t.Fatal("leer:", d)
	}
	w := filepath.Join(tmp, "defekt.wav")
	os.WriteFile(w, wav, 0o644)
	if d := diagnoseSample(w, "0000"); !strings.Contains(d, "keine FLAC-Datei") {
		t.Fatal("WAV:", d)
	}
	if d := diagnoseSample(filepath.Join(tmp, "x.flac"), "x"); !strings.Contains(d, "fehlt") {
		t.Fatal("fehlt:", d)
	}
}
