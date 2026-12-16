package main

import (
	"archive/tar"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// engineScanner is a scanner talking to a fake engine that holds files
func engineScanner(t *testing.T, files map[string]string, digest string) *imageScanner {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/archive"):
			body, ok := files[r.URL.Query().Get("path")]
			if !ok {
				http.Error(w, "no such file", http.StatusNotFound)
				return
			}
			tw := tar.NewWriter(w)
			_ = tw.WriteHeader(&tar.Header{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
			_, _ = io.WriteString(tw, body)
			_ = tw.Close()
		case strings.HasPrefix(r.URL.Path, "/distribution/"):
			if digest == "" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"Descriptor":{"digest":"`+digest+`"}}`)
		case strings.HasPrefix(r.URL.Path, "/images/"):
			_, _ = io.WriteString(w, `{"Created":"2026-01-02T03:04:05Z","Size":1048576,"Architecture":"amd64","RepoDigests":["nginx@sha256:aaa"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	a := &agent{cfg: config{imagePackages: true, imageUpdates: true}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s := newImageScanner(a)
	s.d.sock = "fake"
	s.d.client = &http.Client{Transport: rewrite{u.Host}}
	return s
}

type rewrite struct{ host string }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = r.host
	return http.DefaultTransport.RoundTrip(req)
}

func TestImageScanDebian(t *testing.T) {
	s := engineScanner(t, map[string]string{
		"/usr/lib/os-release": "PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nID=debian\nVERSION_ID=\"12\"\n",
		"/var/lib/dpkg/status": "Package: libssl3\nStatus: install ok installed\nSource: openssl\nVersion: 3.0.11-1\nDescription: x\n more: text\n\n" +
			"Package: bsdutils\nStatus: install ok installed\nSource: util-linux (2.38.1-5)\nVersion: 1:2.38.1-5\n\n" +
			"Package: gone\nStatus: deinstall ok config-files\nVersion: 1\n",
	}, "sha256:bbb")
	img, err := s.scan(context.Background(), "abc", imageUse{name: "nginx:1.27", container: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []agentapi.ImagePackage{{Name: "openssl", Version: "3.0.11-1"}, {Name: "util-linux", Version: "2.38.1-5"}}
	if img.Ecosystem != "Debian:12" || !reflect.DeepEqual(img.Packages, want) || img.Update != "newer" || img.Bytes != 1<<20 {
		t.Fatalf("%+v", img)
	}
}

func TestImageScanAlpineAndUnknown(t *testing.T) {
	s := engineScanner(t, map[string]string{
		"/etc/os-release":       "ID=alpine\nVERSION_ID=3.19.1\n",
		"/lib/apk/db/installed": "P:libcrypto3\nV:3.1.4-r5\no:openssl\n\nP:libssl3\nV:3.1.4-r5\no:openssl\n\nP:musl\nV:1.2.4-r2\n",
	}, "sha256:aaa")
	img, err := s.scan(context.Background(), "abc", imageUse{name: "nginx:alpine", container: "c1"})
	if err != nil || img.Ecosystem != "Alpine:v3.19" || len(img.Packages) != 2 || img.Update != "current" {
		t.Fatalf("%+v %v", img, err)
	}

	s = engineScanner(t, nil, "")
	img, err = s.scan(context.Background(), "abc", imageUse{name: "scratchy", container: "c1"})
	if err != nil || len(img.Packages) != 0 || img.PackagesNote == "" || img.Update != "unknown" || img.UpdateNote == "" {
		t.Fatalf("%+v %v", img, err)
	}
	if st, _ := s.update(context.Background(), "nginx@sha256:aaa", []string{"x"}); st != "pinned" {
		t.Errorf("digest: %s", st)
	}
	if st, _ := s.update(context.Background(), "mine:dev", nil); st != "local" {
		t.Errorf("built here: %s", st)
	}
}

func TestReplacedContainerEvents(t *testing.T) {
	one := 1
	was := ctrState{name: "web", image: "shop:1", imageID: strings.Repeat("a", 64), state: "running"}
	now := ctrState{name: "web", image: "shop:2", imageID: strings.Repeat("b", 64), state: "exited", exit: &one, started: "2026-01-01T00:00:00Z", finished: "2026-01-01T00:00:05Z"}
	evs := replacedEvents(was, now)
	if len(evs) != 2 || evs[0].Kind != "deployed" || evs[0].Detail != "shop:1 → shop:2" || evs[1].Kind != "exited" || evs[1].At != now.finished {
		t.Fatalf("%+v", evs)
	}
	now.image, now.state = "shop:1", "running"
	if evs = replacedEvents(was, now); len(evs) != 1 || evs[0].Detail != "shop:1 (aaaaaaaaaaaa) → shop:1 (bbbbbbbbbbbb)" {
		t.Fatalf("moved tag: %+v", evs)
	}
	now.imageID = was.imageID
	if evs = replacedEvents(was, now); len(evs) != 1 || evs[0].Kind != "recreated" {
		t.Fatalf("same image: %+v", evs)
	}
}

func TestContainerDetailsHideValues(t *testing.T) {
	var in inspected
	in.Path, in.Args = "app", []string{"--password=hunter2"}
	in.Config.Env = []string{"DB_PASSWORD=hunter2", "A=b"}
	in.HostConfig.RestartPolicy.Name, in.HostConfig.RestartPolicy.MaximumRetryCount = "on-failure", 3
	d := containerDetails(in, true, false)
	if !reflect.DeepEqual(d.Env, []string{"A", "DB_PASSWORD"}) || strings.Contains(d.Command, "hunter2") || d.RestartPolicy != "on-failure:3" {
		t.Fatalf("%+v", d)
	}
	if !reflect.DeepEqual(d.Risks, []string{"runs as root"}) {
		t.Errorf("risks %v", d.Risks)
	}
}

func TestContainerOfPID(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	id := strings.Repeat("0123456789abcdef", 4)
	for pid, body := range map[string]string{"7": "0::/system.slice/docker-" + id + ".scope\n", "8": "0::/init.scope\n"} {
		if err := os.MkdirAll(filepath.Join(root, pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, pid, "cgroup"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := containerOfPID(7); got != id {
		t.Errorf("in a container: %q", got)
	}
	if got := containerOfPID(8) + containerOfPID(9); got != "" {
		t.Errorf("on the host: %q", got)
	}
}
