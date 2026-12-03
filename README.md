# CoBiS-Transfer

Data transfer tool of the research project **CoBiS – Coastal Bird Sensing**, a standardised passive acoustic monitoring network for nocturnal bird migration on the North Sea and Baltic Sea coasts (since 2022).

Volunteers maintain Song Meter Mini audio recorders at coastal stations. Every few months they collect the SD card (up to 1 TB of WAV recordings). CoBiS-Transfer brings these recordings safely into the project archive.

*Deutsch: siehe [unten](#deutsch).*

## What the program does

One program, three roles:

- **Sender (volunteers):** reads the recorder's SD card (read-only), repairs damaged WAV files, converts them losslessly to FLAC (bit-exact, verified), and uploads them to the CoBiS cloud storage. Progress is shown in the browser on `http://127.0.0.1` (local only). Transfers can be interrupted and resumed. The volunteer receives a receipt when the data are archived. German and English user interface.
- **Receiver (project archive):** downloads new data from the cloud storage, verifies every file (SHA-256), stores it on two archive disks and only then deletes it from the cloud.
- **Observer (project coordination):** read-only status overview of all stations.

Further features: automatic updates (signed update manifest, Ed25519), self-installation for the current Windows user (no administrator rights), Windows / macOS / Linux.

## Download

Releases: <https://github.com/mejns/cobis-transfer/releases>

Volunteers do not download the program here. They receive a ready-to-use package for their station from the project (a ZIP file with the program and a small configuration file containing their station's storage access). The program file inside is identical to the release on this page.

Windows: open the ZIP file and double-click `CoBiS-Sender.exe`. The program installs itself to `%LOCALAPPDATA%\CoBiS`, creates a desktop shortcut and starts.

## Code signing policy

Windows releases: Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

- All Windows program files are built from this repository by GitHub Actions (`.github/workflows/release.yml`) and only these build artifacts are submitted for signing.
- Every signing request is manually approved.
- macOS and Linux files are not signed.

Team roles:

- Committers and reviewers: [Jonas Buddemeier (@mejns)](https://github.com/mejns)
- Approvers: [Jonas Buddemeier (@mejns)](https://github.com/mejns)

All team members use multi-factor authentication for GitHub and SignPath.

## Privacy policy

This program will not transfer any information to other networked systems unless specifically requested by the user or the person installing or operating it.

In detail:

- **Sender:** uploads the converted audio recordings of the station, a processing report (file list, checksums, recorder log files) and a status file (station, optional name entered by the volunteer, progress, program version) to the CoBiS project storage (Hetzner Storage Box, Hetzner Online GmbH, data centres in Germany/Finland). The storage access is provided by the project. Audio recordings may incidentally contain human voices; they are used for ornithological research only and are deleted from the cloud storage after archiving.
- **Update check:** at start and every 6 hours the program downloads the latest release information from GitHub (`github.com/mejns/cobis-updates`). GitHub receives the usual connection data (IP address). See the [GitHub privacy statement](https://docs.github.com/site-policy/privacy-policies/github-general-privacy-statement).
- **User interface:** runs in the local web browser and is only reachable from the same computer (`127.0.0.1`).
- No analytics, no advertising, no other third parties.

Responsible: CoBiS project, Jonas Buddemeier (project coordination) – contact via GitHub.

## Uninstall

Windows:

1. Close the CoBiS window (black console window) and the browser tab.
2. Delete the folder `%LOCALAPPDATA%\CoBiS` (program).
3. Delete the folder `%APPDATA%\CoBiS-Transfer` (settings and log).
4. Delete the shortcuts “CoBiS-Sender” (or “CoBiS-Empfänger” / “CoBiS-Beobachter”) on the desktop and in the start menu.

macOS: delete `CoBiS-Sender.app` and `~/Library/Application Support/CoBiS-Transfer`.
Linux: delete the program file and `~/.config/CoBiS-Transfer`.

Converted recordings on the volunteer's external disk are not deleted automatically.

## Build

Go ≥ 1.26, no CGO: `./build.sh` → `dist/`. Tests: `go test ./...`. Developer notes (German): [ENTWICKLUNG.md](ENTWICKLUNG.md).

Third-party components: [mewkiz/flac](https://github.com/mewkiz/flac), mewkiz/pkg, mewpkg/term (Unlicense), [icza/bitio](https://github.com/icza/bitio) (Apache-2.0), Go standard library and golang.org/x/net (BSD-3-Clause).

## License

[MIT](LICENSE)

---

## Deutsch

**CoBiS-Transfer** bringt die Aufnahmen der CoBiS-Stationen (Song Meter Mini) von der Speicherkarte ins Projektarchiv: Karte nur lesen → defekte WAV-Dateien reparieren → verlustfrei nach FLAC umwandeln → in den CoBiS-Cloudspeicher hochladen → beim Archiv auf zwei Platten sichern und prüfen → Quittung an den Helfer.

- **Rollen:** Sender (Helferinnen und Helfer), Empfänger (Projektarchiv), Beobachter (Koordination).
- **Code signing policy:** Windows-Dateien: Free code signing provided by SignPath.io, certificate by SignPath Foundation. Gebaut ausschließlich per GitHub Actions aus diesem Repository; jede Signierung wird manuell freigegeben. Autor, Prüfer und Freigeber: Jonas Buddemeier (@mejns).
- **Datenschutz:** Das Programm überträgt nur, was der Nutzer startet: Aufnahmen, Bericht und Status (Station, freiwillig angegebener Name, Fortschritt) an den CoBiS-Speicher bei Hetzner (Deutschland/Finnland); Update-Prüfung bei GitHub (IP-Adresse). Keine Analyse, keine Werbung.
- **Deinstallation (Windows):** Fenster schließen, Ordner `%LOCALAPPDATA%\CoBiS` und `%APPDATA%\CoBiS-Transfer` löschen, Verknüpfungen auf dem Desktop und im Startmenü löschen.
