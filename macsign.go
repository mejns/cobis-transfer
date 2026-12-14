package main

// Ad-hoc-Signatur eines Mac-App-Pakets (ab 0.9.19).
//
// Der Go-Linker signiert die Mac-Programmdatei nur „linker-signed“ (ohne Info.plist und ohne
// Ressourcen). Packen wir sie in ein .app-Paket und legen die Einrichtung des Helfers hinein,
// hält macOS (Apple-Chip, macOS 15) das Paket für beschädigt und bietet kein „Trotzdem öffnen“
// an. Hier wird deshalb beim Erstellen der ZIP eine vollständige Ad-hoc-Signatur erzeugt –
// wie `codesign --sign -`: CodeDirectory mit Info.plist-, Requirements- und CodeResources-Hash,
// dazu Contents/_CodeSignature/CodeResources. Grundlage: Go, cmd/internal/codesign (BSD).

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	csMagicRequirements = 0xfade0c01
	csMagicCodeDir      = 0xfade0c02
	csMagicEmbedded     = 0xfade0cc0
	csMagicBlobWrapper  = 0xfade0b01
	csSlotCodeDir       = 0
	csSlotRequirements  = 2
	csSlotCMS           = 0x10000
	csAdhoc             = 0x2
	csExecSegMain       = 0x1
	csPageBits          = 12
	csPage              = 1 << csPageBits
	lcCodeSignature     = 0x1d
	lcSegment64         = 0x19
	machoMagic64        = 0xfeedfacf
	cpuARM64            = 0x0100000c
	cdHeaderSize        = 88 // CodeDirectory Version 0x20400
)

// errNoMacSig: Programmdatei ohne Signaturbereich – so baut Go die Intel-Fassung (amd64).
// Intel-Macs brauchen keine Signatur; das Paket bleibt dann wie bis 0.9.18 unsigniert.
var errNoMacSig = errors.New("Programmdatei ohne Signaturbereich")

type machoInfo struct {
	sigCmdOff  int    // Lage von LC_CODE_SIGNATURE im Kopf
	sigOff     uint32 // Beginn der Signatur in der Datei (= codeLimit)
	linkCmdOff int    // Lage des __LINKEDIT-Segmentkommandos
	linkOff    uint64 // fileoff von __LINKEDIT
	textOff    uint64 // fileoff/filesize von __TEXT (ausführbares Segment)
	textSize   uint64
	pageAlign  uint64
}

func parseMachoSig(b []byte) (machoInfo, error) {
	var mi machoInfo
	le := binary.LittleEndian
	if len(b) < 32 || le.Uint32(b) != machoMagic64 {
		return mi, errors.New("keine 64-Bit-Mach-O-Datei")
	}
	mi.pageAlign = 0x1000
	if le.Uint32(b[4:]) == cpuARM64 {
		mi.pageAlign = 0x4000
	}
	ncmds := int(le.Uint32(b[16:]))
	off := 32
	mi.sigCmdOff, mi.linkCmdOff = -1, -1
	for i := 0; i < ncmds; i++ {
		if off+8 > len(b) {
			return mi, errors.New("Mach-O-Kopf abgeschnitten")
		}
		cmd, size := le.Uint32(b[off:]), int(le.Uint32(b[off+4:]))
		if size < 8 || off+size > len(b) {
			return mi, errors.New("Mach-O-Kopf ungültig")
		}
		switch cmd {
		case lcCodeSignature:
			mi.sigCmdOff = off
			mi.sigOff = le.Uint32(b[off+8:])
		case lcSegment64:
			name := strings.TrimRight(string(b[off+8:off+24]), "\x00")
			switch name {
			case "__LINKEDIT":
				mi.linkCmdOff = off
				mi.linkOff = le.Uint64(b[off+40:])
			case "__TEXT":
				mi.textOff, mi.textSize = le.Uint64(b[off+40:]), le.Uint64(b[off+48:])
			}
		}
		off += size
	}
	if mi.sigCmdOff < 0 {
		return mi, errNoMacSig
	}
	if mi.linkCmdOff < 0 || mi.sigOff == 0 || int(mi.sigOff) > len(b) {
		return mi, errors.New("Programmdatei ohne gültigen Signaturbereich (__LINKEDIT)")
	}
	if uint64(mi.sigOff) < mi.linkOff {
		return mi, errors.New("Signatur liegt nicht in __LINKEDIT")
	}
	return mi, nil
}

// codeResourcesPlist: Contents/_CodeSignature/CodeResources mit den Standardregeln, die codesign
// für macOS-App-Pakete schreibt (Resources/…; unter --strict nur die erlaubten Auslassungen).
// files: Pfade relativ zu Contents/ (z. B. "Resources/cobis-einrichtung.json").
func codeResourcesPlist(files map[string][]byte) []byte {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var f1, f2 strings.Builder
	for _, k := range keys {
		h1 := sha1.Sum(files[k])
		h2 := sha256.Sum256(files[k])
		fmt.Fprintf(&f1, "\t\t<key>%s</key>\n\t\t<data>\n\t\t%s\n\t\t</data>\n", xmlEsc(k), base64.StdEncoding.EncodeToString(h1[:]))
		fmt.Fprintf(&f2, "\t\t<key>%s</key>\n\t\t<dict>\n\t\t\t<key>hash2</key>\n\t\t\t<data>\n\t\t\t%s\n\t\t\t</data>\n\t\t</dict>\n", xmlEsc(k), base64.StdEncoding.EncodeToString(h2[:]))
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>files</key>
	<dict>
` + f1.String() + `	</dict>
	<key>files2</key>
	<dict>
` + f2.String() + `	</dict>
	<key>rules</key>
	<dict>
		<key>^Resources/</key>
		<true/>
		<key>^Resources/.*\.lproj/</key>
		<dict>
			<key>optional</key>
			<true/>
			<key>weight</key>
			<real>1000</real>
		</dict>
		<key>^Resources/.*\.lproj/locversion.plist$</key>
		<dict>
			<key>omit</key>
			<true/>
			<key>weight</key>
			<real>1100</real>
		</dict>
		<key>^Resources/Base\.lproj/</key>
		<dict>
			<key>weight</key>
			<real>1010</real>
		</dict>
		<key>^version.plist$</key>
		<true/>
	</dict>
	<key>rules2</key>
	<dict>
		<key>.*\.dSYM($|/)</key>
		<dict>
			<key>weight</key>
			<real>11</real>
		</dict>
		<key>^(.*/)?\.DS_Store$</key>
		<dict>
			<key>omit</key>
			<true/>
			<key>weight</key>
			<real>2000</real>
		</dict>
		<key>^(Frameworks|SharedFrameworks|PlugIns|Plug-ins|XPCServices|Helpers|MacOS|Library/(Automator|Spotlight|LoginItems))/</key>
		<dict>
			<key>nested</key>
			<true/>
			<key>weight</key>
			<real>10</real>
		</dict>
		<key>^.*</key>
		<true/>
		<key>^Info\.plist$</key>
		<dict>
			<key>omit</key>
			<true/>
			<key>weight</key>
			<real>20</real>
		</dict>
		<key>^PkgInfo$</key>
		<dict>
			<key>omit</key>
			<true/>
			<key>weight</key>
			<real>20</real>
		</dict>
		<key>^Resources/</key>
		<dict>
			<key>weight</key>
			<real>20</real>
		</dict>
		<key>^Resources/.*\.lproj/</key>
		<dict>
			<key>optional</key>
			<true/>
			<key>weight</key>
			<real>1000</real>
		</dict>
		<key>^Resources/.*\.lproj/locversion.plist$</key>
		<dict>
			<key>omit</key>
			<true/>
			<key>weight</key>
			<real>1100</real>
		</dict>
		<key>^Resources/Base\.lproj/</key>
		<dict>
			<key>weight</key>
			<real>1010</real>
		</dict>
		<key>^[^/]+$</key>
		<dict>
			<key>nested</key>
			<true/>
			<key>weight</key>
			<real>10</real>
		</dict>
		<key>^embedded\.provisionprofile$</key>
		<dict>
			<key>weight</key>
			<real>20</real>
		</dict>
		<key>^version\.plist$</key>
		<dict>
			<key>weight</key>
			<real>20</real>
		</dict>
	</dict>
</dict>
</plist>
`)
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// signMacBundle: Programmdatei mit vollständiger Ad-hoc-Signatur für ein App-Paket mit
// Bezeichner ident, Info.plist und den Ressourcen (Pfade relativ zu Contents/).
// Liefert die neue Programmdatei und den Inhalt von _CodeSignature/CodeResources.
func signMacBundle(bin, infoPlist []byte, resources map[string][]byte, ident string) ([]byte, []byte, error) {
	mi, err := parseMachoSig(bin)
	if err != nil {
		return nil, nil, err
	}
	codeRes := codeResourcesPlist(resources)
	out := append([]byte(nil), bin[:mi.sigOff]...)

	// Blobs außer CodeDirectory
	req := make([]byte, 12)
	binary.BigEndian.PutUint32(req[0:], csMagicRequirements)
	binary.BigEndian.PutUint32(req[4:], 12)
	cms := make([]byte, 8)
	binary.BigEndian.PutUint32(cms[0:], csMagicBlobWrapper)
	binary.BigEndian.PutUint32(cms[4:], 8)

	const nSpecial = 3 // -1 Info.plist, -2 Requirements, -3 CodeResources
	nCode := (int(mi.sigOff) + csPage - 1) / csPage
	identOff := cdHeaderSize
	hashOff := identOff + len(ident) + 1 + nSpecial*sha256.Size
	cdLen := hashOff + nCode*sha256.Size
	const nBlobs = 3
	superHdr := 12 + nBlobs*8
	total := superHdr + cdLen + len(req) + len(cms)
	sigSize := (total + 15) &^ 15

	// Kopf anpassen: Signaturgröße und __LINKEDIT (vor dem Hashen der Seiten!)
	le := binary.LittleEndian
	le.PutUint32(out[mi.sigCmdOff+12:], uint32(sigSize))
	linkFileSize := uint64(mi.sigOff) + uint64(sigSize) - mi.linkOff
	le.PutUint64(out[mi.linkCmdOff+48:], linkFileSize)                                    // filesize
	le.PutUint64(out[mi.linkCmdOff+32:], (linkFileSize+mi.pageAlign-1)&^(mi.pageAlign-1)) // vmsize

	// CodeDirectory
	be := binary.BigEndian
	cd := make([]byte, cdLen)
	be.PutUint32(cd[0:], csMagicCodeDir)
	be.PutUint32(cd[4:], uint32(cdLen))
	be.PutUint32(cd[8:], 0x20400)
	be.PutUint32(cd[12:], csAdhoc)
	be.PutUint32(cd[16:], uint32(hashOff))
	be.PutUint32(cd[20:], uint32(identOff))
	be.PutUint32(cd[24:], nSpecial)
	be.PutUint32(cd[28:], uint32(nCode))
	be.PutUint32(cd[32:], mi.sigOff) // codeLimit
	cd[36] = sha256.Size             // hashSize
	cd[37] = 2                       // SHA-256
	cd[38] = 0                       // platform
	cd[39] = csPageBits
	// 40 spare2, 44 scatter, 48 team, 52 spare3, 56 codeLimit64 – alle 0
	be.PutUint64(cd[64:], mi.textOff)
	be.PutUint64(cd[72:], mi.textSize)
	be.PutUint64(cd[80:], csExecSegMain)
	copy(cd[identOff:], ident) // + NUL (schon 0)
	special := func(slot int, data []byte) {
		h := sha256.Sum256(data)
		copy(cd[hashOff-slot*sha256.Size:], h[:])
	}
	special(1, infoPlist)
	special(2, req)
	special(3, codeRes)
	for i := 0; i < nCode; i++ {
		end := (i + 1) * csPage
		if end > len(out) {
			end = len(out)
		}
		h := sha256.Sum256(out[i*csPage : end])
		copy(cd[hashOff+i*sha256.Size:], h[:])
	}

	// SuperBlob
	sb := make([]byte, superHdr)
	be.PutUint32(sb[0:], csMagicEmbedded)
	be.PutUint32(sb[4:], uint32(total))
	be.PutUint32(sb[8:], nBlobs)
	entry := func(i int, typ uint32, off int) {
		be.PutUint32(sb[12+i*8:], typ)
		be.PutUint32(sb[16+i*8:], uint32(off))
	}
	entry(0, csSlotCodeDir, superHdr)
	entry(1, csSlotRequirements, superHdr+cdLen)
	entry(2, csSlotCMS, superHdr+cdLen+len(req))

	var sig bytes.Buffer
	sig.Write(sb)
	sig.Write(cd)
	sig.Write(req)
	sig.Write(cms)
	sig.Write(make([]byte, sigSize-total))
	out = append(out, sig.Bytes()...)
	return out, codeRes, nil
}
