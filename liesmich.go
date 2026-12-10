package main

// Kurzanleitung, die in jede Windows-ZIP gepackt wird (LIESMICH.txt / README.txt).
// Sender in der eingestellten Sprache, Empfänger/Beobachter auf Deutsch.

import "strings"

const liesmichSender = `CoBiS-Sender – kurze Anleitung
==============================

1. Starten
   Diese ZIP-Datei öffnen und auf „CoBiS-Sender.exe“ doppelklicken.
   Entpacken ist nicht nötig. (Alternativ: Rechtsklick auf die ZIP-Datei →
   „Alle extrahieren“ und die exe im entpackten Ordner starten. Die Datei
   „cobis-einrichtung.json“ muss dann neben der exe liegen.)
   Beim ersten Start richtet sich das Programm ein und legt die Verknüpfung
   „CoBiS-Sender“ auf dem Desktop an. Danach immer darüber starten.
   Updates kommen automatisch, du musst nichts tun.

2. Warnung „Der Computer wurde durch Windows geschützt“
   Das Programm ist nicht digital signiert. Klicke auf „Weitere Informationen“
   und dann auf „Trotzdem ausführen“. Das ist nur beim ersten Start nötig.

3. Meldung „Smart App Control hat eine App blockiert“ (nur Windows 11)
   Gibt es keinen Knopf „Trotzdem ausführen“, ist Smart App Control
   eingeschaltet. Einzelne Programme lassen sich dort nicht freigeben.
   So prüfst du es: Start → „Windows-Sicherheit“ → „App- & Browsersteuerung“
   → „Einstellungen für Smart App Control“.
   - Steht es auf „Aus“: alles in Ordnung.
   - Steht es auf „Ein“ oder „Auswertung“: auf „Aus“ stellen und den
     CoBiS-Sender erneut starten. Bei aktuellem Windows 11 lässt es sich
     später wieder einschalten, dann wird der CoBiS-Sender aber wieder
     blockiert.
   Wenn du unsicher bist, melde dich vorher kurz bei Jonas.

4. Daten übertragen
   - „Festplatte wählen …“: die externe CoBiS-Festplatte auswählen. Dort
     werden die Aufnahmen zusätzlich als FLAC gespeichert.
   - Dann die SD-Karte (oder den Ordner mit den Aufnahmen) wählen und starten.
   - Umwandeln und Hochladen laufen gleichzeitig. Wird es unterbrochen,
     macht das Programm beim nächsten Start dort weiter.
   - SD-Karte erst formatieren, wenn der Sender grün meldet „Alle Daten sind
     bei CoBiS doppelt gesichert“.
   - Wird die Festplatte voll, löscht der Sender selbst ältere FLAC-Dateien,
     die schon bei CoBiS gesichert sind. Du musst dort nichts löschen.

Fragen? Melde dich bei Jonas Buddemeier (CoBiS).
`

const readmeSender = `CoBiS-Sender – quick guide
==========================

1. Starting
   Open this ZIP file and double-click “CoBiS-Sender.exe”. There is no need
   to unzip it. (Alternatively: right-click the ZIP file → “Extract all” and
   start the exe in the extracted folder. The file “cobis-einrichtung.json”
   must then be next to the exe.)
   On first start the program sets itself up and puts a “CoBiS-Sender”
   shortcut on the desktop. Always start it from there afterwards.
   Updates are installed automatically.

2. Warning “Windows protected your PC”
   The program is not digitally signed. Click “More info” and then
   “Run anyway”. This is only needed the first time.

3. Message “Smart App Control blocked an app” (Windows 11 only)
   If there is no “Run anyway” button, Smart App Control is switched on.
   It does not allow exceptions for single programs.
   To check: Start → “Windows Security” → “App & browser control”
   → “Smart App Control settings”.
   - If it is “Off”: everything is fine.
   - If it is “On” or “Evaluation”: switch it to “Off” and start
     CoBiS-Sender again. On an up-to-date Windows 11 you can switch it back
     on later, but then CoBiS-Sender will be blocked again.
   If you are unsure, please contact Jonas first.

4. Transferring data
   - “Choose hard drive …”: select the external CoBiS hard drive. The
     recordings are additionally stored there as FLAC files.
   - Then choose the SD card (or the folder with the recordings) and start.
   - Converting and uploading run at the same time. If interrupted, the
     program continues where it stopped the next time you start it.
   - Only format the SD card when the sender shows the green message
     “All data is stored twice at CoBiS”.
   - If the hard drive gets full, the sender itself deletes older FLAC files
     that are already backed up at CoBiS. You never need to delete anything there.

Questions? Please contact Jonas Buddemeier (CoBiS).
`

const liesmichIntern = `CoBiS – %ROLLE% – kurze Anleitung
=================================

1. Starten
   ZIP-Datei öffnen und auf „%EXE%“ doppelklicken (Entpacken nicht nötig).
   Beim ersten Start richtet sich das Programm ein und legt eine Verknüpfung
   auf dem Desktop an. Danach immer darüber starten. Updates kommen automatisch.

2. Warnung „Der Computer wurde durch Windows geschützt“
   Das Programm ist nicht digital signiert: „Weitere Informationen“ →
   „Trotzdem ausführen“. Nur beim ersten Start nötig.

3. „Smart App Control hat eine App blockiert“ (Windows 11)
   Ohne Knopf „Trotzdem ausführen“ ist Smart App Control eingeschaltet:
   Windows-Sicherheit → App- & Browsersteuerung → Einstellungen für Smart App
   Control → „Aus“. Ist es eingeschaltet, wird das Programm blockiert.
`

// readmeFor liefert Dateiname und Inhalt (Windows-Zeilenenden) der Kurzanleitung.
func readmeFor(p Preset) (string, []byte) {
	name, text := "LIESMICH.txt", liesmichSender
	switch p.Role {
	case "empfaenger", "beobachter":
		rolle := "Empfänger"
		if p.Role == "beobachter" {
			rolle = "Beobachter"
		}
		text = strings.NewReplacer("%ROLLE%", rolle, "%EXE%", zipExeName(p.Role)).Replace(liesmichIntern)
	default:
		if p.Lang == "en" {
			name, text = "README.txt", readmeSender
		}
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	return name, append([]byte{0xEF, 0xBB, 0xBF}, text...) // UTF-8 mit BOM für Editor
}
