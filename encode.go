package main

// WAV → FLAC (verlustfrei). Reine Go-Implementierung, keine externen Programme.

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/frame"
	"github.com/mewkiz/flac/meta"
)

const blockSize = 4096

// bufSeeker puffert Schreibzugriffe und erlaubt trotzdem Seek (für den StreamInfo-Nachtrag).
type bufSeeker struct {
	f *os.File
	w *bufio.Writer
}

func (b *bufSeeker) Write(p []byte) (int, error) { return b.w.Write(p) }
func (b *bufSeeker) Seek(off int64, whence int) (int64, error) {
	if err := b.w.Flush(); err != nil {
		return 0, err
	}
	return b.f.Seek(off, whence)
}
func (b *bufSeeker) Close() error {
	if err := b.w.Flush(); err != nil {
		b.f.Close()
		return err
	}
	if err := b.f.Sync(); err != nil {
		b.f.Close()
		return err
	}
	return b.f.Close()
}

// EncodeResult beschreibt die erzeugte FLAC-Datei.
type EncodeResult struct {
	Bytes   int64
	SHA256  string
	Samples uint64
}

// progressFn meldet gelesene Bytes der Quelldatei.
type progressFn func(n int64)

// EncodeFlac schreibt die nutzbaren Audiodaten von src als FLAC nach dst.
func EncodeFlac(src string, wi *WavInfo, dst string, origName string, onRead progressFn) (*EncodeResult, error) {
	fm := wi.Format
	if fm.BitsPerSample == 32 {
		return nil, fmt.Errorf("%s", tr("32-Bit-Aufnahmen werden noch nicht unterstützt", "32-bit recordings are not supported yet"))
	}
	if fm.Channels > 2 {
		return nil, fmt.Errorf("%s", tr("mehr als 2 Kanäle werden noch nicht unterstützt", "more than 2 channels are not supported yet"))
	}
	in, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	if _, err := in.Seek(wi.DataOffset, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(io.LimitReader(in, wi.DataBytes), 1<<20)

	out, err := os.Create(dst)
	if err != nil {
		return nil, err
	}
	bs := &bufSeeker{f: out, w: bufio.NewWriterSize(out, 1<<20)}

	nFrames := uint64(wi.DataBytes) / uint64(fm.BlockAlign)
	info := &meta.StreamInfo{
		BlockSizeMin:  blockSize,
		BlockSizeMax:  blockSize,
		SampleRate:    uint32(fm.SampleRate),
		NChannels:     uint8(fm.Channels),
		BitsPerSample: uint8(fm.BitsPerSample),
		NSamples:      nFrames,
	}
	enc, err := flac.NewEncoder(bs, info, metadataBlocks(wi, origName)...)
	if err != nil {
		bs.Close()
		return nil, err
	}
	enc.EnablePredictionAnalysis(false) // eigene, schnellere Analyse (analyze.go)

	bytesPerSample := fm.BitsPerSample / 8
	buf := make([]byte, blockSize*fm.BlockAlign)
	chans := frame.ChannelsMono
	if fm.Channels == 2 {
		chans = frame.ChannelsLR
	}
	for {
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			if onRead != nil {
				onRead(int64(n))
			}
			m := n / fm.BlockAlign
			if m > 0 {
				subs := make([]*frame.Subframe, fm.Channels)
				for c := 0; c < fm.Channels; c++ {
					s := make([]int32, m)
					for i := 0; i < m; i++ {
						off := i*fm.BlockAlign + c*bytesPerSample
						s[i] = decodeSample(buf[off:off+bytesPerSample], fm.BitsPerSample)
					}
					subs[c] = &frame.Subframe{
						SubHeader: frame.SubHeader{Pred: frame.PredVerbatim},
						Samples:   s,
						NSamples:  m,
					}
					analyzeSubframeFast(subs[c], fm.BitsPerSample)
				}
				fr := &frame.Frame{
					Header: frame.Header{
						HasFixedBlockSize: true,
						BlockSize:         uint16(m),
						SampleRate:        uint32(fm.SampleRate),
						Channels:          chans,
						BitsPerSample:     uint8(fm.BitsPerSample),
					},
					Subframes: subs,
				}
				if err := enc.WriteFrame(fr); err != nil {
					enc.Close()
					return nil, fmt.Errorf(tr("FLAC-Kodierung: %w", "FLAC encoding: %w"), err)
				}
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			enc.Close()
			return nil, fmt.Errorf(tr("Lesefehler: %w", "read error: %w"), rerr)
		}
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	if err := fixStreamInfoMinBlock(dst); err != nil {
		return nil, err
	}
	size, sum, err := hashFile(dst)
	if err != nil {
		return nil, err
	}
	return &EncodeResult{Bytes: size, SHA256: sum, Samples: nFrames}, nil
}

func decodeSample(b []byte, bits int) int32 {
	switch bits {
	case 8:
		return int32(b[0]) - 128
	case 16:
		return int32(int16(binary.LittleEndian.Uint16(b)))
	case 24:
		v := int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16
		if v&0x800000 != 0 {
			v |= ^0xFFFFFF
		}
		return v
	}
	return 0
}

// fixStreamInfoMinBlock: Der mewkiz-Encoder trägt beim Schließen die Größe des
// (kürzeren) letzten Blocks als kleinste Blockgröße ins STREAMINFO ein. Dann
// halten manche Leser (u. a. die PAM Workbench) die Datei für eine FLAC mit
// variabler Blockgröße und können nicht gezielt hineinspringen. libFLAC schreibt
// bei fester Blockgröße immer min = max = konfigurierte Blockgröße, auch bei
// kurzen Dateien (RFC 9639: min/max ohne den letzten Block). Bytes 8–11.
func fixStreamInfoMinBlock(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	var b [4]byte
	binary.BigEndian.PutUint16(b[0:], blockSize)
	binary.BigEndian.PutUint16(b[2:], blockSize)
	if _, err := f.WriteAt(b[:], 8); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// metadataBlocks: Tags + Original-RIFF-Chunks im Format von „flac --keep-foreign-metadata“.
// Damit bleiben die Song-Meter-Metadaten (z. B. wamd/guan) erhalten und das WAV ist
// mit dem offiziellen flac-Werkzeug wiederherstellbar.
func metadataBlocks(wi *WavInfo, origName string) []*meta.Block {
	tags := [][2]string{
		{"COBIS_ORIGINAL", origName},
		{"ENCODER", "CoBiS-Sender " + appVersion},
	}
	if len(wi.Repairs) > 0 {
		for _, r := range wi.Repairs {
			tags = append(tags, [2]string{"COBIS_REPARIERT", r})
		}
	}
	// GUANO zusätzlich als normale FLAC-Tags, damit Programme die Angaben (Zeit, Ort,
	// Temperatur …) direkt aus der FLAC lesen können. Original-Chunk bleibt unten erhalten.
	for _, c := range append(append([]RawChunk{}, wi.Before...), wi.After...) {
		if c.ID == "guan" {
			tags = append(tags, guanoTags(c.Data)...)
			break
		}
	}
	blocks := []*meta.Block{{
		Header: meta.Header{Type: meta.TypeVorbisComment, Length: 1},
		Body:   &meta.VorbisComment{Vendor: "CoBiS-Sender", Tags: tags},
	}}

	chunkBytes := func(id string, data []byte) []byte {
		b := make([]byte, 8, 8+len(data)+1)
		copy(b, id)
		binary.LittleEndian.PutUint32(b[4:], uint32(len(data)))
		b = append(b, data...)
		if len(data)%2 == 1 {
			b = append(b, 0)
		}
		return b
	}
	var before [][]byte
	hasFmt := false
	for _, c := range wi.Before {
		if c.ID == "fmt " {
			hasFmt = true
		}
		before = append(before, chunkBytes(c.ID, c.Data))
	}
	if !hasFmt {
		fm := wi.Format
		f := make([]byte, 16)
		binary.LittleEndian.PutUint16(f[0:], 1)
		binary.LittleEndian.PutUint16(f[2:], uint16(fm.Channels))
		binary.LittleEndian.PutUint32(f[4:], uint32(fm.SampleRate))
		binary.LittleEndian.PutUint32(f[8:], uint32(fm.SampleRate*fm.BlockAlign))
		binary.LittleEndian.PutUint16(f[12:], uint16(fm.BlockAlign))
		binary.LittleEndian.PutUint16(f[14:], uint16(fm.BitsPerSample))
		before = append([][]byte{chunkBytes("fmt ", f)}, before...)
	}
	var after [][]byte
	for _, c := range wi.After {
		after = append(after, chunkBytes(c.ID, c.Data))
	}
	dataLen := wi.DataBytes
	total := int64(4) // "WAVE"
	for _, b := range before {
		total += int64(len(b))
	}
	total += 8 + dataLen + dataLen%2
	for _, b := range after {
		total += int64(len(b))
	}
	riff := make([]byte, 12)
	copy(riff, "RIFF")
	binary.LittleEndian.PutUint32(riff[4:], uint32(total))
	copy(riff[8:], "WAVE")
	dataHdr := make([]byte, 8)
	copy(dataHdr, "data")
	binary.LittleEndian.PutUint32(dataHdr[4:], uint32(dataLen))

	const riffID = 0x72696666 // "riff"
	app := func(b []byte) *meta.Block {
		return &meta.Block{Header: meta.Header{Type: meta.TypeApplication, Length: 1}, Body: &meta.Application{ID: riffID, Data: b}}
	}
	blocks = append(blocks, app(riff))
	for _, b := range before {
		blocks = append(blocks, app(b))
	}
	blocks = append(blocks, app(dataHdr))
	for _, b := range after {
		blocks = append(blocks, app(b))
	}
	return blocks
}

func hashFile(p string) (int64, string, error) {
	f, err := os.Open(p)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// guanoTags: GUANO-Text („GUANO|Version: 1.0\nKey: Value\n…“) als Vorbis-Kommentare.
// Ganzer Text unter „GUANO“, jedes Feld zusätzlich als „GUANO|<Key>“.
func guanoTags(data []byte) [][2]string {
	txt := strings.TrimRight(strings.TrimLeft(string(data), "\x00"), "\x00 \r\n")
	if !strings.HasPrefix(txt, "GUANO|") || !utf8.ValidString(txt) {
		return nil
	}
	tags := [][2]string{{"GUANO", txt}}
	for _, line := range strings.Split(strings.ReplaceAll(txt, "\r\n", "\n"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			continue
		}
		name := "GUANO|" + strings.Map(func(r rune) rune {
			if r < 0x20 || r > 0x7D || r == '=' { // Vorbis: nur ASCII 0x20–0x7D ohne „=“
				return '_'
			}
			return r
		}, k)
		if strings.HasPrefix(k, "GUANO|") {
			name = strings.Map(func(r rune) rune {
				if r < 0x20 || r > 0x7D || r == '=' {
					return '_'
				}
				return r
			}, k) // „GUANO|Version“ nicht doppelt präfixen
		}
		tags = append(tags, [2]string{name, v})
	}
	return tags
}
