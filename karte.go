package main

// Cloud-Karte (ab 0.9.12): Daten für die Animation der Cloud-Ansicht in Empfänger,
// Beobachter und Sender – Upload-Tempo je Station, Belegung der Cloud je Station und Ort
// des Rechners, der gerade herunterlädt („CoBiS-Datenbank“).
//
// Der aktive Empfänger liest jede Minute die kleinen status.json der Übertragungen in der
// Cloud (je Übertragung ein GET über die gemeinsame Verbindung) und legt die Zusammenfassung
// ab – alle 2 min, solange hoch- oder heruntergeladen wird oder sich etwas ändert, sonst alle 10:
//   .cobis/karte.json           – für den Beobachter und weitere Empfänger-Rechner
//   <Unterkonto>/.cobis-karte.json – für die Sender (die nur ihr eigenes Unterkonto sehen)
// Nur Anzeige: hier wird nichts gelöscht.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Standort: Ort eines Empfänger-Rechners auf der Karte.
type Standort struct {
	Name string  `json:"name"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
}

// Ohne Eintrag: Freiburg (Ralph).
var standardOrt = Standort{Name: "Freiburg", Lon: 7.85, Lat: 47.99}

func (o *Standort) valid() bool {
	return o != nil && o.Lon >= -40 && o.Lon <= 70 && o.Lat >= 20 && o.Lat <= 86 &&
		!math.IsNaN(o.Lon) && !math.IsNaN(o.Lat)
}

type KarteStation struct {
	Station string  `json:"station"`
	UpMBs   float64 `json:"hoch_mb_s,omitempty"` // lädt gerade hoch (MB/s), 0 = nicht
	Bytes   int64   `json:"bytes,omitempty"`     // liegt in der Cloud
}

type Karte struct {
	Zeit      string         `json:"zeit"`
	Stationen []KarteStation `json:"stationen"`
	Ort       Standort       `json:"ort"`
	Rechner   string         `json:"rechner,omitempty"`
	Laedt     bool           `json:"laedt"`                // Empfänger lädt gerade herunter
	DlMBs     float64        `json:"laden_mb_s,omitempty"` // Tempo dabei
	Quota     int64          `json:"quota,omitempty"`
	Eigene    []string       `json:"eigene,omitempty"`   // nur Sender: eigene Station(en)
	Alt       bool           `json:"alt,omitempty"`      // Stand älter als 10 min
	Zaehlung  string         `json:"zaehlung,omitempty"` // Zeitpunkt der Cloud-Zählung (ab 0.9.26)
}

// normStation: „S05“ → „S5“ (Kürzel ohne führende Null).
func normStation(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) > 1 && s[0] == 'S' {
		if n, err := strconv.Atoi(s[1:]); err == nil {
			return "S" + strconv.Itoa(n)
		}
	}
	return s
}

// ---- Download-Tempo des Empfängers ----

type rateMeter struct {
	total atomic.Int64
	mu    sync.Mutex
	samp  []rateSample
}

type rateSample struct {
	t time.Time
	n int64
}

var dlMeter = &rateMeter{}

func (m *rateMeter) add(n int) { m.total.Add(int64(n)) }

// rate: MB/s über die letzten ~20 s; 0, wenn in den letzten 20 s nichts kam.
func (m *rateMeter) rate(now time.Time) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samp = append(m.samp, rateSample{now, m.total.Load()})
	for len(m.samp) > 2 && now.Sub(m.samp[1].t) > 20*time.Second {
		m.samp = m.samp[1:]
	}
	if len(m.samp) > 64 {
		m.samp = m.samp[len(m.samp)-64:]
	}
	a, b := m.samp[0], m.samp[len(m.samp)-1]
	dt := b.t.Sub(a.t).Seconds()
	if dt < 1 || b.n <= a.n {
		return 0
	}
	return round3(float64(b.n-a.n) / dt / 1e6)
}

// countWriter zählt geladene Bytes mit.
type countWriter struct{ m *rateMeter }

func (c countWriter) Write(p []byte) (int, error) { c.m.add(len(p)); return len(p), nil }

// ---- Live-Stand der Helfer ----

type upInfo struct {
	mbs     float64
	updated time.Time
}

var (
	karteMu    sync.Mutex
	liveUp     = map[string]upInfo{} // Station → Tempo laut status.json
	karteRels  []string              // Übertragungen in der Cloud (aus dem letzten Durchlauf)
	karteFern  *Karte                // Beobachter/passiver Rechner: Karte des aktiven Empfängers
	karteSeen  time.Time             // zuletzt in der Oberfläche angesehen
	kartePut   time.Time             // zuletzt für Beobachter/Sender abgelegt
	karteSent  string                // Inhalt der letzten Ablage (ohne Zeit)
	karteTops  []string              // Unterkonten (oberste Ordner)
	karteSPoll time.Time             // Sender: zuletzt gelesen
	karteSDat  *Karte                // Sender: gelesene Karte
)

// upUnknown: Merkwert für „lädt hoch, Tempo unbekannt“ (alter Sender ohne Leistungsmessung);
// die Oberfläche zeigt dann kein Tempo an
const upUnknown = 0.001

// upFromStatus: lädt die Übertragung gerade hoch? (frisch gemeldet, Phase läuft, Tempo > 0)
func upFromStatus(st statusFile, now time.Time) (float64, time.Time) {
	t, err := time.Parse(time.RFC3339, st.Updated)
	if err != nil || st.Phase != "convert" {
		return 0, t
	}
	if st.Leistung == nil { // Sender vor 0.9.9 meldet kein Tempo: arbeitet er gerade, „lädt, Tempo unbekannt“
		if d := now.Sub(t); d <= 10*time.Minute && d >= -10*time.Minute {
			return upUnknown, t
		}
		return 0, t
	}
	if now.Sub(t) > 3*time.Minute || now.Sub(t) < -10*time.Minute {
		return 0, t
	}
	mbs := st.Leistung.UpMBs
	if mbs <= 0 || st.Leistung.UpLoad <= 0 && st.Leistung.Waiting == 0 {
		return 0, t
	}
	if mbs > 200 { // kaputter Wert aus einer status.json soll die Animation nicht lahmlegen
		mbs = 200
	}
	return mbs, t
}

// noteStatus: Stand einer Übertragung merken (mehrere Übertragungen einer Station: die frischeste).
func noteStatus(st statusFile, key string, now time.Time) {
	stn := normStation(st.Station)
	if stn == "" {
		stn = normStation(strings.SplitN(key, "_", 2)[0])
	}
	mbs, t := upFromStatus(st, now)
	karteMu.Lock()
	defer karteMu.Unlock()
	old, ok := liveUp[stn]
	lim := 3 * time.Minute
	if old.mbs == upUnknown {
		lim = 10 * time.Minute
	}
	if ok && mbs == 0 && old.mbs > 0 && now.Sub(old.updated) < lim {
		return // andere Übertragung derselben Station lädt gerade: nicht mit 0 überschreiben
	}
	if !ok || t.After(old.updated) || mbs > 0 && old.mbs == 0 {
		liveUp[stn] = upInfo{mbs, t}
	}
}

func noteKarteRels(rels []string) {
	karteMu.Lock()
	karteRels = append([]string(nil), rels...)
	tops := map[string]bool{}
	for _, r := range rels {
		if i := strings.Index(r, "/"); i > 0 {
			tops[r[:i]] = true
		}
	}
	for t := range tops {
		if !contains(karteTops, t) {
			karteTops = append(karteTops, t)
		}
	}
	sort.Strings(karteTops)
	karteMu.Unlock()
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// buildKarte (Empfänger/Beobachter): aus Cloud-Übersicht, Live-Stand und Download-Tempo.
func (r *Receiver) buildKarte(now time.Time) *Karte {
	cfg := loadRecvConfig()
	k := &Karte{Zeit: now.Format(time.RFC3339), Ort: standardOrt, Rechner: hostName()}
	if cfg.Ort.valid() {
		k.Ort = *cfg.Ort
	}
	by := map[string]*KarteStation{}
	get := func(s string) *KarteStation {
		s = normStation(s)
		if by[s] == nil {
			by[s] = &KarteStation{Station: s}
		}
		return by[s]
	}
	r.mu.Lock()
	ci := r.cloud
	busy := r.busy
	var ralph *RalphInfo
	if r.ralph != nil {
		rc := *r.ralph
		ralph = &rc
	}
	r.mu.Unlock()
	if ci != nil {
		k.Zaehlung = ci.Stand
		for _, it := range ci.Items {
			b := it.AudioB              // nur Tondaten: Verwaltungsdateien färben die Cloud nicht
			if b == 0 && it.Audio > 0 { // Übersicht aus einer Version vor 0.9.15: Gesamtwert
				b = it.Bytes
			}
			get(it.Station).Bytes += b
		}
		k.Quota = ci.Quota
	}
	karteMu.Lock()
	for s, u := range liveUp {
		lim := 3 * time.Minute
		if u.mbs == upUnknown { // alter Sender meldet seltener
			lim = 10 * time.Minute
		}
		if u.mbs > 0 && now.Sub(u.updated) <= lim {
			get(s).UpMBs = u.mbs
		}
	}
	fern := karteFern
	karteMu.Unlock()
	if observer || !lockActive() {
		// Anzeige auf einem Rechner, der nicht lädt: Ort und Tempo des aktiven Empfängers
		k.Laedt, k.DlMBs = false, 0
		// Empfänger vor 0.9.12 legt keine Karte ab: dann wenigstens aus seiner Meldung, ob er gerade lädt
		// (Tempo unbekannt); die Meldung kommt alle 5 min
		if observer && ralph != nil && strings.HasPrefix(ralph.Busy, "Lade ") {
			if t, err := time.Parse(time.RFC3339, ralph.Zeit); err == nil && now.Sub(t) < 11*time.Minute { // zwei Meldeabstände
				k.Laedt = true
			}
		}
		if fern != nil {
			k.Ort, k.Rechner = fern.Ort, fern.Rechner
			if t, err := time.Parse(time.RFC3339, fern.Zeit); err == nil && now.Sub(t) < karteMaxAlter {
				k.Laedt, k.DlMBs = fern.Laedt, fern.DlMBs
			}
			if ci == nil { // noch keine eigene Cloud-Übersicht: die des aktiven Rechners
				k.Zaehlung = fern.Zaehlung
				for _, s := range fern.Stationen {
					get(s.Station).Bytes = s.Bytes
				}
			}
		}
	} else {
		k.DlMBs = dlMeter.rate(now)
		k.Laedt = k.DlMBs > 0 || strings.HasPrefix(busy, "Lade ")
	}
	for _, s := range by {
		if s.Bytes > 0 || s.UpMBs > 0 {
			k.Stationen = append(k.Stationen, *s)
		}
	}
	sort.Slice(k.Stationen, func(a, b int) bool { return k.Stationen[a].Station < k.Stationen[b].Station })
	return k
}

// apiKarte (Empfänger/Beobachter).
func apiKarte(w http.ResponseWriter, r *http.Request) {
	karteMu.Lock()
	first := time.Since(karteSeen) > 3*time.Minute
	karteSeen = time.Now()
	karteMu.Unlock()
	if first {
		go recv.karteTick() // gleich frische Werte holen
	}
	okJSON(w, recv.buildKarte(time.Now()))
}

var karteTickMu sync.Mutex

// karteMaxAlter: so lange gilt eine abgelegte Karte als aktuell (abgelegt wird bei laufenden
// Übertragungen alle 2 min, sonst alle 10 min).
const karteMaxAlter = 15 * time.Minute

// karteLoop (aktiver Empfänger und Beobachter): jede Minute.
func (r *Receiver) karteLoop() {
	for {
		time.Sleep(time.Minute)
		r.karteTick()
	}
}

func (r *Receiver) karteTick() {
	if !karteTickMu.TryLock() {
		return
	}
	defer karteTickMu.Unlock()
	cfg := loadRecvConfig()
	if cfg.Cloud.Empty() {
		return
	}
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	now := time.Now()
	karteMu.Lock()
	seen := now.Sub(karteSeen) < 3*time.Minute
	rels := append([]string(nil), karteRels...)
	tops := append([]string(nil), karteTops...)
	karteMu.Unlock()
	if observer || !lockActive() {
		// nur anzeigen: Karte des aktiven Empfängers lesen, wenn jemand hinsieht
		// (der Beobachter liest die Helfer-Stände ohnehin jede Minute)
		if !seen {
			return
		}
		var b bytes.Buffer
		if rm.Get(ctx, ".cobis/karte.json", &b) == nil {
			var k Karte
			if json.Unmarshal(b.Bytes(), &k) == nil {
				karteMu.Lock()
				karteFern = &k
				if !observer { // weiterer Empfänger-Rechner: Tempo der Helfer aus der Karte (mit deren Zeit)
					kt, _ := time.Parse(time.RFC3339, k.Zeit)
					if now.Sub(kt) < 5*time.Minute {
						kt = now // abgelegt wird alle 2 min: frisch genug, nicht zwischendurch aussetzen
					}
					for _, s := range k.Stationen {
						liveUp[normStation(s.Station)] = upInfo{s.UpMBs, kt}
					}
				}
				karteMu.Unlock()
			}
		}
		return
	}
	// aktiver Empfänger: Helfer-Stände frisch lesen (klein, je Übertragung eine Datei)
	fresh := map[string]upInfo{} // je Station: höchstes Tempo aller Übertragungen, neueste Zeit
	for _, rel := range rels {
		var b bytes.Buffer
		if err := rm.Get(ctx, path.Join(rel, "status.json"), &b); err != nil {
			continue
		}
		var st statusFile
		if json.Unmarshal(b.Bytes(), &st) != nil {
			continue
		}
		stn := normStation(st.Station)
		if stn == "" {
			stn = normStation(strings.SplitN(path.Base(rel), "_", 2)[0])
		}
		mbs, t := upFromStatus(st, now)
		o := fresh[stn]
		if mbs > o.mbs {
			o.mbs = mbs
		}
		if t.After(o.updated) {
			o.updated = t
		}
		fresh[stn] = o
	}
	karteMu.Lock()
	for s, u := range fresh {
		if u.mbs > 0 && u.updated.IsZero() {
			u.updated = now
		}
		liveUp[s] = u
	}
	karteMu.Unlock()
	// ablegen: alle 2 min, wenn sich etwas geändert hat, sonst alle 10 min
	k := r.buildKarte(now)
	// Vergleich grob (Tempo auf 0,5 MB/s, Belegung auf 1 GB), damit nicht jede Schwankung zählt
	type grob struct {
		S      string
		Up, GB int64
	}
	var g []grob
	busyNow := k.Laedt
	for _, s := range k.Stationen {
		g = append(g, grob{s.Station, int64(s.UpMBs*2 + 0.5), s.Bytes / 1e9})
		if s.UpMBs > 0 {
			busyNow = true
		}
	}
	body, _ := json.Marshal(struct {
		S []grob
		O Standort
		L bool
	}{g, k.Ort, k.Laedt})
	karteMu.Lock()
	// läuft etwas, alle 2 min ablegen (Beobachter/Sender sehen sonst „pausiert“); sonst bei
	// Änderung nach 2 min, spätestens alle 10 min
	due := now.Sub(kartePut) >= 10*time.Minute || (busyNow || string(body) != karteSent) && now.Sub(kartePut) >= 2*time.Minute
	if due {
		kartePut, karteSent = now, string(body)
	}
	karteMu.Unlock()
	if !due {
		return
	}
	b, _ := json.Marshal(k)
	if err := rm.PutBytes(ctx, ".cobis/karte.json", b); err != nil {
		logf("Karte ablegen: %v", err)
		karteMu.Lock()
		kartePut = time.Time{}
		karteMu.Unlock()
		return
	}
	// alle Unterkonten (oberste Ordner), auch die ohne laufende Übertragung
	if es, err := rm.List(ctx, ""); err == nil {
		for _, e := range es {
			if e.Dir && !strings.HasPrefix(e.Name, ".") && !contains(tops, e.Name) && !contains(rels, e.Name) { // Übertragung direkt oben: kein Unterkonto
				tops = append(tops, e.Name)
			}
		}
	}
	hk := *k
	hk.Rechner = ""                     // Helfer brauchen den Rechnernamen nicht
	hk.Ort = Standort{Name: k.Ort.Name} // … und nicht die Koordinaten
	hk.Stationen = append([]KarteStation(nil), k.Stationen...)
	for i := range hk.Stationen { // Belegung nur auf 0,1 GB genau
		hk.Stationen[i].Bytes = hk.Stationen[i].Bytes / 1e8 * 1e8
	}
	hb, _ := json.Marshal(hk)
	for _, t := range tops {
		if err := rm.PutBytes(ctx, path.Join(t, ".cobis-karte.json"), hb); err != nil {
			logf("Karte für %s ablegen: %v", t, err)
		}
	}
}

// ---- Sender ----

// apiKarteSender: Karte aus dem eigenen Unterkonto + eigenes Tempo live.
func apiKarteSender(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	c := loadConfig()
	karteMu.Lock()
	poll := now.Sub(karteSPoll) >= time.Minute
	if poll {
		karteSPoll = now
	}
	k := karteSDat
	karteMu.Unlock()
	if poll && !c.Cloud.Empty() {
		go fetchSenderKarte(c.Cloud)
	}
	out := Karte{Zeit: now.Format(time.RFC3339), Ort: standardOrt}
	if k != nil {
		out = *k
		out.Rechner = ""
		out.Stationen = append([]KarteStation(nil), k.Stationen...)
		if t, err := time.Parse(time.RFC3339, k.Zeit); err != nil || now.Sub(t) > karteMaxAlter {
			out.Alt, out.Laedt, out.DlMBs = true, false, 0
			for i := range out.Stationen {
				out.Stationen[i].UpMBs = 0 // altes Tempo nicht als laufend zeigen
			}
		}
	}
	own := []string{}
	if c.StationCode != "" {
		own = append(own, normStation(c.StationCode))
	}
	for _, s := range c.Stations {
		if n := normStation(s.Code); !contains(own, n) {
			own = append(own, n)
		}
	}
	out.Eigene = own
	// eigenes Hochladen live (nicht erst über den Empfänger)
	js := job.Status()
	if js.Transfer && js.Phase == "convert" && js.UpRate > 0 && job.Running() {
		job.mu.Lock()
		stn := normStation(job.meta.Station)
		job.mu.Unlock()
		if stn == "" && len(own) > 0 {
			stn = own[0]
		}
		set := false
		for i := range out.Stationen {
			if out.Stationen[i].Station == stn {
				out.Stationen[i].UpMBs, set = round3(js.UpRate), true
			}
		}
		if !set && stn != "" {
			out.Stationen = append(out.Stationen, KarteStation{Station: stn, UpMBs: round3(js.UpRate)})
		}
	}
	okJSON(w, out)
}

func fetchSenderKarte(a Access) {
	rm, err := openRemote(a)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var b bytes.Buffer
	err = rm.Get(ctx, ".cobis-karte.json", &b)
	if errors.Is(err, errNotFound) {
		return // Empfänger hat (noch) keine Karte abgelegt
	}
	if err != nil {
		return
	}
	var k Karte
	if json.Unmarshal(b.Bytes(), &k) == nil {
		karteMu.Lock()
		karteSDat = &k
		karteMu.Unlock()
	}
}

// setOrt: Ort dieses Empfänger-Rechners speichern (leerer Name = zurück auf Freiburg).
func setOrt(o Standort) error {
	o.Name = strings.TrimSpace(o.Name)
	recvCfgMu.Lock()
	defer recvCfgMu.Unlock()
	c := loadRecvConfig()
	if o.Name == "" {
		c.Ort = nil
	} else {
		if o.Lon == 0 && o.Lat == 0 { // ab der Anordnung ohne Karte genügt der Name
			o.Lon, o.Lat = standardOrt.Lon, standardOrt.Lat
		}
		if !o.valid() {
			return errors.New("Ort liegt außerhalb der Karte")
		}
		if len([]rune(o.Name)) > 40 {
			o.Name = string([]rune(o.Name)[:40])
		}
		c.Ort = &o
	}
	karteMu.Lock()
	kartePut = time.Time{} // gleich neu ablegen
	karteMu.Unlock()
	return saveRecvConfig(c)
}
