package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/net/webdav"
)

func TestDav(t *testing.T) {
	initLoggerForTest()
	dir := t.TempDir()
	h := &webdav.Handler{FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "u1" || p != "geheim" {
			w.WriteHeader(401)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	a := Access{URL: srv.URL, User: "u1", Pass: "geheim"}
	if err := testRemote(a); err != nil {
		t.Fatal(err)
	}
	bad := a
	bad.Pass = "x"
	if err := testRemote(bad); err == nil {
		t.Fatal("falsches Passwort nicht erkannt")
	}
	code := a.Code()
	if b, err := parseCode(" " + code[:20] + "\n" + code[20:]); err != nil || b != a {
		t.Fatal("Code", err)
	}
	rm, _ := openRemote(a)
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "x.flac")
	os.WriteFile(src, bytes.Repeat([]byte("a"), 100000), 0o644)
	var sent int64
	if err := rm.Put(ctx, "S10/sitzung/audio/x.flac", src, func(n int64) { sent += n }); err != nil {
		t.Fatal(err)
	}
	if sent != 100000 {
		t.Fatal("Fortschritt", sent)
	}
	es, err := rm.List(ctx, "S10/sitzung/audio")
	if err != nil || len(es) != 1 || es[0].Name != "x.flac" || es[0].Size != 100000 {
		t.Fatalf("List %+v %v", es, err)
	}
	top, _ := rm.List(ctx, "")
	if len(top) != 1 || !top[0].Dir || top[0].Name != "S10" {
		t.Fatalf("Top %+v", top)
	}
	var b bytes.Buffer
	if err := rm.Get(ctx, "S10/sitzung/audio/x.flac", &b); err != nil || b.Len() != 100000 {
		t.Fatal("Get", err)
	}
	if err := rm.Delete(ctx, "S10/sitzung/audio/x.flac"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "S10/sitzung/audio/x.flac")); !os.IsNotExist(err) {
		t.Fatal("nicht gelöscht")
	}
	if _, err := rm.List(ctx, "gibtsnicht"); err != errNotFound {
		t.Fatal("404", err)
	}
	// Unterordner-Zugang (wie Hetzner-Unterkonto)
	sub := Access{URL: srv.URL, User: "u1", Pass: "geheim", Base: "S10"}
	rs, _ := openRemote(sub)
	if err := rs.PutBytes(ctx, "a/b.txt", []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "S10/a/b.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestJSCode(t *testing.T) {
	c := os.Getenv("CODE")
	if c == "" {
		t.Skip()
	}
	a, err := parseCode(c)
	if err != nil || a.Pass != "päss+/=" || a.Name != "S10 Spiekeroog" {
		t.Fatal(a, err)
	}
}
