package main

import (
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf16"
)

// FAT32-Prüfung (ab 0.9.22): In einem FAT-Ordner haben höchstens 65 536 Verzeichniseinträge
// Platz; ein langer Dateiname belegt mehrere davon (13 Zeichen je Zusatzeintrag). Bei den
// Recorder-Namen (32 Zeichen) passen nur etwa 16 380 Dateien in einen Ordner – danach meldet
// Windows „The directory or file cannot be created“ (Nigehörn, 16.12.2026: 2 462 Fehler).
const fatMaxEntries = 65536

var fsTypeFn = fsType // in Tests ersetzbar

func isFAT(t string) bool {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "FAT", "FAT12", "FAT16", "FAT32", "MSDOS", "VFAT":
		return true
	}
	return false
}

// fatEntries: Verzeichniseinträge für einen Namen (vorsichtig: immer mit langem Namen gerechnet)
func fatEntries(name string) int {
	n := len(utf16.Encode([]rune(name)))
	return 1 + (n+12)/13
}

// fatLocalRel: Ablage einer FLAC-Datei auf der Sicherungsplatte (relativ zu audio/, mit /).
// Auf FAT-Platten in einem Tagesordner direkt unter audio/ („_2026-10-19/Data/…“): darin landen
// höchstens die Aufnahmen eines Tages, und audio/ selbst bekommt nur einen Eintrag je Tag – auch
// wenn ein alter, flacher Ordner (Data) schon voll ist. Ohne Datum im Namen: 64 feste Fächer.
func fatLocalRel(rel string, fat bool) string {
	if !fat {
		return rel
	}
	day := ""
	if t, _, ok := fileTime(rel); ok {
		day = "_" + t.Format("2006-01-02")
	} else {
		h := fnv.New32a()
		h.Write([]byte(strings.ToLower(path.Base(rel))))
		day = fmt.Sprintf("_ohne-datum-%02d", h.Sum32()%64)
	}
	return day + "/" + rel
}

var fatDayRe = regexp.MustCompile(`^_(\d{4}-\d{2}-\d{2}|ohne-datum-\d{2})$`)

// stripFatDay: führenden Tagesordner einer FAT-Ablage entfernen (Quelle ist der audio-Ordner
// einer früheren Sitzung) – in die Cloud gehört immer der gewohnte Pfad.
func stripFatDay(rel string) string {
	if i := strings.Index(rel, "/"); i > 0 && fatDayRe.MatchString(rel[:i]) {
		return rel[i+1:]
	}
	return rel
}

// fatOverflow schätzt, wie viele der noch umzuwandelnden Dateien wegen der FAT-Ordnergrenze
// nicht mehr in ihren Zielordner passen (0 = alles passt oder kein FAT). Gerechnet wird mit der
// Ablage in Tagesordnern; neue Ordner belegen selbst Einträge in ihrem übergeordneten Ordner.
func fatOverflow(audioDir string, todo []srcFile, workers int, fat bool) int {
	if len(todo) == 0 || !fat {
		return 0
	}
	byDir := map[string][]string{}
	newDirs := map[string]bool{}
	for _, f := range todo {
		rel := stripFatDay(strings.TrimSuffix(f.Rel, filepath.Ext(f.Rel)) + ".flac")
		dst := filepath.Join(audioDir, filepath.FromSlash(fatLocalRel(rel, true)))
		d := filepath.Dir(dst)
		byDir[d] = append(byDir[d], filepath.Base(dst))
		for p := d; len(p) > len(audioDir); p = filepath.Dir(p) {
			if newDirs[p] {
				break // schon geprüft
			}
			if _, err := os.Stat(p); err == nil {
				break
			}
			newDirs[p] = true
		}
	}
	for p := range newDirs { // neuer Ordner: ein Eintrag in seinem Elternordner
		par := filepath.Dir(p)
		byDir[par] = append(byDir[par], "/"+filepath.Base(p))
	}
	type dirCount struct{ entries, files, part, free int }
	counts := map[string]*dirCount{}
	blocked := map[string]bool{} // neue Ordner, die selbst keinen Platz mehr finden
	for d, names := range byDir {
		used := 2 // „.“ und „..“
		have := map[string]bool{}
		if list, err := os.ReadDir(d); err == nil {
			for _, e := range list {
				used += fatEntries(e.Name())
				have[strings.ToLower(e.Name())] = true // FAT unterscheidet keine Groß-/Kleinschreibung
			}
		}
		c := &dirCount{}
		var subdirs []string
		for _, n := range names {
			dir := strings.HasPrefix(n, "/")
			n = strings.TrimPrefix(n, "/")
			if have[strings.ToLower(n)] {
				continue // liegt schon dort (belegt seinen Eintrag bereits)
			}
			c.entries += fatEntries(n)
			if dir {
				subdirs = append(subdirs, filepath.Join(d, n))
				continue // Ordner: Eintrag zählt, ist aber keine Aufnahme
			}
			c.files++
			if p := fatEntries(n + ".part"); p > c.part {
				c.part = p
			}
		}
		if workers > 0 {
			used += workers * c.part // gleichzeitig angelegte .part-Dateien
		}
		c.free = fatMaxEntries - used
		if c.entries > c.free && len(subdirs) > 0 {
			for _, sd := range subdirs { // vorsichtig: dann gilt keiner der neuen Ordner als sicher
				blocked[sd] = true
			}
		}
		counts[d] = c
	}
	over := 0
	for d, c := range counts {
		if c.files == 0 {
			continue
		}
		cut := false
		for p := d; len(p) > len(audioDir); p = filepath.Dir(p) {
			if blocked[p] {
				cut = true
				break
			}
		}
		if cut {
			over += c.files
			continue
		}
		if free := c.free; c.entries > free {
			if free < 0 {
				free = 0
			}
			per := (c.entries + c.files - 1) / c.files
			fit := free / per
			if fit > c.files {
				fit = c.files
			}
			over += c.files - fit
		}
	}
	return over
}

func fatWarning(target string, n int) string {
	drive := filepath.VolumeName(target)
	if drive == "" {
		drive = target
	}
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(tr("Die Sicherungsplatte (%s) hat das Format FAT32. Darin passen in einen Ordner nur etwa 16.000 Aufnahmen – etwa %d Aufnahmen dieser Karte können deshalb nicht umgewandelt und nicht hochgeladen werden. Alles andere läuft normal weiter. Bitte die Karte nicht formatieren und CoBiS Bescheid geben: Die Platte lässt sich ohne Datenverlust auf NTFS umstellen, danach die Karte noch einmal wählen und starten.",
			"The backup drive (%s) uses the FAT32 format. A folder there holds only about 16,000 recordings – so about %d recordings of this card cannot be converted and uploaded. Everything else continues normally. Please do not format the card and let CoBiS know: the drive can be switched to NTFS without losing data; afterwards select the card again and start."), drive, n)
	}
	return fmt.Sprintf(tr("Die Sicherungsplatte (%s) hat das Format FAT32 (MS-DOS). Darin passen in einen Ordner nur etwa 16.000 Aufnahmen – etwa %d Aufnahmen dieser Karte können deshalb nicht umgewandelt und nicht hochgeladen werden. Alles andere läuft normal weiter. Bitte die Karte nicht formatieren und CoBiS Bescheid geben.",
		"The backup drive (%s) uses the FAT32 (MS-DOS) format. A folder there holds only about 16,000 recordings – so about %d recordings of this card cannot be converted and uploaded. Everything else continues normally. Please do not format the card and let CoBiS know."), drive, n)
}
