package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSurveyCloud(t *testing.T) {
	root := t.TempDir()
	mk := func(p string, n int) {
		f := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, make([]byte, n), 0o644)
	}
	mk("S11/S11_Norderney_x/state.jsonl", 10)
	mk("S11/S11_Norderney_x/status.json", 5)
	mk("S11/S11_Norderney_x/audio/2026/a.flac", 1000)
	mk("S11/S11_Norderney_x/audio/2026/b.flac", 2000)
	mk("S4/S4_Helgoland_y/state.jsonl", 7)
	mk(".cobis/empfaenger.json", 50)
	r := &Receiver{sessions: map[string]*RecvSession{}}
	r.surveyCloud(RecvConfig{Cloud: Access{URL: "file://" + root}}, true)
	c := r.cloud
	if c == nil || len(c.Items) != 2 || c.Items[0].Key != "S11_Norderney_x" || c.Items[0].Audio != 2 || c.Items[0].Logs != 2 || c.Items[0].Bytes != 3015 || c.System != 50 || c.Used != 3015+7+50 || c.Quota != 1e12 || !c.Tarif {
		t.Fatalf("%+v", c)
	}
	if c.Items[1].Audio != 0 || c.Items[1].Station != "S4" {
		t.Fatalf("%+v", c.Items[1])
	}
}
