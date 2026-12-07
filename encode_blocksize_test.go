package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mewkiz/flac"
)

// Die FLAC muss im STREAMINFO min = max = 4096 tragen (feste Blockgröße),
// sonst springen libFLAC-basierte Leser (u. a. die PAM Workbench) falsch.
func TestEncodeFixedBlockSizeHeader(t *testing.T) {
	type tc struct{ n, ch, bits int }
	cases := []tc{
		{48000*3 + 1234, 1, 16}, {4096 * 5, 1, 16}, {4096, 1, 16}, {4097, 1, 16},
		{1000, 1, 16}, {10, 1, 16}, {48000 + 77, 2, 16}, {48000 + 77, 1, 24}, {9000, 2, 24},
	}
	sample := func(i, c, bits int) int32 {
		v := int32((i*7+c*13)%600 - 300)
		if bits == 24 {
			v *= 9000
		}
		return v
	}
	for _, k := range cases {
		t.Run(fmt.Sprintf("n%d_ch%d_%dbit", k.n, k.ch, k.bits), func(t *testing.T) {
			dir := t.TempDir()
			wav := filepath.Join(dir, "SMMK99-S99_20260101_000000.wav")
			bps := k.bits / 8
			align := bps * k.ch
			data := make([]byte, k.n*align)
			for i := 0; i < k.n; i++ {
				for c := 0; c < k.ch; c++ {
					v := uint32(sample(i, c, k.bits))
					off := i*align + c*bps
					for j := 0; j < bps; j++ {
						data[off+j] = byte(v >> (8 * j))
					}
				}
			}
			h := make([]byte, 44)
			copy(h, "RIFF")
			binary.LittleEndian.PutUint32(h[4:], uint32(36+len(data)))
			copy(h[8:], "WAVEfmt ")
			binary.LittleEndian.PutUint32(h[16:], 16)
			binary.LittleEndian.PutUint16(h[20:], 1)
			binary.LittleEndian.PutUint16(h[22:], uint16(k.ch))
			binary.LittleEndian.PutUint32(h[24:], 48000)
			binary.LittleEndian.PutUint32(h[28:], uint32(48000*align))
			binary.LittleEndian.PutUint16(h[32:], uint16(align))
			binary.LittleEndian.PutUint16(h[34:], uint16(k.bits))
			copy(h[36:], "data")
			binary.LittleEndian.PutUint32(h[40:], uint32(len(data)))
			if err := os.WriteFile(wav, append(h, data...), 0o644); err != nil {
				t.Fatal(err)
			}
			wi, err := AnalyzeWav(wav)
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, "out.flac")
			if _, err := EncodeFlac(wav, wi, dst, filepath.Base(wav), nil); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			mn, mx := binary.BigEndian.Uint16(b[8:10]), binary.BigEndian.Uint16(b[10:12])
			if mn != blockSize || mx != blockSize {
				t.Fatalf("Blockgröße min %d / max %d, erwartet %d/%d", mn, mx, blockSize, blockSize)
			}
			st, err := flac.ParseFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if st.Info.NSamples != uint64(k.n) {
				t.Fatalf("NSamples %d != %d", st.Info.NSamples, k.n)
			}
			got := 0
			for {
				fr, err := st.ParseNext()
				if err != nil {
					break
				}
				for c := 0; c < k.ch; c++ {
					for i, s := range fr.Subframes[c].Samples {
						if want := sample(got+i, c, k.bits); s != want {
							t.Fatalf("Kanal %d Sample %d: %d != %d", c, got+i, s, want)
						}
					}
				}
				got += int(fr.BlockSize)
			}
			if got != k.n {
				t.Fatalf("%d Samples dekodiert, erwartet %d", got, k.n)
			}
		})
	}
}
