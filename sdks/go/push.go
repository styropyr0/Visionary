package visionary

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Pushing over HTTP: a visionary:// URL sends rows to the Visionary server
// instead of a database (sdks/SPEC.md, "Pushing over HTTP"). pushStore reads
// table, columns and rows back out of the SDK's own statements; the server
// creates the tables and deletes old rows itself.

const (
	pushPath = "/api/ingest/push"
	// pushMaxJSON splits a batch into requests; the server takes 16 MB.
	pushMaxJSON  = 4 << 20
	pushTimeout  = 30 * time.Second
	pushMaxReply = 4 << 20
)

const dialectPush Dialect = "push"

type pushStore struct {
	base, key, environment string

	client   *http.Client
	logger   *slog.Logger
	rejected atomic.Bool

	mu sync.Mutex
	// instance is who claimed the plan request being answered
	instance string
}

// pushError is an answer other than 200.
type pushError struct {
	status     int
	message    string
	retryAfter time.Duration
}

func (e *pushError) Error() string {
	return fmt.Sprintf("visionary push: status %d: %s", e.status, e.message)
}

func isPushURL(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "visionary://")
}

var errPushURL = errors.New("visionary: the visionary:// URL is not valid; copy it again from Settings → API keys (visionary://KEY@host?environment=production)")

func newPushStore(raw string, logger *slog.Logger) (*pushStore, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	// The parse error would repeat the URL, key included
	if err != nil || u.Hostname() == "" || u.User == nil || u.User.Username() == "" {
		return nil, errPushURL
	}
	if logger == nil {
		logger = slog.Default()
	}
	q := u.Query()
	scheme := "https"
	if loopback(u.Hostname()) {
		scheme = "http"
	}
	switch strings.ToLower(q.Get("tls")) {
	case "":
	case "off", "false", "0":
		scheme = "http"
	case "on", "true", "1":
		scheme = "https"
	default:
		return nil, errors.New("visionary: tls in the visionary:// URL must be on or off")
	}
	p := &pushStore{
		base:   scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/") + pushPath,
		key:    u.User.Username(),
		logger: logger,
	}
	if e := q.Get("environment"); e != "" {
		var ok bool
		if p.environment, ok = NormalizeEnvironment(e); !ok {
			return nil, ErrNoEnvironment
		}
	}
	// Its own transport: the default one may be wrapped to record spans
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: parallelFlushes, IdleConnTimeout: 90 * time.Second}
	p.client = &http.Client{
		Timeout:   pushTimeout,
		Transport: t,
		// A redirect would turn the POST into a GET, or take the key elsewhere
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return p, nil
}

func loopback(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// pushRetry says how long to wait before sending again, and whether to.
func pushRetry(err error, attempt int) (time.Duration, bool) {
	wait := min(time.Second<<min(attempt-1, 4), 10*time.Second)
	var pe *pushError
	if errors.As(err, &pe) {
		if pe.status != http.StatusTooManyRequests && pe.status != http.StatusRequestTimeout && pe.status < 500 {
			return 0, false
		}
		wait = max(wait, min(pe.retryAfter, 30*time.Second))
	}
	return wait, true
}

func (p *pushStore) dialect() Dialect   { return dialectPush }
func (p *pushStore) stringParams() bool { return false }

func (p *pushStore) close() error {
	p.client.CloseIdleConnections()
	return nil
}

func (p *pushStore) execScript(context.Context, string) error { return nil }

func (p *pushStore) columns(context.Context, string) ([]string, error) { return nil, nil }

var insertHead = regexp.MustCompile(`^INSERT INTO (\w+) \(([^)]*)\)`)

type pushTableRows struct {
	Table   string            `json:"table"`
	Columns []string          `json:"columns"`
	Rows    []json.RawMessage `json:"rows"`
}

func (p *pushStore) batch(ctx context.Context, stmts []stmt) error {
	var tables []*pushTableRows
	size := 0
	send := func() error {
		if len(tables) == 0 {
			return nil
		}
		body := map[string]any{"tables": tables}
		tables, size = nil, 0
		var answer struct {
			Rejected int `json:"rejected"`
		}
		if err := p.call(ctx, http.MethodPost, "/rows", body, &answer); err != nil {
			return err
		}
		if answer.Rejected > 0 && !p.rejected.Swap(true) {
			p.logger.Warn("visionary: the server did not take every row; it may be older than this SDK", "rejected", answer.Rejected)
		}
		return nil
	}
	for _, st := range stmts {
		m := insertHead.FindStringSubmatch(st.sql)
		if m == nil {
			return errors.New("visionary push: not an insert")
		}
		cols := strings.Split(m[2], ", ")
		var t *pushTableRows
		for args := st.args; len(args) >= len(cols); args = args[len(cols):] {
			row, err := json.Marshal(pushValues(args[:len(cols)]))
			if err != nil {
				return fmt.Errorf("visionary push: encode %s: %w", m[1], err)
			}
			if size > 0 && size+len(row) > pushMaxJSON {
				if err := send(); err != nil {
					return err
				}
				t = nil
			}
			if t == nil {
				t = &pushTableRows{Table: m[1], Columns: cols}
				tables = append(tables, t)
			}
			t.Rows = append(t.Rows, row)
			size += len(row) + 1
		}
	}
	return send()
}

// pushValues leaves out what JSON has no form for.
func pushValues(args []any) []any {
	out := make([]any, len(args))
	for i, v := range args {
		if f, ok := v.(float64); ok && (math.IsNaN(f) || math.IsInf(f, 0)) {
			v = nil
		}
		out[i] = v
	}
	return out
}

var settingQuery = regexp.MustCompile(`FROM visionary_settings WHERE name (LIKE|=) '([^'%]*)%?'$`)

// rows answers the reads the SDK makes: settings and pending plan requests.
func (p *pushStore) rows(ctx context.Context, query string, _ ...any) ([][]string, error) {
	if strings.Contains(query, "FROM explain_requests") {
		var answer struct {
			Pending []struct {
				ID        int64  `json:"id"`
				Target    string `json:"target"`
				Statement string `json:"statement"`
			} `json:"pending"`
		}
		if err := p.call(ctx, http.MethodGet, "/explain", nil, &answer); err != nil {
			return nil, err
		}
		out := make([][]string, 0, len(answer.Pending))
		for _, r := range answer.Pending {
			out = append(out, []string{strconv.FormatInt(r.ID, 10), r.Target, r.Statement})
		}
		return out, nil
	}
	m := settingQuery.FindStringSubmatch(query)
	if m == nil {
		return nil, errors.New("visionary push: this read is not available")
	}
	by := "name"
	if m[1] == "LIKE" {
		by = "prefix"
	}
	var answer struct {
		Settings [][2]string `json:"settings"`
	}
	if err := p.call(ctx, http.MethodGet, "/settings?"+by+"="+url.QueryEscape(m[2]), nil, &answer); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(answer.Settings))
	for _, s := range answer.Settings {
		if by == "name" {
			out = append(out, []string{s[1]})
		} else {
			out = append(out, []string{s[0], s[1]})
		}
	}
	return out, nil
}

// execChanges claims and answers plan requests. Deleting old rows is the
// server's job.
func (p *pushStore) execChanges(ctx context.Context, query string, args ...any) (int64, error) {
	if !strings.HasPrefix(query, "UPDATE explain_requests") {
		return 0, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.Contains(query, "claimed_by = ") {
		p.instance = fmt.Sprint(args[0])
		var answer struct {
			Claimed bool `json:"claimed"`
		}
		err := p.call(ctx, http.MethodPost, fmt.Sprintf("/explain/%v/claim", args[1]), map[string]any{"instance": p.instance}, &answer)
		if err != nil || !answer.Claimed {
			return 0, err
		}
		return 1, nil
	}
	err := p.call(ctx, http.MethodPost, fmt.Sprintf("/explain/%v/result", args[4]),
		map[string]any{"instance": p.instance, "status": args[0], "plan": args[1], "error": args[2]}, nil)
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func (p *pushStore) call(ctx context.Context, method, path string, body, answer any) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("visionary push: encode: %w", err)
		}
		var b bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		payload = &b
	}
	req, err := http.NewRequestWithContext(quiet(ctx), method, p.base+path, payload)
	if err != nil {
		return errPushURL
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", "gzip")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("visionary push: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, pushMaxReply))
	if err != nil {
		return fmt.Errorf("visionary push: read the answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return pushFailure(resp, raw)
	}
	if answer == nil {
		return nil
	}
	if err := json.Unmarshal(raw, answer); err != nil {
		return &pushError{status: http.StatusNotFound, message: "the answer is not from a Visionary server with data push; check the host in the URL and the server's version"}
	}
	return nil
}

func pushFailure(resp *http.Response, raw []byte) error {
	e := &pushError{status: resp.StatusCode}
	var said struct {
		Error string `json:"error"`
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		e.message = "the server redirects; use the address it redirects to in the visionary:// URL"
	case json.Unmarshal(raw, &said) == nil && said.Error != "":
		e.message = said.Error
	default:
		e.message = http.StatusText(resp.StatusCode)
	}
	if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
		e.retryAfter = time.Duration(n) * time.Second
	}
	return e
}
