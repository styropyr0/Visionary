package analytics

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"github.com/styropyr0/visionary/internal/uptimecore"
)

// URLs admins set can't reach the server's own network unless outbound_allow_private is on
// Cloud metadata addresses are refused for every outbound call

type outboundKey struct{}

func withOutbound(ctx context.Context, allowPrivate bool) context.Context {
	return context.WithValue(ctx, outboundKey{}, allowPrivate)
}

func (s *Server) outboundCtx(ctx context.Context) context.Context {
	return withOutbound(ctx, s.confBool("outbound_allow_private"))
}

var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("100.100.100.200"),
	netip.MustParseAddr("fd00:ec2::254"),
}

func metadataAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLinkLocalUnicast() {
		return true
	}
	for _, m := range metadataAddrs {
		if a == m {
			return true
		}
	}
	return false
}

func outboundGuard(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		a, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("%w: %s", uptimecore.ErrBlockedAddress, host)
		}
		if metadataAddr(a) {
			return fmt.Errorf("%w: %s is a link-local or cloud metadata address", uptimecore.ErrBlockedAddress, a)
		}
		if !allowPrivate && uptimecore.BlockedAddr(a) {
			return fmt.Errorf("%w: %s is a private or loopback address (an admin can allow it in Settings → Server → Other)", uptimecore.ErrBlockedAddress, a)
		}
		return nil
	}
}

func outboundTransport(allowPrivate bool) *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			allow := allowPrivate
			if v, ok := ctx.Value(outboundKey{}).(bool); ok {
				allow = v
			}
			d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: outboundGuard(allow)}
			return d.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        50,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
}

var (
	strictTransport = outboundTransport(false)
	localTransport  = outboundTransport(true)
)

func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
