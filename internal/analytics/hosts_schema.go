package analytics

import (
	"strings"

	sdk "github.com/styropyr0/visionary/sdks/go"
)

// hostsSchema creates the tables the host agent (cmd/visionary-agent) fills
// through the ingest API, and security_events, which the agent and the
// server's own detectors both write. Host metrics themselves go to
// system_metrics with sdk = 'agent'.
//
//   - host_inventory: one row per host, replaced on every report.
//   - host_processes, host_mounts, host_units: snapshots, one set of rows per
//     host per report (about once a minute).
//   - security_events: one row per finding. source is 'host' (from the
//     agent), 'api' (detected from api_logs) or 'audit' (Visionary's audit
//     log); severity is 'info', 'warning' or 'critical'; count says how many
//     occurrences one row stands for (e.g. 12 failed SSH logins in a minute).
//   - host_containers: snapshots of the host's containers, one set per report.
//   - container_metrics: one row per running container per sample.
//   - container_events: restarts, OOM kills, exits, redeploys and health changes.
//   - container_details, container_processes, container_images: see
//     containers_detail.go
//   - host_gpus: one row per GPU per sample
//   - host_gpu_processes, host_sensors: snapshots per report of the
//     processes holding GPU memory and of every temperature and fan
//   - host_storage: what fills the disks, one set of rows per storage scan
//     (every few hours)
//   - db_servers, db_stats, db_sessions, db_statements: the databases the
//     agent reads (dbactivity.go)
func (s *Server) hostsSchema() []string {
	return []string{s.q.hostsTables(), s.q.containerDetailTables(), s.q.dbActivityTables()}
}

func (q sqlDialect) hostsTables() string {
	// The dialects differ only in the id column and indexed text types.
	id, key, ts, real, big := "INTEGER PRIMARY KEY AUTOINCREMENT", "TEXT", "TEXT", "REAL", "INTEGER"
	tail, index := "", "CREATE INDEX IF NOT EXISTS"
	switch q.d {
	case sdk.Postgres:
		id, real, big = "BIGSERIAL PRIMARY KEY", "DOUBLE PRECISION", "BIGINT"
	case sdk.MySQL:
		id, key, ts, real, big = "BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY", "VARCHAR(255)", "VARCHAR(32)", "DOUBLE", "BIGINT"
		tail, index = " CHARACTER SET utf8mb4", "CREATE INDEX" // duplicate-index errors are ignored
	}
	ddl := `CREATE TABLE IF NOT EXISTS host_inventory (
    host          {key} NOT NULL PRIMARY KEY,
    service       TEXT,
    environment   {env},
    os            TEXT,
    kernel        TEXT,
    arch          TEXT,
    cpu_count     INTEGER,
    mem_total_mb  {real},
    boot_time     {ts},
    agent_version TEXT,
    ip            TEXT,
    first_seen    {ts} NOT NULL,
    last_seen     {ts} NOT NULL
){tail};
CREATE TABLE IF NOT EXISTS host_processes (
    id          {id},
    created_at  {ts} NOT NULL,
    host        {key} NOT NULL,
    pid         INTEGER NOT NULL,
    name        TEXT NOT NULL,
    username    TEXT,
    cpu_percent {real},
    rss_mb      {real},
    cmdline     TEXT
){tail};
{index} idx_host_processes_host_created ON host_processes (host, created_at);
{index} idx_host_processes_created ON host_processes (created_at);
CREATE TABLE IF NOT EXISTS host_mounts (
    id             {id},
    created_at     {ts} NOT NULL,
    host           {key} NOT NULL,
    mount          TEXT NOT NULL,
    device         TEXT,
    fstype         TEXT,
    used_percent   {real},
    free_gb        {real},
    total_gb       {real},
    inodes_percent {real}
){tail};
{index} idx_host_mounts_host_created ON host_mounts (host, created_at);
{index} idx_host_mounts_created ON host_mounts (created_at);
CREATE TABLE IF NOT EXISTS host_units (
    id         {id},
    created_at {ts} NOT NULL,
    host       {key} NOT NULL,
    unit       TEXT NOT NULL,
    state      TEXT NOT NULL,
    sub        TEXT
){tail};
{index} idx_host_units_host_created ON host_units (host, created_at);
{index} idx_host_units_created ON host_units (created_at);
CREATE TABLE IF NOT EXISTS security_events (
    id         {id},
    created_at {ts} NOT NULL,
    source     {key} NOT NULL,
    kind       {key} NOT NULL,
    severity   {key} NOT NULL,
    host       {key},
    service    TEXT,
    environment {env},
    actor      TEXT,
    ip         {key},
    target     TEXT,
    detail     TEXT,
    count      INTEGER NOT NULL DEFAULT 1
){tail};
{index} idx_security_events_created ON security_events (created_at);
{index} idx_security_events_kind_created ON security_events (kind, created_at);
{index} idx_security_events_host_created ON security_events (host, created_at);
{index} idx_security_events_ip_created ON security_events (ip, created_at);
CREATE TABLE IF NOT EXISTS host_containers (
    id              {id},
    created_at      {ts} NOT NULL,
    host            {key} NOT NULL,
    container_id    TEXT NOT NULL,
    name            {key} NOT NULL,
    image           TEXT,
    project         TEXT,
    state           TEXT NOT NULL,
    health          TEXT,
    restarts        INTEGER,
    exit_code       INTEGER,
    oom_killed      INTEGER,
    started_at      {ts},
    finished_at     {ts},
    cpu_limit_cores {real},
    mem_limit_mb    {real},
    ports           TEXT
){tail};
{index} idx_host_containers_host_created ON host_containers (host, created_at);
{index} idx_host_containers_created ON host_containers (created_at);
CREATE TABLE IF NOT EXISTS container_metrics (
    id                    {id},
    created_at            {ts} NOT NULL,
    host                  {key} NOT NULL,
    container             {key} NOT NULL,
    cpu_percent           {real},
    cpu_cores             {real},
    cpu_throttled_percent {real},
    mem_used_mb           {real},
    mem_limit_mb          {real},
    mem_percent           {real},
    net_rx_kbps           {real},
    net_tx_kbps           {real},
    blk_read_kbps         {real},
    blk_write_kbps        {real},
    pids                  INTEGER,
    mem_anon_mb           {real},
    mem_cache_mb          {real},
    net_errors            {real},
    net_dropped           {real}
){tail};
{index} idx_container_metrics_created ON container_metrics (created_at);
{index} idx_container_metrics_container_created ON container_metrics (container, created_at);
CREATE TABLE IF NOT EXISTS container_events (
    id         {id},
    created_at {ts} NOT NULL,
    host       {key} NOT NULL,
    container  {key} NOT NULL,
    image      TEXT,
    kind       {key} NOT NULL,
    severity   {key} NOT NULL,
    exit_code  INTEGER,
    detail     TEXT,
    count      INTEGER NOT NULL DEFAULT 1,
    happened_at TEXT
){tail};
{index} idx_container_events_created ON container_events (created_at);
{index} idx_container_events_container_created ON container_events (container, created_at);
CREATE TABLE IF NOT EXISTS host_gpus (
    id               {id},
    created_at       {ts} NOT NULL,
    host             {key} NOT NULL,
    gpu_index        INTEGER NOT NULL,
    uuid             TEXT,
    name             TEXT,
    vendor           TEXT,
    util_percent     {real},
    mem_util_percent {real},
    mem_used_mb      {real},
    mem_total_mb     {real},
    temp_c           {real},
    power_w          {real},
    power_limit_w    {real},
    fan_percent      {real},
    clock_mhz        {real},
    max_clock_mhz    {real}
){tail};
{index} idx_host_gpus_host_created ON host_gpus (host, created_at);
{index} idx_host_gpus_created ON host_gpus (created_at);
CREATE TABLE IF NOT EXISTS host_gpu_processes (
    id          {id},
    created_at  {ts} NOT NULL,
    host        {key} NOT NULL,
    gpu_index   INTEGER,
    gpu_uuid    TEXT,
    pid         INTEGER NOT NULL,
    name        TEXT,
    used_mem_mb {real}
){tail};
{index} idx_host_gpu_processes_host_created ON host_gpu_processes (host, created_at);
{index} idx_host_gpu_processes_created ON host_gpu_processes (created_at);
CREATE TABLE IF NOT EXISTS host_sensors (
    id         {id},
    created_at {ts} NOT NULL,
    host       {key} NOT NULL,
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL,
    value      {real},
    unit       TEXT
){tail};
{index} idx_host_sensors_host_created ON host_sensors (host, created_at);
{index} idx_host_sensors_created ON host_sensors (created_at);
CREATE TABLE IF NOT EXISTS host_storage (
    id         {id},
    created_at {ts} NOT NULL,
    host       {key} NOT NULL,
    mount      TEXT,
    kind       {key} NOT NULL,
    path       TEXT NOT NULL,
    bytes      {big} NOT NULL,
    files      {big},
    partial    INTEGER
){tail};
{index} idx_host_storage_host_created ON host_storage (host, created_at);
{index} idx_host_storage_created ON host_storage (created_at)`
	return strings.NewReplacer("{id}", id, "{env}", envType(q.d), "{key}", key, "{ts}", ts, "{real}", real, "{big}", big, "{tail}", tail, "{index}", index).Replace(ddl)
}
