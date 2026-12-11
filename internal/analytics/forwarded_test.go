package analytics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/styropyr0/visionary/internal/uptimecore"
)

func TestForwardedClient(t *testing.T) {
	cf := []netip.Prefix{netip.MustParsePrefix("173.245.48.0/20")}
	cases := []struct {
		name, peer string
		xff        []string
		trusted    []netip.Prefix
		want       string
	}{
		{"no header", "10.0.0.2", nil, nil, "10.0.0.2"},
		{"one proxy", "10.0.0.2", []string{"203.0.113.9"}, nil, "203.0.113.9"},
		{"client writes a fake first", "10.0.0.2", []string{"1.2.3.4, 203.0.113.9"}, nil, "203.0.113.9"},
		{"fake loopback", "10.0.0.2", []string{"127.0.0.1, 203.0.113.9"}, nil, "203.0.113.9"},
		{"two private proxies", "127.0.0.1", []string{"9.9.9.9, 203.0.113.9, 10.1.1.1"}, nil, "203.0.113.9"},
		{"split headers", "10.0.0.2", []string{"9.9.9.9", "203.0.113.9"}, nil, "203.0.113.9"},
		{"public CDN not listed", "10.0.0.2", []string{"203.0.113.9, 173.245.48.7"}, nil, "173.245.48.7"},
		{"public CDN listed", "10.0.0.2", []string{"203.0.113.9, 173.245.48.7"}, cf, "203.0.113.9"},
		{"direct caller writes the header", "198.51.100.4", []string{"10.9.9.9"}, nil, "198.51.100.4"},
		{"garbage stops the walk", "10.0.0.2", []string{"203.0.113.9, junk, 10.0.0.3"}, nil, "10.0.0.3"},
		{"all on the LAN", "10.0.0.2", []string{"192.168.1.20"}, nil, "192.168.1.20"},
	}
	for _, c := range cases {
		if got := forwardedClient(c.xff, c.peer, c.trusted); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestOutboundGuard(t *testing.T) {
	strict, local := outboundGuard(false), outboundGuard(true)
	for _, addr := range []string{"169.254.169.254:80", "[fe80::1]:80", "100.100.100.200:80", "[fd00:ec2::254]:80"} {
		if strict("tcp", addr, nil) == nil || local("tcp", addr, nil) == nil {
			t.Errorf("metadata %s should always be refused", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:80", "10.0.0.5:443", "[::1]:80"} {
		if strict("tcp", addr, nil) == nil {
			t.Errorf("%s should be refused by default", addr)
		}
		if err := local("tcp", addr, nil); err != nil {
			t.Errorf("%s should be allowed for local services: %v", addr, err)
		}
	}
	if err := strict("tcp", "203.0.113.9:443", nil); err != nil {
		t.Errorf("public address refused: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	c := &http.Client{Transport: strictTransport}
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, err := c.Do(req); !errors.Is(err, uptimecore.ErrBlockedAddress) {
		t.Fatalf("loopback webhook should be refused, got %v", err)
	}
	req, _ = http.NewRequestWithContext(withOutbound(context.Background(), true), http.MethodGet, srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("allowed private request failed: %v", err)
	}
	resp.Body.Close()
}

func allowPrivateOutbound(t *testing.T, s *Server) {
	t.Helper()
	ctx := context.Background()
	if err := s.writeSettings(ctx, map[string]string{settingConfig + "outbound_allow_private": "true"}); err != nil {
		t.Fatal(err)
	}
	if err := s.refreshLive(ctx); err != nil {
		t.Fatal(err)
	}
}
