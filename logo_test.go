package main

import (
	"bytes"
	"image/png"
	"net/http/httptest"
	"testing"
)

func TestServeLogo(t *testing.T) {
	for _, c := range []struct {
		p  string
		n  int
		ok bool
	}{{"/logo-56.png", 56, true}, {"/logo-168.png", 168, true}, {"/favicon.png", 64, true}, {"/logo.png", 256, true}, {"/logo-5.png", 0, false}, {"/logo-abc.png", 0, false}, {"/logo-300.png", 0, false}} {
		w := httptest.NewRecorder()
		serveLogo(w, httptest.NewRequest("GET", c.p, nil))
		if !c.ok {
			if w.Code != 404 {
				t.Fatal(c.p, w.Code)
			}
			continue
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if err != nil || cfg.Width != c.n {
			t.Fatal(c.p, cfg.Width, err)
		}
	}
}
