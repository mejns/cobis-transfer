package main

// Mehrstufiges Programmsymbol: Windows zeigt Verknüpfungen je nach Ansicht in
// 16–256 Pixel an. Enthält die ICO nur das 256er-Bild, skaliert Explorer es selbst
// herunter, oft unscharf. Wir legen deshalb fertige, sauber verkleinerte Stufen ab.

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// icoName: Dateiname des Symbols im Installationsordner. Ein neuer Name sorgt dafür,
// dass Explorer kein altes Symbol aus seinem Zwischenspeicher zeigt.
const icoName = "CoBiS_logo.ico"

var icoSizes = []int{16, 20, 24, 32, 40, 48, 64, 96, 128, 256}

// icoFromPNG baut aus dem 256er-Logo eine ICO mit allen gängigen Größen (PNG-Einträge, Vista+).
func icoFromPNG(src []byte) []byte {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return icoSingle(src)
	}
	var imgs [][]byte
	var sizes []int
	for _, s := range icoSizes {
		var b []byte
		if img.Bounds().Dx() == s && img.Bounds().Dy() == s {
			b = src
		} else {
			var buf bytes.Buffer
			if err := png.Encode(&buf, resizeArea(img, s)); err != nil {
				continue
			}
			b = buf.Bytes()
		}
		imgs = append(imgs, b)
		sizes = append(sizes, s)
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(imgs))})
	off := 6 + 16*len(imgs)
	for i, b := range imgs {
		d := byte(sizes[i])
		if sizes[i] >= 256 {
			d = 0
		}
		out.Write([]byte{d, d, 0, 0})
		binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&out, binary.LittleEndian, [2]uint32{uint32(len(b)), uint32(off)})
		off += len(b)
	}
	for _, b := range imgs {
		out.Write(b)
	}
	return out.Bytes()
}

// icoSingle: Notlösung, falls das PNG nicht lesbar ist.
func icoSingle(src []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, [3]uint16{0, 1, 1})
	b.Write([]byte{0, 0, 0, 0})
	binary.Write(&b, binary.LittleEndian, [2]uint16{1, 32})
	binary.Write(&b, binary.LittleEndian, [2]uint32{uint32(len(src)), 22})
	b.Write(src)
	return b.Bytes()
}

// resizeArea verkleinert per Flächenmittel mit vormultipliziertem Alpha (keine
// dunklen Ränder an transparenten Kanten).
func resizeArea(src image.Image, n int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, n, n))
	fx, fy := float64(sw)/float64(n), float64(sh)/float64(n)
	for y := 0; y < n; y++ {
		y0, y1 := float64(y)*fy, float64(y+1)*fy
		for x := 0; x < n; x++ {
			x0, x1 := float64(x)*fx, float64(x+1)*fx
			var r, g, b, a, wsum float64
			for sy := int(y0); sy < sh && float64(sy) < y1; sy++ {
				wy := minf(float64(sy+1), y1) - maxf(float64(sy), y0)
				for sx := int(x0); sx < sw && float64(sx) < x1; sx++ {
					wx := minf(float64(sx+1), x1) - maxf(float64(sx), x0)
					w := wx * wy
					c := color.NRGBA64Model.Convert(src.At(sb.Min.X+sx, sb.Min.Y+sy)).(color.NRGBA64)
					al := float64(c.A) / 65535
					r += float64(c.R) / 65535 * al * w
					g += float64(c.G) / 65535 * al * w
					b += float64(c.B) / 65535 * al * w
					a += al * w
					wsum += w
				}
			}
			if wsum == 0 || a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r/a*255 + 0.5), G: uint8(g/a*255 + 0.5), B: uint8(b/a*255 + 0.5),
				A: uint8(a/wsum*255 + 0.5),
			})
		}
	}
	return dst
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// Logo in passender Pixelgröße für die Oberfläche (/logo-<n>.png, n = 16–256),
// einmal berechnet und zwischengespeichert. So muss der Browser nicht selbst
// von 256 Pixeln herunterrechnen (unscharf, v. a. bei 125/150 % Skalierung).
var (
	logoMu    sync.Mutex
	logoCache = map[int][]byte{}
)

func logoSized(n int) ([]byte, error) {
	logoMu.Lock()
	defer logoMu.Unlock()
	if b, ok := logoCache[n]; ok {
		return b, nil
	}
	src, err := uiFS.ReadFile("ui/logo.png")
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	if img.Bounds().Dx() == n {
		logoCache[n] = src
		return src, nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, resizeArea(img, n)); err != nil {
		return nil, err
	}
	logoCache[n] = buf.Bytes()
	return logoCache[n], nil
}

// serveLogo liefert /logo.png, /favicon.png (64 px, aus dem Logo) und /logo-<n>.png.
func serveLogo(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	n := 256
	switch {
	case name == "favicon.png":
		n = 64
	case strings.HasPrefix(name, "logo-") && strings.HasSuffix(name, ".png"):
		v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "logo-"), ".png"))
		if err != nil || v < 16 || v > 256 {
			http.NotFound(w, r)
			return
		}
		n = v
	}
	b, err := logoSized(n)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=86400")
	w.Write(b)
}
