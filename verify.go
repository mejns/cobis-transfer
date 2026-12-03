package main

// Prüft eine vorhandene FLAC-Datei vollständig: alle Frames dekodieren (CRC) und die
// MD5-Prüfsumme der Audiodaten mit dem Wert im Dateikopf vergleichen.

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"fmt"
	"io"
	"os"

	"github.com/mewkiz/flac"
)

type countReader struct {
	r  io.Reader
	fn func(int64)
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.fn != nil {
		c.fn(int64(n))
	}
	return n, err
}

func VerifyFlac(path string, onRead progressFn) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := flac.New(bufio.NewReaderSize(&countReader{r: f, fn: onRead}, 1<<20))
	if err != nil {
		return fmt.Errorf(tr("Dateikopf ungültig: %v", "invalid file header: %v"), err)
	}
	h := md5.New()
	var n uint64
	for {
		fr, err := st.ParseNext()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf(tr("Audiodaten fehlerhaft nach %d Samples: %v", "audio data faulty after %d samples: %v"), n, err)
		}
		fr.Hash(h)
		n += uint64(fr.BlockSize)
	}
	if st.Info.NSamples != 0 && n != st.Info.NSamples {
		return fmt.Errorf(tr("unvollständig: %d von %d Samples", "incomplete: %d of %d samples"), n, st.Info.NSamples)
	}
	var zero [16]byte
	if st.Info.MD5sum != zero && !bytes.Equal(h.Sum(nil), st.Info.MD5sum[:]) {
		return fmt.Errorf("%s", tr("MD5-Prüfsumme stimmt nicht", "MD5 checksum does not match"))
	}
	return nil
}
