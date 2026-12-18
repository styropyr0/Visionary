# Security: OWASP API Top 10 / CWE tagging, attack-origin Sankey, and attack map

## Intent and why

Visionary's Security module already detects attacks (`security_events`,
produced by the rules in `internal/analytics/security_rules_library.go`) and
already tags every rule with a MITRE ATT&CK Tactic/Technique. It has no
framework-literate classification for API-specific findings (OWASP API
Security Top 10 / CWE), and no visual answer to "where did this come from and
what did it hit" at a glance. A competitor's API security product
(CodeXray) markets exactly that: an OWASP mapping and a view of attack
origins. This project closes that specific gap by *labeling and
visualizing data Visionary already collects* — it adds no new detector and
no new data collection.

This is the first of three planned follow-ups (per-endpoint risk scoring,
then a compliance export); those are separate design docs. Passive L7/network
capture was considered and explicitly dropped by the user.

## Goals

- Tag every built-in detection rule template with an OWASP API Security Top
  10 (2023) category and one representative CWE ID.
- Surface that tag wherever a finding or rule already appears (Findings
  table, rule detail, Signals).
- Add a Sankey diagram — Source country → OWASP category → Target route —
  to Security → Traffic, scoped to the page's existing time range, with an
  OWASP-category filter (chips).
- Add a world map (reusing the Locations globe/map) to the same tab,
  plotting where attack-flagged requests came from, sized by count, sharing
  the same OWASP filter as the Sankey.

## Non-goals

- Automatically tagging user-authored custom rules (`security_rules`) with
  an OWASP category — there's no sound way to infer one. They get an
  optional, blank-by-default field instead.
- Per-endpoint risk scoring and the compliance export — next projects.
- Any change to detection logic, thresholds, or what gets written to
  `security_events`.
- Passive L7/network capture — dropped.

## Anti-goals

(Things that would make this a failure even if it technically works.)

- A Sankey so dense with thin threads between many countries/routes that it
  reads as a hairball instead of an answer.
- An OWASP/CWE mapping that's wrong or sloppy — this is the one part of the
  feature making a factual claim ("this finding is a CWE-307"), so it has to
  hold up, not just look plausible.
- Showing the map or Sankey as empty with no explanation when no geo
  database is configured, instead of the same prompt Locations already
  shows.

## Constraints

- Reuse the existing GeoIP setup (Settings → Server → Threat intelligence,
  `s.lookupIP` in `security_intel.go`) — no second geo system.
- Follow the existing tagging pattern on `ruleTemplate` (parallel fields,
  not a redesign of the rules engine).
- Reuse the chart stack (echarts, `web/src/charts/option.ts`) and the
  Locations geo-grouping helpers (`requestsByIP`, `groupPlaces`, `cityKey`,
  `cityList` in `internal/analytics/locations.go`) rather than inventing a
  parallel aggregation path.
- Geo resolution stays an in-memory mmdb lookup per distinct IP in range —
  same cost Locations already pays; no new network calls per request.

## Approaches considered, and what was picked

1. **Scope of the Sankey/map** — *all* findings that have an IP, filterable
   by OWASP category (**picked**) vs. restricting to web/injection-category
   findings only (rejected: loses brute-force/credential-stuffing
   geography, which is one filter click away either way under the picked
   option).
2. **Placement** — Security → Traffic tab, which already has "Findings by
   kind," "Top offending IPs," "Top probed paths" at the same grain
   (**picked**) vs. a new tab (rejected: redundant surface for the same
   data).
3. **Sankey shape** — three columns, Source country → OWASP category →
   Target route (**picked**) vs. a two-column variant (rejected: drops
   the "landed where" dimension that was the point of asking for this).
4. **Taxonomy** — OWASP API Security Top 10 (2023), API1–API10, each with
   one representative CWE (**picked**: precise for an API product) vs.
   mirroring CodeXray's labels from the competitor screenshot (rejected:
   those labels mix the *web* OWASP Top 10 2021 numbering inconsistently —
   e.g. labeling XSS "A7" when A07:2021 is actually authentication
   failures — not worth reproducing an error).

## Decided (the builder shouldn't need to re-decide these)

**Backend**

- Add `OWASP string` and `CWE string` to `ruleTemplate` and `detectionRule`
  (`security_rules_library.go`), filled in for every built-in template. A
  draft mapping is below for a reviewer to sanity-check, not gospel.
- Custom (non-template) rules in `security_rules` get the same two columns,
  nullable, blank by default. A picker UI for setting them by hand can come
  later; not required for this project.
- **Tagging a `security_events` row with OWASP/CWE** (builder-check found
  this underspecified; resolved and confirmed against a mock-data spike):
  `security_events.kind` is not a template ID. Two source families need two
  lookups, both done once per query, not per row:
  - Rule-sourced findings have `kind = "rule:" + security_rules.id`. Join
    `security_events` → `security_rules` (strip the `"rule:"` prefix to get
    the id) → read `security_rules.template`, then look that template up in
    the in-memory `ruleTemplates` table for its `OWASP`/`CWE`.
  - Hardcoded-detector findings (`security_detect.go`/`security_more.go`:
    `credential_stuffing`, `auth_bruteforce`, `scanner`, and the rest) have
    no template at all — their `kind` literal *is* the identity. Add a
    small static `map[string]struct{ OWASP, CWE string }` keyed by these
    kinds, next to the detectors that emit them, and fall back to it when
    the row's kind doesn't resolve via the rule-template path.
  - A kind that resolves through neither path (host-agent or audit-log
    kinds, which aren't API findings) gets no OWASP tag and is excluded
    from the Sankey/map, not shown as "Other OWASP".
- **Target route column** (the other builder-check gap): `target` on
  `security_events` is the rule's `GroupBy` value, which for IP-keyed rules
  (most web-attack templates) is the IP address itself, not a path —
  `security_events` has no route/path column, and `target == ip` is exactly
  how to tell those rows apart from ones that already carry a real route
  (`auth_bruteforce`, `credential_stuffing`, `idor_probe`, and others
  already set `target` to a route or label, not the IP — those are used
  directly, no lookup needed). For the `target == ip` rows, recover the
  route the same way `handleLocationCountry` already resolves per-IP detail
  from `api_logs`: build the `IN (...)` IP list with the existing `ipLists`
  helper (`internal/analytics/locations.go`) scoped to the same time range
  as the Sankey/map query (no separate per-event window), query
  `api_logs` grouped by `ip, COALESCE(route, path)` for those IPs, and take
  each IP's top route by count. An IP with no matching `api_logs` row
  (host-agent-only setups, or the SDK not logging routes) falls back to the
  literal `"Other"` node.
- New endpoint, e.g. `GET /api/security/attacks`, taking the usual time
  range plus an optional `owasp` filter, returning:
  - Sankey triples `{source_country, owasp, target_route, count}` — source
    countries capped at top 8 by count, target routes capped at top 10,
    overflow folded into one `"Other"` node on each side. The OWASP column
    is never capped (it's the fixed 10-item list already).
  - City-level dots `{city, country, lat, lon, count}` for the map, built
    the same way `requestsByIP` → `groupPlaces` → `cityKey` → `cityList`
    already build Locations' city list, but querying `security_events`
    (filtered to rows with a non-empty `ip`, resolving to an OWASP tag as
    above, and, when the filter is set, matching it) instead of `api_logs`.
- No geo database configured: the endpoint reports that the same way
  `handleLocations` already does, so the frontend can show the exact
  `DatabaseSetup` component Locations uses.

**Frontend**

- Add `"sankey"` to the `VizType` union (`web/src/lib/api.ts`) and a case in
  `charts/option.ts` building echarts' native `sankey` series — no new
  charting library.
- Add an OWASP-category chip row above both charts (same segmented-control
  pattern as Locations' metric picker) that filters both at once.
- Feed the map's city dots into the existing `WorldView` component
  unchanged: map `count` onto the field `WorldView` already sizes dots by
  (`requests`), with a custom `tip` renderer showing the attack-specific
  facts instead of request/latency stats. No changes to `WorldView` itself.
- Tag display: wherever a finding or rule already shows its ATT&CK
  Tactic/Technique, show the OWASP category and CWE next to it, same
  styling.

## Draft OWASP API Security Top 10 (2023) → CWE table

For the reviewer to check, not to take as final:

| OWASP | Category | CWE | Example rules |
|---|---|---|---|
| API1 | Broken Object Level Authorization | CWE-639 | `records_walk`, `forbidden_per_user` |
| API2 | Broken Authentication | CWE-287 (brute force: CWE-307) | `login_bruteforce`, `credential_stuffing`, `password_spray`, `failed_then_success`, `otp_guessing` |
| API3 | Broken Object Property Level Authorization | CWE-213 | `mass_export` |
| API4 | Unrestricted Resource Consumption | CWE-770 | `request_flood_ip`, `errors_from_one_ip` |
| API5 | Broken Function Level Authorization | CWE-285 | `app_user_new_ip_admin_route`, `new_admin_user` |
| API6 | Unrestricted Access to Sensitive Business Flows | CWE-799 | `card_testing`, `mass_delete` |
| API7 | Server Side Request Forgery | CWE-918 | `cloud_metadata` |
| API8 | Security Misconfiguration | CWE-16 | `config_file_probing`, `cms_admin_probing`, `odd_http_methods` |
| API9 | Improper Inventory Management | CWE-1059 | `forced_browsing`, `scanner_agent`, `graphql_introspection` |
| API10 | Unsafe Consumption of APIs | CWE-829 | `forged_webhooks`, `jndi_lookup` |

(`sql_injection`, `xss_attempts`, `command_injection`, `path_traversal`,
`injection_then_errors` don't have a dedicated 2023 API category — OWASP
folded classic injection into the broader list. These get **API8:
Security Misconfiguration** with their specific CWE kept precise:
CWE-89 (SQL), CWE-79 (XSS), CWE-78 (command), CWE-22 (path traversal).
Host-agent and Visionary-audit rules (`ssh_*`, `sudo_new_user`,
`new_api_key`, etc.) aren't API findings at all — they get no OWASP tag.)

## What's left to the builder

- The complete per-rule table for all ~33 templates (the one above covers
  representative examples, not every rule).
- Final top-N cutoffs (8 countries / 10 routes) — tune after looking at
  real data if the diagram looks off.
- Whether "Other" Sankey nodes get a distinct color or plain gray.
- Exact wording for the tag shown next to ATT&CK tags in the UI.

## Spike (throwaway, superseded by this doc)

A mock-data spike validated the Sankey/map rendering and the two decisions
above visually: `web/src/charts/option.ts` (`buildSankey`), a `"sankey"`
`VizType` in `web/src/lib/api.ts`, the `SankeyChart` registration in
`web/src/components/Chart.tsx`, and a hardcoded-mock "Attacks (spike)" tab
in `web/src/views/Security.tsx`. The chart-builder and `VizType` pieces are
real infrastructure and should be kept (with the hardcoded mock rows
removed) when wiring up the real `/api/security/attacks` endpoint; the
"Attacks (spike)" tab itself should be replaced by the real placement
decided above (Security → Traffic), not kept as a separate tab.
