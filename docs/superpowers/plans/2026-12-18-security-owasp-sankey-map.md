# OWASP API Top 10 / CWE Tagging + Attack Sankey/Map Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Tag every API-relevant detection rule and hardcoded detector with an OWASP API Security Top 10 (2023) category and a CWE, surface that tag wherever ATT&CK tags already show, and add a Sankey diagram (source country → OWASP category → target route) plus an attack-origin map to Security → Traffic, backed by a new `GET /api/security/attacks` endpoint.

**Architecture:** OWASP/CWE values live as two new string fields on `ruleTemplate` and `detectionRule` (same pattern as the existing `Tactic`/`Technique` fields) for rule-sourced findings, plus a small static `kind → {OWASP, CWE}` map for the ~20 hardcoded-detector kinds that have no template at all. A new query-time resolver (`resolveOWASP`) answers both cases for historical `security_events` rows, independent of whatever a finding's `detail` JSON happens to hold, so the new endpoint works over events written before this feature shipped. The new endpoint reuses `security_events`' existing `ip`/`target` columns, `s.lookupIP`, and the `ipLists` IN-list pattern `handleLocationCountry` already uses against `api_logs`, exactly as the design doc decided. The frontend keeps the spike's chart infrastructure (`buildSankey`, the `"sankey"` `VizType`) and throws away only its mock data and standalone tab, wiring the real panels into the existing Traffic tab instead.

**Tech Stack:** Go (database/sql via the existing `s.db.Query`/`s.db.Exec` wrapper), React + TypeScript, echarts (already wired for `"sankey"` from the spike).

**Spec:** `docs/superpowers/specs/2026-12-18-security-owasp-sankey-map-design.md`

## Global Constraints

- OWASP field values are short codes only: `"API1"` through `"API10"`, or `""` for untagged. Full category names live in a frontend-only label map (this taxonomy is fixed and never fetched from the backend, unlike the MITRE tactic/technique lists).
- CWE field values are `"CWE-<number>"` strings (e.g. `"CWE-307"`), or `""` for untagged.
- Host-agent (`hosts` category), Visionary-audit (`visionary` category), and container (`containers` category) rule templates get no OWASP/CWE tag — they are not API findings. Two hardcoded kinds are in the same position: `ssh_bruteforce` (host-agent) and `portal_bruteforce`/`portal_account_targeted` (Visionary's own sign-in portal, not the customer's API).
- No change to detection logic, thresholds, or the existing columns written to `security_events` (design doc non-goal). Tags are either carried in a finding's existing `detail` JSON blob (for display) or resolved at query time (for the new endpoint) — never a new `security_events` column.
- Sankey: source countries capped at top 8 by count, target routes capped at top 10 by count, overflow folded into one `"Other"` node per side. The OWASP column is never capped. The map is not capped by the Sankey's top-8 — it shows up to `locationMaxCities` (400) cities, same ceiling Locations already uses.
- No geo database configured: the endpoint responds the same shape `handleLocations` does (`{"enabled": false, "can_admin": ...}`) so the frontend can show the exact `DatabaseSetup` component Locations uses.

## Review Focus

- An `owasp` filter value that matches no rows (e.g. a category with zero findings in range) must return empty Sankey/map data, not an error or a 500 from an empty `IN ()` clause.
- A `security_events` row whose `kind` resolves to no OWASP tag (hosts/visionary/containers, or an unrecognized kind) must be dropped from the Sankey/map silently, never shown as a blank or `"Other"` OWASP node — only `source_country` and `target_route` ever fold into `"Other"`.
- An IP with no matching `api_logs` row in range (host-agent-only deployments, or an SDK not logging routes) must fall back to the `"Other"` target node, not an empty string or a crash.
- A custom (non-template) rule with no `owasp`/`cwe` ever set in its spec must round-trip through create/read/update as `""`, not `null` or a missing-key panic when the frontend reads the field.
- Two different rule IDs that both resolve to the same OWASP category must still sum into one Sankey link for that category, not two separate ones with the same label.

---

## Task 1: OWASP/CWE fields on `ruleTemplate` and `detectionRule`

**Files:**
- Modify: `internal/analytics/security_rules_library.go`
- Modify: `internal/analytics/security_rules.go`
- Test: `internal/analytics/security_rules_test.go`

**Interfaces:**
- Produces: `ruleTemplate.OWASP string`, `ruleTemplate.CWE string` fields; `detectionRule.OWASP string`, `detectionRule.CWE string` fields (JSON tags `"owasp,omitempty"` / `"cwe,omitempty"`); `templateByID(id string) (ruleTemplate, bool)` (already exists, now returns the new fields too).

- [ ] **Step 1: Write the failing test**

In `security_rules_test.go`, add `TestTemplateOWASPTags`: call `templateByID("sql_injection")` and assert `OWASP == "API8"` and `CWE == "CWE-89"`; call `templateByID("ssh_bruteforce_then_login")` and assert both are `""`; call `templateByID("records_walk")` and assert `OWASP == "API1"` and `CWE == "CWE-639"`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/analytics/... -run TestTemplateOWASPTags -v`
Expected: FAIL (`OWASP` undefined on `ruleTemplate`, compile error)

- [ ] **Step 3: Add `OWASP string` and `CWE string` fields to `ruleTemplate` (`security_rules_library.go`, in the struct starting at line 3) and to `detectionRule` (`security_rules.go`, in the struct starting at line 15), both with json tags `` `json:"owasp,omitempty"` `` / `` `json:"cwe,omitempty"` ``. Add `OWASP: t.OWASP, CWE: t.CWE` to `(t ruleTemplate) rule()`'s returned literal (`security_rules_library.go:25`).**

Then add `OWASP: "...", CWE: "..."` to every `ruleTemplates` literal whose `ID` appears in the table below (leave every other literal unchanged — no fields added means both stay `""`):

| ID | OWASP | CWE |
|---|---|---|
| login_bruteforce | API2 | CWE-307 |
| credential_stuffing | API2 | CWE-307 |
| password_spray | API2 | CWE-307 |
| failed_then_success | API2 | CWE-307 |
| otp_guessing | API2 | CWE-307 |
| new_country_for_user | API2 | CWE-287 |
| auth_error_spike | API2 | CWE-287 |
| password_reset_flood | API4 | CWE-770 |
| signup_probing | API2 | CWE-287 |
| rejected_tokens | API2 | CWE-287 |
| scripted_logins | API2 | CWE-287 |
| account_many_ips | API2 | CWE-287 |
| new_browser_for_user | API2 | CWE-287 |
| scan_then_login | API2 | CWE-287 |
| app_user_new_ip_admin_route | API5 | CWE-285 |
| forbidden_per_user | API1 | CWE-639 |
| mass_export | API3 | CWE-213 |
| card_testing | API6 | CWE-799 |
| mass_delete | API6 | CWE-799 |
| records_walk | API1 | CWE-639 |
| new_admin_user | API5 | CWE-285 |
| export_new_ip | API3 | CWE-213 |
| path_traversal | API8 | CWE-22 |
| sql_injection | API8 | CWE-89 |
| forced_browsing | API9 | CWE-1059 |
| scanner_agent | API9 | CWE-1059 |
| xss_attempts | API8 | CWE-79 |
| command_injection | API8 | CWE-78 |
| jndi_lookup | API10 | CWE-829 |
| cloud_metadata | API7 | CWE-918 |
| config_file_probing | API8 | CWE-16 |
| cms_admin_probing | API8 | CWE-16 |
| odd_http_methods | API8 | CWE-16 |
| graphql_introspection | API9 | CWE-1059 |
| injection_then_errors | API8 | CWE-89 |
| errors_from_one_ip | API4 | CWE-770 |
| request_flood_ip | API4 | CWE-770 |
| forged_webhooks | API10 | CWE-829 |
| secrets_in_logs | API8 | CWE-532 |
| log_auth_failures | API2 | CWE-287 |
| db_auth_failures | API2 | CWE-287 |
| token_errors_logs | API2 | CWE-287 |
| csrf_failures | API8 | CWE-352 |
| permission_denied_logs | API1 | CWE-639 |
| rate_limited_logs | API4 | CWE-770 |

Every `ID` whose `Category` is `hosts`, `visionary`, or `containers` is intentionally not in this table — leave those literals exactly as they are (no `OWASP`/`CWE` fields).

No `security_rules` table migration is needed for custom rules: `scanDetectionRule` (`security_rules.go:299`) unmarshals the whole `detectionRule` struct from the `spec` JSON column, and `specJSON()` (`security_rules.go:312`) marshals the whole struct back — adding `OWASP`/`CWE` fields to `detectionRule` makes them round-trip through `spec` automatically, exactly like `Distinct` or `Learn` already do. A custom rule that never sets them reads back as `""` for both.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/analytics/... -run TestTemplateOWASPTags -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/analytics/security_rules_library.go internal/analytics/security_rules.go internal/analytics/security_rules_test.go
git commit -m "Tag detection rule templates with OWASP API Top 10 category and CWE"
```

## Task 2: Hardcoded-detector kind tags and the query-time resolver

**Files:**
- Create: `internal/analytics/security_owasp.go`
- Test: `internal/analytics/security_owasp_test.go`

**Interfaces:**
- Consumes: `templateByID(id string) (ruleTemplate, bool)` (Task 1); `s.db.Query` (existing DB wrapper, see any handler in `internal/analytics/security_rules.go` for its call shape); `security_rules` table columns `id, template` (`internal/analytics/security_schema.go`).
- Produces: `func (s *Server) resolveOWASP(ctx context.Context, kinds []string) (map[string]struct{ OWASP, CWE string }, error)` — one entry per input `kind` that resolves to a non-empty tag; kinds that don't resolve are simply absent from the result map (not present with blank values).

- [ ] **Step 1: Write the failing test**

In `security_owasp_test.go`: seed a `security_rules` row (`INSERT INTO security_rules (id, name, kind, enabled, template, spec, created_at, updated_at) VALUES (1, 'x', 'rule:1', 1, 'sql_injection', '{}', ..., ...)`). Call `s.resolveOWASP(ctx, []string{"rule:1", "credential_stuffing", "ssh_bruteforce", "not_a_real_kind"})`. Assert the result has exactly two keys: `"rule:1"` → `{OWASP: "API8", CWE: "CWE-89"}` and `"credential_stuffing"` → `{OWASP: "API2", CWE: "CWE-307"}`; assert `"ssh_bruteforce"` and `"not_a_real_kind"` are absent.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/analytics/... -run TestResolveOWASP -v`
Expected: FAIL (`resolveOWASP` undefined)

- [ ] **Step 3: Implement `security_owasp.go`**

Define `var hardcodedKindTags = map[string]struct{ OWASP, CWE string }{...}` with exactly these entries (every kind not listed resolves to nothing):

| kind | OWASP | CWE |
|---|---|---|
| credential_stuffing | API2 | CWE-307 |
| auth_bruteforce | API2 | CWE-307 |
| auth_bruteforce_slow | API2 | CWE-307 |
| distributed_login_attack | API2 | CWE-307 |
| scanner | API9 | CWE-1059 |
| account_targeted | API2 | CWE-287 |
| account_targeted_slow | API2 | CWE-287 |
| rate_abuse | API4 | CWE-770 |
| forbidden_spike | API5 | CWE-285 |
| login_as_other | API1 | CWE-639 |
| rate_limited | API4 | CWE-770 |
| idor_probe | API1 | CWE-639 |
| enumeration | API1 | CWE-639 |
| injection_attempt | API8 | CWE-89 |
| route_rate_limit | API4 | CWE-770 |
| otp_abuse | API2 | CWE-307 |
| new_login_location | API2 | CWE-287 |
| new_login_device | API2 | CWE-287 |
| impossible_travel | API2 | CWE-287 |
| listed_ip_login | API2 | CWE-287 |
| session_spread | API2 | CWE-287 |
| risky_account_change | API5 | CWE-285 |

(`ssh_bruteforce`, `portal_bruteforce`, `portal_account_targeted` are deliberately absent — not API findings.)

Implement `resolveOWASP`: split `kinds` into those matching `"rule:" + <int>` (strip the prefix to get the id) and literal kinds. For literal kinds, look each up in `hardcodedKindTags` directly — no DB call. For rule ids, one query `SELECT id, template FROM security_rules WHERE id IN (...)` (dedupe ids first; empty id list skips the query entirely — do not run `IN ()`), then for each returned `(id, template)` call `templateByID(template)` and, if found and its `OWASP != ""`, add `"rule:" + id` → `{t.OWASP, t.CWE}` to the result.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/analytics/... -run TestResolveOWASP -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/analytics/security_owasp.go internal/analytics/security_owasp_test.go
git commit -m "Add the hardcoded-detector OWASP tag map and a kind resolver"
```

## Task 3: Surface the tag on findings, signals and the rule list

**Files:**
- Modify: `internal/analytics/security_rules_eval.go`
- Modify: `internal/analytics/security_intel.go`
- Test: `internal/analytics/security_rules_test.go`, `internal/analytics/security_test.go`

**Interfaces:**
- Consumes: `hardcodedKindTags` (Task 2); `detectionRule.OWASP`/`.CWE` (Task 1).
- Produces: a persisted finding's `detail` JSON gains `"owasp"`/`"cwe"` keys (string), present only when non-empty — same convention as the existing `"tactic"`/`"technique"` keys.

- [ ] **Step 1: Write the failing test**

In `security_rules_test.go`, extend (or add beside) an existing test that runs a `sql_injection`-style rule end to end and reads back the created `security_events` row's `detail`: assert `detail["owasp"] == "API8"` and `detail["cwe"] == "CWE-89"`.

In `security_test.go`, find the existing test that triggers `auth_bruteforce` (or add one using the same fixture pattern as the `credential_stuffing`/`auth_bruteforce` tests already there) and assert the resulting finding/event's `detail` has `"owasp": "API2", "cwe": "CWE-307"`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/analytics/... -run "TestRule.*OWASP|TestBruteforce.*OWASP" -v` (use whatever names Step 1 gave the tests)
Expected: FAIL (missing keys in `detail`)

- [ ] **Step 3: Add the tag at both injection points**

In `security_rules_eval.go`'s `signalFinding` (around line 691-696, right after the existing `if r.Technique != ""` block), add:
```go
if r.OWASP != "" {
    f.detail["owasp"] = r.OWASP
}
if r.CWE != "" {
    f.detail["cwe"] = r.CWE
}
```

In `security_intel.go`'s `prepareFindings` loop (the per-finding loop starting at line 352), after the existing geo-lookup block, add: if `hardcodedKindTags[f.kind]` resolves, set `f.detail["owasp"]`/`f.detail["cwe"]` the same way (initialize `f.detail` to `map[string]any{}` first if it is `nil`, matching the existing nil-check pattern already in that function for the geo fields).

- [ ] **Step 4: Run tests to verify they pass**

Run the same command as Step 2.
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/analytics/security_rules_eval.go internal/analytics/security_intel.go internal/analytics/security_rules_test.go internal/analytics/security_test.go
git commit -m "Write OWASP/CWE tags into finding detail alongside the MITRE tags"
```

## Task 4: `GET /api/security/attacks` endpoint

**Files:**
- Create: `internal/analytics/security_attacks.go`
- Modify: `internal/analytics/security.go` (register the route)
- Test: `internal/analytics/security_attacks_test.go`

**Interfaces:**
- Consumes: `s.rangeOf(w, r) (timeRange, bool)` (`telemetry.go`); `s.geoEnabled()`, `s.geoSource()`, `s.lookupIP(ip) geoInfo` (`locations.go`/`security_intel.go`); `ipLists(ips []*ipStats) (lists []string, covered int)` (`locations.go` — note this takes `[]*ipStats`, see Step 3 for how this task builds that slice); `resolveOWASP` (Task 2).
- Produces: `GET /api/security/attacks?from=...&to=...&owasp=API2` (owasp optional) → JSON `{"enabled": bool}` when no geo DB, else `{"enabled": true, "can_admin": bool, "source": string, "sankey": [{"source_country": string, "owasp": string, "target_route": string, "count": int64}], "cities": [...same shape cityList already returns...]}`.

- [ ] **Step 1: Write the failing test**

In `security_attacks_test.go`: with no geo DB configured, `GET /api/security/attacks` returns `{"enabled": false, ...}` (mirror the existing `TestLocations...NotConfigured`-style test in `locations_test.go`).

With a geo DB configured (reuse `locationsDB(t)` from `locations_test.go`) and fixture rows: insert `security_events` rows for a `sql_injection`-equivalent kind (use a seeded `security_rules` row + `rule:<id>` kind, or a hardcoded kind like `credential_stuffing` for simplicity) with `ip` set to an address the fixture DB resolves to a known country, and `target` equal to that same `ip` (forcing the route-recovery path); also insert a matching `api_logs` row with a real `route` for that `ip` in the same time range. Assert the response's `sankey` contains one entry with `source_country` equal to the fixture's country code, `owasp` equal to the expected tag, and `target_route` equal to the `api_logs` row's route (not the IP). Add a second fixture event with no matching `api_logs` row and assert its `target_route` is `"Other"`.

Add a third fixture event whose `kind` has no OWASP tag (e.g. `ssh_bruteforce` style) and assert it contributes no Sankey or city entry.

Add a test for the `owasp` filter: two events with different tags, query with `?owasp=API2`, assert only the matching one appears. Add a second filter test using an `owasp` value that matches neither fixture event (e.g. `?owasp=API10`) and assert the response is `200` with empty `sankey` and `cities` lists, not an error.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/analytics/... -run TestHandleAttacks -v`
Expected: FAIL (404, route doesn't exist)

- [ ] **Step 3: Implement `security_attacks.go`**

Register `mux.Handle("GET /api/security/attacks", s.authed(s.handleAttacks))` inside `securityRoutes` (`security.go`, alongside the existing `s.securityActivityRoutes(mux)` call at line 216).

`handleAttacks(w http.ResponseWriter, r *http.Request)`:
1. `tr, ok := s.rangeOf(w, r)`; if `!ok`, return (already wrote the error).
2. If `!s.geoEnabled()`, write `{"enabled": false, "can_admin": s.can(r, "admin")}` and return.
3. Query `SELECT COALESCE(ip,''), kind, COALESCE(target,''), COUNT(*) AS n FROM security_events WHERE created_at >= ? AND created_at < ? AND ip IS NOT NULL AND ip <> '' GROUP BY ip, kind, target` over the range from `tr`.
4. Collect distinct `kind` values from the rows, call `resolveOWASP`; drop any row whose kind isn't in the result. If the `owasp` query param is set, also drop rows whose resolved OWASP doesn't match it.
5. Partition remaining rows into those needing route recovery (`target == ip || target == ""`) and those that already have one. Build a `[]*ipStats` (one entry per distinct `ip` needing recovery, each with `geo: s.lookupIP(ip)`; the other `ipStats` fields can be left zero since `ipLists` only reads `.ip`) and pass it to `ipLists` to get the IN-list chunks; for each chunk, query `SELECT ip, COALESCE(route, path) AS r, COUNT(*) AS n FROM api_logs WHERE created_at >= ? AND created_at < ? AND ip IN (...) GROUP BY ip, COALESCE(route, path)` over the same range, and keep the top route per `ip` by `n`. An `ip` with no result keeps `"Other"`.
6. For every row (both kinds), resolve `source_country` via `s.lookupIP(ip).Country` (empty country also folds to `"Other"`), and build a map keyed by `(source_country, owasp, target_route)` summing counts.
7. Compute total count per country and per route across the whole map; keep the top 8 countries and top 10 routes by that total, remapping every other country/route key to `"Other"` (merge-summing colliding keys after remapping). Emit the final list as `sankey`.
8. Build `cities`: reuse the same per-`ip` aggregation (sum of counts per `ip`, independent of the Sankey's top-8/top-10 capping) grouped by `cityKey`-equivalent (country + city from `s.lookupIP`), capped at `locationMaxCities`, same output shape `cityList` produces (`city, country, country_name, lat, lon, requests, ips, ...` — reuse `placeStats`/`groupPlaces` by constructing the same `[]*ipStats` shape with `requests` set from this endpoint's counts instead of `api_logs` latency stats).
9. Write `{"enabled": true, "can_admin": s.can(r, "admin"), "source": s.geoSource(), "sankey": ..., "cities": ...}`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/analytics/... -run TestHandleAttacks -v`
Expected: PASS

- [ ] **Step 5: Run the full analytics package test suite to check for regressions**

Run: `go test ./internal/analytics/...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/analytics/security_attacks.go internal/analytics/security.go internal/analytics/security_attacks_test.go
git commit -m "Add GET /api/security/attacks: OWASP Sankey triples and attack-origin city dots"
```

## Task 5: Frontend — real Attacks panel in Security → Traffic

**Files:**
- Modify: `web/src/lib/security.ts`
- Modify: `web/src/views/Security.tsx`
- Test: none (no existing frontend test harness for this view; verified by typecheck + manual check per Step 4)

**Interfaces:**
- Consumes: `securityApi` pattern (`web/src/lib/security.ts:297`); `"sankey"` `VizType` and `buildSankey` (already in `web/src/lib/api.ts` / `web/src/charts/option.ts` from the spike, unchanged); `WorldView` (`web/src/components/WorldView.tsx`, unchanged); `CityStats` (`web/src/lib/locations.ts`).
- Produces: `securityApi.attacks(from: Date, to: Date, owasp?: string, signal?: AbortSignal) => Promise<AttacksView>`; `AttacksView` type exported from `web/src/lib/security.ts`: `{ enabled: false, can_admin: boolean } | { enabled: true, can_admin: boolean, source: string, sankey: { source_country: string; owasp: string; target_route: string; count: number }[], cities: CityStats[] }`.

- [ ] **Step 1: Add `OWASP_LABELS` and `securityApi.attacks`**

In `web/src/lib/security.ts`: add `export const OWASP_LABELS: Record<string, string> = { API1: "Broken Object Level Authorization", API2: "Broken Authentication", API3: "Broken Object Property Level Authorization", API4: "Unrestricted Resource Consumption", API5: "Broken Function Level Authorization", API6: "Unrestricted Access to Sensitive Business Flows", API7: "Server Side Request Forgery", API8: "Security Misconfiguration", API9: "Improper Inventory Management", API10: "Unsafe Consumption of APIs" }`. Add the `AttacksView` type and `attacks()` method to `securityApi`, following the exact call shape of `securityApi.findings` (line 300) for the `owasp` filter param.

- [ ] **Step 2: Add the real panel to `TrafficTab`, reusing the still-present spike as reference**

In `web/src/views/Security.tsx`, add a new `AttacksPanel` component (placed right before `<AuditSection .../>` inside `TrafficTab`, after the `top_agents` `SecurityTable`): fetch via `securityApi.attacks` using `useApp()`'s `resolved.from`/`resolved.to` (same pattern `useSecurityPanel` uses) and local `owasp` filter state. Reuse the OWASP chip row, the `<VizView .../>` sankey wiring, and the `<WorldView mode="map" .../>` wiring from the still-present `AttacksSpikeTab` function below it almost unchanged, but: feed them from `data.sankey`/`data.cities` (mapping `owasp` through `OWASP_LABELS` for the node label) instead of `SPIKE_ROWS`/`SPIKE_CITIES`, and render `<DatabaseSetup canAdmin={data.can_admin} onReady={...refetch...} />` (import from `./Locations`) when `!data.enabled`, which the spike never needed since it had no real "no geo db" state.

- [ ] **Step 3: Remove the spike**

Now that `AttacksPanel` is live in `TrafficTab`, delete the `"attacks-spike"` entry from `TABS`, the `{tab === "attacks-spike" && <AttacksSpikeTab />}` line, and the whole `AttacksSpikeTab` function plus its `SPIKE_OWASP`/`SPIKE_ROWS`/`SPIKE_CITIES` constants. Remove the now-unused `"attacks-spike"` member from the `SecTab` union. Leave `WorldView`, `rampColor`, `scaleOf`, `CityStats` imports in place — `AttacksPanel` still uses them.

- [ ] **Step 4: Typecheck and manually verify**

Run: `cd web && npx tsc -b`
Expected: no errors

Run the app (`run` skill or `go run ./cmd/visionary` against a scratch DB with seeded `security_events`/`api_logs` and a geo DB, as done for the spike) and open Security → Traffic: confirm the Sankey and map render from real data, the OWASP chips filter both, and `DatabaseSetup` shows when no geo DB is configured.

- [ ] **Step 5: Commit**

```bash
git add web/src/lib/security.ts web/src/views/Security.tsx
git commit -m "Wire the Attacks Sankey and map into Security > Traffic, replacing the spike"
```

## Task 6: Surface OWASP/CWE next to the MITRE tags

**Files:**
- Modify: `web/src/views/Security.rules.tsx`

**Interfaces:**
- Consumes: `OWASP_LABELS` (Task 5); `detectionRule.owasp`/`.cwe` (now present on the JSON the rules API already returns, per Task 1's json tags); a finding's `detail.owasp`/`detail.cwe` (now present per Task 3).

- [ ] **Step 1: Add `"owasp"` and `"cwe"` to `RULE_DETAIL`**

In `web/src/views/Security.rules.tsx`, add `"owasp"` and `"cwe"` to the `RULE_DETAIL` set (line 756) so the generic finding-detail renderer stops hiding them as raw keys.

- [ ] **Step 2: Render the tag next to `MitreTags`**

Add a small `OwaspTag({ owasp, cwe }: { owasp?: string; cwe?: string })` component next to `MitreTags` (same file): renders nothing if both are empty, otherwise a `pill` (same `className="pill"` styling `MitreTags` uses) showing `${owasp} ${OWASP_LABELS[owasp] ?? ""}`.replace(/^ /, "")\` with a `title` attribute showing the `cwe`, linking nowhere (unlike `MitreTags`' MITRE link — there's no single canonical per-CWE URL convention worth hardcoding here).

Render `<OwaspTag owasp={d.owasp as string | undefined} cwe={d.cwe as string | undefined} />` next to the existing `<MitreTags .../>` call at line 835 (the finding-detail drawer), and next to wherever the Rules list/detail already renders `<MitreTags rule={...} />` for a `DetectionRule` (search the file for other `<MitreTags` call sites and add the sibling `<OwaspTag owasp={rule.owasp} cwe={rule.cwe} />` at each).

- [ ] **Step 3: Typecheck**

Run: `cd web && npx tsc -b`
Expected: no errors

- [ ] **Step 4: Manually verify**

Open a rule's detail (Security → Rules) and a finding with a tagged kind (Security → Findings or Signals): confirm the OWASP pill shows next to the MITRE tactic/technique pill in both places.

- [ ] **Step 5: Commit**

```bash
git add web/src/views/Security.rules.tsx
git commit -m "Show the OWASP/CWE tag next to MITRE tactic/technique tags"
```
