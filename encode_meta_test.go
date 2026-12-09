package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/meta"
)

func riffChunk(id string, data []byte) []byte {
	b := make([]byte, 8, 8+len(data)+1)
	copy(b, id)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(data)))
	b = append(b, data...)
	if len(data)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

// WAV wie vom Song Meter: fmt, guan, wamd, data, danach ein weiterer Chunk.
func testWavWithMeta(n int) (wav, pcm []byte) {
	f := make([]byte, 16)
	binary.LittleEndian.PutUint16(f[0:], 1)
	binary.LittleEndian.PutUint16(f[2:], 1)
	binary.LittleEndian.PutUint32(f[4:], 48000)
	binary.LittleEndian.PutUint32(f[8:], 96000)
	binary.LittleEndian.PutUint16(f[12:], 2)
	binary.LittleEndian.PutUint16(f[14:], 16)
	guano := []byte("GUANO|Version: 1.0\nTimestamp: 2026-10-17T21:15:00+01:00\nLoc Position: 53.717172 7.228862\nTemperature Int: 9.25\nMake: Wildlife Acoustics, Inc.\nModel: Song Meter Mini\nWA|Song Meter|Prefix: SMMK26-S11\n")
	wamd := []byte{1, 0, 2, 0, 0, 0, 1, 0, 2, 0, 5, 0, 0, 0, 'S', 'M', 'M', 'K', '1'}
	pcm = make([]byte, n*2)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(i%500-250)))
	}
	body := []byte("WAVE")
	body = append(body, riffChunk("fmt ", f)...)
	body = append(body, riffChunk("guan", guano)...)
	body = append(body, riffChunk("wamd", wamd)...)
	body = append(body, riffChunk("data", pcm)...)
	body = append(body, riffChunk("LIST", []byte("INFOxyz"))...)
	wav = append([]byte("RIFF\x00\x00\x00\x00"), body...)
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(body)))
	return wav, pcm
}

func encodeAndRead(t *testing.T, wav []byte) (tags [][2]string, riff []byte) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "SMMK26-S11_20261017_211500.wav")
	os.WriteFile(src, wav, 0o644)
	wi, err := AnalyzeWav(src)
	if err != nil || wi.Unusable != "" {
		t.Fatalf("Analyse: %v %s", err, wi.Unusable)
	}
	dst := filepath.Join(dir, "out.flac")
	if _, err := EncodeFlac(src, wi, dst, filepath.Base(src), nil); err != nil {
		t.Fatal(err)
	}
	st, err := flac.ParseFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, b := range st.Blocks {
		switch body := b.Body.(type) {
		case *meta.VorbisComment:
			tags = body.Tags
		case *meta.Application:
			if body.ID == 0x72696666 {
				riff = append(riff, body.Data...)
			}
		}
	}
	return
}

func tagValue(tags [][2]string, k string) string {
	for _, t := range tags {
		if t[0] == k {
			return t[1]
		}
	}
	return ""
}

func TestEncodeKeepsGuanoAndWamd(t *testing.T) {
	wav, pcm := testWavWithMeta(10000)
	tags, riff := encodeAndRead(t, wav)
	// Original-WAV muss sich wie mit „flac -d --keep-foreign-metadata“ bytegleich ergeben:
	// alle riff-Blöcke ohne die Audiodaten, die zwischen „data“-Kopf und Folgechunks gehören.
	i := bytes.Index(riff, []byte("data"))
	rebuilt := append(append(append([]byte{}, riff[:i+8]...), pcm...), riff[i+8:]...)
	if !bytes.Equal(rebuilt, wav) {
		t.Fatalf("WAV nicht wiederherstellbar (%d/%d Bytes)", len(rebuilt), len(wav))
	}
	for k, want := range map[string]string{
		"GUANO|Version":              "1.0",
		"GUANO|Timestamp":            "2026-10-17T21:15:00+01:00",
		"GUANO|Loc Position":         "53.717172 7.228862",
		"GUANO|WA|Song Meter|Prefix": "SMMK26-S11",
		"COBIS_ORIGINAL":             "SMMK26-S11_20261017_211500.wav",
	} {
		if got := tagValue(tags, k); got != want {
			t.Errorf("%s: %q statt %q", k, got, want)
		}
	}
	if !bytes.HasPrefix([]byte(tagValue(tags, "GUANO")), []byte("GUANO|Version: 1.0\nTimestamp")) {
		t.Errorf("GUANO-Volltext fehlt")
	}
}

func TestEncodeRescuesMetaFromDamagedHeader(t *testing.T) {
	wav, _ := testWavWithMeta(10000)
	copy(wav[0:4], "XXXX") // RIFF-Kennung kaputt → Notfall-Suche
	tags, riff := encodeAndRead(t, wav)
	if !bytes.Contains(riff, []byte("guanO")) && !bytes.Contains(riff, []byte("guan")) {
		t.Fatal("guan nicht gerettet")
	}
	if !bytes.Contains(riff, []byte("wamd")) {
		t.Fatal("wamd nicht gerettet")
	}
	if tagValue(tags, "GUANO|Timestamp") == "" {
		t.Fatal("GUANO-Tags fehlen")
	}
}
