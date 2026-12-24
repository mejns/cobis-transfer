package main

// Cloud-Speicher für die Übertragung (WebDAV, z. B. Hetzner Storage Box).
//
// Zugang = Adresse + Benutzer + Passwort (+ optionaler Unterordner). Er wird als
// „Zugangscode“ weitergegeben (COBIS-… = base64 eines kleinen JSON), damit Helfer nur
// eine Zeile einfügen müssen. Jede Station bekommt eigene Zugangsdaten (Unterkonto),
// Ralph den Hauptzugang, der alle Stationsordner sieht.
//
// Hochgeladen wird jede Datei erst als „<name>.part“ und danach umbenannt – eine Datei
// mit dem endgültigen Namen ist also immer vollständig.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Access struct {
	URL  string `json:"u"`
	User string `json:"n"`
	Pass string `json:"p"`
	Base string `json:"o,omitempty"` // Unterordner im Speicher (optional)
	Name string `json:"s,omitempty"` // Bezeichnung, z. B. Station (nur zur Anzeige)
}

func (a Access) Empty() bool { return strings.TrimSpace(a.URL) == "" }

const codePrefix = "COBIS-"

func (a Access) Code() string {
	b, _ := json.Marshal(a)
	return codePrefix + base64.RawURLEncoding.EncodeToString(b)
}

func parseCode(code string) (Access, error) {
	c := strings.Join(strings.Fields(code), "") // Zeilenumbrüche/Leerzeichen beim Kopieren
	if !strings.HasPrefix(strings.ToUpper(c), codePrefix) {
		return Access{}, fmt.Errorf("%s", tr("das ist kein CoBiS-Zugangscode (er beginnt mit „COBIS-“)", "this is not a CoBiS access code (it starts with “COBIS-”)"))
	}
	b, err := base64.RawURLEncoding.DecodeString(c[len(codePrefix):])
	if err != nil {
		return Access{}, fmt.Errorf("%s", tr("Zugangscode unvollständig – bitte komplett kopieren", "access code incomplete – please copy all of it"))
	}
	var a Access
	if json.Unmarshal(b, &a) != nil || a.URL == "" {
		return Access{}, fmt.Errorf("%s", tr("Zugangscode ungültig", "access code invalid"))
	}
	return a, nil
}

type RemoteEntry struct {
	Name  string
	Dir   bool
	Size  int64
	MTime time.Time
}

var errNotFound = errors.New("nicht gefunden")

type Remote interface {
	List(ctx context.Context, rel string) ([]RemoteEntry, error)
	Put(ctx context.Context, rel, local string, progress func(int64)) error
	PutBytes(ctx context.Context, rel string, data []byte) error
	Get(ctx context.Context, rel string, w io.Writer) error
	Delete(ctx context.Context, rel string) error
	MkdirAll(ctx context.Context, rel string) error
}

func openRemote(a Access) (Remote, error) {
	u := strings.TrimSpace(a.URL)
	if u == "" {
		return nil, fmt.Errorf("%s", tr("kein Cloud-Zugang eingerichtet", "no cloud access set up"))
	}
	// Nur für Tests: lokaler Ordner statt Server.
	if strings.HasPrefix(u, "file://") {
		return &dirRemote{root: filepath.Join(filepath.FromSlash(strings.TrimPrefix(u, "file://")), filepath.FromSlash(a.Base))}, nil
	}
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" {
		return nil, fmt.Errorf(tr("Cloud-Adresse ungültig: %s", "invalid cloud address: %s"), u)
	}
	p := strings.TrimRight(pu.Path, "/")
	if b := strings.Trim(a.Base, "/"); b != "" {
		p += "/" + b
	}
	pu.Path = p
	// Je Zugang eine gemeinsame Verbindung (Hetzner: max. 10 Verbindungen je Box) – sonst
	// öffnen Durchlauf, Sperre, Lebenszeichen und Veröffentlichen je eigene Verbindungen.
	key := pu.String() + "\x00" + a.User + "\x00" + a.Pass
	remotesMu.Lock()
	defer remotesMu.Unlock()
	if d, ok := remotes[key]; ok {
		return d, nil
	}
	d := &davRemote{base: pu, user: a.User, pass: a.Pass, made: map[string]bool{},
		hc: &http.Client{Timeout: 0,
			// keinen Umleitungen folgen: Go machte aus PUT/MOVE/DELETE/MKCOL bei 301/302 ein GET,
			// dessen 200 als Erfolg galt (ab 0.9.26) – 3xx wird jetzt als Fehler sichtbar
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
				DialContext: (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext, TLSHandshakeTimeout: 30 * time.Second,
				ResponseHeaderTimeout: 2 * time.Minute, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 4, MaxConnsPerHost: 4}}}
	remotes[key] = d
	return d, nil
}

var (
	remotesMu sync.Mutex
	remotes   = map[string]*davRemote{}
)

// putAtomic: kleine Datei so hochladen, dass Leser nie eine halb geschriebene Fassung sehen
// (erst .part, dann umbenennen).
func putAtomic(ctx context.Context, rm Remote, rel string, data []byte) error {
	f, err := os.CreateTemp("", "cobis-*.tmp")
	if err != nil {
		return rm.PutBytes(ctx, rel, data)
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return rm.PutBytes(ctx, rel, data)
	}
	return rm.Put(ctx, rel, f.Name(), nil)
}

// ---------- WebDAV ----------

type davRemote struct {
	base       *url.URL
	user, pass string
	hc         *http.Client
	mu         sync.Mutex
	made       map[string]bool
}

func (d *davRemote) url(rel string, dir bool) string {
	u := *d.base
	parts := []string{}
	for _, p := range strings.Split(strings.Trim(filepath.ToSlash(rel), "/"), "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	u.Path = d.base.Path + "/" + strings.Join(parts, "/")
	if dir && !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return u.String()
}

func (d *davRemote) do(ctx context.Context, method, u string, body io.Reader, size int64, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 && body != nil {
		req.ContentLength = size
	}
	req.SetBasicAuth(d.user, d.pass)
	req.Header.Set("User-Agent", "CoBiS-Transfer/"+appVersion)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf(tr("Cloud nicht erreichbar: %w", "cloud not reachable: %w"), err)
	}
	// Ordner ohne „/“ am Ende: manche WebDAV-Server leiten auf dieselbe Adresse mit „/“ um.
	// Genau diesen Fall einmal mit derselben Methode wiederholen (ohne Inhalt); alle anderen
	// Umleitungen bleiben Fehler (ab 0.9.26)
	if (resp.StatusCode == 301 || resp.StatusCode == 302 || resp.StatusCode == 307 || resp.StatusCode == 308) && body == nil {
		if loc, lerr := resp.Location(); lerr == nil && loc.String() == strings.TrimSuffix(u, "/")+"/" && !strings.HasSuffix(u, "/") {
			drain(resp)
			return d.do(ctx, method, loc.String(), nil, -1, hdr)
		}
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		resp.Body.Close()
		return nil, fmt.Errorf(tr("Cloud-Zugang abgelehnt (Benutzer/Passwort prüfen, HTTP %d)", "cloud access denied (check user/password, HTTP %d)"), resp.StatusCode)
	}
	if resp.StatusCode == 507 {
		resp.Body.Close()
		return nil, fmt.Errorf("%s", tr("Cloud-Speicher ist voll", "cloud storage is full"))
	}
	return resp, nil
}

func drain(r *http.Response) {
	io.Copy(io.Discard, io.LimitReader(r.Body, 1<<16))
	r.Body.Close()
}

type davMultistatus struct {
	Responses []struct {
		Href  string `xml:"href"`
		Props []struct {
			Prop struct {
				Size     string `xml:"getcontentlength"`
				Modified string `xml:"getlastmodified"`
				Type     struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
			} `xml:"prop"`
			Status string `xml:"status"`
		} `xml:"propstat"`
	} `xml:"response"`
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/><d:getlastmodified/></d:prop></d:propfind>`

func (d *davRemote) List(ctx context.Context, rel string) ([]RemoteEntry, error) {
	u := d.url(rel, true)
	resp, err := d.do(ctx, "PROPFIND", u, strings.NewReader(propfindBody), int64(len(propfindBody)), map[string]string{"Depth": "1", "Content-Type": "application/xml"})
	if err != nil {
		return nil, err
	}
	defer drain(resp)
	if resp.StatusCode == 404 {
		return nil, errNotFound
	}
	if resp.StatusCode != 207 {
		return nil, fmt.Errorf(tr("Ordner %q nicht lesbar (HTTP %d)", "folder %q not readable (HTTP %d)"), rel, resp.StatusCode)
	}
	var ms davMultistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf(tr("Antwort der Cloud unlesbar: %w", "unreadable answer from the cloud: %w"), err)
	}
	self, _ := url.Parse(u)
	selfPath := strings.TrimRight(self.Path, "/")
	var out []RemoteEntry
	for _, r := range ms.Responses {
		hu, err := url.Parse(r.Href)
		if err != nil {
			continue
		}
		hp := strings.TrimRight(hu.Path, "/")
		if hp == selfPath || hp == "" {
			continue
		}
		e := RemoteEntry{Name: path.Base(hp)}
		for _, ps := range r.Props {
			if ps.Status != "" && !strings.Contains(ps.Status, " 200") {
				continue
			}
			if ps.Prop.Type.Collection != nil {
				e.Dir = true
			}
			if n, err := strconv.ParseInt(strings.TrimSpace(ps.Prop.Size), 10, 64); err == nil {
				e.Size = n
			}
			if t, err := http.ParseTime(ps.Prop.Modified); err == nil {
				e.MTime = t
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func (d *davRemote) MkdirAll(ctx context.Context, rel string) error {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" || rel == "." {
		return nil
	}
	cur := ""
	for _, p := range strings.Split(rel, "/") {
		cur = path.Join(cur, p)
		d.mu.Lock()
		done := d.made[cur]
		d.mu.Unlock()
		if done {
			continue
		}
		resp, err := d.do(ctx, "MKCOL", d.url(cur, true), nil, -1, nil)
		if err != nil {
			return err
		}
		drain(resp)
		if resp.StatusCode == 409 || resp.StatusCode == 404 { // Elternordner inzwischen weg: Merker verwerfen
			d.forgetDirs(path.Dir(cur))
		}
		// 201 angelegt, 405 existiert schon (manche Server: 301/409 bei vorhandenem Ordner)
		if resp.StatusCode != 201 && resp.StatusCode != 405 && resp.StatusCode != 301 {
			return fmt.Errorf(tr("Ordner %q kann in der Cloud nicht angelegt werden (HTTP %d)", "folder %q cannot be created in the cloud (HTTP %d)"), cur, resp.StatusCode)
		}
		d.mu.Lock()
		d.made[cur] = true
		d.mu.Unlock()
	}
	return nil
}

// forgetTree: Merker für rel und alles darunter verwerfen (nach dem Löschen eines Ordners).
func (d *davRemote) forgetTree(rel string) {
	rel = strings.Trim(rel, "/")
	d.mu.Lock()
	defer d.mu.Unlock()
	for k := range d.made {
		if k == rel || strings.HasPrefix(k, rel+"/") {
			delete(d.made, k)
		}
	}
}

// forgetDirs: Merker „Ordner schon angelegt“ für rel und alle Elternordner verwerfen.
func (d *davRemote) forgetDirs(rel string) {
	rel = strings.Trim(rel, "/")
	d.mu.Lock()
	defer d.mu.Unlock()
	for rel != "" && rel != "." {
		delete(d.made, rel)
		rel = path.Dir(rel)
	}
}

type progressReader struct {
	r  io.Reader
	fn func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 && p.fn != nil {
		p.fn(int64(n))
	}
	return n, err
}

func (d *davRemote) putReader(ctx context.Context, rel string, body io.Reader, size int64) error {
	if err := d.MkdirAll(ctx, path.Dir(filepath.ToSlash(rel))); err != nil {
		return err
	}
	resp, err := d.do(ctx, "PUT", d.url(rel, false), body, size, map[string]string{"Content-Type": "application/octet-stream"})
	if err != nil {
		return err
	}
	drain(resp)
	if resp.StatusCode == 404 || resp.StatusCode == 409 { // Ordner inzwischen weg: beim nächsten Versuch neu anlegen
		d.forgetDirs(path.Dir(filepath.ToSlash(rel)))
	}
	if resp.StatusCode != 201 && resp.StatusCode != 204 && resp.StatusCode != 200 {
		return fmt.Errorf(tr("Hochladen von %s fehlgeschlagen (HTTP %d)", "upload of %s failed (HTTP %d)"), path.Base(rel), resp.StatusCode)
	}
	return nil
}

func (d *davRemote) Put(ctx context.Context, rel, local string, progress func(int64)) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	part := rel + ".part"
	sent := int64(0)
	pr := &progressReader{r: f, fn: func(n int64) {
		sent += n
		if progress != nil {
			progress(n)
		}
	}}
	if err := d.putReader(ctx, part, pr, st.Size()); err != nil {
		if progress != nil && sent > 0 {
			progress(-sent) // abgebrochene Datei nicht als übertragen zählen
		}
		return err
	}
	uncount := func() { // Datei gilt erst nach dem Umbenennen als übertragen
		if progress != nil && sent > 0 {
			progress(-sent)
		}
	}
	resp, err := d.do(ctx, "MOVE", d.url(part, false), nil, -1, map[string]string{"Destination": d.url(rel, false), "Overwrite": "T"})
	if err != nil {
		uncount()
		return err
	}
	drain(resp)
	if resp.StatusCode == 201 || resp.StatusCode == 204 || resp.StatusCode == 200 {
		return nil
	}
	if resp.StatusCode == 405 || resp.StatusCode == 501 { // Server kann nicht umbenennen
		f.Seek(0, io.SeekStart)
		if err := d.putReader(ctx, rel, f, st.Size()); err != nil {
			uncount()
			return err
		}
		d.Delete(ctx, part)
		return nil
	}
	uncount()
	return fmt.Errorf(tr("Umbenennen von %s in der Cloud fehlgeschlagen (HTTP %d)", "renaming %s in the cloud failed (HTTP %d)"), path.Base(rel), resp.StatusCode)
}

func (d *davRemote) PutBytes(ctx context.Context, rel string, data []byte) error {
	return d.putReader(ctx, rel, bytes.NewReader(data), int64(len(data)))
}

func (d *davRemote) Get(ctx context.Context, rel string, w io.Writer) error {
	resp, err := d.do(ctx, "GET", d.url(rel, false), nil, -1, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return errNotFound
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf(tr("Herunterladen von %s fehlgeschlagen (HTTP %d)", "download of %s failed (HTTP %d)"), path.Base(rel), resp.StatusCode)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

func (d *davRemote) Delete(ctx context.Context, rel string) error {
	resp, err := d.do(ctx, "DELETE", d.url(rel, false), nil, -1, nil)
	if err != nil {
		return err
	}
	drain(resp)
	if resp.StatusCode == 404 || resp.StatusCode == 204 || resp.StatusCode == 200 || resp.StatusCode == 202 {
		d.forgetTree(rel)
		return nil
	}
	return fmt.Errorf(tr("Löschen von %s in der Cloud fehlgeschlagen (HTTP %d)", "deleting %s in the cloud failed (HTTP %d)"), path.Base(rel), resp.StatusCode)
}

// ---------- lokaler Ordner (nur Tests) ----------

type dirRemote struct{ root string }

func (r *dirRemote) p(rel string) string { return filepath.Join(r.root, filepath.FromSlash(rel)) }

func (r *dirRemote) List(ctx context.Context, rel string) ([]RemoteEntry, error) {
	ents, err := os.ReadDir(r.p(rel))
	if os.IsNotExist(err) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	var out []RemoteEntry
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, RemoteEntry{Name: e.Name(), Dir: e.IsDir(), Size: fi.Size(), MTime: fi.ModTime()})
	}
	return out, nil
}

func (r *dirRemote) MkdirAll(ctx context.Context, rel string) error {
	return os.MkdirAll(r.p(rel), 0o755)
}

func (r *dirRemote) Put(ctx context.Context, rel, local string, progress func(int64)) error {
	os.MkdirAll(filepath.Dir(r.p(rel)), 0o755)
	in, err := os.Open(local)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(r.p(rel) + ".part")
	if err != nil {
		return err
	}
	_, err = io.Copy(out, &progressReader{r: in, fn: progress})
	out.Close()
	if err != nil {
		return err
	}
	return os.Rename(r.p(rel)+".part", r.p(rel))
}

func (r *dirRemote) PutBytes(ctx context.Context, rel string, data []byte) error {
	os.MkdirAll(filepath.Dir(r.p(rel)), 0o755)
	return os.WriteFile(r.p(rel), data, 0o644)
}

func (r *dirRemote) Get(ctx context.Context, rel string, w io.Writer) error {
	f, err := os.Open(r.p(rel))
	if os.IsNotExist(err) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func (r *dirRemote) Delete(ctx context.Context, rel string) error {
	err := os.RemoveAll(r.p(rel))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// testRemote prüft Schreiben, Lesen und Löschen (Knopf „Verbindung prüfen“).
func testRemote(a Access) error {
	rm, err := openRemote(a)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := rm.List(ctx, ""); err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	name := ".cobis-test-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := rm.PutBytes(ctx, name, []byte("ok")); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := rm.Get(ctx, name, &b); err != nil || b.String() != "ok" {
		rm.Delete(ctx, name)
		if err == nil {
			err = fmt.Errorf("%s", tr("Testdatei kam verändert zurück", "test file came back changed"))
		}
		return err
	}
	return rm.Delete(ctx, name)
}
