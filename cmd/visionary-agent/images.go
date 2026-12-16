package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// imageScanner looks at each image in use about once a day: its size and
// age, its distribution's packages, and whether the registry has another
// image behind the same tag. Everything goes through the engine's API: the
// package list is copied out of a container, and the engine asks the registry.
type imageScanner struct {
	a *agent
	d *dockerCollector // its own, so the main loop's needs no lock

	mu   sync.Mutex
	used map[string]imageUse // by image ID
	out  []agentapi.ContainerImage

	scanned map[string]time.Time // only run touches it
}

type imageUse struct{ name, container string }

const (
	imageEvery     = 24 * time.Hour
	imagesPerSend  = 5
	maxPackages    = 5000
	maxPackageFile = 32 << 20
)

func newImageScanner(a *agent) *imageScanner {
	return &imageScanner{a: a, d: newDockerCollector(a, a.cfg.docker), used: map[string]imageUse{}, scanned: map[string]time.Time{}}
}

// use notes the images of this report's containers
func (s *imageScanner) use(all []listed, details map[string]inspected) {
	used := map[string]imageUse{}
	for _, c := range all {
		in, ok := details[c.ID]
		id := imageID(in.Image)
		if !ok || id == "" {
			continue
		}
		if _, have := used[id]; !have || c.State == "running" {
			used[id] = imageUse{name: fallbackStr(in.Config.Image, c.Image), container: c.ID}
		}
	}
	s.mu.Lock()
	s.used = used
	s.mu.Unlock()
}

// take hands a few scanned images to one report
func (s *imageScanner) take() []agentapi.ContainerImage {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := min(imagesPerSend, len(s.out))
	out := s.out[:n:n]
	s.out = s.out[n:]
	return out
}

func (s *imageScanner) run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.scanDue(ctx)
		}
	}
}

func (s *imageScanner) scanDue(ctx context.Context) {
	s.mu.Lock()
	used := s.used // replaced as a whole, never changed
	s.mu.Unlock()
	for id := range s.scanned {
		if _, ok := used[id]; !ok {
			delete(s.scanned, id)
		}
	}
	if len(used) == 0 || s.d.socket() == "" {
		return
	}
	for id, u := range used {
		if ctx.Err() != nil {
			return
		}
		if at, ok := s.scanned[id]; ok && time.Since(at) < imageEvery {
			continue
		}
		s.scanned[id] = time.Now()
		img, err := s.scan(ctx, id, u)
		if err != nil {
			s.a.once("image-scan", "image details unavailable", "image", u.name, "err", err)
			continue
		}
		s.mu.Lock()
		s.out = append(s.out, img)
		s.mu.Unlock()
	}
}

type inspectedImage struct {
	Created      string   `json:"Created"`
	Size         int64    `json:"Size"`
	Architecture string   `json:"Architecture"`
	RepoDigests  []string `json:"RepoDigests"`
}

func (s *imageScanner) scan(ctx context.Context, id string, u imageUse) (agentapi.ContainerImage, error) {
	var in inspectedImage
	if err := s.d.get(ctx, "/images/sha256:"+id+"/json", &in); err != nil {
		return agentapi.ContainerImage{}, err
	}
	img := agentapi.ContainerImage{ID: id, Name: u.name, Bytes: in.Size, Created: dockerTime(in.Created), Arch: in.Architecture, Update: "off"}
	if s.a.cfg.imageUpdates {
		img.Update, img.UpdateNote = s.update(ctx, u.name, in.RepoDigests)
	}
	if s.a.cfg.imagePackages {
		img.OS, img.Ecosystem, img.Packages, img.PackagesNote = s.packages(ctx, u.container)
	} else {
		img.PackagesNote = "Reading packages is off on this agent (VISIONARY_AGENT_IMAGE_PACKAGES)."
	}
	return img, nil
}

// update asks the registry, through the engine, what the tag points to now
func (s *imageScanner) update(ctx context.Context, name string, digests []string) (string, string) {
	switch {
	case strings.Contains(name, "@sha256:"):
		return "pinned", ""
	case strings.HasPrefix(name, "sha256:"):
		return "unknown", "The container was started from an image ID, not a tag."
	case len(digests) == 0:
		return "local", ""
	}
	var out struct {
		Descriptor struct {
			Digest string `json:"digest"`
		} `json:"Descriptor"`
	}
	if err := s.d.getWithin(ctx, 30*time.Second, 1<<20, "/distribution/"+name+"/json", &out); err != nil {
		return "unknown", clipRunes("The registry could not be asked: "+redact(err.Error()), 300)
	}
	if out.Descriptor.Digest == "" {
		return "unknown", "The registry named no digest."
	}
	for _, d := range digests {
		if strings.HasSuffix(d, "@"+out.Descriptor.Digest) {
			return "current", ""
		}
	}
	return "newer", ""
}

// packages reads the distribution and its installed packages from a container
func (s *imageScanner) packages(ctx context.Context, container string) (osName, ecosystem string, pkgs []agentapi.ImagePackage, note string) {
	var rel map[string]string
	read := false
	// /etc/os-release is often a link, which the engine copies as a link
	for _, p := range []string{"/usr/lib/os-release", "/etc/os-release"} {
		files, err := s.files(ctx, container, p)
		read = read || err == nil || errors.Is(err, errNoFile)
		if err == nil && len(files) > 0 && len(files[0]) > 0 {
			rel = osRelease(files[0])
			break
		}
	}
	if !read {
		return "", "", nil, "The image's files could not be read."
	}
	if rel == nil {
		return "", "", nil, "The image has no Linux distribution in it, so there are no system packages to check."
	}
	osName = clipRunes(fallbackStr(rel["PRETTY_NAME"], rel["ID"]), 128)
	ecosystem = osvEcosystem(rel)
	var paths []string
	parse := dpkgPackages
	switch {
	case strings.HasPrefix(ecosystem, "Alpine:"):
		paths, parse = []string{"/lib/apk/db/installed", "/usr/lib/apk/db/installed"}, apkPackages
	case ecosystem != "":
		// Distroless images keep one file per package in status.d
		paths = []string{"/var/lib/dpkg/status", "/var/lib/dpkg/status.d"}
	default:
		return osName, "", nil, "Only Debian, Ubuntu and Alpine packages can be checked."
	}
	for _, p := range paths {
		files, err := s.files(ctx, container, p)
		if err != nil {
			continue
		}
		if pkgs = parse(files); len(pkgs) > 0 {
			return osName, ecosystem, pkgs[:min(maxPackages, len(pkgs))], ""
		}
	}
	return osName, ecosystem, nil, "The image's package list could not be read."
}

var errNoFile = errors.New("no such file")

// files copies a file, or the files of a directory, out of a container
func (s *imageScanner) files(ctx context.Context, container, path string) ([][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://engine/containers/"+container+"/archive?path="+url.QueryEscape(path), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNoFile
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", path, resp.Status)
	}
	var out [][]byte
	tr := tar.NewReader(io.LimitReader(resp.Body, maxPackageFile))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || strings.HasSuffix(h.Name, ".md5sums") {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
}

func osRelease(b []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

// osvEcosystem is what osv.dev calls the distribution, "" for others
func osvEcosystem(rel map[string]string) string {
	v := rel["VERSION_ID"]
	if v == "" {
		return ""
	}
	parts := strings.Split(v, ".")
	switch rel["ID"] {
	case "debian":
		return "Debian:" + parts[0]
	case "alpine":
		if len(parts) >= 2 {
			return "Alpine:v" + parts[0] + "." + parts[1]
		}
	case "ubuntu":
		if strings.Contains(rel["VERSION"], "LTS") {
			return "Ubuntu:" + v + ":LTS"
		}
		return "Ubuntu:" + v
	}
	return ""
}

// stanzas calls f with the fields of each block; blank lines separate blocks
func stanzas(files [][]byte, f func(map[string]string)) {
	for _, b := range files {
		cur := map[string]string{}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, 4<<20)
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if len(cur) > 0 {
					f(cur)
					cur = map[string]string{}
				}
				continue
			}
			if line[0] == ' ' || line[0] == '\t' {
				continue
			}
			if k, v, ok := strings.Cut(line, ":"); ok {
				cur[k] = strings.TrimSpace(v)
			}
		}
		if len(cur) > 0 {
			f(cur)
		}
	}
}

// dpkgPackages are the source packages behind the installed ones, which is
// how vulnerabilities are filed
func dpkgPackages(files [][]byte) []agentapi.ImagePackage {
	set := map[agentapi.ImagePackage]bool{}
	stanzas(files, func(f map[string]string) {
		if st := f["Status"]; st != "" && !strings.HasSuffix(st, " installed") {
			return
		}
		p := agentapi.ImagePackage{Name: f["Package"], Version: f["Version"]}
		if src := f["Source"]; src != "" {
			name, ver, has := strings.Cut(src, " (")
			p.Name = name
			if has {
				p.Version = strings.TrimSuffix(ver, ")")
			}
		}
		addPackage(set, p)
	})
	return sortedPackages(set)
}

func apkPackages(files [][]byte) []agentapi.ImagePackage {
	set := map[agentapi.ImagePackage]bool{}
	stanzas(files, func(f map[string]string) {
		addPackage(set, agentapi.ImagePackage{Name: fallbackStr(f["o"], f["P"]), Version: f["V"]})
	})
	return sortedPackages(set)
}

func addPackage(set map[agentapi.ImagePackage]bool, p agentapi.ImagePackage) {
	if p.Name != "" && p.Version != "" {
		set[p] = true
	}
}

func sortedPackages(set map[agentapi.ImagePackage]bool) []agentapi.ImagePackage {
	out := make([]agentapi.ImagePackage, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Version < out[j].Version
	})
	return out
}
