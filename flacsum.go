package main

// Prüfsummen mit Rücksicht auf die FLAC-Blockgrößen-Korrektur: Bis Sender 0.9.4 stand im
// STREAMINFO als kleinste Blockgröße die Größe des letzten, kürzeren Blocks (min ≠ max).
// Ralph hat solche Dateien nachträglich korrigiert (min = max); dabei ändern sich nur die
// Bytes 8–11 im Dateikopf, die Audiodaten nicht. Die Prüfsumme des Senders passt dann nicht
// mehr. sumMatches erkennt genau diese Korrektur – jede andere Abweichung fällt weiter auf.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
)

// sumMatches: Datei hat die erwartete Prüfsumme oder unterscheidet sich davon nur durch
// die Blockgrößen-Korrektur im FLAC-Kopf.
func sumMatches(p, want string) bool {
	_, sum, err := hashFile(p)
	if err != nil {
		return false
	}
	if sum == want {
		return true
	}
	return flacBlockFixMatches(p, want)
}

// flacBlockFixMatches: Prüfsumme der Datei so berechnen, als stünde im Kopf noch die
// ursprüngliche (falsche) kleinste Blockgröße.
func flacBlockFixMatches(p, want string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	hdr := make([]byte, 42)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return false
	}
	if string(hdr[:4]) != "fLaC" || hdr[4]&0x7f != 0 {
		return false
	}
	si := hdr[8:]
	mn, mx := binary.BigEndian.Uint16(si[0:2]), binary.BigEndian.Uint16(si[2:4])
	if mn != mx || mx == 0 {
		return false // nicht korrigiert
	}
	n := (uint64(si[13]&0x0f) << 32) | uint64(binary.BigEndian.Uint32(si[14:18]))
	if n == 0 {
		return false
	}
	// Mögliche Originale: min = Länge des letzten Blocks (max unverändert); bei Dateien mit
	// nur einem Block min = max = n.
	var cands [][2]uint16
	if r := n % uint64(mx); r != 0 && n > uint64(mx) {
		cands = append(cands, [2]uint16{uint16(r), mx})
	}
	if n < uint64(mx) {
		cands = append(cands, [2]uint16{uint16(n), uint16(n)})
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return false
	}
	for _, c := range cands {
		h := sha256.New()
		h.Write(hdr[:8])
		var b [4]byte
		binary.BigEndian.PutUint16(b[0:], c[0])
		binary.BigEndian.PutUint16(b[2:], c[1])
		h.Write(b[:])
		h.Write(hdr[12:])
		h.Write(rest)
		if hex.EncodeToString(h.Sum(nil)) == want {
			return true
		}
	}
	return false
}
