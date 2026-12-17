package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/net/webdav"
)

// Ende-zu-Ende: Sender lädt in einen „Cloud“-Ordner hoch, Empfänger holt, sichert,
// löscht in der Cloud und legt die Quittung ab, die der Sender lesen kann.
func TestCloudRoundtrip(t *testing.T) {
	tmp := t.TempDir()
	cloud := filepath.Join(tmp, "cloud")
	os.MkdirAll(filepath.Join(cloud, "S10"), 0o755)
	u := "file://" + filepath.ToSlash(cloud)
	roundtrip(t, tmp, cloud, Access{URL: u, Base: "S10"}, Access{URL: u}, false)
}

func TestCloudRoundtripDav(t *testing.T) {
	tmp := t.TempDir()
	cloud := filepath.Join(tmp, "cloud")
	os.MkdirAll(filepath.Join(cloud, "S10"), 0o755)
	h := &webdav.Handler{FileSystem: webdav.Dir(cloud), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(h)
	defer srv.Close()
	roundtrip(t, tmp, cloud, Access{URL: srv.URL, Base: "S10"}, Access{URL: srv.URL}, false)
}

// FAT32 (ab 0.9.22): Dateien liegen beim Helfer in Tagesordnern, in der Cloud und bei Ralph
// aber unter dem gewohnten Pfad.
func TestCloudRoundtripFatLokal(t *testing.T) {
	tmp := t.TempDir()
	cloud := filepath.Join(tmp, "cloud")
	os.MkdirAll(filepath.Join(cloud, "S10"), 0o755)
	u := "file://" + filepath.ToSlash(cloud)
	roundtrip(t, tmp, cloud, Access{URL: u, Base: "S10"}, Access{URL: u}, true)
}

func roundtrip(t *testing.T, tmp, cloud string, sender, recvA Access, lokal bool) {
	appDir = filepath.Join(tmp, "app")
	os.MkdirAll(appDir, 0o755)
	initLoggerForTest()

	// Sitzung beim Helfer
	sess := filepath.Join(tmp, "hdd", "S10_Spiekeroog_2026-11-14_SMMK10-S10")
	os.MkdirAll(filepath.Join(sess, "audio"), 0o755)
	os.MkdirAll(filepath.Join(sess, "logs"), 0o755)
	os.WriteFile(filepath.Join(sess, "logs", "SMMK10-S10_Summary.txt"), []byte("x"), 0o644)
	st, _ := os.Create(filepath.Join(sess, "state.jsonl"))
	names := []string{"SMMK10-S10_20261113_001500.flac", "SMMK10-S10_20261114_001500.flac"}
	for i, n := range names {
		data := []byte("flacdata" + n)
		e := FileEntry{Rel: "Data/" + n, Status: "ok", Flac: n, Bytes: int64(len(data))}
		if lokal {
			e.Lokal = fatLocalRel(n, true)
		}
		os.MkdirAll(filepath.Dir(filepath.Join(sess, "audio", filepath.FromSlash(e.localRel()))), 0o755)
		os.WriteFile(filepath.Join(sess, "audio", filepath.FromSlash(e.localRel())), data, 0o644)
		h := sha256.Sum256(data)
		e.SHA256 = hex.EncodeToString(h[:])
		b, _ := json.Marshal(e)
		st.Write(append(b, '\n'))
		_ = i
	}
	st.Close()
	b, _ := json.Marshal(statusFile{statusMeta: statusMeta{Station: "S10", StationName: "Spiekeroog"}, Phase: "done", TotalFiles: 2, LastFile: "14.11.2026 00:15"})
	os.WriteFile(filepath.Join(sess, "status.json"), b, 0o644)

	saveConfig(Config{StationCode: "S10", TargetDir: filepath.Join(tmp, "hdd"), Cloud: sender})
	j := &Job{current: map[string]bool{}}
	if err := j.upload(context.Background(), sess, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cloud, "S10", filepath.Base(sess), "audio", names[0])); err != nil {
		t.Fatal("nicht hochgeladen:", err)
	}
	if lokal {
		if _, err := os.Stat(filepath.Join(cloud, "S10", filepath.Base(sess), "audio", "_2026-11-13")); !os.IsNotExist(err) {
			t.Fatal("Tagesordner darf nicht in die Cloud")
		}
	}
	if up := loadUploaded(sess); len(up) != 4 || !up[kennungFile] {
		t.Fatalf("Ledger: %v", up)
	}

	// Empfänger mit Hauptzugang
	d1 := filepath.Join(tmp, "p1", "CoBiS_Audio")
	os.MkdirAll(d1, 0o755)
	saveRecvConfig(RecvConfig{Disk1: d1, Cloud: recvA})
	steppingClock(t)
	r := &Receiver{sessions: map[string]*RecvSession{}}
	r.scanOnce()
	r.scanOnce() // gelöscht wird im Durchlauf nach dem Sichern
	if _, err := os.Stat(filepath.Join(d1, "2026", "2026_SPI", "10-12", names[1])); err != nil {
		t.Fatal("nicht im Archiv:", err)
	}
	if _, err := os.Stat(filepath.Join(cloud, "S10", filepath.Base(sess), "audio", names[0])); !os.IsNotExist(err) {
		t.Fatal("in der Cloud nicht gelöscht")
	}
	if _, err := os.Stat(filepath.Join(cloud, "S10", filepath.Base(sess), "quittung.json")); err != nil {
		t.Fatal("keine Quittung:", err)
	}
	s := r.sessions[filepath.Base(sess)]
	if s == nil || s.Secured != 2 || s.Uploaded != 2 {
		t.Fatalf("Sitzung: %+v", s)
	}
	fetchReceipt(filepath.Base(sess), nil)
	if readReceipt(cloudPrefix+filepath.Base(sess)) == nil {
		t.Fatal("Sender sieht Quittung nicht")
	}
}
