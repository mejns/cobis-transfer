package main

import (
	"os"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	if os.Getenv("CT_SRC") == "" {
		t.Skip("CT_SRC/CT_OUT setzen: Quellordner mit WAVs und Zielordner")
	}
	appDir = t.TempDir()
	initLoggerForTest()
	cfg := Config{StationCode: "S1", StationName: "Greifswalder Oie", TargetDir: os.Getenv("CT_OUT")}
	if err := job.Start(os.Getenv("CT_SRC"), cfg); err != nil {
		t.Fatal(err)
	}
	for job.Running() {
		time.Sleep(50 * time.Millisecond)
	}
	s := job.Status()
	t.Logf("%+v", s)
	if s.Phase != "done" {
		t.Fatal(s.Message)
	}
}

func TestStationOfRecorder(t *testing.T) {
	for in, want := range map[string]string{"SMMK10-S10": "S10", "SMMK15": "", "2MA08396-S16": "S16", "SMMK19_S21": "S21", "SMMK5-S05": "S5", "SMMK1_s01": "S1", "X-S010": "S10"} {
		if got := stationOfRecorder(in); got != want {
			t.Errorf("%s: %q statt %q", in, got, want)
		}
	}
}
