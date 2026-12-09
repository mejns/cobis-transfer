package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestSumMatchesBlockFix(t *testing.T) {
	for _, n := range []int{10000, 1000} {
		wav, _ := testWavWithMeta(n)
		dir := t.TempDir()
		src := filepath.Join(dir, "x.wav")
		os.WriteFile(src, wav, 0o644)
		wi, _ := AnalyzeWav(src)
		dst := filepath.Join(dir, "x.flac")
		if _, err := EncodeFlac(src, wi, dst, "x.wav", nil); err != nil {
			t.Fatal(err)
		}
		fixed, _ := os.ReadFile(dst) // so sieht die korrigierte Datei aus (min = max = 4096)
		old := append([]byte(nil), fixed...)
		if n > 4096 {
			binary.BigEndian.PutUint16(old[8:], uint16(n%4096)) // alter Sender: min = letzter Block
		} else {
			binary.BigEndian.PutUint16(old[8:], uint16(n)) // ein Block: min = max = n
			binary.BigEndian.PutUint16(old[10:], uint16(n))
		}
		s := sha256.Sum256(old)
		oldSHA := hex.EncodeToString(s[:])
		if !sumMatches(dst, oldSHA) {
			t.Fatalf("n=%d: korrigierte Datei nicht erkannt", n)
		}
		// unveränderte alte Datei passt natürlich auch
		op := filepath.Join(dir, "old.flac")
		os.WriteFile(op, old, 0o644)
		if !sumMatches(op, oldSHA) {
			t.Fatalf("n=%d: Originaldatei nicht erkannt", n)
		}
		// jede andere Veränderung fällt auf
		bad := append([]byte(nil), fixed...)
		bad[len(bad)-1] ^= 1
		bp := filepath.Join(dir, "bad.flac")
		os.WriteFile(bp, bad, 0o644)
		if sumMatches(bp, oldSHA) {
			t.Fatalf("n=%d: veränderte Audiodaten nicht erkannt", n)
		}
		other := append([]byte(nil), fixed...)
		other[20] ^= 1 // anderes Byte im Kopf
		ob := filepath.Join(dir, "other.flac")
		os.WriteFile(ob, other, 0o644)
		if sumMatches(ob, oldSHA) {
			t.Fatalf("n=%d: andere Kopfänderung nicht erkannt", n)
		}
	}
}
