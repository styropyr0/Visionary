package analytics

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// Addresses refused by country, region or allow list get no answer at all. The
// connection is reset, so a browser says the site can't be reached

var errQuiet = errors.New("refused without an answer")

type quietConnKey struct{}

// quietConn never writes a byte until a valid key opens it, not even the
// server's own answer to a malformed request
type quietConn struct {
	net.Conn
	open atomic.Bool
}

func (c *quietConn) Write(b []byte) (int, error) {
	if c.open.Load() {
		return c.Conn.Write(b)
	}
	if bytes.HasPrefix(b, []byte("HTTP/1.1 100 ")) {
		return len(b), nil
	}
	_ = c.Close()
	return 0, errQuiet
}

func (c *quietConn) Close() error {
	if !c.open.Load() {
		resetOnClose(c.Conn)
	}
	return c.Conn.Close()
}

func resetOnClose(c net.Conn) {
	if q, ok := c.(*quietConn); ok {
		c = q.Conn
	}
	if t, ok := c.(interface{ SetLinger(int) error }); ok {
		_ = t.SetLinger(0)
	}
}

type quietListener struct {
	net.Listener
	s    *Server
	drop bool
}

func (l *quietListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, err := netip.ParseAddrPort(c.RemoteAddr().String())
		if err != nil || !l.s.accessRefuses(p.Addr()) || l.s.ownSpec().Open {
			return c, nil
		}
		if !l.drop {
			return &quietConn{Conn: c}, nil
		}
		resetOnClose(c)
		_ = c.Close()
	}
}

// QuietListener keeps connections from refused countries silent
func (s *Server) QuietListener(ln net.Listener) net.Listener {
	return &quietListener{Listener: ln, s: s}
}

// ConnContext lets the handler find the connection a request came over
func (s *Server) ConnContext(ctx context.Context, c net.Conn) context.Context {
	if q, ok := c.(*quietConn); ok {
		return context.WithValue(ctx, quietConnKey{}, q)
	}
	return ctx
}

func hangUp(w http.ResponseWriter) {
	c, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	resetOnClose(c)
	_ = c.Close()
}

func keyedPath(path string) bool {
	switch path {
	case agentapi.Path, agentapi.LocationPollPath, agentapi.BlocksPath, agentapi.DatabasesPath, agentapi.LocationResultsPath, "/loki/api/v1/push", "/api/v1/write":
		return true
	}
	for _, p := range []string{"/v1/", "/api/ingest/", "/api/heartbeat/", "/scim/v2/"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// keyedWriter answers only a request that was accepted. Anything else, a
// wrong key above all, hangs up
type keyedWriter struct {
	http.ResponseWriter
	conn    *quietConn
	decided bool
	dropped bool
}

func (w *keyedWriter) WriteHeader(code int) {
	if w.decided || code < 200 {
		return
	}
	w.decided = true
	if code >= 300 {
		w.dropped = true
		hangUp(w.ResponseWriter)
		return
	}
	if w.conn != nil {
		w.conn.open.Store(true)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *keyedWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.dropped {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func noPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kw, ok := w.(*keyedWriter); ok {
			kw.WriteHeader(http.StatusNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ingestReadKey(r *http.Request) bool {
	key := otlpKey(r)
	if s.ingestKeyValid(key, "server") {
		return true
	}
	_, ok := s.lookupKey(r.Context(), key, "push")
	return ok
}

func (s *Server) keyedOnly(w http.ResponseWriter, r *http.Request, next http.Handler) {
	reads := r.Method == http.MethodGet || r.Method == http.MethodHead
	if !keyedPath(r.URL.Path) || r.Method == http.MethodOptions || reads && strings.HasPrefix(r.URL.Path, "/api/ingest/") && !s.ingestReadKey(r) {
		hangUp(w)
		return
	}
	q, _ := r.Context().Value(quietConnKey{}).(*quietConn)
	kw := &keyedWriter{ResponseWriter: w, conn: q}
	next.ServeHTTP(kw, r)
	kw.WriteHeader(http.StatusOK)
}
