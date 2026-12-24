package main

// Cloud-Übersicht (ab 0.8.7): Was liegt gerade im Cloud-Speicher? Ralphs Empfänger
// zählt alle 5 Minuten durch und meldet das Ergebnis mit nach .cobis/empfaenger.json;
// der Beobachter zeigt es von dort an. Nur lesen – hier wird nichts gelöscht.

import (
	"context"
	"encoding/xml"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

type CloudItem struct {
	Key     string `json:"key"`
	Station string `json:"station"`
	Audio   int    `json:"audio"`
	Logs    int    `json:"logs"`
	Bytes   int64  `json:"bytes"`
	AudioB  int64  `json:"audio_bytes"`        // nur Tondaten (für die Farbe der Cloud-Ansicht)
	Oldest  string `json:"aelteste,omitempty"` // RFC3339
}

type CloudInfo struct {
	Zeit   string      `json:"zeit"`
	Stand  string      `json:"stand,omitempty"` // Zeitpunkt der Zählung (RFC3339, ab 0.9.26)
	Quota  int64       `json:"quota"`           // 0 = unbekannt
	Tarif  bool        `json:"tarif,omitempty"` // Quota aus dem Tarif, nicht von der Cloud gemeldet
	Used   int64       `json:"used"`
	System int64       `json:"system"`
	Items  []CloudItem `json:"items"`
}

var lastSurvey time.Time

// surveyCloud: höchstens alle 5 Minuten (force: sofort).
func (r *Receiver) surveyCloud(cfg RecvConfig, force bool) {
	if !force && time.Since(lastSurvey) < 5*time.Minute {
		return
	}
	lastSurvey = time.Now()
	rm, err := openRemote(cfg.Cloud)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rels, err := findCloudSessions(ctx, rm)
	if err != nil {
		return
	}
	ci := &CloudInfo{Zeit: time.Now().Format("15:04"), Stand: time.Now().Format(time.RFC3339)}
	var sum int64
	for _, rel := range rels {
		it := CloudItem{Key: path.Base(rel), Station: strings.SplitN(path.Base(rel), "_", 2)[0]}
		var oldest time.Time
		for p, e := range listTree(ctx, rm, rel, 4) {
			it.Bytes += e.Size
			if strings.HasPrefix(p, "audio/") {
				it.Audio++
				it.AudioB += e.Size
				if !e.MTime.IsZero() && (oldest.IsZero() || e.MTime.Before(oldest)) {
					oldest = e.MTime
				}
			} else {
				it.Logs++
			}
		}
		if !oldest.IsZero() {
			it.Oldest = oldest.Format(time.RFC3339)
		}
		sum += it.Bytes
		ci.Items = append(ci.Items, it)
	}
	for _, e := range listTree(ctx, rm, ".cobis", 2) {
		ci.System += e.Size
	}
	sort.Slice(ci.Items, func(a, b int) bool { return ci.Items[a].Bytes > ci.Items[b].Bytes })
	ci.Used = sum + ci.System
	if d, ok := rm.(*davRemote); ok {
		if used, avail, err := d.quota(ctx); err == nil && used+avail > 0 {
			ci.Used, ci.Quota = used, used+avail
		}
	}
	if ci.Quota == 0 { // Hetzner meldet keine Gesamtgröße → Tarif (Standard BX11 = 1 TB)
		tb := cfg.CloudTB
		if tb <= 0 {
			tb = 1
		}
		ci.Quota, ci.Tarif = int64(tb*1e12), true
	}
	r.mu.Lock()
	r.cloud = ci
	r.mu.Unlock()
}

// quota: RFC 4331 (quota-used-bytes / quota-available-bytes) am Wurzelordner.
func (d *davRemote) quota(ctx context.Context) (int64, int64, error) {
	body := `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:quota-used-bytes/><d:quota-available-bytes/></d:prop></d:propfind>`
	resp, err := d.do(ctx, "PROPFIND", d.url("", true), strings.NewReader(body), int64(len(body)), map[string]string{"Depth": "0", "Content-Type": "application/xml"})
	if err != nil {
		return 0, 0, err
	}
	defer drain(resp)
	if resp.StatusCode != 207 {
		return 0, 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var ms struct {
		R []struct {
			P []struct {
				Prop struct {
					Used  string `xml:"quota-used-bytes"`
					Avail string `xml:"quota-available-bytes"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return 0, 0, err
	}
	for _, r := range ms.R {
		for _, p := range r.P {
			u, e1 := strconv.ParseInt(strings.TrimSpace(p.Prop.Used), 10, 64)
			a, e2 := strconv.ParseInt(strings.TrimSpace(p.Prop.Avail), 10, 64)
			if e1 == nil && e2 == nil {
				return u, a, nil
			}
		}
	}
	return 0, 0, fmt.Errorf("keine Quota-Angaben")
}
