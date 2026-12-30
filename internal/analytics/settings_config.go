package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Settings → Server: the server's options, kept in visionary_settings as
// config.<key> and edited in the dashboard. Only the database connection,
// VISIONARY_ADDR and VISIONARY_ENABLE_AUTH come from the environment.
//
// A value is read as the stored setting, else the default.

type confKind string

const (
	confText     confKind = "text"
	confLong     confKind = "long" // several lines
	confSecret   confKind = "secret"
	confInt      confKind = "int"
	confFloat    confKind = "float"
	confBool     confKind = "bool"
	confDuration confKind = "duration"
	confChoice   confKind = "choice"
)

// confDef is one setting, named by its key.
type confDef struct {
	Key     string   `json:"key"`
	Group   string   `json:"group"`
	Label   string   `json:"label"`
	Help    string   `json:"help"`
	Kind    confKind `json:"kind"`
	Default string   `json:"default"`
	Choices []string `json:"choices,omitempty"`
	// Min and Max bound numbers (and durations, in seconds); 0 is unbounded.
	Min float64 `json:"min,omitempty"`
	Max float64 `json:"max,omitempty"`
	// Restart marks values read once at start.
	Restart bool `json:"restart,omitempty"`
}

const settingConfig = "config."

var confGroups = []struct {
	Key, Label, Help string
}{
	{"analyst", "AI analyst", "The model behind Explore and Ask, and what it should know about your data."},
	// Shown on Settings → Sign-in
	{"signin", "Sessions", "How long people stay signed in."},
	{"sessions", "Proxy and access", "How the server sits behind a proxy, and who can reach Visionary."},
	{"email", "Email", "The SMTP server for email alerts and digests."},
	{"alerts", "Alerts", "How often alert rules are checked, and the time zone of digests."},
	{"ingest", "Ingest", "Keys, origins and rate limits for SDKs, OpenTelemetry, host agents and frontend apps. Keys created under API keys work as well."},
	{"security", "Security detectors", "What the request log is scanned for, and how sensitive each detector is."},
	{"security_accounts", "Account takeover", "Signs that someone else is using an account: new places and devices, impossible travel, and changes right after a risky sign-in."},
	{"security_abuse", "API abuse", "Scraping, guessing IDs, injection attempts, per-route limits, and sign-up or code-sending floods."},
	{"security_intel", "Threat intelligence", "Where IP addresses are, who runs them, and whether a blocklist names them."},
	{"security_response", "Response", "Where Block IP and End sessions on a finding are sent."},
	{"ci", "CI", "GitHub Actions sends workflow runs and jobs to /api/ingest/ci/github, signed with this secret. Other CI systems post runs and JUnit reports with a server key."},
	{"logs_archive", "Log archive", "An S3-compatible bucket (AWS S3, Cloudflare R2, MinIO, Backblaze B2) that keeps every finished hour of logs as gzipped NDJSON, so they outlive retention. Archived hours can be loaded back from Settings → Logs."},
	{"other", "Other", ""},
}

var confDefs = []confDef{
	{Key: "ai_provider", Group: "analyst", Label: "Provider", Help: "Who runs the model. Each one's address is known; only what it needs is asked for.", Kind: confChoice, Choices: aiProviderIDs(), Default: "openai"},
	{Key: "openai_api_key", Group: "analyst", Label: "OpenAI API key", Kind: confSecret},
	{Key: "anthropic_api_key", Group: "analyst", Label: "Anthropic API key", Kind: confSecret},
	{Key: "gemini_api_key", Group: "analyst", Label: "Gemini API key", Kind: confSecret},
	{Key: "azure_openai_api_key", Group: "analyst", Label: "Azure OpenAI API key", Kind: confSecret},
	{Key: "azure_openai_endpoint", Group: "analyst", Label: "Azure resource", Help: "The resource name, or its endpoint such as https://my-resource.openai.azure.com.", Kind: confText},
	{Key: "azure_openai_api_version", Group: "analyst", Label: "API version", Kind: confText, Default: "2024-10-21"},
	{Key: "openrouter_api_key", Group: "analyst", Label: "OpenRouter API key", Kind: confSecret},
	{Key: "groq_api_key", Group: "analyst", Label: "Groq API key", Kind: confSecret},
	{Key: "mistral_api_key", Group: "analyst", Label: "Mistral API key", Kind: confSecret},
	{Key: "deepseek_api_key", Group: "analyst", Label: "DeepSeek API key", Kind: confSecret},
	{Key: "together_api_key", Group: "analyst", Label: "Together AI API key", Kind: confSecret},
	{Key: "ollama_host", Group: "analyst", Label: "Ollama address", Help: "Where Ollama runs, seen from this server.", Kind: confText, Default: "http://localhost:11434"},
	{Key: "lmstudio_host", Group: "analyst", Label: "LM Studio address", Help: "Where LM Studio's server runs, seen from this server.", Kind: confText, Default: "http://localhost:1234"},
	{Key: "vllm_host", Group: "analyst", Label: "vLLM address", Help: "Where vLLM serves, seen from this server.", Kind: confText, Default: "http://localhost:8000"},
	{Key: "openai_api_base", Group: "analyst", Label: "Base URL", Help: "The API's address up to /chat/completions, e.g. https://llm.example.com/v1.", Kind: confText},
	{Key: "custom_api_key", Group: "analyst", Label: "API key", Help: "Leave empty if the server takes none.", Kind: confSecret},
	{Key: "model", Group: "analyst", Label: "Model", Help: "Empty uses the provider's default.", Kind: confText},
	{Key: "explore_tables", Group: "analyst", Label: "Your tables Explore may read", Help: "Comma-separated tables of your application in this database, e.g. users, orders. Explore and the analyst can then join them with logs and requests, read-only; their rows are sent to the model like any result. Visionary's own tables with secrets are never readable.", Kind: confText},
	{Key: "reasoning", Group: "analyst", Label: "Reasoning effort", Help: "For reasoning models on OpenAI-style APIs; leave empty for others.", Kind: confChoice, Choices: []string{"", "low", "medium", "high"}},
	{Key: "app_name", Group: "analyst", Label: "Product name", Help: "The product whose API is analysed, used in answers.", Kind: confText, Default: "the application"},
	{Key: "data_notes", Group: "analyst", Label: "Notes about your data", Help: "Anything the analyst should know, such as what each user_role means.", Kind: confLong},
	{Key: "max_rows", Group: "analyst", Label: "Rows per query", Help: "The most rows a query returns.", Kind: confInt, Default: "5000", Min: 1, Max: 100000},
	{Key: "max_range_days", Group: "analyst", Label: "Longest time range (days)", Kind: confInt, Default: "90", Min: 1, Max: 3650},

	{Key: "session_ttl", Group: "signin", Label: "Session length", Help: "Sign-ins last this long at most, or until the API's token expires.", Kind: confDuration, Default: "12h", Min: 300},
	{Key: "role_check_interval", Group: "signin", Label: "Re-check roles every", Help: "How often a signed-in user's role is confirmed with your API.", Kind: confDuration, Default: "5m", Min: 30},
	{Key: "trust_proxy", Group: "sessions", Label: "Behind a trusted proxy", Help: "Read the client IP and scheme from X-Forwarded-For and X-Forwarded-Proto.", Kind: confBool, Default: "false"},
	{Key: "trusted_proxy_ranges", Group: "sessions", Label: "Public proxy ranges", Help: "Comma-separated addresses or CIDR ranges of proxies in front of Visionary that have public addresses, such as Cloudflare's. Private addresses are always taken as proxies. Without this, a CDN in front of another proxy is seen as the client.", Kind: confText},
	{Key: "secure_cookie", Group: "sessions", Label: "Secure cookie", Help: "auto sets it on HTTPS requests.", Kind: confChoice, Choices: []string{"auto", "true", "false"}, Default: "auto"},
	{Key: "portal_allow_ips", Group: "sessions", Label: "Allow Visionary only from", Help: "Comma-separated addresses or CIDR ranges. Empty allows every address; the server's own machine is always allowed, so you can't lock yourself out. To choose countries or draw areas instead, use Access.", Kind: confText},
	{Key: "access_allow_ips", Group: "sessions", Label: "Always allowed by access rules", Help: "Comma-separated addresses or CIDR ranges that no rule on the Access page refuses, on Visionary, machines or containers. Add your office, your VPN, and servers that live in a country you block.", Kind: confText},
	{Key: "portal_require_2fa", Group: "sessions", Label: "Require two-step sign-in", Help: "Accounts mode: everyone must set up an authenticator app before using Visionary.", Kind: confBool, Default: "false"},

	{Key: "smtp_host", Group: "email", Label: "SMTP host", Kind: confText},
	{Key: "smtp_port", Group: "email", Label: "Port", Kind: confInt, Default: "587", Min: 1, Max: 65535},
	{Key: "smtp_user", Group: "email", Label: "User", Kind: confText},
	{Key: "smtp_password", Group: "email", Label: "Password", Kind: confSecret},
	{Key: "smtp_from", Group: "email", Label: "From address", Help: "Defaults to the user.", Kind: confText},

	{Key: "alerts_interval", Group: "alerts", Label: "Check rules every", Kind: confDuration, Default: "1m", Min: 10, Restart: true},
	{Key: "digest_tz", Group: "alerts", Label: "Digest time zone", Help: "An IANA name such as Asia/Kolkata; UTC when empty.", Kind: confText},

	{Key: "ingest_keys", Group: "ingest", Label: "Server keys", Help: "Comma-separated keys SDKs, OpenTelemetry and host agents may send with.", Kind: confSecret},
	{Key: "client_keys", Group: "ingest", Label: "Client keys", Help: "Comma-separated keys for browser and mobile apps.", Kind: confSecret},
	{Key: "default_environment", Group: "ingest", Label: "Default environment", Help: "The environment (production, stage) given to data that names none and whose key has none: OpenTelemetry, shipped logs, syslog, remote write and CI. Empty leaves it unset. SDKs and host agents always send their own.", Kind: confText},
	{Key: "client_origins", Group: "ingest", Label: "Allowed web origins", Help: "Comma-separated, e.g. https://app.example.com. Empty allows any.", Kind: confText},
	{Key: "client_rate_per_ip", Group: "ingest", Label: "Frontend events per IP per minute", Help: "0 turns the limit off.", Kind: confInt, Default: "120", Max: 1000000},
	{Key: "client_rate_per_key", Group: "ingest", Label: "Frontend events per key per minute", Help: "0 turns the limit off.", Kind: confInt, Default: "6000", Max: 10000000},
	{Key: "replay", Group: "ingest", Label: "Accept session replays", Help: "Stores the page recordings the browser SDK sends when its replay option is on. Inputs are masked on the device; see Help on Frontend.", Kind: confBool, Default: "false"},
	{Key: "replay_max_mb", Group: "ingest", Label: "Session replay storage (MB)", Help: "When replays take more than this, the oldest are deleted. 0 means no cap; Settings → Data sets how long they are kept.", Kind: confInt, Default: "2048", Max: 10000000},
	{Key: "otlp_rate", Group: "ingest", Label: "OpenTelemetry requests per second", Kind: confInt, Default: "50", Max: 100000},
	{Key: "otlp_grpc", Group: "ingest", Label: "Accept OpenTelemetry over gRPC", Help: "Serves OTLP/gRPC on the port below, for exporters set to OTEL_EXPORTER_OTLP_PROTOCOL=grpc. OTLP/HTTP on the main port always works. Plaintext: put TLS in front with a proxy that speaks HTTP/2.", Kind: confBool, Default: "false", Restart: true},
	{Key: "otlp_grpc_addr", Group: "ingest", Label: "OpenTelemetry gRPC address", Help: "host:port or :port to listen on.", Kind: confText, Default: ":4317", Restart: true},
	{Key: "sdk_system_metrics", Group: "ingest", Label: "SDK system metrics", Help: "Server SDKs sample the machine and process they run in (CPU, memory, disks, network, runtime) for the System page, for teams not running the host agent. Turning it off stops every service within 30 seconds, without a redeploy. VISIONARY_SYSTEM_METRICS=false turns it off in one service. Older SDK versions ignore this switch.", Kind: confBool, Default: "true"},
	{Key: "push_rate", Group: "ingest", Label: "Data push requests per second", Help: "Requests from SDKs that send with a visionary:// URL. Extra ones are told to try again.", Kind: confInt, Default: "200", Max: 100000},
	{Key: "agent_rate", Group: "ingest", Label: "Host agent reports per second", Kind: confInt, Default: "50", Max: 100000},
	{Key: "spans", Group: "ingest", Label: "Keep OpenTelemetry spans", Kind: confBool, Default: "true"},
	{Key: "errors", Group: "ingest", Label: "Keep OpenTelemetry errors", Kind: confBool, Default: "true"},
	{Key: "span_threshold_ms", Group: "ingest", Label: "Span threshold outside requests (ms)", Kind: confInt, Default: "100", Max: 600000},
	{Key: "span_max", Group: "ingest", Label: "Spans kept per request", Kind: confInt, Default: "100", Max: 10000},

	{Key: "security", Group: "security", Label: "Detectors on", Kind: confBool, Default: "true", Restart: true},
	{Key: "security_interval", Group: "security", Label: "Scan every", Kind: confDuration, Default: "1m", Min: 10, Restart: true},
	{Key: "security_window", Group: "security", Label: "Look back", Kind: confDuration, Default: "5m", Min: 60, Max: 3600, Restart: true},
	{Key: "security_dedupe", Group: "security", Label: "Repeat a finding after", Kind: confDuration, Default: "10m", Restart: true},
	{Key: "security_bruteforce", Group: "security", Label: "Failed logins from one IP", Kind: confInt, Default: "10", Min: 1, Restart: true},
	{Key: "security_stuffing_accounts", Group: "security", Label: "Accounts tried from one IP", Kind: confInt, Default: "5", Min: 1, Restart: true},
	{Key: "security_targeted_ips", Group: "security", Label: "IPs failing on one account", Kind: confInt, Default: "5", Min: 1, Restart: true},
	{Key: "security_scanner_hits", Group: "security", Label: "Scanner paths from one IP", Kind: confInt, Default: "3", Min: 1, Restart: true},
	{Key: "security_rate_min", Group: "security", Label: "Requests per minute before a rate finding", Kind: confInt, Default: "120", Min: 1, Restart: true},
	{Key: "security_rate_factor", Group: "security", Label: "Times the usual rate", Kind: confFloat, Default: "5", Min: 1, Restart: true},
	{Key: "security_forbidden", Group: "security", Label: "403s from one IP", Kind: confInt, Default: "20", Min: 1, Restart: true},
	{Key: "security_login_routes", Group: "security", Label: "Login routes", Help: "Comma-separated words or routes; empty matches login, signin, auth, token, otp, password and session.", Kind: confText, Restart: true},
	{Key: "security_ignore_ips", Group: "security", Label: "Ignore IPs", Help: "Comma-separated addresses or CIDR ranges, such as your own monitors.", Kind: confText, Restart: true},
	{Key: "security_other_account_fails", Group: "security", Label: "Failed sign-ins as someone else", Help: "A browser signed in as one user that fails this many times to sign in as another account.", Kind: confInt, Default: "3", Min: 1, Restart: true},
	{Key: "security_portal_failures", Group: "security", Label: "Failed Visionary sign-ins from one IP", Help: "Sign-ins to this dashboard, from its audit log.", Kind: confInt, Default: "5", Min: 1, Restart: true},
	{Key: "security_slow_window", Group: "security", Label: "Slow attacks: look back", Help: "A second, longer window for attacks that stay under the limits above.", Kind: confDuration, Default: "24h", Min: 3600, Max: 604800, Restart: true},
	{Key: "security_slow_failures", Group: "security", Label: "Slow attacks: failed logins from one IP", Kind: confInt, Default: "30", Min: 1, Restart: true},
	{Key: "security_slow_ips", Group: "security", Label: "Slow attacks: IPs failing on one account", Kind: confInt, Default: "10", Min: 1, Restart: true},
	{Key: "security_distributed_ips", Group: "security", Label: "Distributed attacks: IPs failing on login routes", Help: "Many addresses each failing only a few times, as a botnet does.", Kind: confInt, Default: "50", Min: 2, Restart: true},

	{Key: "security_user_ips", Group: "security_accounts", Label: "IPs for one user at once", Help: "One account used from this many addresses in one window, in different countries or on different devices, looks like a stolen session.", Kind: confInt, Default: "5", Min: 2, Restart: true},
	{Key: "security_sensitive_routes", Group: "security_accounts", Label: "Sensitive routes", Help: "Comma-separated words or routes; empty matches password, email, phone, mfa, 2fa, totp, recovery, api-key, payout, bank and withdraw.", Kind: confText, Restart: true},
	{Key: "security_risky_window", Group: "security_accounts", Label: "Watch changes after a risky sign-in for", Kind: confDuration, Default: "1h", Min: 300, Max: 86400, Restart: true},

	{Key: "security_enum_ids", Group: "security_abuse", Label: "Records read through one route", Help: "Distinct IDs one user or IP reads through a route such as /orders/:id in one window.", Kind: confInt, Default: "50", Min: 2, Restart: true},
	{Key: "security_idor_ids", Group: "security_abuse", Label: "Records refused through one route", Help: "Distinct IDs answered 403 or 404 for one user or IP: someone trying records that aren't theirs.", Kind: confInt, Default: "20", Min: 2, Restart: true},
	{Key: "security_injection_hits", Group: "security_abuse", Label: "Injection attempts from one IP", Help: "SQL injection, script, template, command or JNDI patterns in a path or query string.", Kind: confInt, Default: "3", Min: 1, Restart: true},
	{Key: "security_route_limits", Group: "security_abuse", Label: "Route limits", Help: "One per line: an optional method, a route or path glob, and requests per minute for one user or IP. Example: POST /api/export* 10. Only flags; to refuse the requests, enforce them under Security → Rate limits.", Kind: confLong, Restart: true},
	{Key: "security_rate_limited_hits", Group: "security_abuse", Label: "Rate-limited requests from one IP", Help: "Requests the SDKs refused under Security → Rate limits, in the window, before an IP becomes a finding.", Kind: confInt, Default: "100", Min: 1, Restart: true},
	{Key: "security_signup_routes", Group: "security_abuse", Label: "Sign-up routes", Help: "Comma-separated words or routes; empty matches signup, sign-up, register and create-account.", Kind: confText, Restart: true},
	{Key: "security_signup_max", Group: "security_abuse", Label: "Sign-ups from one IP", Kind: confInt, Default: "10", Min: 1, Restart: true},
	{Key: "security_otp_routes", Group: "security_abuse", Label: "Code-sending routes", Help: "Comma-separated words or routes; empty matches otp, send-code, verify, magic-link, resend and sms.", Kind: confText, Restart: true},
	{Key: "security_otp_max", Group: "security_abuse", Label: "Codes sent from one IP", Kind: confInt, Default: "10", Min: 1, Restart: true},

	{Key: "geoip_city_db", Group: "security_intel", Label: "Location database", Help: "A GeoLite2-City or DB-IP City Lite .mmdb file: a path on the server, or an http(s) URL to download it from (.mmdb, .gz or MaxMind's .tar.gz). A URL is kept in a private folder on the server, checked, refreshed daily, and deleted when you change or clear it. GeoLite2 City is downloaded by default; clear this to do without. Adds places to findings and turns on the new-location and impossible-travel checks.", Kind: confText, Default: defaultCityDB},
	{Key: "geoip_asn_db", Group: "security_intel", Label: "Network database", Help: "A GeoLite2-ASN or DB-IP ASN Lite .mmdb file: a path on the server, or an http(s) URL to download it from, handled the same way as the location database. GeoLite2 ASN is downloaded by default. Names who runs each address.", Kind: confText, Default: defaultASNDB},
	{Key: "security_blocklists", Group: "security_intel", Label: "Blocklist feeds", Help: "One URL per line, each a list of IP addresses or CIDR ranges, such as https://check.torproject.org/torbulkexitlist. Fetched every 6 hours; findings from listed addresses are raised one level.", Kind: confLong},

	{Key: "security_osv", Group: "security_intel", Label: "Look up vulnerable packages", Help: "Sends the package names and versions your services report, and those of the system packages in your container images, to osv.dev to find known vulnerabilities for Security → Posture and Containers. Nothing else is sent.", Kind: confBool, Default: "true"},

	{Key: "security_action_webhook", Group: "security_response", Label: "Action webhook", Help: "Block IP and End sessions on a finding POST JSON here, for your firewall, API gateway or app to act on.", Kind: confText},
	{Key: "security_action_secret", Group: "security_response", Label: "Webhook signing secret", Help: "Signs each call with HMAC-SHA256 in the X-Visionary-Signature header.", Kind: confSecret},

	{Key: "github_webhook_secret", Group: "ci", Label: "GitHub webhook secret", Help: "The secret of the repository or organization webhook that sends Workflow runs and Workflow jobs events. Without it the webhook is refused.", Kind: confSecret},

	{Key: "logs_archive_endpoint", Group: "logs_archive", Label: "Endpoint", Help: "e.g. https://s3.us-east-1.amazonaws.com, https://<account>.r2.cloudflarestorage.com, http://minio:9000. Empty turns the archive off.", Kind: confText},
	{Key: "logs_archive_bucket", Group: "logs_archive", Label: "Bucket", Kind: confText},
	{Key: "logs_archive_region", Group: "logs_archive", Label: "Region", Help: "auto for R2; the bucket's region for S3.", Kind: confText, Default: "auto"},
	{Key: "logs_archive_access_key", Group: "logs_archive", Label: "Access key ID", Kind: confText},
	{Key: "logs_archive_secret_key", Group: "logs_archive", Label: "Secret access key", Kind: confSecret},
	{Key: "logs_archive_prefix", Group: "logs_archive", Label: "Folder", Help: "Objects are written under it, as <folder>/2026/10/28/11.ndjson.gz.", Kind: confText, Default: "visionary-logs"},
	{Key: "rollups", Group: "other", Label: "Chart summaries", Help: "Pre-aggregate requests and system metrics so long ranges load fast.", Kind: confBool, Default: "true", Restart: true},
	{Key: "uptime_allow_private", Group: "other", Label: "Uptime checks may reach private addresses", Kind: confBool, Default: "false"},
	{Key: "outbound_allow_private", Group: "other", Label: "Webhooks and feeds may reach private addresses", Help: "Alert webhooks, the security action webhook and blocklist feeds can't reach loopback or private addresses unless this is on. Cloud metadata addresses stay blocked either way.", Kind: confBool, Default: "false"},
	{Key: "uptime_override_hosts", Group: "other", Label: "Hosts runs from CI may target", Help: "A run from CI can point checks at another origin, such as a preview deployment. The check's own site is always allowed (pr-12.example.com for app.example.com); list other hosts here, comma separated, with * as a wildcard: *.vercel.app, *.netlify.app.", Kind: confText},
	{Key: "uptime_chrome_path", Group: "other", Label: "Browser for browser checks", Help: "Path to Chrome, Chromium or Edge on the server. Empty uses VISIONARY_CHROME, then the usual install locations and PATH.", Kind: confText},
	{Key: "uptime_browser_workers", Group: "other", Label: "Browser checks at once", Help: "Each one is a browser tab; 1 or 2 suit a small server.", Kind: confInt, Default: "2", Min: 1, Max: 8, Restart: true},
	{Key: "update_check", Group: "other", Label: "Check for new versions", Kind: confBool, Default: "true"},
}

var confByKey = func() map[string]*confDef {
	m := make(map[string]*confDef, len(confDefs))
	for i := range confDefs {
		m[confDefs[i].Key] = &confDefs[i]
	}
	return m
}()

// conf returns a setting's value: stored, else the default. key must name a
// confDef.
func (s *Server) conf(key string) string {
	d, ok := confByKey[key]
	if !ok {
		panic("analytics: no setting for " + key)
	}
	if v, ok := s.live().Config[key]; ok {
		return v
	}
	return d.Default
}

func (s *Server) maxRows() int      { return s.confInt("max_rows") }
func (s *Server) maxRangeDays() int { return s.confInt("max_range_days") }

func (s *Server) confInt(key string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s.conf(key))); err == nil {
		return n
	}
	n, _ := strconv.Atoi(confByKey[key].Default)
	return n
}

func (s *Server) confFloat(key string) float64 {
	if f, err := strconv.ParseFloat(strings.TrimSpace(s.conf(key)), 64); err == nil {
		return f
	}
	f, _ := strconv.ParseFloat(confByKey[key].Default, 64)
	return f
}

func (s *Server) confBool(key string) bool {
	if b, err := strconv.ParseBool(strings.TrimSpace(s.conf(key))); err == nil {
		return b
	}
	b, _ := strconv.ParseBool(confByKey[key].Default)
	return b
}

func (s *Server) confDuration(key string) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.conf(key))); err == nil && d > 0 {
		return d
	}
	d, _ := time.ParseDuration(confByKey[key].Default)
	return d
}

// normalize checks a value for d and returns it as stored.
func (d *confDef) normalize(v string) (string, error) {
	v = strings.TrimSpace(v)
	bounds := func(f float64, unit string) error {
		if d.Min != 0 && f < d.Min || d.Max != 0 && f > d.Max || f < 0 {
			lo, hi := strconv.FormatFloat(d.Min, 'f', -1, 64), strconv.FormatFloat(d.Max, 'f', -1, 64)
			if d.Max == 0 {
				return fmt.Errorf("%s is at least %s%s", d.Label, lo, unit)
			}
			return fmt.Errorf("%s is %s to %s%s", d.Label, lo, hi, unit)
		}
		return nil
	}
	switch d.Kind {
	case confInt:
		n, err := strconv.Atoi(v)
		if err != nil {
			return "", fmt.Errorf("%s must be a whole number", d.Label)
		}
		return strconv.Itoa(n), bounds(float64(n), "")
	case confFloat:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return "", fmt.Errorf("%s must be a number", d.Label)
		}
		return strconv.FormatFloat(f, 'f', -1, 64), bounds(f, "")
	case confBool:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return "", fmt.Errorf("%s must be true or false", d.Label)
		}
		return strconv.FormatBool(b), nil
	case confDuration:
		t, err := time.ParseDuration(v)
		if err != nil || t <= 0 {
			return "", fmt.Errorf("%s must be a duration such as 30s, 5m or 12h", d.Label)
		}
		return t.String(), bounds(t.Seconds(), " seconds")
	case confChoice:
		for _, c := range d.Choices {
			if strings.EqualFold(v, c) {
				return c, nil
			}
		}
		return "", fmt.Errorf("%s must be one of %s", d.Label, strings.Join(d.Choices, ", "))
	}
	if len(v) > 100000 {
		return "", fmt.Errorf("%s is too long", d.Label)
	}
	if d.Key == "security_ignore_ips" {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p == "" {
				continue
			}
			if _, err := netip.ParsePrefix(p); err != nil {
				if _, err := netip.ParseAddr(p); err != nil {
					return "", fmt.Errorf("%q is not an IP address or CIDR range", p)
				}
			}
		}
	}
	if d.Key == "otlp_grpc_addr" {
		addr := v
		if !strings.Contains(addr, ":") {
			addr = ":" + addr
		}
		_, port, err := net.SplitHostPort(addr)
		if n, perr := strconv.Atoi(port); err != nil || perr != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%s must be host:port or :port", d.Label)
		}
	}
	if d.Key == "default_environment" && v != "" {
		e := normEnvironment(v)
		if e == "" {
			return "", fmt.Errorf("%q is not an environment name: use up to 63 letters, digits, dots, dashes or underscores, starting with a letter or digit", v)
		}
		v = e
	}
	if d.Key == "digest_tz" && v != "" {
		if _, err := time.LoadLocation(v); err != nil {
			return "", fmt.Errorf("%q is not a time zone", v)
		}
	}
	return v, nil
}

// confValue is one setting as the dashboard sees it. Secrets are never sent
// back: only whether one is set.
type confValue struct {
	confDef
	Value  string `json:"value"`
	Set    bool   `json:"set"`
	Stored bool   `json:"stored"`
}

func (s *Server) confView() []confValue {
	stored := s.live().Config
	out := make([]confValue, 0, len(confDefs))
	for _, d := range confDefs {
		v := confValue{confDef: d}
		raw, ok := stored[d.Key]
		v.Stored = ok
		if !ok {
			raw = d.Default
		}
		v.Set = raw != ""
		if d.Kind != confSecret {
			v.Value = raw
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) handleConfigSettings(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": confGroups, "settings": s.confView(), "restart_pending": s.restartPending(), "ai_providers": aiProviders})
}

// handleRevealSecret shows one stored secret to an admin who asks for it. The
// settings list never carries secrets; each reveal is audited instead.
func (s *Server) handleRevealSecret(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	key := r.PathValue("key")
	if d, ok := confByKey[key]; !ok || d.Kind != confSecret {
		writeError(w, http.StatusNotFound, "no secret setting "+key)
		return
	}
	s.audit(r, "settings.secret_viewed", key, nil)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"value": s.conf(key)})
}

// handlePutConfig saves settings by key; null resets one to its default.
// A secret left out stays as it is.
func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "admin") {
		return
	}
	var body map[string]*string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	set, reset := map[string]string{}, []string{}
	var changed []string
	for k, v := range body {
		d, ok := confByKey[k]
		if !ok {
			writeError(w, http.StatusBadRequest, "unknown setting "+k)
			return
		}
		if v == nil {
			reset = append(reset, settingConfig+k)
			changed = append(changed, k)
			continue
		}
		val, err := d.normalize(*v)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		set[settingConfig+k] = val
		changed = append(changed, k)
	}
	if slices.ContainsFunc(changed, func(k string) bool {
		return k == "access_allow_ips" || k == "portal_allow_ips" || k == "trusted_proxy_ranges"
	}) {
		next := func(k string) string {
			if v, ok := set[settingConfig+k]; ok {
				return v
			}
			if slices.Contains(reset, settingConfig+k) {
				return ""
			}
			return s.conf(k)
		}
		if err := s.checkAccessAllow(r, next); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.writeSettings(r.Context(), set); err != nil {
		s.fail(w, err)
		return
	}
	if err := s.deleteSettings(r.Context(), reset); err != nil {
		s.fail(w, err)
		return
	}
	// Names only: values may be secrets.
	s.audit(r, "settings.server", "", map[string]any{"changed": changed})
	if err := s.refreshLive(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	s.applyConfig()
	for _, k := range changed {
		if k == "geoip_city_db" || k == "geoip_asn_db" {
			// Start the fetch now instead of at the loop's next tick.
			in := s.intel()
			in.mu.Lock()
			in.checked = time.Time{}
			in.mu.Unlock()
			go s.syncGeoDBs(context.WithoutCancel(r.Context()), false)
			break
		}
	}
	s.handleConfigSettings(w, r)
}

// applyConfig rebuilds what is made from settings rather than read at each
// use: the analyst's client.
func (s *Server) applyConfig() {
	setOwnTables(s.conf("explore_tables"))
	next := s.newLLM()
	prev := s.llmP.Load()
	if prev != nil && next != nil && prev.cfg == next.cfg {
		return
	}
	switch {
	case prev == nil && next == nil && !s.analystLogged.Swap(true):
		s.logger.Info("the AI analyst is off until a model provider is set up in Settings → Server")
	case prev != nil && next == nil:
		s.logger.Info("the AI analyst is off: its provider is no longer set up")
	case next != nil:
		s.logger.Info("AI analyst", "provider", next.cfg.Provider, "model", next.cfg.Model)
	}
	s.llmP.Store(next)
}

// deleteSettings removes rows, so their defaults apply again.
func (s *Server) deleteSettings(ctx context.Context, names []string) error {
	for _, n := range names {
		if err := s.db.Exec(ctx, `DELETE FROM visionary_settings WHERE name = ?`, n); err != nil {
			return dbErr(err)
		}
	}
	s.announce("settings")
	return nil
}
