package main

// Sprache des Senders (ab 0.8.9): Deutsch oder Englisch.
//
// Jeder Text, den ein Helfer sieht, steht im Code als Paar: tr("Deutsch", "English").
// In der Oberfläche (ui/index.html) entsprechend T("Deutsch", "English") bzw.
// data-en="…" an statischen Elementen. lang_test.go prüft, dass nichts nur auf
// Deutsch dasteht – neue Texte also immer gleich zweisprachig schreiben.

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
)

var curLang atomic.Value // "de" | "en"

func setLang(l string) {
	l = strings.ToLower(strings.TrimSpace(l))
	if l != "en" {
		l = "de"
	}
	curLang.Store(l)
}

func langEN() bool { v, _ := curLang.Load().(string); return v == "en" }

// tr: Text in der eingestellten Sprache.
func tr(de, en string) string {
	if langEN() {
		return en
	}
	return de
}

// apiLang: Sprache umstellen (Einstellungen).
func apiLang(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lang string `json:"lang"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errJSON(w, err)
		return
	}
	c := loadConfig()
	c.Lang = "de"
	if strings.EqualFold(req.Lang, "en") {
		c.Lang = "en"
	}
	cfgMu.Lock()
	err := writeJSON(filepath.Join(appDir, "config.json"), c)
	cfgMu.Unlock()
	if err != nil {
		errJSON(w, err)
		return
	}
	setLang(c.Lang)
	okJSON(w, map[string]any{"lang": c.Lang})
}
