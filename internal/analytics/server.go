package analytics

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/styropyr0/visionary/internal/authbridge"
	"github.com/styropyr0/visionary/internal/db"
)

// UserAgent identifies Visionary to the auth API and model provider.
const UserAgent = "Visionary/1.0"

type Server struct {
	cfg Config
	db  db.DB
	q   sqlDialect

	overview map[string]string

	traceCache traceCache
	system   map[string]string
	// perf holds the Performance panels for the Apdex rule they were built
	// with; performance() rebuilds them when the rule changes.
	perf    atomic.Pointer[perfPanels]
	liveSet liveHolder
	// signinP and llmP follow Settings; see signin() and llm().
	signinP atomic.Pointer[signin]
	llmP    atomic.Pointer[llmSlot]
	auth    *auth
	logger  *slog.Logger
	static  fs.FS

	routesMu sync.Mutex
	routes   []string
	routesAt time.Time

	// seen holds the SDK tables known to have rows; see sources.
	seenMu sync.Mutex
	seen   map[string]bool

	// schemaPending is set while some tables could not be created; Start
	// keeps retrying until they are.
	schemaPending atomic.Bool
	analystLogged atomic.Bool
}

// New wires the server. static is the built frontend (index.html at its root).
func New(cfg Config, logger *slog.Logger, static fs.FS) (*Server, error) {
	conn, err := db.Open(db.Config{
		URL:          cfg.DatabaseURL,
		D1APIBase:    cfg.D1APIBase,
		D1AccountID:  cfg.D1AccountID,
		D1DatabaseID: cfg.D1DatabaseID,
		D1APIToken:   cfg.D1APIToken,
		D1ReadToken:  cfg.D1ReadToken,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("database", "backend", conn.Name())
	q := sqlDialect{conn.Dialect()}
	s := &Server{cfg: cfg, db: scopedDB{conn}, q: q, overview: overviewPanels(q), system: systemPanels(q), logger: logger, static: static}
	a, err := newAuth(s)
	if err != nil {
		return nil, err
	}
	s.auth = a
	// Sign-in, the analyst and the rest of Settings load in Start.
	return s, nil
}

// Init creates the tables. On failure Start retries in the background, so a
// database that is briefly unavailable still gets them.
func (s *Server) Init(ctx context.Context) error {
	err := s.ensureSchema(ctx)
	s.schemaPending.Store(err != nil)
	return err
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/auth/config", s.handleAuthConfig)
	mux.HandleFunc("POST /api/auth/start", s.handleAuthStart)
	mux.HandleFunc("POST /api/auth/complete", s.handleAuthComplete)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.Handle("GET /api/session", s.authed(s.handleSession))
	mux.Handle("GET /api/meta", s.authed(s.handleMeta))
	mux.Handle("GET /api/project", s.authed(s.handleProject))
	mux.Handle("GET /api/overview/{panel}", s.authed(s.handleOverview))
	mux.Handle("GET /api/system/{panel}", s.authed(s.handleSystem))
	mux.Handle("GET /api/performance/slow-requests", s.authed(s.handleSlowRequests))
	mux.Handle("GET /api/performance/{panel}", s.authed(s.handlePerformance))
	mux.Handle("POST /api/analyst", s.authed(s.handleAnalyst))
	mux.Handle("POST /api/query", s.authed(s.handleQuery))
	mux.Handle("GET /api/panels", s.authed(s.handleListPanels))
	mux.Handle("POST /api/panels", s.authed(s.handleCreatePanel))
	mux.Handle("DELETE /api/panels/{id}", s.authed(s.handleDeletePanel))
	mux.Handle("GET /api/logs", s.authed(s.handleLogs))
	mux.Handle("GET /api/logs/{id}", s.authed(s.handleLog))
	s.featureRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	mux.Handle("/", noPage(s.spa()))
	return securityHeaders(drainBodies(s.portalGuard(mux)))
}

type sessionKey struct{}

// authed requires a signed-in session (or a read API key) and re-confirms
// the role with the API every RoleCheckEvery. Writes also require a JSON body,
// which a cross-site form cannot send, on top of the SameSite=Strict cookie.
// Handlers check what the role may do with s.can.
func (s *Server) authed(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key, ok := bearerKey(r); ok {
			s.keyAuthed(w, r, key, h)
			return
		}
		if needsJSON(r) && !isJSON(r) {
			writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
			return
		}
		sg := s.signin()
		if sg.open != "" {
			s.serveAs(w, r, localSession, h)
			return
		}
		if sg.broken != nil {
			writeError(w, http.StatusUnauthorized, "sign in required")
			return
		}
		sess, ok := s.auth.read(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "sign in required")
			return
		}
		var next *session
		var changed bool
		var err error
		if isSSOSession(sess) {
			next, changed, err = s.confirmSSO(r.Context(), sess)
		} else if sg.cfg.Type == authbridge.TypeAccounts {
			next, changed, err = s.confirmAccount(r.Context(), sess)
		} else {
			next, changed, err = s.auth.confirm(r.Context(), sg, sess)
		}
		if err == nil && s.roleOf(next) == roleNone {
			// The role mapping changed since sign-in.
			err = errNotAllowed
		}
		if err != nil {
			s.auth.clear(w, r)
			s.logger.Info("session rejected", "user_id", sess.UserID, "reason", err.Error())
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		if next.NoTwoStep && s.confBool("portal_require_2fa") && !twoStepAllowed(r.URL.Path) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Set up two-step sign-in to keep using Visionary.", "two_step_setup": true})
			return
		}
		if changed {
			if err := s.auth.write(w, r, next); err != nil {
				s.fail(w, err)
				return
			}
		}
		s.serveAs(w, r, next, h)
	})
}

func needsJSON(r *http.Request) bool {
	return r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch
}

// handleAuthConfig tells the sign-in screen which flow to render. type is
// "none" while sign-in is off, with open saying why; a setup that can't be
// used comes with its error, so the screen can say how to get back in.
func (s *Server) handleAuthConfig(w http.ResponseWriter, _ *http.Request) {
	sg := s.signin()
	out := map[string]any{}
	b, _ := json.Marshal(sg.cfg.Public())
	_ = json.Unmarshal(b, &out)
	if sg.open != "" {
		out["open"] = sg.open
	}
	if sg.broken != nil {
		out["error"] = sg.broken.Error()
	}
	out["sso"] = s.ssoButtons()
	writeJSON(w, http.StatusOK, out)
}

// localSession stands in for a user when sign-in is off.
var localSession = &session{UserID: "local", Name: "Local user", Roles: []string{"local"}, Role: "admin", Expires: 4102444800} // 2100-01-01

// completeShared checks the team password. Sessions carry a random token only
// so logout can end them; there is no API to re-check against.
func (s *Server) completeShared(w http.ResponseWriter, r *http.Request, sg *signin, password string) {
	granted := s.auth.checkShared(sg, password)
	if granted == roleNone {
		s.logger.Warn("shared password sign-in failed", "ip", s.auth.clientIP(r))
		s.auditAs(r, nil, "auth.sign_in_failed", "", map[string]any{"mode": "shared"})
		writeError(w, http.StatusUnauthorized, "That password isn't right.")
		return
	}
	token := make([]byte, 24)
	if _, err := rand.Read(token); err != nil {
		s.fail(w, err)
		return
	}
	user := authbridge.User{ID: "team", Name: "Team", Roles: []string{"team"}}
	if granted == roleViewer {
		user = authbridge.User{ID: "team-viewer", Name: "Team (read-only)", Roles: []string{"team-viewer"}}
	}
	sess := s.auth.newSession(&authbridge.Result{Token: "shared:" + hex.EncodeToString(token), User: user})
	sess.Role = granted.String()
	if err := s.auth.write(w, r, sess); err != nil {
		s.fail(w, err)
		return
	}
	s.auditAs(r, sess, "auth.sign_in", sess.UserID, map[string]any{"mode": "shared"})
	writeJSON(w, http.StatusOK, s.sessionView(sess))
}

// handleAuthStart sends the one-time code (otp flow).
func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identifier string `json:"identifier"`
	}
	if !s.loginPreflight(w, r, &body) {
		return
	}
	sg := s.signin()
	if sg.bridge == nil || sg.cfg.Type != authbridge.TypeOTP {
		writeError(w, http.StatusBadRequest, "sign-in doesn't use codes")
		return
	}
	id, ok := s.identifier(w, sg, body.Identifier)
	if !ok {
		return
	}
	sentTo, err := sg.bridge.Start(r.Context(), id)
	if err != nil {
		s.apiFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"sent_to": sentTo})
}

// handleAuthComplete signs in through the auth API and lets only users with
// an allowed role in. Anyone else's freshly issued API session is revoked
// straight away.
func (s *Server) handleAuthComplete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identifier string   `json:"identifier"`
		Code       string   `json:"code"`
		Password   string   `json:"password"`
		Latitude   *float64 `json:"latitude"`
		Longitude  *float64 `json:"longitude"`
	}
	if !s.loginPreflight(w, r, &body) {
		return
	}
	sg := s.signin()
	switch {
	case sg.open != "":
		writeJSON(w, http.StatusOK, s.sessionView(localSession))
		return
	case sg.broken != nil:
		writeError(w, http.StatusServiceUnavailable, "Sign-in isn't working: "+sg.broken.Error())
		return
	case sg.cfg.Type == authbridge.TypeShared:
		s.completeShared(w, r, sg, body.Password)
		return
	case sg.cfg.Type == authbridge.TypeAccounts:
		s.completeAccount(w, r, body.Identifier, body.Password, body.Code)
		return
	case sg.cfg.Type == authbridge.TypeSSO:
		writeError(w, http.StatusBadRequest, "Sign in with your identity provider's button.")
		return
	}
	cfg := &sg.cfg
	id, ok := s.identifier(w, sg, body.Identifier)
	if !ok {
		return
	}
	var pos *authbridge.Position
	if body.Latitude != nil && body.Longitude != nil {
		if *body.Latitude < -90 || *body.Latitude > 90 || *body.Longitude < -180 || *body.Longitude > 180 {
			writeError(w, http.StatusBadRequest, "That location isn't valid.")
			return
		}
		pos = &authbridge.Position{Latitude: *body.Latitude, Longitude: *body.Longitude}
	}
	if pos == nil && cfg.Location == authbridge.LocationRequired {
		writeError(w, http.StatusBadRequest, "Allow location access to sign in: "+cfg.Provider+" needs it.")
		return
	}
	if cfg.Location == authbridge.LocationNone {
		pos = nil
	}
	secret := body.Password
	if cfg.Type == authbridge.TypeOTP {
		secret = body.Code
		if len(secret) != cfg.CodeLength || strings.Trim(secret, "0123456789") != "" {
			writeError(w, http.StatusBadRequest, "Enter the "+strconv.Itoa(cfg.CodeLength)+"-digit code.")
			return
		}
	} else if secret == "" || len(secret) > 1024 {
		writeError(w, http.StatusBadRequest, "Enter your password.")
		return
	}

	res, err := sg.bridge.Complete(r.Context(), id, secret, r.UserAgent(), pos)
	if err != nil {
		if res != nil {
			s.revoke(sg, res.Token)
		}
		// A rejected code or password, not an outage: the Security page counts these.
		var ae *authbridge.APIError
		if errors.As(err, &ae) && !ae.Unavailable() {
			s.auditAs(r, nil, "auth.sign_in_failed", maskIdentifier(id), map[string]any{"mode": cfg.Type, "status": ae.Status})
		}
		s.apiFail(w, err)
		return
	}
	if !sg.roles.allowed(&res.User) {
		s.revoke(sg, res.Token)
		s.logger.Warn("sign-in refused: role not allowed", "user_id", res.User.ID, "roles", res.User.Roles)
		s.auditAs(r, &session{UserID: res.User.ID, Name: res.User.Name, Roles: res.User.Roles}, "auth.sign_in_refused", res.User.ID,
			map[string]any{"roles": res.User.Roles})
		writeError(w, http.StatusForbidden, "This account doesn't have access to Visionary.")
		return
	}
	sess := s.auth.newSession(res)
	if err := s.auth.write(w, r, sess); err != nil {
		s.fail(w, err)
		return
	}
	s.logger.Info("sign-in", "user_id", sess.UserID, "roles", sess.Roles)
	s.auditAs(r, sess, "auth.sign_in", sess.UserID, map[string]any{"mode": cfg.Type, "roles": sess.Roles})
	writeJSON(w, http.StatusOK, s.sessionView(sess))
}

func (s *Server) identifier(w http.ResponseWriter, sg *signin, raw string) (string, bool) {
	id, err := sg.bridge.Normalize(raw)
	if err != nil {
		hint := sg.cfg.Identifier.PatternHint
		if hint == "" {
			hint = "Check the " + strings.ToLower(sg.cfg.Identifier.Label) + "."
		}
		writeError(w, http.StatusBadRequest, hint)
		return "", false
	}
	return id, true
}

// loginPreflight applies the JSON and rate-limit checks shared by sign-in.
func (s *Server) loginPreflight(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !isJSON(r) {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return false
	}
	if !s.auth.allowLogin(r) {
		// Read the body anyway: answering before it is read makes some
		// clients see a reset connection instead of the 429.
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 256<<10))
		writeError(w, http.StatusTooManyRequests, "Too many attempts. Try again in a minute.")
		return false
	}
	if err := readJSON(r, dst); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// apiFail passes the API's own message through for rejected requests (wrong
// code, unknown number, cooldown) and hides details of outages.
func (s *Server) apiFail(w http.ResponseWriter, err error) {
	var ae *authbridge.APIError
	if errors.As(err, &ae) && !ae.Unavailable() {
		status := ae.Status
		if status == http.StatusUnauthorized {
			// The API's 401 here means a bad code or password, not a missing
			// Visionary session.
			status = http.StatusBadRequest
		}
		writeError(w, status, ae.Message)
		return
	}
	s.logger.Error("auth api call failed", "err", err)
	writeError(w, http.StatusBadGateway, "Can't reach "+s.signin().cfg.Provider+" right now. Try again shortly.")
}

// revoke logs a token out on the API without holding up the response.
func (s *Server) revoke(sg *signin, token string) {
	if token == "" || sg.bridge == nil || strings.HasPrefix(token, ssoPrefix) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := sg.bridge.Logout(ctx, token); err != nil {
			s.logger.Warn("revoke api session", "err", err)
		}
	}()
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := s.auth.read(r); ok {
		s.auth.markSignedOut(sess)
		s.shareSignOut(sess)
		s.revoke(s.signin(), sess.Token)
		s.auditAs(r, sess, "auth.sign_out", sess.UserID, nil)
	}
	s.auth.clear(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	out := s.sessionView(sessionFrom(r))
	if s.signin().open == "" && s.can(r, "admin") {
		s.noteAccessPeer(r.Context(), "admin", s.auth.clientIP(r), s.accessWho(r))
	}
	if rl := s.requestRole(r); rl != s.roleOf(sessionFrom(r)) {
		out["role"] = rl.String()
		out["permissions"] = map[string]bool{"view": rl >= roleViewer, "edit": rl >= roleEditor, "admin": rl >= roleAdmin}
	}
	for k, v := range s.workspaceView(r) {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

// sessionView is what the UI knows about the user: who they are and what
// their role lets them do, so it can hide actions they can't take.
func (s *Server) sessionView(sess *session) map[string]any {
	r := s.roleOf(sess)
	return map[string]any{
		"user": map[string]any{"id": sess.UserID, "name": sess.Name, "handle": sess.Handle, "roles": sess.Roles, "role": r.String()},
		"role": r.String(),
		"permissions": map[string]bool{
			"view": r >= roleViewer, "edit": r >= roleEditor, "admin": r >= roleAdmin,
		},
		"expires_at": sess.expiresAt().UTC(),
	}
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	model := ""
	if s.llm() != nil {
		model = s.modelName()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ask_enabled":    s.llm() != nil,
		"app_name":       s.conf("app_name"),
		"model":          model,
		"routes":         s.knownRoutes(r.Context()),
		"max_rows":       s.maxRows(),
		"max_range_days": s.maxRangeDays(),
		"apdex_ms":       s.apdex().DefaultMs,
		"slo_target":     s.sloTarget(),
		"sources":        s.sources(r.Context()),
		"sign_in_open":   s.signin().open,
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("panel")
	sql, ok := s.overview[name]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown panel")
		return
	}
	tr, err := parseRange(r.URL.Query(), s.maxRangeDays())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if name == "stats" {
		s.handleStats(w, r, sql, tr)
		return
	}
	res, err := s.runTemplate(r.Context(), sql, tr, true)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// errNoSystemMetrics is answered with 404 so the System view can explain how
// to turn the recorder on, instead of showing a SQL error.
const errNoSystemMetrics = "no system metrics yet: a Visionary SDK in your service writes them to system_metrics while VISIONARY_SYSTEM_METRICS is on (the default) and its database points here"

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	sql, ok := s.system[r.PathValue("panel")]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown panel")
		return
	}
	tr, err := parseRange(r.URL.Query(), s.maxRangeDays())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	clause, err := s.systemClause(r.Context(), tr, r.URL.Query().Get("instance"))
	switch {
	case errors.Is(err, errInvalidInstance):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil && missingTable(err, "system_metrics"):
		writeError(w, http.StatusNotFound, errNoSystemMetrics)
		return
	case err != nil:
		s.fail(w, err)
		return
	}
	res, err := s.runTemplate(r.Context(), strings.ReplaceAll(sql, "{{instance}}", clause), tr, true)
	if err != nil {
		if missingTable(err, "system_metrics") {
			writeError(w, http.StatusNotFound, errNoSystemMetrics)
			return
		}
		s.fail(w, err)
		return
	}
	if r.PathValue("panel") == "instances" {
		withSystemKeys(res)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleStats returns the window and the one before it, for deltas.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request, sql string, tr timeRange) {
	var (
		wg              sync.WaitGroup
		cur, prev       *Result
		curErr, prevErr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); cur, curErr = s.runTemplate(r.Context(), sql, tr, true) }()
	go func() { defer wg.Done(); prev, prevErr = s.runTemplate(r.Context(), sql, tr.previous(), true) }()
	wg.Wait()
	if curErr != nil {
		s.fail(w, curErr)
		return
	}
	if prevErr != nil {
		s.logger.Warn("previous-period stats failed", "err", prevErr)
	}
	writeJSON(w, http.StatusOK, map[string]any{"current": cur, "previous": prev})
}

func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query string `json:"query"`
		From  string `json:"from"`
		To    string `json:"to"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tr, err := parseRange(rangeValues(body.From, body.To), s.maxRangeDays())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.runTemplate(r.Context(), body.Query, tr, false)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListPanels(w http.ResponseWriter, r *http.Request) {
	panels, err := s.listPanels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"panels": panels})
}

func (s *Server) handleCreatePanel(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "edit") {
		return
	}
	var p Panel
	if err := readJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.createPanel(r.Context(), p)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, "panel.create", strconv.FormatInt(created.ID, 10), map[string]any{"title": created.Title})
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleDeletePanel(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "edit") {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid panel id")
		return
	}
	if err := s.deletePanel(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, "panel.delete", strconv.FormatInt(id, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	tr, err := parseRange(r.URL.Query(), s.maxRangeDays())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.listLogs(r.Context(), tr, r.URL.Query())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*Result
		Places map[string]origin `json:"places"`
	}{res, s.originsIn(res)})
}

func (s *Server) handleLog(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid log id")
		return
	}
	res, err := s.getLog(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(res.Rows) == 0 {
		writeError(w, http.StatusNotFound, "log not found")
		return
	}
	ip := ""
	if i := slices.Index(res.Columns, "ip"); i >= 0 {
		ip = toString(res.Rows[0][i])
	}
	writeJSON(w, http.StatusOK, struct {
		*Result
		Origin origin `json:"origin"`
	}{res, s.originOf(ip)})
}

// fail maps query errors to 400 with their message; anything else is logged
// and reported as a generic upstream failure.
func (s *Server) fail(w http.ResponseWriter, err error) {
	var qe *queryError
	if errors.As(err, &qe) {
		writeError(w, http.StatusBadRequest, qe.Error())
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	s.logger.Error("analytics request failed", "err", err)
	writeError(w, http.StatusBadGateway, "upstream request failed")
}

// spa serves built assets and falls back to index.html for client routes.
func (s *Server) spa() http.Handler {
	files := http.FileServerFS(s.static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" {
			if f, err := s.static.Open(name); err == nil {
				st, statErr := f.Stat()
				f.Close()
				if statErr == nil && !st.IsDir() {
					if strings.HasPrefix(name, "assets/") {
						// Vite fingerprints asset names, so they never change.
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
		}
		index, err := fs.ReadFile(s.static, "index.html")
		if err != nil {
			http.Error(w, "frontend is not built; run npm run build in web/analytics", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}

// drainBodies reads what a handler left of a small request body. A client
// that sent Connection: close would otherwise have its socket closed with
// unread data, which Windows turns into a reset that can cut off the end of
// the response.
func drainBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 256<<10))
		}
	})
}

func securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data:; font-src 'self' data:; connect-src 'self'; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func rangeValues(from, to string) map[string][]string {
	return map[string][]string{"from": {from}, "to": {to}}
}

func isJSON(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

func readJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid JSON body")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError answers with a message people read in the dashboard, so it
// starts with a capital letter whatever error it came from.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": sentence(msg)})
}

// sentence capitalizes the first letter of msg.
func sentence(msg string) string {
	r, n := utf8.DecodeRuneInString(msg)
	if n == 0 || !unicode.IsLower(r) {
		return msg
	}
	return string(unicode.ToUpper(r)) + msg[n:]
}

// missingTable reports a "table does not exist" error in any supported dialect.
func missingTable(err error, table string) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, table) &&
		(strings.Contains(msg, "no such table") || strings.Contains(msg, "does not exist") || strings.Contains(msg, "doesn't exist"))
}
