package analytics

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

// The location and network databases may be set to a path on the server or to
// an http(s) URL. A URL is downloaded into a private folder of its own, checked
// as a real database of the right kind, and only then swapped in, so a bad
// download never replaces a working file. Changing or clearing the URL deletes
// the old file. Only files this code made (names matching geoFileRe) are ever
// touched in that folder.

// Downloaded unless an admin sets another file, or clears the setting.
const (
	defaultCityDB = "https://github.com/styropyr0/GeoLite.mmdb/releases/download/geolite2/GeoLite2-City.mmdb"
	defaultASNDB  = "https://github.com/styropyr0/GeoLite.mmdb/releases/download/geolite2/GeoLite2-ASN.mmdb"
)

const (
	geoMaxBytes = 512 << 20
	geoEvery    = 24 * time.Hour
	geoRetry    = time.Hour
)

type geoKind struct {
	name, key, label string
	accepts          func(dbType string) bool
}

var geoKinds = []geoKind{
	{"city", "geoip_city_db", "location", func(t string) bool {
		t = strings.ToLower(t)
		return strings.Contains(t, "city") || strings.Contains(t, "country")
	}},
	{"asn", "geoip_asn_db", "network", func(t string) bool { return strings.Contains(strings.ToLower(t), "asn") }},
}

// geoDL is one URL-backed database: what was asked for and what is on disk.
type geoDL struct {
	url     string
	file    string
	fetched time.Time
	checked time.Time
	retry   time.Time
	err     string
	busy    bool
}

var geoFileRe = regexp.MustCompile(`^(city|asn)-[0-9a-f]{16}-\d+\.(mmdb|part)$`)

func isGeoURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// geoDisplayURL drops the query, fragment and password: download links often carry
// a license key.
func geoDisplayURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid URL)"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

// cleanErr strips the URL net/http puts in its errors.
func cleanErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

func geoHash(setting string) string {
	h := sha256.Sum256([]byte(setting))
	return hex.EncodeToString(h[:8])
}

// geoDir is where downloads are kept: VISIONARY_DATA_DIR/geoip, else the
// user cache folder.
func (in *intelState) geoDir() string {
	if in.dir != "" {
		return in.dir
	}
	if d := strings.TrimSpace(os.Getenv("VISIONARY_DATA_DIR")); d != "" {
		return filepath.Join(d, "geoip")
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "visionary", "geoip")
}

// geoPath is the local file to open for a setting; in.mu must be held.
func (in *intelState) geoPath(name, setting string) string {
	setting = strings.TrimSpace(setting)
	if !isGeoURL(setting) {
		return setting
	}
	if d := in.dl[name]; d != nil && d.url == setting {
		return d.file
	}
	return ""
}

// removeGeoFiles deletes this kind's downloads except keep, and part-files
// left by an interrupted download.
func removeGeoFiles(dir, name, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !geoFileRe.MatchString(n) || !strings.HasPrefix(n, name+"-") {
			continue
		}
		p := filepath.Join(dir, n)
		if p == keep {
			continue
		}
		if strings.HasSuffix(n, ".part") {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) < time.Hour {
				continue
			}
		}
		_ = os.Remove(p)
	}
}

// newestGeoFile finds the download a previous run left for this URL.
func newestGeoFile(dir, name, hash string) (string, time.Time) {
	entries, _ := os.ReadDir(dir)
	var best string
	var at time.Time
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, name+"-"+hash+"-") || !strings.HasSuffix(n, ".mmdb") || !geoFileRe.MatchString(n) {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().After(at) {
			best, at = filepath.Join(dir, n), info.ModTime()
		}
	}
	return best, at
}

// syncGeoDBs brings the downloads in line with the settings: fetches what is
// missing or a day old, and deletes what no setting names any more.
func (s *Server) syncGeoDBs(ctx context.Context, force bool) {
	in := s.intel()
	in.dlMu.Lock()
	defer in.dlMu.Unlock()
	for _, k := range geoKinds {
		s.syncGeoDB(ctx, in, k, force)
	}
}

func (s *Server) syncGeoDB(ctx context.Context, in *intelState, k geoKind, force bool) {
	setting := strings.TrimSpace(s.conf(k.key))
	dir := in.geoDir()
	if !isGeoURL(setting) {
		in.mu.Lock()
		delete(in.dl, k.name)
		in.mu.Unlock()
		removeGeoFiles(dir, k.name, "")
		return
	}

	in.mu.Lock()
	d := in.dl[k.name]
	if d == nil || d.url != setting {
		d = &geoDL{url: setting}
		d.file, d.fetched = newestGeoFile(dir, k.name, geoHash(setting))
		d.checked = d.fetched
		in.dl[k.name] = d
	}
	keep, since, hasFile := d.file, d.fetched, d.file != ""
	due := !hasFile || time.Since(d.checked) > geoEvery
	wait := time.Now().Before(d.retry)
	in.mu.Unlock()

	removeGeoFiles(dir, k.name, keep)
	if !force && (!due || wait) {
		return
	}

	in.mu.Lock()
	d.busy = true
	in.mu.Unlock()
	path, modified, err := s.downloadGeoDB(ctx, k, setting, dir, since, hasFile)
	in.mu.Lock()
	d.busy = false
	switch {
	case err != nil:
		d.err, d.retry = err.Error(), time.Now().Add(geoRetry)
	case !modified:
		d.err, d.checked = "", time.Now()
	default:
		d.file, d.err, d.fetched, d.checked = path, "", time.Now(), time.Now()
		in.checked = time.Time{} // lookups open the new file at once
	}
	in.mu.Unlock()

	if err != nil {
		s.logger.Warn("security: database download failed", "database", k.label, "url", geoDisplayURL(setting), "err", err.Error())
		return
	}
	if modified {
		s.logger.Info("security: database downloaded", "database", k.label, "url", geoDisplayURL(setting))
		removeGeoFiles(dir, k.name, path)
	}
}

// downloadGeoDB fetches raw into dir and returns the finished file. A 304
// answer returns modified false.
func (s *Server) downloadGeoDB(ctx context.Context, k geoKind, raw, dir string, since time.Time, conditional bool) (string, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	cctx, cancel := context.WithTimeout(s.outboundCtx(ctx), 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", false, errors.New(cleanErr(err))
	}
	req.Header.Set("User-Agent", "Visionary database fetcher")
	if conditional && !since.IsZero() {
		req.Header.Set("If-Modified-Since", since.UTC().Format(http.TimeFormat))
	}
	client := &http.Client{Transport: strictTransport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
			return errors.New("refusing a redirect from https to http")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, errors.New(cleanErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && conditional {
		return "", false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("HTTP %s", resp.Status)
	}
	if resp.ContentLength > geoMaxBytes {
		return "", false, errors.New("the file is too large")
	}

	hash := geoHash(raw)
	raw1, err := os.CreateTemp(dir, k.name+"-"+hash+"-*.part")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(raw1.Name())
	n, err := io.Copy(raw1, io.LimitReader(resp.Body, geoMaxBytes+1))
	if err != nil {
		raw1.Close()
		return "", false, errors.New(cleanErr(err))
	}
	if n > geoMaxBytes {
		raw1.Close()
		return "", false, errors.New("the file is too large")
	}

	ready := raw1.Name()
	if head := make([]byte, 2); readAt(raw1, head) && head[0] == 0x1f && head[1] == 0x8b {
		unpacked, err := os.CreateTemp(dir, k.name+"-"+hash+"-*.part")
		if err != nil {
			raw1.Close()
			return "", false, err
		}
		defer os.Remove(unpacked.Name())
		err = unpackMMDB(raw1, unpacked)
		unpacked.Close()
		if err != nil {
			raw1.Close()
			return "", false, err
		}
		ready = unpacked.Name()
	}
	raw1.Close()

	r, err := maxminddb.Open(ready)
	if err != nil {
		return "", false, errors.New("not a MaxMind database file")
	}
	kind := r.Metadata.DatabaseType
	if !k.accepts(kind) {
		r.Close()
		return "", false, fmt.Errorf("this is a %s database, but a %s one is needed", kind, k.label)
	}
	err = r.Verify()
	r.Close()
	if err != nil {
		return "", false, errors.New("the database is damaged")
	}

	final := filepath.Join(dir, fmt.Sprintf("%s-%s-%d.mmdb", k.name, hash, time.Now().Unix()))
	if err := os.Rename(ready, final); err != nil {
		return "", false, err
	}
	return final, true, nil
}

func readAt(f *os.File, b []byte) bool {
	_, err := f.ReadAt(b, 0)
	return err == nil
}

// unpackMMDB writes the database inside a .gz, or inside a tar.gz as MaxMind
// serves it, to dst. Names inside the archive are never used as paths.
func unpackMMDB(src *os.File, dst io.Writer) error {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return errors.New("the download is not a valid archive")
	}
	defer gz.Close()
	br := bufio.NewReaderSize(gz, 1<<16)
	var from io.Reader = br
	if head, _ := br.Peek(512); len(head) >= 262 && string(head[257:262]) == "ustar" {
		tr := tar.NewReader(br)
		for {
			h, err := tr.Next()
			if err != nil {
				return errors.New("the archive holds no .mmdb file")
			}
			if h.Typeflag == tar.TypeReg && strings.HasSuffix(strings.ToLower(h.Name), ".mmdb") {
				from = tr
				break
			}
		}
	}
	n, err := io.Copy(dst, io.LimitReader(from, geoMaxBytes+1))
	if err != nil {
		return errors.New("the download is not a valid archive")
	}
	if n > geoMaxBytes {
		return errors.New("the file is too large")
	}
	return nil
}
