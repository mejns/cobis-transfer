package main

// WAV-Analyse und -Reparatur.
// Liest nur – die Quelldatei wird nie verändert.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
)

// WavFormat beschreibt das PCM-Format einer Datei.
type WavFormat struct {
	Channels      int
	SampleRate    int
	BitsPerSample int
	BlockAlign    int
}

// RawChunk ist ein unveränderter RIFF-Chunk (z. B. wamd/guan von Wildlife Acoustics).
type RawChunk struct {
	ID   string
	Data []byte
}

// WavInfo ist das Ergebnis der Analyse.
type WavInfo struct {
	Format     WavFormat
	FormatOK   bool  // fmt-Chunk gefunden und gültig
	DataOffset int64 // Beginn der Audiodaten
	DataBytes  int64 // nutzbare Audiodaten (ganze Frames)
	Before     []RawChunk
	After      []RawChunk
	Repairs    []string // was korrigiert wurde (leer = Datei war in Ordnung)
	Unusable   string   // Grund, falls unbrauchbar
	FileSize   int64
}

const maxHeaderScan = 4 << 20 // max. 4 MB nach Chunks vor den Audiodaten suchen

var errUnusable = errors.New("unbrauchbar")

// AnalyzeWav untersucht eine WAV-Datei und bestimmt, welcher Teil verwertbar ist.
func AnalyzeWav(path string) (*WavInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	info := &WavInfo{FileSize: st.Size()}
	if st.Size() == 0 {
		info.Unusable = tr("Datei ist leer (0 Byte)", "file is empty (0 bytes)")
		return info, nil
	}
	headLen := st.Size()
	if headLen > maxHeaderScan {
		headLen = maxHeaderScan
	}
	head := make([]byte, headLen)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, fmt.Errorf(tr("Lesefehler im Dateikopf: %w", "read error in file header: %w"), err)
	}

	if len(head) < 12 || string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		info.Repairs = append(info.Repairs, tr("RIFF/WAVE-Kennung fehlt oder ist beschädigt", "RIFF/WAVE marker missing or damaged"))
		return scanForChunks(info, head)
	}
	riffSize := int64(binary.LittleEndian.Uint32(head[4:8]))
	if riffSize+8 != st.Size() {
		info.Repairs = append(info.Repairs, tr("Größenangabe im Dateikopf korrigiert", "size entry in file header corrected"))
	}

	// Chunks der Reihe nach durchgehen.
	pos := int64(12)
	for {
		if pos+8 > int64(len(head)) {
			info.Repairs = append(info.Repairs, tr("Chunk-Struktur unvollständig", "chunk structure incomplete"))
			return scanForChunks(info, head)
		}
		id := string(head[pos : pos+4])
		size := int64(binary.LittleEndian.Uint32(head[pos+4 : pos+8]))
		if id == "data" {
			info.DataOffset = pos + 8
			finishData(info, size)
			break
		}
		if !validChunkID(id) {
			info.Repairs = append(info.Repairs, tr("ungültiger Chunk im Kopf", "invalid chunk in header"))
			return scanForChunks(info, head)
		}
		end := pos + 8 + size
		if end > int64(len(head)) {
			info.Repairs = append(info.Repairs, fmt.Sprintf(tr("Chunk %q überschreitet Dateiende", "chunk %q extends beyond end of file"), id))
			return scanForChunks(info, head)
		}
		body := head[pos+8 : end]
		if id == "fmt " {
			parseFmt(info, body)
		}
		info.Before = append(info.Before, RawChunk{ID: id, Data: append([]byte(nil), body...)})
		pos = end + size%2 // Padding-Byte
	}

	// Chunks nach den Audiodaten (nur wenn die data-Länge im Kopf plausibel war).
	if info.Unusable == "" {
		readTrailingChunks(f, info)
	}
	return info, nil
}

func validChunkID(id string) bool {
	for i := 0; i < 4; i++ {
		c := id[i]
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func parseFmt(info *WavInfo, b []byte) {
	if len(b) < 16 {
		return
	}
	tag := binary.LittleEndian.Uint16(b[0:2])
	fm := WavFormat{
		Channels:      int(binary.LittleEndian.Uint16(b[2:4])),
		SampleRate:    int(binary.LittleEndian.Uint32(b[4:8])),
		BlockAlign:    int(binary.LittleEndian.Uint16(b[12:14])),
		BitsPerSample: int(binary.LittleEndian.Uint16(b[14:16])),
	}
	if tag == 0xFFFE && len(b) >= 26 { // WAVE_FORMAT_EXTENSIBLE
		tag = binary.LittleEndian.Uint16(b[24:26])
	}
	if tag != 1 || fm.Channels < 1 || fm.Channels > 8 || fm.SampleRate < 1000 || fm.SampleRate > 655350 {
		return
	}
	switch fm.BitsPerSample {
	case 8, 16, 24, 32:
	default:
		return
	}
	if fm.BlockAlign != fm.Channels*fm.BitsPerSample/8 {
		fm.BlockAlign = fm.Channels * fm.BitsPerSample / 8
		info.Repairs = append(info.Repairs, tr("BlockAlign im Formatkopf korrigiert", "BlockAlign in format header corrected"))
	}
	info.Format = fm
	info.FormatOK = true
}

// finishData legt die nutzbare Länge der Audiodaten fest.
func finishData(info *WavInfo, declared int64) {
	avail := info.FileSize - info.DataOffset
	use := declared
	switch {
	case declared == 0 || declared == 0xFFFFFFFF:
		info.Repairs = append(info.Repairs, tr("Aufnahme war nicht sauber abgeschlossen (z. B. Karte entnommen oder Strom weg) – Audiodaten vollständig übernommen", "recording was not closed properly (e.g. card removed or power lost) – audio data fully kept"))
		use = avail
	case declared > avail:
		info.Repairs = append(info.Repairs, tr("Datei ist abgeschnitten – vorhandener Teil wird übernommen", "file is truncated – the existing part is kept"))
		use = avail
	}
	if info.FormatOK && info.Format.BlockAlign > 0 {
		rest := use % int64(info.Format.BlockAlign)
		if rest != 0 {
			use -= rest
			info.Repairs = append(info.Repairs, tr("unvollständiges letztes Sample entfernt", "incomplete last sample removed"))
		}
	}
	info.DataBytes = use
	if use <= 0 {
		info.Unusable = tr("enthält keine Audiodaten", "contains no audio data")
	}
}

// scanForChunks sucht "fmt " und "data" im Rohkopf, wenn die Struktur kaputt ist.
func scanForChunks(info *WavInfo, head []byte) (*WavInfo, error) {
	info.Before = nil
	if i := bytes.Index(head, []byte("fmt ")); i >= 0 && i+8 <= len(head) {
		sz := int(binary.LittleEndian.Uint32(head[i+4 : i+8]))
		if sz >= 16 && i+8+sz <= len(head) {
			parseFmt(info, head[i+8:i+8+sz])
		}
	}
	i := bytes.Index(head, []byte("data"))
	if i < 0 || i+8 > len(head) {
		info.Unusable = tr("kein Audiodaten-Bereich (data) gefunden", "no audio data section (data) found")
		return info, nil
	}
	info.DataOffset = int64(i + 8)
	finishData(info, int64(binary.LittleEndian.Uint32(head[i+4:i+8])))
	info.Before = rescueMetaChunks(head[:i])
	return info, nil
}

// rescueMetaChunks: Bei beschädigter Chunk-Struktur die Metadaten von Wildlife
// Acoustics (GUANO „guan“, „wamd“) trotzdem retten, wenn sie vollständig vor den
// Audiodaten liegen.
func rescueMetaChunks(head []byte) []RawChunk {
	type found struct {
		pos int
		c   RawChunk
	}
	var fs []found
	for _, id := range []string{"guan", "wamd"} {
		for off := 0; ; {
			k := bytes.Index(head[off:], []byte(id))
			if k < 0 {
				break
			}
			p := off + k
			off = p + 4
			if p+8 > len(head) {
				break
			}
			sz := int(binary.LittleEndian.Uint32(head[p+4 : p+8]))
			if sz <= 0 || sz > 1<<20 || p+8+sz > len(head) {
				continue
			}
			body := head[p+8 : p+8+sz]
			if id == "guan" && !bytes.HasPrefix(bytes.TrimLeft(body, "\x00"), []byte("GUANO|")) {
				continue
			}
			fs = append(fs, found{p, RawChunk{ID: id, Data: append([]byte(nil), body...)}})
			break // je Kennung nur der erste passende
		}
	}
	sort.Slice(fs, func(a, b int) bool { return fs[a].pos < fs[b].pos })
	var out []RawChunk
	for _, f := range fs {
		out = append(out, f.c)
	}
	return out
}

func readTrailingChunks(f *os.File, info *WavInfo) {
	pos := info.DataOffset + info.DataBytes
	if info.DataBytes%2 == 1 {
		pos++
	}
	for pos+8 <= info.FileSize {
		hdr := make([]byte, 8)
		if _, err := f.ReadAt(hdr, pos); err != nil {
			return
		}
		id := string(hdr[0:4])
		size := int64(binary.LittleEndian.Uint32(hdr[4:8]))
		if !validChunkID(id) || size > (1<<24)-64 || pos+8+size > info.FileSize { // passt sonst nicht in einen FLAC-Block (24 Bit Länge)
			return // Rest ist kein sauberer Chunk – ignorieren
		}
		body := make([]byte, size)
		if _, err := f.ReadAt(body, pos+8); err != nil {
			return
		}
		info.After = append(info.After, RawChunk{ID: id, Data: body})
		pos += 8 + size + size%2
	}
}
