package main

// Prüft, dass alles, was ein Helfer im Sender sieht, auch auf Englisch da ist:
//   1. ui/index.html: feste Texte haben data-en (bzw. data-en-ph / data-en-title),
//   2. ui/index.html: Texte im Skript stehen in T("Deutsch", "English"),
//   3. Go-Dateien des Senders: Meldungen stehen in tr("Deutsch", "English").
// Schlägt der Test fehl, fehlt irgendwo die englische Fassung.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

var germanRe = regexp.MustCompile(`[äöüßÄÖÜ]|(?i:\b(und|nicht|bitte|wird|werden|wählen|Datei|Dateien|Ordner|Festplatte|Karte|noch|fertig|von|bis|ist|sind|Fehler|keine|Keine|Hochladen|Umwandeln|Einstellungen|Abbrechen|Speichern|Weiter|Zurück|Schließen|Öffnen|Station wählen)\b)`)

// Interne Kennwerte (keine Anzeige): Status- und Engpass-Werte.
var machineValues = map[string]bool{"fehler": true, "unbrauchbar": true, "hochladen": true, "umwandeln": true, "gemischt": true, "datei": true, "sitzung": true}

// Texte, die in beiden Sprachen gleich sind.
var sameInBoth = map[string]bool{"CoBiS-Sender": true, "Version": true, "· Update:": true, "Station": true, "Start": true,
	"Deutsch": true, "English": true, "✕": true, "OK": true, "0": true, "(": true, ")": true, "0 %": true}

func TestUIHTMLTranslated(t *testing.T) {
	b, err := os.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := html.Parse(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	attr := func(n *html.Node, k string) (string, bool) {
		for _, a := range n.Attr {
			if a.Key == k {
				return a.Val, true
			}
		}
		return "", false
	}
	var walk func(n *html.Node, covered bool)
	walk = func(n *html.Node, covered bool) {
		if n.Type == html.ElementNode {
			if n.Data == "script" || n.Data == "style" || n.Data == "title" {
				return
			}
			if _, ok := attr(n, "data-en"); ok {
				covered = true
			}
			for _, k := range []string{"placeholder", "title"} {
				if v, ok := attr(n, k); ok && germanRe.MatchString(v) {
					key := map[string]string{"placeholder": "data-en-ph", "title": "data-en-title"}[k]
					if _, ok := attr(n, key); !ok {
						t.Errorf("index.html: %s=%q ohne %s", k, v, key)
					}
				}
			}
		}
		if n.Type == html.TextNode && !covered {
			txt := strings.TrimSpace(n.Data)
			if txt != "" && !sameInBoth[txt] && regexp.MustCompile(`[A-Za-zÄÖÜäöüß]{2}`).MatchString(txt) {
				t.Errorf("index.html: Text ohne englische Fassung (data-en fehlt): %q", txt)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, covered)
		}
	}
	walk(doc, false)
}

func TestUIScriptTranslated(t *testing.T) {
	b, err := os.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	var js strings.Builder
	for _, m := range regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(string(b), -1) {
		js.WriteString(m[1])
	}
	src := js.String()
	// Stationsnamen sind Eigennamen und in beiden Sprachen gleich.
	src = regexp.MustCompile(`(?s)const STATIONS = \[.*?\];`).ReplaceAllString(src, "")
	src = regexp.MustCompile(`(?m)(^|\s)//.*$`).ReplaceAllString(src, "$1")
	lit := "(`[^`]*`|\"(?:[^\"\\\\\\n]|\\\\.)*\"|'(?:[^'\\\\\\n]|\\\\.)*')"
	tcall := regexp.MustCompile(`\bT\(\s*` + lit + `\s*,\s*` + lit + `\s*\)`)
	// zweite Fassung darf nicht deutsch sein
	for _, m := range tcall.FindAllStringSubmatch(src, -1) {
		if regexp.MustCompile(`[äöüßÄÖÜ]`).MatchString(m[2]) {
			t.Errorf("index.html: englische Fassung enthält Umlaute: %s", m[2])
		}
	}
	src = tcall.ReplaceAllString(src, `""`)
	for _, m := range regexp.MustCompile(lit).FindAllString(src, -1) {
		inner := m[1 : len(m)-1]
		inner = regexp.MustCompile(`\$\{[^}]*\}`).ReplaceAllString(inner, "")
		inner = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(inner, " ")
		if germanRe.MatchString(inner) && !machineValues[inner] {
			t.Errorf("index.html (Skript): Text ohne T(\"…\", \"…\"): %s", m)
		}
	}
}

// Go: Meldungen des Senders müssen in tr("…", "…") stehen.
// Nicht geprüft: Protokoll (logf), Empfänger-Ereignisse, Konsole des Erstell-Scripts, Bericht für CoBiS.
var senderGoFiles = []string{"preview.go", "job.go", "history.go", "upload.go", "wavfix.go", "verify.go", "encode.go",
	"multistation.go", "update.go", "config.go", "remote.go", "main.go", "pickdir_windows.go", "platz.go", "fat.go"}

var goSkipCalls = map[string]bool{"logf": true, "event": true, "sevent": true, "Println": true, "Printf": true, "tr": true, "MustCompile": true}

// Meldungen nur für Ralph/Jonas (Empfänger/Beobachter) – bleiben deutsch.
var goReceiverOnly = []string{"Platte 1 und 2 liegen auf derselben Festplatte", "unbekannte Entscheidung", "CoBiS-Empfänger", "der Beobachter kann den Empfänger",
	"der Beobachter hat keinen eigenen Ort", "nicht gefunden"} // errNotFound: interner Marker

func TestGoMessagesTranslated(t *testing.T) {
	fset := token.NewFileSet()
	for _, fn := range senderGoFiles {
		f, err := parser.ParseFile(fset, fn, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		var stack []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			switch x := n.(type) {
			case *ast.Field:
				if x.Tag != nil {
					return true
				}
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(x.Value)
				if err != nil || !germanRe.MatchString(s) || machineValues[s] {
					return true
				}
				if len(stack) >= 2 {
					if fl, ok := stack[len(stack)-2].(*ast.Field); ok && fl.Tag == x {
						return true
					}
				}
				for i := len(stack) - 2; i >= 0; i-- {
					if c, ok := stack[i].(*ast.CallExpr); ok {
						name := ""
						switch fx := c.Fun.(type) {
						case *ast.Ident:
							name = fx.Name
						case *ast.SelectorExpr:
							name = fx.Sel.Name
						}
						if goSkipCalls[name] {
							return true
						}
					}
				}
				for _, r := range goReceiverOnly {
					if strings.Contains(s, r) {
						return true
					}
				}
				t.Errorf("%s: Meldung ohne tr(\"…\", \"…\"): %q", fset.Position(x.Pos()), s)
			}
			return true
		})
	}
}

// Die Cloud-Karte (ui/cloudmap.js) läuft auch im Sender: Texte in TR("Deutsch", "English").
func TestKarteTranslated(t *testing.T) {
	b, err := os.ReadFile("ui/cloudmap.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	src = regexp.MustCompile(`(?s)const STATIONS = \[.*?\];`).ReplaceAllString(src, "")
	src = regexp.MustCompile(`(?m)(^|\s)//.*$`).ReplaceAllString(src, "$1")
	lit := "(`[^`]*`|\"(?:[^\"\\\\\\n]|\\\\.)*\"|'(?:[^'\\\\\\n]|\\\\.)*')"
	tcall := regexp.MustCompile(`\bTR\(\s*` + lit + `\s*,\s*` + lit + `\s*\)`)
	n := 0
	for _, m := range tcall.FindAllStringSubmatch(src, -1) {
		n++
		if regexp.MustCompile(`[äöüßÄÖÜ]`).MatchString(m[2]) {
			t.Errorf("cloudmap.js: englische Fassung enthält Umlaute: %s", m[2])
		}
	}
	if n < 5 {
		t.Errorf("cloudmap.js: nur %d TR-Aufrufe gefunden – Test passt nicht mehr zur Datei", n)
	}
	src = tcall.ReplaceAllString(src, `""`)
	for _, m := range regexp.MustCompile(lit).FindAllString(src, -1) {
		inner := regexp.MustCompile(`\$\{[^}]*\}`).ReplaceAllString(m[1:len(m)-1], "")
		if germanRe.MatchString(inner) {
			t.Errorf("cloudmap.js: Text ohne TR(\"…\", \"…\"): %s", m)
		}
	}
}
