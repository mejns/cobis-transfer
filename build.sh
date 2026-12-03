#!/bin/sh
# Baut Helfer-App und Empfänger (gleiches Programm; der Empfänger-Modus wird über den
# Dateinamen „Empfaenger“ aktiviert) für Windows, macOS und Linux. Benötigt Go ≥ 1.26.
# Ist go-winres installiert, bekommt die Windows-exe Metadaten + Symbol wie im Release.
set -e
cd "$(dirname "$0")"
rm -rf dist && mkdir -p dist
V=$(sed -n 's/^const appVersion = "\(.*\)"$/\1/p' main.go)
W=$(command -v go-winres || echo "$(go env GOPATH)/bin/go-winres")
if [ -x "$W" ]; then
  "$W" simply --arch amd64 --manifest cli --product-name "CoBiS-Transfer" \
    --product-version "$V.0" --file-version "$V.0" \
    --file-description "CoBiS-Transfer - Coastal Bird Sensing data transfer" \
    --copyright "Copyright (c) 2026 Jonas Buddemeier, MIT License" \
    --original-filename "CoBiS-Transfer.exe" --icon ui/logo.png
fi
for t in windows/amd64 darwin/arm64 darwin/amd64 linux/amd64; do
  os=${t%/*}; ar=${t#*/}; ext=""; [ "$os" = windows ] && ext=.exe
  GOOS=$os GOARCH=$ar CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "dist/CoBiS-Sender_${os}_${ar}$ext" .
  cp "dist/CoBiS-Sender_${os}_${ar}$ext" "dist/CoBiS-Empfaenger_${os}_${ar}$ext"
done
rm -f rsrc_*.syso
ls -l dist
