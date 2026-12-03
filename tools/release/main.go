// Erzeugt manifest.json + manifest.sig für ein Update-Release (Auto-Update).
//
//	go run ./tools/release -dir <Ordner mit cobis_*> -version 0.9.2 [-notes "…"] [-key <datei>]
//
// Der private Update-Schlüssel kommt aus -key (Datei) oder aus der Umgebungsvariablen
// COBIS_UPDATE_KEY (GitHub-Secret). Erwartet im Ordner:
// cobis_windows_amd64.exe, cobis_darwin_arm64, cobis_darwin_amd64, cobis_linux_amd64.
// Prüft, dass der Schlüssel zum öffentlichen Schlüssel im Programm passt.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// muss mit updatePubKey in update.go übereinstimmen
const pubKey = "f4tdfxiQ9tLF7JgUh97JDGExz9zOXY9+A1IEd/ntwc4="

var targets = []string{"windows_amd64.exe", "darwin_arm64", "darwin_amd64", "linux_amd64"}

func main() {
	dir := flag.String("dir", "release", "Ordner mit den Programmdateien cobis_*")
	keyFile := flag.String("key", "", "Pfad zum privaten Update-Schlüssel (sonst COBIS_UPDATE_KEY)")
	ver := flag.String("version", "", "Versionsnummer, z. B. 0.9.2")
	notes := flag.String("notes", "", "Kurzbeschreibung")
	flag.Parse()
	if *ver == "" {
		fail("Versionsnummer fehlt (-version)")
	}
	raw := os.Getenv("COBIS_UPDATE_KEY")
	if *keyFile != "" {
		b, err := os.ReadFile(*keyFile)
		must(err)
		raw = string(b)
	}
	if strings.TrimSpace(raw) == "" {
		fail("Update-Schlüssel fehlt (-key oder COBIS_UPDATE_KEY)")
	}
	priv, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	must(err)
	if len(priv) != ed25519.PrivateKeySize {
		fail("Update-Schlüssel hat falsches Format")
	}
	pub := ed25519.PrivateKey(priv).Public().(ed25519.PublicKey)
	if base64.StdEncoding.EncodeToString(pub) != pubKey {
		fail("Update-Schlüssel passt nicht zum öffentlichen Schlüssel im Programm")
	}
	files := map[string]string{}
	for _, t := range targets {
		name := "cobis_" + t
		f, err := os.Open(filepath.Join(*dir, name))
		must(err)
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		must(err)
		files[name] = hex.EncodeToString(h.Sum(nil))
	}
	man, _ := json.MarshalIndent(map[string]any{"version": *ver, "files": files, "notes": *notes}, "", "  ")
	must(os.WriteFile(filepath.Join(*dir, "manifest.json"), man, 0o644))
	sig := ed25519.Sign(ed25519.PrivateKey(priv), man)
	if !ed25519.Verify(pub, man, sig) {
		fail("Signatur-Kontrolle fehlgeschlagen")
	}
	must(os.WriteFile(filepath.Join(*dir, "manifest.sig"), []byte(base64.StdEncoding.EncodeToString(sig)), 0o644))
	fmt.Println("manifest.json + manifest.sig für", *ver, "erstellt in", *dir)
}

func must(err error) {
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "Fehler:", msg)
	os.Exit(1)
}
