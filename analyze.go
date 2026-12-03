package main

// Schnelle Prädiktor-Wahl für den FLAC-Encoder (ersetzt die langsame Brute-Force-Analyse
// der Bibliothek): fester Prädiktor Ordnung 0–4 + partitionierte Rice-Kodierung,
// angelehnt an libFLAC. Verlustfrei – es ändert sich nur die Kompression/Geschwindigkeit.

import (
	"math/bits"

	"github.com/mewkiz/flac/frame"
)

const maxPartOrder = 6

func analyzeSubframeFast(sf *frame.Subframe, bps int) {
	s := sf.Samples
	n := len(s)
	if n < 5 {
		return // verbatim
	}
	allEq := true
	for i := 1; i < n; i++ {
		if s[i] != s[0] {
			allEq = false
			break
		}
	}
	if allEq {
		sf.Pred = frame.PredConstant
		return
	}

	// Ordnung mit kleinster Summe absoluter Residuen wählen.
	var sum [5]uint64
	for i := 4; i < n; i++ {
		a := int64(s[i])
		b := a - int64(s[i-1])
		c := b - (int64(s[i-1]) - int64(s[i-2]))
		d := c - ((int64(s[i-1]) - int64(s[i-2])) - (int64(s[i-2]) - int64(s[i-3])))
		e := d - (((int64(s[i-1]) - int64(s[i-2])) - (int64(s[i-2]) - int64(s[i-3]))) -
			((int64(s[i-2]) - int64(s[i-3])) - (int64(s[i-3]) - int64(s[i-4]))))
		sum[0] += abs64(a)
		sum[1] += abs64(b)
		sum[2] += abs64(c)
		sum[3] += abs64(d)
		sum[4] += abs64(e)
	}
	order := 0
	for o := 1; o < 5; o++ {
		if sum[o] < sum[order] {
			order = o
		}
	}

	res := make([]uint32, n-order) // zigzag-gefaltete Residuen
	for i := order; i < n; i++ {
		var r int64
		switch order {
		case 0:
			r = int64(s[i])
		case 1:
			r = int64(s[i]) - int64(s[i-1])
		case 2:
			r = int64(s[i]) - 2*int64(s[i-1]) + int64(s[i-2])
		case 3:
			r = int64(s[i]) - 3*int64(s[i-1]) + 3*int64(s[i-2]) - int64(s[i-3])
		case 4:
			r = int64(s[i]) - 4*int64(s[i-1]) + 6*int64(s[i-2]) - 4*int64(s[i-3]) + int64(s[i-4])
		}
		if r > 1<<30 || r < -(1<<30) {
			return // extrem – lieber verbatim
		}
		res[i-order] = uint32((r << 1) ^ (r >> 63))
	}

	maxK := uint(14)
	method := frame.ResidualCodingMethodRice1
	if bps > 16 {
		maxK = 30
		method = frame.ResidualCodingMethodRice2
	}
	paramBits := 4
	if method == frame.ResidualCodingMethodRice2 {
		paramBits = 5
	}

	bestBits := uint64(1<<63 - 1)
	var bestParts []frame.RicePartition
	bestP := 0
	for p := 0; p <= maxPartOrder; p++ {
		parts := 1 << p
		if n%parts != 0 || n/parts <= order {
			break
		}
		per := n / parts
		total := uint64(0)
		ps := make([]frame.RicePartition, parts)
		start := 0
		for k := 0; k < parts; k++ {
			cnt := per
			if k == 0 {
				cnt -= order
			}
			var sumv uint64
			for _, v := range res[start : start+cnt] {
				sumv += uint64(v)
			}
			kk, b := bestRice(sumv, uint64(cnt), maxK)
			ps[k].Param = kk
			total += b + uint64(paramBits)
			start += cnt
		}
		if total < bestBits {
			bestBits, bestParts, bestP = total, ps, p
		}
	}
	fixedBits := bestBits + uint64(order*bps) + 6
	if fixedBits >= uint64(n*bps) {
		return // verbatim ist nicht schlechter
	}
	sf.Pred = frame.PredFixed
	sf.Order = order
	sf.ResidualCodingMethod = method
	sf.RiceSubframe = &frame.RiceSubframe{PartOrder: bestP, Partitions: bestParts}
}

// bestRice schätzt den optimalen Rice-Parameter aus der Summe der Werte.
func bestRice(sum, cnt uint64, maxK uint) (uint, uint64) {
	if cnt == 0 {
		return 0, 0
	}
	mean := sum / cnt
	k := uint(0)
	if mean > 0 {
		k = uint(bits.Len64(mean)) - 1
	}
	best, bestB := uint(0), uint64(1<<63-1)
	for _, c := range []uint{k - 1, k, k + 1} {
		if c > maxK { // auch Unterlauf (k=0 → c sehr groß)
			continue
		}
		b := cnt*(uint64(c)+1) + (sum >> c)
		if b < bestB {
			best, bestB = c, b
		}
	}
	return best, bestB
}

func abs64(v int64) uint64 {
	if v < 0 {
		return uint64(-v)
	}
	return uint64(v)
}
