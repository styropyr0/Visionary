package analytics

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// API keys. A key is "vis_" plus 32 random bytes; only its SHA-256 is stored,
// with the first characters kept visible so people can tell keys apart.
// Scopes: read, editor and admin use the HTTP API with that role's rights,
// server and client send from SDKs and OTLP (client is public), scim manages
// people for an identity provider, ci only runs checks and reports tests and
// push is the key in an SDK's visionary:// URL (push.go)

const (
	keyPrefix     = "vis_"
	keyVisibleLen = 12
	maxKeyName    = 80
	// keyCacheTTL bounds how long a revoked key keeps working on other
	// instances; revoking on this one takes effect at once.
	keyCacheTTL = 30 * time.Second
)

var keyScopes = []string{"read", "editor", "admin", "server", "client", "scim", "ci", "push"}

var keyRoles = map[string]role{"read": roleViewer, "editor": roleEditor, "admin": roleAdmin, "ci": roleViewer}

var ciKeyPaths = []string{"/api/uptime/runs", "/api/uptime/playwright"}

func ciKeyAllowed(r *http.Request) bool {
	for _, p := range ciKeyPaths {
		if r.URL.Path == p || strings.HasPrefix(r.URL.Path, p+"/") {
			return true
		}
	}
	return false
}

func isCIKey(r *http.Request) bool {
	sess := sessionFrom(r)
	return sess != nil && strings.HasPrefix(sess.UserID, "key:") && slices.Contains(sess.Roles, "ci")
}

type cachedKey struct {
	id      int64
	name    string
	scope   string
	env     string
	expires time.Time // zero: never
}

// keyStore caches the active keys by hash, so ingest endpoints and API
// clients don't query the database on every request, and batches last-used
// times into one write a minute.
type keyStore struct {
	mu     sync.Mutex
	byHash map[string]cachedKey
	loaded time.Time
	used   map[int64]time.Time
	loads  singleflight.Group
}

func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func newKeySecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return keyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) lookupKey(ctx context.Context, raw string, scopes ...string) (cachedKey, bool) {
	if !strings.HasPrefix(raw, keyPrefix) || len(raw) > 128 {
		return cachedKey{}, false
	}
	ks := &s.team().keys
	ks.mu.Lock()
	fresh := ks.byHash != nil && time.Since(ks.loaded) < keyCacheTTL
	ks.mu.Unlock()
	if !fresh {
		s.reloadKeys(ctx)
	}
	h := hashKey(raw)
	ks.mu.Lock()
	defer ks.mu.Unlock()
	k, ok := ks.byHash[h]
	if !ok || !slices.Contains(scopes, k.scope) || (!k.expires.IsZero() && time.Now().After(k.expires)) {
		return cachedKey{}, false
	}
	ks.used[k.id] = time.Now().UTC()
	return k, true
}

// reloadKeys refreshes the cache; concurrent callers share one query. On a
// database error the old set stays in use and the next call retries.
func (s *Server) reloadKeys(ctx context.Context) {
	ks := &s.team().keys
	_, _, _ = ks.loads.Do("keys", func() (any, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		rows, err := s.db.Query(cctx, `SELECT id, name, scope, key_hash, expires_at, environment FROM visionary_api_keys WHERE revoked_at IS NULL`)
		if err != nil {
			s.logger.Warn("load api keys", "err", err)
			return nil, err
		}
		next := make(map[string]cachedKey, len(rows.Rows))
		for _, row := range rows.Rows {
			if len(row) != 6 {
				continue
			}
			k := cachedKey{id: toInt(row[0]), name: toString(row[1]), scope: toString(row[2]), env: normEnvironment(toString(row[5]))}
			if v := toString(row[4]); v != "" {
				k.expires, _ = time.Parse(tsLayout, v)
			}
			next[toString(row[3])] = k
		}
		ks.mu.Lock()
		ks.byHash, ks.loaded = next, time.Now()
		ks.mu.Unlock()
		return nil, nil
	})
}

func (s *Server) invalidateKeys() {
	s.announce("keys")
	ks := &s.team().keys
	ks.mu.Lock()
	ks.loaded = time.Time{}
	ks.mu.Unlock()
}

// flushKeyUse writes the batched last-used times once a minute.
func (s *Server) flushKeyUse(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.writeKeyUse(context.Background())
			return
		case <-tick.C:
			s.writeKeyUse(ctx)
		}
	}
}

func (s *Server) writeKeyUse(ctx context.Context) {
	ks := &s.team().keys
	ks.mu.Lock()
	used := ks.used
	ks.used = map[int64]time.Time{}
	ks.mu.Unlock()
	for id, at := range used {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.db.Exec(cctx, `UPDATE visionary_api_keys SET last_used_at = ? WHERE id = ?`, at.Format(tsLayout), id)
		cancel()
		if err != nil {
			s.logger.Warn("record api key use", "err", err)
		}
	}
}

// pendingUse is the newest unwritten last-used time of a key.
func (s *Server) pendingUse(id int64) (time.Time, bool) {
	ks := &s.team().keys
	ks.mu.Lock()
	defer ks.mu.Unlock()
	t, ok := ks.used[id]
	return t, ok
}

// ingestKeyValid checks a key presented to an ingest endpoint. scope is
// "server" (SDKs and OTLP, the Server keys setting) or "client" (browser and
// mobile apps, Client keys); both lists are comma separated. Keys created
// under API keys with the same scope are accepted too.
func (s *Server) ingestKeyValid(key, scope string) bool {
	_, ok := s.ingestKeyFor(key, scope)
	return ok
}

// ingestKey is what an accepted key says about the data sent with it. Keys
// from the settings lists have no environment of their own.
type ingestKey struct {
	Environment string
}

func (s *Server) ingestKeyFor(key, scope string) (ingestKey, bool) {
	if key == "" {
		return ingestKey{}, false
	}
	name := "ingest_keys"
	if scope == "client" {
		name = "client_keys"
	}
	for _, k := range strings.Split(s.conf(name), ",") {
		if k = strings.TrimSpace(k); k != "" && constantTimeEqual(k, key) {
			return ingestKey{}, true
		}
	}
	if scope != "server" && scope != "client" {
		return ingestKey{}, false
	}
	k, ok := s.lookupKey(context.Background(), key, scope)
	return ingestKey{Environment: k.env}, ok
}

// bearerKey returns a Visionary API key from the Authorization header.
func bearerKey(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return "", false
	}
	key := strings.TrimSpace(h[7:])
	return key, strings.HasPrefix(key, keyPrefix)
}

// readPosts are the POST endpoints that only read: read keys may call them.
var readPosts = []string{"/api/query", "/api/analyst", "/api/applogs/ask", "/api/applogs/explain", "/api/settings/logs/rules/test"}

// Read keys never write, whatever the handler would allow. Editor and admin keys
// are held to the handlers' own role checks
func (s *Server) keyAuthed(w http.ResponseWriter, r *http.Request, raw string, h http.HandlerFunc) {
	k, ok := s.lookupKey(r.Context(), raw, "read", "editor", "admin", "ci")
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid, expired or revoked API key")
		return
	}
	if k.scope == "ci" && !ciKeyAllowed(r) {
		writeError(w, http.StatusForbidden, "CI keys can only run uptime checks and report test runs")
		return
	}
	readOnly := r.Method == http.MethodGet || r.Method == http.MethodHead ||
		(r.Method == http.MethodPost && slices.Contains(readPosts, r.URL.Path))
	if !readOnly && k.scope == "read" {
		writeError(w, http.StatusForbidden, "read API keys are read-only")
		return
	}
	if needsJSON(r) && !isJSON(r) {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	roles := []string{"api-key"}
	if k.scope == "ci" {
		roles = append(roles, "ci")
	}
	sess := &session{
		UserID:  "key:" + strconv.FormatInt(k.id, 10),
		Name:    "API key " + k.name,
		Roles:   roles,
		Role:    keyRoles[k.scope].String(),
		Expires: time.Now().Add(time.Hour).Unix(),
	}
	s.serveAs(w, r, sess, h)
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT `+keyColumns+` FROM visionary_api_keys ORDER BY id DESC`)
	if err != nil {
		s.fail(w, err)
		return
	}
	keys := make([]map[string]any, 0, len(rows.Rows))
	for _, row := range rows.Rows {
		if len(row) == 10 {
			keys = append(keys, s.keyView(row))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

const keyColumns = `id, name, scope, prefix, created_by, created_at, expires_at, last_used_at, revoked_at, environment`

func (s *Server) keyView(row []any) map[string]any {
	id := toInt(row[0])
	lastUsed := toString(row[7])
	if t, ok := s.pendingUse(id); ok {
		lastUsed = t.Format(tsLayout)
	}
	return map[string]any{
		"id": id, "name": toString(row[1]), "scope": toString(row[2]), "prefix": toString(row[3]),
		"created_by": toString(row[4]), "created_at": toString(row[5]), "expires_at": nullable(row[6]),
		"last_used_at": nullable(lastUsed), "revoked_at": nullable(row[8]), "environment": nullable(row[9]),
	}
}

func (s *Server) handleGetKey(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	id, ok := pathID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid key id")
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT `+keyColumns+` FROM visionary_api_keys WHERE id = ?`, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(rows.Rows) == 0 || len(rows.Rows[0]) != 10 {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}
	writeJSON(w, http.StatusOK, s.keyView(rows.Rows[0]))
}

func nullable(v any) any {
	if s := toString(v); s != "" {
		return s
	}
	return nil
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	var body struct {
		Name        string `json:"name"`
		Scope       string `json:"scope"`
		ExpiresDays int    `json:"expires_days"`
		Environment string `json:"environment"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" || len(body.Name) > maxKeyName {
		writeError(w, http.StatusBadRequest, "name must be 1–"+strconv.Itoa(maxKeyName)+" characters")
		return
	}
	if !slices.Contains(keyScopes, body.Scope) {
		writeError(w, http.StatusBadRequest, "scope must be read, editor, admin, server, client, scim, ci or push")
		return
	}
	if body.ExpiresDays < 0 || body.ExpiresDays > 3650 {
		writeError(w, http.StatusBadRequest, "expiry must be 0 (never) to 3650 days")
		return
	}
	env := normEnvironment(body.Environment)
	if strings.TrimSpace(body.Environment) != "" && env == "" {
		writeError(w, http.StatusBadRequest, "environment must be up to 63 lowercase letters, digits, dots, dashes or underscores, starting with a letter or digit; leave it empty for none")
		return
	}
	if env == "" && body.Scope == "push" {
		writeError(w, http.StatusBadRequest, "a data push key needs an environment, such as production or stage: everything sent with it is filed under that one")
		return
	}
	if env != "" && body.Scope != "server" && body.Scope != "client" && body.Scope != "push" {
		writeError(w, http.StatusBadRequest, "only server, client and data push keys send data, so only they take an environment; leave it empty for this scope")
		return
	}
	secret, err := newKeySecret()
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now().UTC()
	expires := ""
	if body.ExpiresDays > 0 {
		expires = now.AddDate(0, 0, body.ExpiresDays).Format(tsLayout)
	}
	sess := sessionFrom(r)
	by := fallback(sess.Name, sess.UserID)
	prefix := secret[:keyVisibleLen]
	id, err := s.db.InsertID(r.Context(), `INSERT INTO visionary_api_keys (name, scope, prefix, key_hash, created_by, created_at, expires_at, environment)
VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''))`, body.Name, body.Scope, prefix, hashKey(secret), by, now.Format(tsLayout), expires, env)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.invalidateKeys()
	s.audit(r, "api_key.create", strconv.FormatInt(id, 10), map[string]any{"name": body.Name, "scope": body.Scope, "prefix": prefix, "expires_at": nullable(expires), "environment": nullable(env)})
	writeJSON(w, http.StatusCreated, map[string]any{
		"key": map[string]any{
			"id": id, "name": body.Name, "scope": body.Scope, "prefix": prefix, "created_by": by,
			"created_at": now.Format(tsLayout), "expires_at": nullable(expires), "last_used_at": nil, "revoked_at": nil,
			"environment": nullable(env),
		},
		// Shown once; only the hash is kept.
		"secret": secret,
	})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid key id")
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT name, revoked_at FROM visionary_api_keys WHERE id = ?`, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(rows.Rows) == 0 || len(rows.Rows[0]) != 2 {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}
	if toString(rows.Rows[0][1]) != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.db.Exec(r.Context(), `UPDATE visionary_api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		time.Now().UTC().Format(tsLayout), id); err != nil {
		s.fail(w, err)
		return
	}
	s.invalidateKeys()
	s.audit(r, "api_key.revoke", strconv.FormatInt(id, 10), map[string]any{"name": toString(rows.Rows[0][0])})
	w.WriteHeader(http.StatusNoContent)
}
