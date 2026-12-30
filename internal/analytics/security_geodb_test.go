package analytics

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

func buildMMDB(t *testing.T, dbType string) []byte {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: dbType, Languages: []string{"en"}, Description: map[string]string{"en": "test"}})
	if err != nil {
		t.Fatal(err)
	}
	_, nw, _ := net.ParseCIDR("8.8.8.0/24")
	rec := mmdbtype.Map{
		"autonomous_system_number":       mmdbtype.Uint32(15169),
		"autonomous_system_organization": mmdbtype.String("Example Net"),
		"country": mmdbtype.Map{"iso_code": mmdbtype.String("US"), "names": mmdbtype.Map{"en": mmdbtype.String("United States")}},
	}
	if err := w.Insert(nw, rec); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := w.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

func tarGz(t *testing.T, name string, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	tw.WriteHeader(&tar.Header{Name: "../../evil/" + name, Mode: 0o600, Size: int64(len(b)), Typeflag: tar.TypeReg})
	tw.Write(b)
	tw.Close()
	return gz(t, buf.Bytes())
}

func geoFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// Tests must not download the real databases.
func init() {
	confByKey["geoip_city_db"].Default = ""
	confByKey["geoip_asn_db"].Default = ""
}

func TestGeoDatabaseDefault(t *testing.T) {
	s := openTestDB(t)
	allowPrivateOutbound(t, s)
	in := s.intel()
	in.dir = filepath.Join(t.TempDir(), "geoip")
	city := buildMMDB(t, "GeoLite2-City")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(city) }))
	defer srv.Close()
	d := confByKey["geoip_city_db"]
	d.Default = srv.URL + "/city.mmdb"
	t.Cleanup(func() { d.Default = ""; closeIntel(in) })

	ctx := context.Background()
	s.syncGeoDBs(ctx, false)
	if g := s.lookupIP("8.8.8.8"); g.Country != "US" {
		t.Fatalf("nothing set should use the default: %+v", g)
	}
	// Cleared on purpose is not the same as never set.
	if err := s.writeSettings(ctx, map[string]string{settingConfig + "geoip_city_db": ""}); err != nil {
		t.Fatal(err)
	}
	if err := s.refreshLive(ctx); err != nil {
		t.Fatal(err)
	}
	closeIntel(in)
	s.syncGeoDBs(ctx, false)
	in.mu.Lock()
	in.checked = time.Time{}
	in.mu.Unlock()
	if g := s.lookupIP("8.8.8.8"); g.Country != "" {
		t.Fatalf("a cleared setting should turn lookups off: %+v", g)
	}
	if files := geoFiles(t, in.dir); len(files) != 0 {
		t.Fatalf("clearing should delete the download, got %v", files)
	}
}

func TestGeoDatabaseDownload(t *testing.T) {
	s := openTestDB(t)
	allowPrivateOutbound(t, s)
	in := s.intel()
	in.dir = filepath.Join(t.TempDir(), "geoip")
	// Something unrelated in the folder must never be touched.
	if err := os.MkdirAll(in.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(in.dir, "notes.txt")
	os.WriteFile(keep, []byte("mine"), 0o600)

	asn, city := buildMMDB(t, "GeoLite2-ASN"), buildMMDB(t, "GeoLite2-City")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/asn.mmdb":
			w.Write(asn)
		case "/asn2.mmdb.gz":
			w.Write(gz(t, asn))
		case "/city.tar.gz":
			w.Write(tarGz(t, "GeoLite2-City.mmdb", city))
		case "/junk":
			w.Write([]byte("<html>not a database</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	set := func(key, v string) {
		t.Helper()
		if err := s.writeSettings(context.Background(), map[string]string{settingConfig + key: v}); err != nil {
			t.Fatal(err)
		}
		if err := s.refreshLive(context.Background()); err != nil {
			t.Fatal(err)
		}
		in.mu.Lock()
		in.checked = in.checked.Add(-time.Minute)
		in.mu.Unlock()
	}
	ctx := context.Background()
	t.Cleanup(func() { closeIntel(in) })
	sync := func(force bool) {
		s.syncGeoDBs(ctx, force)
		in.mu.Lock()
		in.checked = time.Time{}
		in.mu.Unlock()
	}

	// A URL is downloaded and used.
	set("geoip_asn_db", srv.URL+"/asn.mmdb?license_key=SECRET")
	sync(false)
	if g := s.lookupIP("8.8.8.8"); g.ASN != 15169 || g.Org != "Example Net" {
		t.Fatalf("lookup after download: %+v dl=%+v", g, in.dl["asn"])
	}
	files := geoFiles(t, in.geoDir())
	if len(files) != 2 {
		t.Fatalf("want the download and notes.txt, got %v", files)
	}
	first := in.dl["asn"].file

	// A second pass within a day downloads nothing.
	n := hits.Load()
	sync(false)
	if hits.Load() != n {
		t.Fatal("fetched again before it was due")
	}

	// Changing the URL deletes the old file and uses the new one.
	set("geoip_asn_db", srv.URL+"/asn2.mmdb.gz")
	sync(false)
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("old file should be gone: %v", err)
	}
	if g := s.lookupIP("8.8.8.8"); g.ASN != 15169 {
		t.Fatalf("lookup after URL change: %+v", g)
	}

	// A tar.gz is unpacked without trusting names inside it.
	set("geoip_city_db", srv.URL+"/city.tar.gz")
	sync(false)
	if g := s.lookupIP("8.8.8.8"); g.Country != "US" {
		t.Fatalf("city lookup: %+v", g)
	}
	if _, err := os.Stat(filepath.Join(in.dir, "..", "evil")); err == nil {
		t.Fatal("archive name escaped the folder")
	}

	// A wrong kind or junk never replaces a working file.
	good := in.dl["city"].file
	set("geoip_city_db", srv.URL+"/asn.mmdb")
	sync(false)
	if d := in.dl["city"]; d.file != "" || !strings.Contains(d.err, "location") {
		t.Fatalf("an ASN file in the location slot should be refused: %+v", d)
	}
	if _, err := os.Stat(good); !os.IsNotExist(err) {
		t.Fatal("the previous URL's file should be deleted on change")
	}
	set("geoip_city_db", srv.URL+"/junk")
	sync(false)
	if d := in.dl["city"]; d.file != "" || d.err == "" {
		t.Fatalf("junk should be refused: %+v", d)
	}
	if strings.Contains(in.dl["city"].err, "SECRET") {
		t.Fatal("error leaks the URL")
	}

	// A missing file keeps the last good one while the error is shown.
	set("geoip_asn_db", srv.URL+"/asn2.mmdb.gz")
	sync(false)
	current := in.dl["asn"].file
	srv.Config.Handler = http.NotFoundHandler()
	sync(true)
	if d := in.dl["asn"]; d.file != current || d.err == "" {
		t.Fatalf("a failed refresh must keep the good file: %+v", d)
	}

	// Clearing the settings deletes the downloads, and only those.
	set("geoip_asn_db", "")
	set("geoip_city_db", "")
	sync(false)
	if files := geoFiles(t, in.dir); len(files) != 1 || files[0] != "notes.txt" {
		t.Fatalf("clearing should leave only unrelated files, got %v", files)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal(err)
	}
}

func TestGeoDatabaseLocalPathUnchanged(t *testing.T) {
	s := openTestDB(t)
	in := s.intel()
	in.dir = filepath.Join(t.TempDir(), "geoip")
	p := filepath.Join(t.TempDir(), "asn.mmdb")
	os.WriteFile(p, buildMMDB(t, "DBIP-ASN-Lite"), 0o600)
	if err := s.writeSettings(context.Background(), map[string]string{settingConfig + "geoip_asn_db": p}); err != nil {
		t.Fatal(err)
	}
	if err := s.refreshLive(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeIntel(in) })
	s.syncGeoDBs(context.Background(), false)
	if g := s.lookupIP("8.8.8.8"); g.ASN != 15169 {
		t.Fatalf("path setting should still work: %+v", g)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("a local path must never be deleted")
	}
}

func closeIntel(in *intelState) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.city.open("")
	in.asn.open("")
}

func TestTravelPoint(t *testing.T) {
	city := geoInfo{Country: "IN", CountryName: "India", City: "Thrissur", Lat: 10.5, Lon: 76.2, HasLoc: true, Accuracy: 50}
	if !travelPoint(city) {
		t.Fatal("a city-level place should count for travel")
	}
	country := geoInfo{Country: "IN", CountryName: "India", Lat: 21.9, Lon: 77.9, HasLoc: true, Accuracy: 1000}
	if travelPoint(country) {
		t.Fatal("a country's centre must not count for travel")
	}
	wide := city
	wide.Accuracy = 500
	if travelPoint(wide) {
		t.Fatal("a place that may be 500 km off must not count for travel")
	}
}
