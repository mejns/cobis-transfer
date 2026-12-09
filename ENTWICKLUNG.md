# CoBiS-Transfer – Entwicklerhinweise (deutsch)

Öffentliche Beschreibung, Code signing policy, Datenschutz und Deinstallation: siehe README.md.

Bringt die Aufnahmen einer Song-Meter-Mini-Karte in Ralphs Archiv: einlesen → defekte WAVs reparieren → verlustfrei nach FLAC → (später) hochladen.

## Stand v0.1 (Etappe 1, ohne Cloud)
- **Keine Installation:** eine einzige Datei pro Betriebssystem (`dist/`). Doppelklick → Bedienung öffnet sich im Browser (http://127.0.0.1:47831). Läuft nur lokal, nichts geht ins Internet.
- **Einmalige Einrichtung:** Station (Liste aus der Standorttabelle), Name (optional), Speicherort.
- **Bedienung:** Karte/Festplatte wählen → Start. Fortschrittsbalken, Restzeit + Uhrzeit „fertig gegen …“, Tempo, Zähler für reparierte/unbrauchbare Dateien.
- **Unterbrechen erlaubt:** Jede fertige Datei wird sofort protokolliert (`state.jsonl`). PC aus, Karte in anderen Leser/Port, Karte vorher auf Festplatte kopiert → beim nächsten Start geht es an derselben Stelle weiter (Erkennung über Fingerabdruck aus Dateinamen + Größen, nicht über den Laufwerksbuchstaben).
- **Karte bleibt unverändert** (nur Lesezugriff). Zielordner auf der Karte wird abgelehnt.
- **Energiesparmodus** wird während der Umwandlung verhindert (Windows, macOS, Linux mit systemd).
- **Speicherplatz** wird vor dem Start geprüft.

### Reparatur defekter WAVs
| Fall | Behandlung |
|---|---|
| Datenlänge im Kopf 0 / FFFFFFFF (Stromausfall) | tatsächliche Länge verwenden |
| Datei abgeschnitten | vorhandenen Teil übernehmen, auf ganze Samples kürzen |
| RIFF-Kopf/Formatangaben zerstört | `data` suchen, Format von intakter Nachbardatei |
| 0 Byte / keine Audiodaten | „unbrauchbar“, Original (<200 MB) in `defekt/` |
| Lesefehler | „Fehler“, beim nächsten Lauf erneut versucht |

Alle Fälle stehen im Bericht und als Tag `COBIS_REPARIERT` in der FLAC-Datei.

### FLAC
- Reiner Go-Encoder (mewkiz/flac) + eigene schnelle Prädiktor-Wahl (`analyze.go`): fester Prädiktor + partitionierte Rice-Kodierung. Kompression nur ca. 3 % schlechter als `flac -5`, ca. 30 MB/s pro Kern (bis 4 Kerne parallel).
- **Verlustfrei geprüft:** dekodierte Samples bitgenau identisch mit dem WAV.
- Song-Meter-Metadaten (alle RIFF-Chunks wie `wamd`/`guan`) bleiben im Format von `flac --keep-foreign-metadata` erhalten → Original-WAV mit dem offiziellen flac-Werkzeug wiederherstellbar (*noch mit echten Dateien zu prüfen*).
- Tags: `COBIS_ORIGINAL` (Dateiname), `ENCODER`.

### Ergebnis pro Karte
```
<Ziel>/S4_Helgoland_2026-10-19_SMA15082/
  audio/…/*.flac        Ordnerstruktur der Karte bleibt erhalten
  logs/                 alle Nicht-WAV-Dateien der Karte (Summary, Config …)
  defekt/               unbrauchbare Originale
  manifest.json         jede Datei mit Status, Größe, SHA-256 (für Ralphs Prüfung)
  bericht.json          Kennzahlen maschinenlesbar (später → Google-Tabelle)
  Bericht.txt           lesbarer Bericht: Zeitraum, Lücken > 2 h, Akku/Temperatur aus Summary-Log, auffällige Dateien
  state.jsonl           Fortschrittsprotokoll (Fortsetzen)
```
Einstellungen und Protokoll der App: Windows `%APPDATA%\CoBiS-Transfer\`, macOS `~/Library/Application Support/CoBiS-Transfer/`, Linux `~/.config/CoBiS-Transfer/`.

## Empfänger (Ralph) – ab v0.2
`CoBiS-Empfaenger_*.exe` ist dasselbe Programm; der Dateiname schaltet den Empfänger-Modus ein (alternativ Start mit `--empfaenger`). Läuft auf Port 47832, also parallel zur Helfer-App (47831) – zum Entwickeln beide auf einem PC.
- **Einstellungen:** Eingang (Ordner, in dem die Helfer-Daten ankommen), Platte 1, Platte 2.
- Alle 10 s: neue Sitzungsordner im Eingang erkennen (bis 3 Ebenen tief), jede fertige FLAC auf **beide** Platten kopieren und dort per SHA-256 gegen das Protokoll des Helfers prüfen. Erst dann gilt sie als gesichert (Protokoll `gesichert/*.jsonl`). Fehlt eine Platte, wird nichts gesichert. **Im Eingang wird nichts gelöscht.**
- Archivstruktur: `<Platte>/S10_Spiekeroog/S10_Spiekeroog_2026-10-19_SMA15082/audio …` + Bericht, Logs, defekte Originale.
- **Panel:** alle Stationen als Karten; pro Übertragung Balken „angekommen“ und „gesichert auf Platte 1 + 2“, Status des Helfers (arbeitet / pausiert / fertig), reparierte/unbrauchbare Dateien. Klick öffnet den Ordner auf Platte 1.
- **Wecker:** Ton + Desktop-Benachrichtigung bei „Neue Daten eingetroffen“, „komplett gesichert“ und Prüfsummenfehlern; Zähler im Browser-Tab. Ereignisse zusätzlich in `ereignisse.log`.
- Die Helfer-App schreibt dafür alle 15 s eine `status.json` (Station, Gesamtumfang, Fortschritt) in den Sitzungsordner.

**Testen ohne Cloud:** Helfer-App Zielordner = z. B. `C:\CoBiS-Test\Eingang`, Empfänger Eingang = derselbe Ordner, Platte 1/2 = zwei andere Ordner (oder echte USB-Platten).

## Cloud-Übertragung (ab v0.8.0, ersetzt den OneDrive-Ordner)
Speicher: WebDAV (geplant Hetzner Storage Box; jeder WebDAV-Speicher geht). Code: `remote.go` (WebDAV-Client), `upload.go` (Sender), `cloudsync.go` (Empfänger).
- **Zugangscode** `COBIS-…` = base64url(JSON {u: Adresse, n: Benutzer, p: Passwort, o: Unterordner, s: Bezeichnung}). Erzeugen im Empfänger unter Einstellungen → „Zugangscode erstellen“ (nur im Browser, nichts gespeichert). Helfer fügen ihn einmal in der Einrichtung ein, „Verbindung prüfen“ testet Schreiben/Lesen/Löschen.
- **Hetzner:** je Station ein Unterkonto (eigenes Verzeichnis, z. B. `S10`, WebDAV aktivieren) → Code für die Station; Ralph bekommt einen Code mit dem Hauptkonto (sieht alle Stationsordner). Max. 10 gleichzeitige Verbindungen je Box → Sender 2, Empfänger 2 parallele Übertragungen.
- **Sender:** lädt schon während der Umwandlung alle 30 s fertige FLACs hoch, nach der Umwandlung den Rest (bei Netzfehlern automatisch erneut, Pause wächst bis 10 min). Jede Datei als `.part`, danach umbenannt. Fortschritt echt in Bytes. Erledigt: `hochgeladen.txt` im Sitzungsordner. `status.json` alle 30 s als Lebenszeichen. Quittung: `quittung.json` in der Cloud (alle 3 min geprüft).
- **Empfänger:** alle 2 min Sitzungen suchen (Ordner mit `state.jsonl`, Ebene 1 oder 2), Protokolle + Logs in einen Arbeitsordner im Temp, je Runde bis ca. 8 GB Audio **direkt auf eine Platte** laden (ab 0.9.8, siehe „Gleichwertige Platten“), dann jede auf einer angeschlossenen Platte gesicherte Datei **in der Cloud löschen**. Protokolle/Logs/Quittung (wenige KB) bleiben in der Cloud.
- Tests: `go test -run 'TestCloud|TestDav' .` (lokaler Ordner und echter WebDAV-Server im Test).

## Windows-Paket als ZIP + Code-Signatur (ab v0.9.2, 02.12.2026)
- ZIP statt angehängtem Block, damit die exe unverändert bleibt (Voraussetzung für eine spätere Signatur; derzeit unsigniert).
- Programmdatei_erstellen erzeugt für Windows `Versand\CoBiS-Sender_S11_Norderney.zip` mit `CoBiS-Sender.exe` (unverändert) + `cobis-einrichtung.json` (gleicher Inhalt wie früher der Block). Empfänger/Beobachter: `CoBiS-Empfaenger.zip` / `CoBiS-Beobachter.zip`.
- Start (`zippreset.go`): Block (alt/Linux) → Mac-App-Paket → `cobis-einrichtung.json` neben der exe → läuft die exe aus einem Temp-Ordner (Doppelklick direkt im geöffneten ZIP), wird die ZIP gesucht: Name aus dem Temp-Ordner (`Temp1_<zip>`), sonst neueste `CoBiS-*.zip` mit genau dieser exe (Name + Größe) in Downloads (echter Download-Ordner per Windows-API), Desktop, Dokumente (auch OneDrive), Benutzerordner. Danach Installation wie bisher. Die installierte Kopie sucht nicht.
- Vorlagen: Programmdatei_erstellen lädt die veröffentlichten Programmdateien des neuesten Releases (ab 0.9.2) nach `vorlage\<Version>\` (SHA-256 gegen manifest.json geprüft), sonst `dist\`.
- Hetzner-Hauptkonto steht nur lokal in `_lokal\hauptkonto.txt` (wird beim ersten Start des Scripts abgefragt).

## Veröffentlichen (ab v0.9.2): GitHub Actions (SignPath abgelehnt 03.12.2026)
- `Veroeffentlichen.cmd` (Jonas, Doppelklick): lädt den Quellcode über die GitHub-API nach `mejns/cobis-transfer` (ohne `_signatur`, `_lokal`, `Versand`, `_to_delete`, `dist`, `release`, `vorlage`, Programmdateien) und setzt den Tag `v<appVersion>`. Kurzbeschreibung kommt aus `release_notes.txt`. Kein git nötig; Token aus `_signatur\github_token.txt`.
- `.github/workflows/release.yml`: Tag → Version prüfen (Tag = appVersion) → `go vet` + Tests (inkl. lang_test) → Build Windows/Mac/Linux mit Datei-Metadaten (go-winres: Produktname CoBiS-Transfer, Version) → Windows-exe an SignPath (wartet auf Jonas' Freigabe) → `manifest.json` mit Secret `COBIS_UPDATE_KEY` signieren (`tools/release`) → Release in `mejns/cobis-transfer` (Download-Seite) und `mejns/cobis-updates` (Auto-Update, Secret `COBIS_UPDATES_TOKEN`).
- SignPath Foundation hat den Antrag am 03.12.2026 abgelehnt (zu wenig öffentliche Sichtbarkeit; erneut bewerben möglich). Signatur muss kostenlos bleiben → Windows unsigniert. Der sign-Job bleibt im Workflow, läuft aber nur, wenn die Variable SIGNPATH_ORGANIZATION_ID gesetzt ist.
- Alter Weg (Release_erstellen + Release_veroeffentlichen) bleibt bis zum ersten erfolgreichen Lauf als Notlösung liegen.

## Fertig eingerichtete Programmdateien (ab v0.8.0, 30.11.2026)
Helfer und Ralph sollen nichts einrichten müssen. Erzeugt werden die Dateien ausschließlich mit `Programmdatei_erstellen.cmd` (siehe unten). In den Programmen selbst ist dafür nichts mehr einstellbar: Der Sender zeigt bei vorkonfigurierten Dateien Station und Zugangscode nicht an („Station umstellen“ bei Karten einer anderen Station bleibt erlaubt); der Empfänger zeigt den Cloud-Zugang nur als Status, das Eingabefeld erscheint nur, solange keiner eingerichtet ist. „Zugangscode erstellen“ gibt es im Empfänger nicht mehr.
- Technik (`preset.go`): An die exe wird ein Block angehängt: base64(JSON {rolle, code, station, station_name}) + 8 Byte Länge + `COBISPRE`. Der Code steckt nur codiert, nicht verschlüsselt darin → nur per privatem Download-Link (z. B. OneDrive-Freigabe) verschicken, **nicht als Mailanhang** (exe wird von den meisten Mailanbietern blockiert).
- Erster Start: Einrichtung wird übernommen (Sender: Station + Zugang, Festplatte/Name bleiben; Empfänger: nur Hauptzugang, Platte 1/2 bleiben). Unter Windows installiert sich das Programm nach `%LOCALAPPDATA%\CoBiS\CoBiS-Sender.exe` bzw. `CoBiS-Empfaenger.exe` (reine Programmdatei ohne Block, also identisch mit dem Release → Auto-Update wie gewohnt), legt Verknüpfungen auf dem Desktop und im Startmenü an und startet die installierte Kopie. Danach nur noch über das Desktop-Symbol starten.
- Der Helfer wählt beim ersten Start nur einmal die externe Festplatte (keine automatische Auswahl). Station und Zugangscode werden in der Einrichtung nicht angezeigt.
- **Script:** `Programmdatei_erstellen.cmd` doppelklicken → Station (z. B. S11) bzw. Ralph wählen, Benutzer des Hetzner-Unterkontos, Passwort (verdeckt) → Datei in `Versand\` (z. B. `CoBiS-Sender_S11_Norderney.exe`, `CoBiS-Empfaenger.exe`). Intern: `dist\CoBiS-Sender_windows_amd64.exe --paket` (Angaben über Umgebungsvariablen COBIS_P_*, Verbindung wird vorher geprüft). Adresse wird aus dem Benutzer gebildet: `https://<benutzer>.your-storagebox.de`.
- macOS/Linux: keine Selbstinstallation; Mac-Helfer vorerst mit der normalen Datei + Zugangscode.

## Programmdateien für Mac und Linux (ab v0.9.0)
- Programmdatei_erstellen, Option 1: Frage „Betriebssystem des Helfers“ – [1] Windows (Standard), [2] Mac (Apple-Chip), [3] Mac (Intel), [4] Linux. Das Script übergibt die Vorlage aus `dist\` (`COBIS_P_OS`, `COBIS_P_VORLAGE`), erzeugt wird mit dem Windows-Programm (`package_os.go`).
- **Windows:** `…​.exe` wie bisher.
- **Linux:** `…_Linux.tar.gz` mit ausführbarem Programm (Einrichtung angehängt) + LIESMICH_README.txt.
- **Mac:** `…_Mac.zip` / `…_Mac-Intel.zip` mit `CoBiS-Sender.app`. Das Programm bleibt unverändert (Apple-Signatur), die Einrichtung liegt in `Contents/Resources/cobis-einrichtung.json` und wird bei jedem Start gelesen. Helfer: App in „Programme“ ziehen, beim ersten Start Rechtsklick → Öffnen (unsigniert, Gatekeeper). Noch nicht auf einem echten Mac getestet.
- Mac/Linux installieren sich nicht selbst (kein Desktop-Symbol), Auto-Update ersetzt das Programm an Ort und Stelle.

## Sprache Deutsch/Englisch im Sender (ab v0.8.9)
- Einstellungen → „Sprache / Language“: Deutsch oder English, sofort umgeschaltet, gespeichert in `config.json` (`sprache`).
- Programmdatei_erstellen: bei Option 1 Frage „Sprache des Programms“ → `COBIS_P_SPRACHE` → Block-Feld `sprache`. Englische Dateien heißen `…_EN.exe`. Die Vorgabe gilt nur, solange der Helfer noch keine Sprache gewählt hat; umstellen kann er jederzeit.
- **Regel für alle künftigen Änderungen:** Jeder Text, den ein Helfer sieht, steht zweisprachig im Code – Go: `tr("Deutsch", "English")`, Oberfläche: `T("Deutsch", "English")`, festes HTML: `data-en="…"` (Platzhalter `data-en-ph`, Tooltip `data-en-title`). `lang_test.go` prüft das; fehlt eine englische Fassung, schlägt der Test fehl und es wird nicht gebaut.
- Nicht übersetzt (bleibt deutsch): Empfänger/Beobachter (Ralph, Jonas), Protokoll, Bericht.txt (geht an CoBiS), Konsole des Erstell-Scripts. Stationsnamen sind Eigennamen.

## Cloud-Ansicht (ab v0.8.8, nur Empfänger + Beobachter)
- Umschalter „Übersicht | Cloud“ im Kopf. Cloud: Belegung (RFC-4331-Quota der Storage Box, sonst Summe), je Übertragung Dateien, Protokolle, Größe, ältestes Stück, Stand (Ralph holt ab / Helfer lädt hoch / wartet – Platte 1 fehlt / nur Protokolle), dazu `.cobis`.
- Gesamtgröße: Hetzner meldet sie per WebDAV nicht → Tarifgröße aus Ralphs `empfaenger.json`-Einstellung `cloud_tb` (Standard 1 = BX11 1 TB; bei Upgrade auf BX21 dort 5 eintragen). Anzeige „(laut Tarif)“ (ab v0.9.1).
- Ralphs Empfänger zählt alle 5 Min durch (`cloudinfo.go`, `surveyCloud`, auch wenn Platte 1 fehlt) und meldet das als `cloud_info` in `.cobis/empfaenger.json`; der Beobachter zeigt es von dort.
- Programmdatei-Script: bei mehreren Stationen heißt die Datei jetzt `CoBiS-Sender_S21_St.Peter-Böhl_S26_Husum.exe`.

## Empfänger/Beobachter neu gestaltet (ab v0.8.7)
- Schmale Statusleiste (Cloud, Platte 1/2, Summe, letzte Prüfung) statt Statuskarte.
- Kacheln je Station, sortiert: Hinweis (gelb) → aktiv (blau) → komplett (grün, 24 h nach „komplett“). Danach Standby-Kacheln (klein: zuletzt, Dateien, aufgenommen bis) und Stationen ohne Daten.
- Je Übertragung drei Balken (beim Helfer, Platte 1, Platte 2) mit Zeitpunkt bei ✓; Hinweistext, was zu tun ist.
- Verlauf rechts nur mit Stations-Ereignissen: Uhrzeit, Station, was passiert ist, Aufnahmezeitraum + Dateizahl; nach Tagen gruppiert. Spalte per Maus verbreiterbar (gemerkt in localStorage `cobisSW`).
- `RecvEvent` hat dafür neu `key, station, station_name, was, von, bis, dateien` (alte Einträge werden aus dem Text erkannt).

## Gemeinsame Fortschrittsanzeige (ab v0.8.6)
- Sender: Umwandeln und Hochladen als ein Schritt („2 · Umwandeln & Hochladen“, „3 · Bei CoBiS“). Ein Balken: hell = umgewandelt, dunkel = hochgeladen. Große Zahl = Hochgeladen gemessen an der geschätzten FLAC-Gesamtmenge.
- Je eine Zeile für Umwandeln und Hochladen mit Tempo und „bis ca.“; Restzeit oben = der langsamere der beiden Schritte, Hinweis welcher die Dauer bestimmt.
- Backend (`job.go`, `estimate`): `flac_est_bytes` (FLAC bisher × Quelle gesamt / Quelle fertig), `conv_rate_mbs`, `up_rate_mbs`, `conv_eta`, `up_eta`, `engpass`.
- Signieren unter Windows: `Release_erstellen.cmd` (ruft `tools\release_tool.exe` mit `_signatur\update_privat.key` auf), danach `Release_veroeffentlichen.cmd`.

## Mehrere Stationen pro Helfer (ab v0.8.5)
- **Script:** bei Option 1 mehrere Kürzel eingeben, z. B. `S15,S17` (auch `S15 S17` oder `S15+S17`). Für jede Station werden Unterkonto und Passwort abgefragt und die Verbindung geprüft. Ergebnis z. B. `Versand\CoBiS-Sender_S15_S17.exe`. Intern: `COBIS_P_ANZAHL` + `COBIS_P_STATION_i/NAME_i/USER_i/PASS_i`.
- **Block:** zusätzlich `stationen: [{station, station_name, code}]`; `code`/`station` enthalten weiter die erste Station. Einzeldateien (ohne `stationen`) bleiben unverändert gültig.
- **Sender:** Einstellungen `stationen` (je Station eigener Zugang); `station_code`/`cloud` = zuletzt benutzte Station. Nach Kartenwahl wird die Station aus dem Kürzel im Dateinamen erkannt (`SMMK10-S15_…`). Fehlt es (oder passt es zu keiner eigenen Station / mehrere auf einer Karte), fragt die Oberfläche kurz per Auswahl nach; Start erst danach. Fortsetzen einer begonnenen Karte nimmt deren Station.
- Hochladen, Lebenszeichen und Quittung nutzen immer den Zugang der Station der jeweiligen Übertragung (aus `status.json` bzw. Ordnername `Sxx_…`), auch wenn inzwischen eine andere Station eingestellt ist.
- „Bisherige Übertragungen“ zeigt alle Stationen des Helfers. Kopfzeile zeigt alle Kürzel.
- Wird später eine Einzeldatei gestartet, gilt wieder nur deren Station.

## Beobachter + dauerhafter Verlauf (ab v0.8.1)
- **Empfänger (Ralph)** schreibt jedes Ereignis dauerhaft nach `verlauf.jsonl` (Einstellungsordner) und liest es beim Start wieder ein – der Verlauf bleibt stehen (Anzeige: letzte 1000, gespeichert: letzte 5000). Nach jedem Durchgang meldet er seinen Stand in die Cloud: `.cobis/empfaenger.json` (Übertragungen, Platten, Zeitpunkt, Version) und bei Änderungen `.cobis/verlauf.jsonl`.
- **Beobachter (Jonas)**: `CoBiS-Beobachter.exe` (Script Option 3, Hauptzugang). Port 47833, eigene Einstellungsdateien (`beobachter_*`), läuft also auch neben Sender/Empfänger auf demselben PC. Liest jede Minute Ralphs Stand + Verlauf und die `status.json` der Helfer direkt aus der Cloud (Live-Upload-Fortschritt, auch Übertragungen, die bei Ralph noch nicht angekommen sind). Lädt nichts herunter, löscht nichts, braucht keine Platten. Anzeige „Ralphs Empfänger: läuft / nicht aktiv · zuletzt gemeldet …“.
- Modus über Dateinamen („Beobachter“) oder `--beobachter`.
- **Logo (ab v0.8.2):** Die exe enthält (noch) kein eingebautes Symbol. Bei der Installation bzw. beim ersten Start aus `%LOCALAPPDATA%\CoBiS` wird `CoBiS.ico` (aus ui/logo.png) abgelegt und die Verknüpfungen werden einmalig mit Logo neu angelegt – auch bei älteren Installationen nach dem Update.

## Sender-Oberfläche (ab v0.8.3)
- Ansprache durchgehend per Du.
- „❔ Anleitung“ oben rechts: optionaler Rundgang in 8 Schritten (Festplatte, Karte wählen, Start, Umwandeln/Hochladen, Quittung, Bisherige Übertragungen), hebt das jeweilige Element hervor; startet nicht von selbst.
- „Bisherige Übertragungen“: nur die der eingestellten Station; mit ✕ ausblenden (Daten bleiben, `ausgeblendet` in sessions.json; wird wieder angezeigt, sobald dieselbe Karte erneut benutzt wird).
- Desktop-Symbol mit Logo auch für den Sender (Merker `logo_<Rolle>.ok` im Installationsordner).

## Archivstruktur bei Ralph (ab v0.5.0, abgestimmt 25.11.2026)
```
<Laufwerk>\CoBiS_Audio\JJJJ\JJJJ_KÜR\MM-MM\<Audio>.flac      (Quartal nach Aufnahmedatum)
<Laufwerk>\CoBiS_Audio\JJJJ\JJJJ_KÜR\JJJJMMTT_<Log>           (Datum = letzter Log-Eintrag)
<Laufwerk>\Berichte\JJJJ\JJJJ_KÜR\JJJJMMTT_Sxx_Bericht.txt
<Laufwerk>\defekte Files\JJJJ\JJJJ_KÜR\MM-MM\<Original>
```
Kürzel aus Tabelle „aktive_Standorte_Details“ (archive.go). Platte 1 und 2 sind gleichwertig; der Abgleich legt jede Datei unter demselben Pfad ab wie auf der Quelle (auch _2-Namen). Gleich benannte Datei mit anderem Inhalt → Dialog im Empfänger (beide behalten mit _2 / überschreiben / neue verwerfen), Entscheidungen in entscheidungen.json. Hauptordner darf kein Laufwerks-Stamm sein.

## Auto-Update (ab v0.7.0)
Sender und Empfänger prüfen beim Start und alle 6 h `github.com/mejns/cobis-updates` (neuestes Release). Nur mit dem privaten Schlüssel signierte Versionen werden installiert (Ed25519, öffentlicher Schlüssel in update.go). Nie während einer Umwandlung/Übertragung. Die laufende Datei wird ersetzt (Name bleibt → Sender bleibt Sender, Empfänger bleibt Empfänger) und das Programm startet neu.

**Neue Version veröffentlichen:**
1. `appVersion` in main.go erhöhen, `./build.sh`
2. `go run ./tools/release -key _signatur/update_privat.key -version X.Y.Z -notes "…"` → Ordner `release/` (6 Dateien)
3. `Release_veroeffentlichen.cmd` doppelklicken → lädt die 6 Dateien als Release `vX.Y.Z` hoch (erst Entwurf, dann veröffentlicht).
   Einmalig vorher: GitHub → Settings → Developer settings → Fine-grained tokens → nur Repo `cobis-updates`, Recht „Contents: Read and write“ → Token in `_signatur/github_token.txt` speichern (nie weitergeben).
   Ohne Script: GitHub → Releases → „Draft a new release“ → Tag `vX.Y.Z` → 6 Dateien hineinziehen → „Publish release“.

**Geheimer Schlüssel** `_signatur/update_privat.key`: niemals auf GitHub hochladen oder weitergeben. Geht er verloren, kann kein Update mehr signiert werden (dann neues Schlüsselpaar + einmalig manuell verteilen).

## Bauen
`./build.sh` (Go ≥ 1.22) → `dist/` für Windows, macOS (Intel/Apple Silicon), Linux. Kein CGO, keine externen Programme.

Test mit eigenen Daten: `CT_SRC=<Kartenordner> CT_OUT=<Ziel> go test -count=1 -run TestRun -v .`

## Hinweise für Helfer (später in die Anleitung)
- **Windows:** Beim ersten Start evtl. „Der Computer wurde durch Windows geschützt“ → „Weitere Informationen“ → „Trotzdem ausführen“ (App ist noch nicht signiert). Das schwarze Fenster offen lassen.
- **macOS:** Rechtsklick → „Öffnen“ → „Öffnen“ (nicht signiert). Ggf. vorher `chmod +x`.

## Offen / nächste Schritte
1. **Mit echten Daten testen** (Etappe 0): Samplerate, Kompressionsrate, echte defekte Dateien, Summary-Log-Format, wamd-Rückweg mit `flac -d --keep-foreign-metadata`.
2. ✓ Upload-Modul (v0.8.0, WebDAV).
3. ✓ Empfänger lädt aus der Cloud und löscht nach Sicherung (v0.8.0). Offen: Eintrag in die Google-Tabelle, Beobachter-Modus für Jonas.
4. Wartungserinnerung per Google-Apps-Script in der Standorttabelle.
5. ✓ Stationsliste nach Tabelle (30.11.2026): Alfsee = S32 (ALF), Usedom = S22 (USD). Fehmarn ohne Koordinaten.
6. Windows-Signatur: SignPath-Antrag abgelehnt (03.12.2026), muss kostenlos bleiben → derzeit unsigniert. Option: Microsoft Store (MSIX, kostenlos signiert) – großer Umbau.


## Gleichwertige Platten, mehrere Rechner (ab 0.9.8)
Plan: Projekt-Doc `CoBiS_Transfer_Gleichwertige_Platten_Plan.md`. Dateien: `platte.go`, `linie.go`, `abgleich.go`, `zustand.go`, `sperre.go`, `entdecken.go`, `cloudsync.go`.
- **Jede Platte beschreibt sich selbst:** `<Laufwerk>:\_CoBiS\platte.json` (Linie, Platten-ID, Seriennummer, Hauptordner, Vorgängerin) und `\_CoBiS\ledger\<Übertragung>.tsv` (datei, sha, rel mit „/“, zeit; rel leer = verworfen). Das Platten-Ledger ist maßgeblich („was liegt auf mir“), die Datei selbst schlägt das Ledger. Das alte lokale Ledger (`%AppData%\CoBiS-Transfer\gesichert`) wird nur noch einmal je Rechner und Platte übernommen, nicht mehr geschrieben.
- **Zustand in der Cloud** `.cobis/empfaenger/`: `platten.json` (Zuordnung der Platten – gilt vor der lokalen Einstellung; Format + Mindestversion), `entscheidungen.json`, `ledger/<Platten-ID>/` (Spiegel, nur Anzeige), `lokal/<Rechner>/` (altes Ledger), `sperre.json`.
- **Sperre:** nur ein Rechner arbeitet; Lebenszeichen jede Minute, Übernahme nach 10 min laut Serverzeit oder per Knopf „Hier übernehmen“; Rechner ohne eingerichtete Platte nimmt nie automatisch; beim Schließen des Fensters freigegeben. Ohne Internet: nur Abgleich der Platten.
- **Laden:** direkt nach `<Ziel>.laden` auf Platte 1 (sonst Platte 2), SHA beim Laden, umbenennen, gegenlesen, Ledger, dann Cloud löschen. Löschen nur aufgrund einer angeschlossenen Platte (Ledger + Größe, Seriennummer + Kennung unmittelbar davor geprüft), nie aufgrund eines Spiegels. Quittung, sobald alles auf mindestens einer Platte liegt.
- **Abgleich:** stecken beide, bekommt jede, was der anderen fehlt (gleicher Pfad, Quelle gegen SHA geprüft); frühere Platten, die stecken, sind nur Quelle. Anzeige „N Dateien nur auf Platte X, älteste seit N Tagen“ (gelb ab 14, rot ab 30 Tagen).
- **Neuer Rechner:** nur Cloud-Zugang nötig; Platten werden über `platte.json` + Seriennummer gefunden, Stand und Verlauf beim Aktivwerden aus der Cloud übernommen.
- **Plattenwechsel:** neue Platte einer Linie → Rückfrage „bisherige voll“ (neue erbt deren Liste, nichts wird kopiert) oder „ersetzt“ (Abgleich befüllt sie). Volle Platte (unter 20 GB frei) = nur noch Quelle.
- **Testen:** `go test ./...` (fakeDrives simuliert Laufwerke + Seriennummern; Cloud als Ordner und als WebDAV).
