// Package agentapi is the wire format of the host agent (cmd/visionary-agent):
// the JSON body it posts to POST /api/agent/v1/report, which the server
// (internal/analytics, hosts_ingest.go) decodes into the same types.
//
// One report covers one report interval (a minute by default): the samples
// taken in it, the latest inventory and snapshots, and the security findings
// since the previous report. Times are RFC 3339 in UTC.
package agentapi

// Path is where reports are posted.
const Path = "/api/agent/v1/report"

// Report is one agent report.
type Report struct {
	// Host names the machine; it is system_metrics.instance and
	// host_inventory.host. Letters, digits and . _ : - only, up to 128.
	Host    string `json:"host"`
	Service string `json:"service,omitempty"`
	// Environment (production, stage) is required; it is stored on the host
	// and on every row of the report.
	Environment string `json:"environment"`
	// At is when the report was made; snapshots and events carry this time.
	At string `json:"at"`
	// ReportS is the agent's report interval in seconds, so the server can
	// tell an online host from a stale one.
	ReportS float64 `json:"report_s"`
	// Runtime describes the OS, e.g. "Ubuntu 24.04 (linux 6.8.0-45-generic)";
	// it fills system_metrics.runtime.
	Runtime   string    `json:"runtime"`
	Inventory Inventory `json:"inventory"`
	Samples   []Sample  `json:"samples"`
	Processes []Process `json:"processes,omitempty"`
	Mounts    []Mount   `json:"mounts,omitempty"`
	// Units are failed systemd services plus the watched ones
	// (VISIONARY_AGENT_UNITS). Nil when systemd is not readable.
	Units  []Unit  `json:"units,omitempty"`
	Events []Event `json:"events,omitempty"`
	// Containers are the Docker (or Podman) containers on the host, running
	// and stopped, at report time. Nil when no container engine answered.
	Containers []Container `json:"containers,omitempty"`
	// ContainerSamples are per-container readings taken with Samples.
	ContainerSamples []ContainerSample `json:"container_samples,omitempty"`
	// ContainerEvents are restarts, OOM kills, exits and failed health
	// checks seen since the previous report.
	ContainerEvents []ContainerEvent `json:"container_events,omitempty"`
	// Images are the images in use that were scanned since the previous
	// report, about once a day each.
	Images []ContainerImage `json:"images,omitempty"`
	// GPUProcesses and Sensors are snapshots at report time
	GPUProcesses []GPUProcess `json:"gpu_processes,omitempty"`
	Sensors      []Sensor     `json:"sensors,omitempty"`
	// Storage is what fills the disks, sent once after each scan (every few
	// hours); nil in the reports between.
	Storage *Storage `json:"storage,omitempty"`
	// Databases are the database servers the agent samples
	// (VISIONARY_AGENT_DATABASES); nil when none is configured.
	Databases []Database `json:"databases,omitempty"`
	// Brokers are the message brokers the agent samples
	// (VISIONARY_AGENT_QUEUES); nil when none is configured.
	Brokers []Broker `json:"brokers,omitempty"`
}

// Broker is one message broker's health and queues, sampled every
// queue-interval since the previous report.
type Broker struct {
	// Name labels it: the URL's name= parameter, else host:port. Same
	// characters as Database.Server.
	Name string `json:"name"`
	// Kind is rabbitmq, redis or kafka.
	Kind    string `json:"kind"`
	Version string `json:"version,omitempty"`
	// Notes say what could not be read and why.
	Notes   []string       `json:"notes,omitempty"`
	Samples []BrokerSample `json:"samples,omitempty"`
}

// BrokerSample is one read of a broker: its health and every queue seen.
type BrokerSample struct {
	At string `json:"at"`
	// Up is false when the broker could not be reached; Alarms are what it
	// reports wrong, e.g. "memory", "disk" (RabbitMQ) or "maxmemory" (Redis).
	Up     bool     `json:"up"`
	Alarms []string `json:"alarms,omitempty"`
	// Connections and Channels are client connections now (channels:
	// RabbitMQ only); MemoryBytes is the broker's own memory use.
	Connections *int64        `json:"connections,omitempty"`
	Channels    *int64        `json:"channels,omitempty"`
	MemoryBytes *int64        `json:"memory_bytes,omitempty"`
	Queues      []QueueSample `json:"queues,omitempty"`
}

// MaxQueues is how many queues one broker sample may carry; the agent keeps
// the deepest.
const MaxQueues = 500

// QueueSample is one queue (a Kafka consumer group on a topic, a Sidekiq or
// BullMQ queue in Redis) at one read. Counts not known for the kind are nil.
type QueueSample struct {
	// Name is the queue, or "topic/group" for Kafka; VHost RabbitMQ's.
	Name  string `json:"name"`
	VHost string `json:"vhost,omitempty"`
	// Ready waits to be delivered; Unacked is delivered and being worked on;
	// Delayed is scheduled for later; Dead gave up (dead-letter, Sidekiq's
	// dead set, BullMQ failed); Retry waits to be retried.
	Ready   *int64 `json:"ready,omitempty"`
	Unacked *int64 `json:"unacked,omitempty"`
	Delayed *int64 `json:"delayed,omitempty"`
	Retry   *int64 `json:"retry,omitempty"`
	Dead    *int64 `json:"dead,omitempty"`
	// Lag is a Kafka consumer group's messages behind the topic's end.
	Lag       *int64 `json:"lag,omitempty"`
	Consumers *int64 `json:"consumers,omitempty"`
	// Rates are per second over the sample interval.
	PublishRate *float64 `json:"publish_rate,omitempty"`
	DeliverRate *float64 `json:"deliver_rate,omitempty"`
	AckRate     *float64 `json:"ack_rate,omitempty"`
	// OldestAgeS is how long the head message has waited.
	OldestAgeS *float64 `json:"oldest_age_s,omitempty"`
}

// Database is what one database server ran since the previous report.
// Statement text is always redacted (internal/sqlredact): no literal values.
type Database struct {
	// Server names it: the DSN's name= parameter, else host:port/database.
	// Letters, digits and . _ : / @ - only, up to 128.
	Server string `json:"server"`
	// Engine is postgres or mysql; Version the server's, e.g. "16.4" or
	// "8.0.39" ("10.11.8-MariaDB").
	Engine  string `json:"engine"`
	Version string `json:"version,omitempty"`
	// Notes say what could not be read and why, e.g. a missing grant or
	// extension; empty when everything was.
	Notes      []string      `json:"notes,omitempty"`
	Samples    []DBSample    `json:"samples,omitempty"`
	Sessions   []DBSession   `json:"sessions,omitempty"`
	Statements []DBStatement `json:"statements,omitempty"`
	// Errors are what the server wrote to its error log since the previous report.
	Errors []DBError `json:"errors,omitempty"`
}

// DBColumns are the values a DBSample may carry, the db_stats columns after
// created_at, host, server and engine:
//
//   - connections: client sessions now; max_connections: the server's limit.
//   - active: sessions running a statement; idle_in_tx: sessions idle inside
//     an open transaction; waiting: sessions waiting on a lock.
//   - longest_query_s: the longest-running statement; longest_tx_s: the
//     oldest open transaction; longest_idle_tx_s: the longest a session has
//     sat idle in a transaction.
//   - commits, rollbacks, deadlocks: since the previous sample (deltas of the
//     server's counters, left out on the first sample and after a restart).
var DBColumns = []string{
	"connections", "max_connections", "active", "idle_in_tx", "waiting",
	"longest_query_s", "longest_tx_s", "longest_idle_tx_s",
	"commits", "rollbacks", "deadlocks",
}

// DBSample is one db_stats row.
type DBSample struct {
	At     string             `json:"at"`
	Values map[string]float64 `json:"values"`
}

// DBSession is one statement or transaction seen running, once per report
// however many samples saw it, with what the last of them read.
type DBSession struct {
	PID      int64  `json:"pid"`
	User     string `json:"user,omitempty"`
	Database string `json:"database,omitempty"`
	Client   string `json:"client,omitempty"` // the client's address
	App      string `json:"app,omitempty"`    // application_name (PostgreSQL)
	// State is active, idle in transaction, idle in transaction (aborted),
	// or MySQL's command (Query, Execute...).
	State string `json:"state"`
	Query string `json:"query,omitempty"` // redacted
	// QueryStart is when the statement started, ElapsedS how long it had run
	// when last seen (idle in a transaction: how long it has sat idle);
	// TxAgeS is the open transaction's age.
	QueryStart string   `json:"query_start,omitempty"`
	ElapsedS   float64  `json:"elapsed_s"`
	TxAgeS     *float64 `json:"tx_age_s,omitempty"`
	// WaitEvent is what it waits on, e.g. "Lock: transactionid", "IO:
	// DataFileRead" or MySQL's state ("Waiting for table metadata lock").
	WaitEvent string `json:"wait_event,omitempty"`
	// BlockedBy are the sessions holding the lock it waits for; LockType,
	// LockMode and LockObject describe that lock, e.g. "relation",
	// "RowExclusiveLock", "public.orders".
	BlockedBy  []int64 `json:"blocked_by,omitempty"`
	LockType   string  `json:"lock_type,omitempty"`
	LockMode   string  `json:"lock_mode,omitempty"`
	LockObject string  `json:"lock_object,omitempty"`
	// SeenAt is the last sample that saw it; sessions of the report's
	// latest sample are the ones running now.
	SeenAt string `json:"seen_at"`
}

// DBStatement is one normalized statement's work since the previous
// statement poll (pg_stat_statements or performance_schema's digests): the
// differences of the server's cumulative counters, never the totals.
type DBStatement struct {
	At string `json:"at"`
	// IntervalS is the time the deltas cover.
	IntervalS float64 `json:"interval_s"`
	// ID is the server's queryid or digest.
	ID       string  `json:"id"`
	Database string  `json:"database,omitempty"`
	User     string  `json:"user,omitempty"`
	Query    string  `json:"query"` // redacted
	Calls    int64   `json:"calls"`
	TotalMs  float64 `json:"total_ms"`
	Rows     int64   `json:"rows"`
	// MaxMs is the slowest single call since the server's statistics were
	// last reset: the servers keep no maximum per interval.
	MaxMs        float64 `json:"max_ms,omitempty"`
	RowsExamined *int64  `json:"rows_examined,omitempty"` // MySQL
	Errors       *int64  `json:"errors,omitempty"`        // MySQL
}

// Storage is one scan of what uses the disks.
type Storage struct {
	At    string  `json:"at"`
	TookS float64 `json:"took_s"`
	// Partial is set when the scan stopped at its time or file budget, so the
	// sizes are at least what they say.
	Partial bool          `json:"partial,omitempty"`
	Items   []StorageItem `json:"items"`
}

// StorageItem is one thing taking space. Kind is "dir" (Path is a directory
// on Mount, its size with everything under it on the same filesystem),
// "docker_images", "docker_build_cache" (totals), "docker_image",
// "docker_container" (a container's writable layer, Path its name) or
// "docker_volume".
type StorageItem struct {
	Mount string `json:"mount,omitempty"`
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Files int64  `json:"files,omitempty"`
}

// Inventory describes the machine.
type Inventory struct {
	OS           string  `json:"os"`     // e.g. "Ubuntu 24.04"
	Kernel       string  `json:"kernel"` // e.g. "6.8.0-45-generic"
	Arch         string  `json:"arch"`   // e.g. "x86_64"
	CPUCount     int     `json:"cpu_count"`
	MemTotalMB   float64 `json:"mem_total_mb"`
	BootTime     string  `json:"boot_time"`
	AgentVersion string  `json:"agent_version"`
	IP           string  `json:"ip,omitempty"` // primary address
}

// Sample is one system_metrics row: the sample time and the values of
// visionary.HostColumns that could be read.
type Sample struct {
	At     string             `json:"at"`
	Values map[string]float64 `json:"values"`
	// GPUs are the host_gpus rows read with this sample
	GPUs []GPU `json:"gpus,omitempty"`
}

// GPU is one device's reading. A nil value is one the driver did not report
type GPU struct {
	Index          int      `json:"index"`
	UUID           string   `json:"uuid,omitempty"`
	Name           string   `json:"name"`
	Vendor         string   `json:"vendor"`
	UtilPercent    *float64 `json:"util_percent,omitempty"`
	MemUtilPercent *float64 `json:"mem_util_percent,omitempty"`
	MemUsedMB      *float64 `json:"mem_used_mb,omitempty"`
	MemTotalMB     *float64 `json:"mem_total_mb,omitempty"`
	TempC          *float64 `json:"temp_c,omitempty"`
	PowerW         *float64 `json:"power_w,omitempty"`
	PowerLimitW    *float64 `json:"power_limit_w,omitempty"`
	FanPercent     *float64 `json:"fan_percent,omitempty"`
	ClockMHz       *float64 `json:"clock_mhz,omitempty"`
	MaxClockMHz    *float64 `json:"max_clock_mhz,omitempty"`
}

// GPUProcess is a process holding GPU memory, from nvidia-smi
type GPUProcess struct {
	GPUUUID   string  `json:"gpu_uuid"`
	GPUIndex  int     `json:"gpu_index"`
	PID       int64   `json:"pid"`
	Name      string  `json:"name"`
	UsedMemMB float64 `json:"used_mem_mb"`
}

// Sensor is a temperature (unit C) or fan (unit rpm) reading
type Sensor struct {
	Name  string  `json:"name"`
	Kind  string  `json:"kind"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// Process is one row of the top-processes snapshot.
type Process struct {
	PID        int32   `json:"pid"`
	Name       string  `json:"name"`
	Username   string  `json:"username,omitempty"`
	CPUPercent float64 `json:"cpu_percent"` // percent of one core
	RSSMB      float64 `json:"rss_mb"`
	// Cmdline is clipped to 300 characters with secrets redacted.
	Cmdline string `json:"cmdline,omitempty"`
}

// Mount is one real filesystem.
type Mount struct {
	Mount         string   `json:"mount"`
	Device        string   `json:"device,omitempty"`
	FSType        string   `json:"fstype,omitempty"`
	UsedPercent   float64  `json:"used_percent"`
	FreeGB        float64  `json:"free_gb"`
	TotalGB       float64  `json:"total_gb"`
	InodesPercent *float64 `json:"inodes_percent,omitempty"` // nil when the filesystem has no inodes
}

// Unit is a systemd service.
type Unit struct {
	Unit  string `json:"unit"`
	State string `json:"state"` // active, inactive, failed, activating, not-found, ...
	Sub   string `json:"sub,omitempty"`
}

// Event is a host security finding, aggregated over the report interval.
// The server sets source = 'host' and the severity.
type Event struct {
	// Kind is ssh_failed, ssh_login, sudo, port_opened, port_closed,
	// updates_pending, or:
	//   - ssh_key_added, ssh_key_removed: Actor is the account owning the
	//     authorized_keys file, Target "<type> SHA256:<fp> <comment>", Detail
	//     the file's path. The key itself is never sent.
	//   - file_changed: Target is a watched system file, Detail created,
	//     modified, deleted or permissions changed (comma-joined), plus
	//     "; new UID 0 account <name>" for /etc/passwd.
	//   - suspicious_process: Actor is the process's user, Target
	//     "pid <N> <exe> <cmdline>" (redacted), Detail the reason, e.g. "runs
	//     from /tmp", "deleted executable", "known miner xmrig", "shell
	//     attached to a network socket", "netcat with exec".
	//   - container_privileged: Target is the container, Detail "<image>:
	//     <reasons>" (privileged, host network, host PID, docker socket
	//     mounted, CAP_SYS_ADMIN, all capabilities).
	//   - container_root: Target is the container, Detail the image.
	//   - container_new_image: Target is the container, Detail "<image>
	//     <short image ID>" for an image this host had not run before.
	Kind   string `json:"kind"`
	Actor  string `json:"actor,omitempty"`  // the user name tried or used
	IP     string `json:"ip,omitempty"`     // the remote address
	Target string `json:"target,omitempty"` // the sudo command, or "tcp 0.0.0.0:5432 postgres"
	Detail string `json:"detail,omitempty"` // e.g. "3 security" for updates_pending
	Count  int    `json:"count"`            // occurrences; updates_pending: total updates
	// Security is the security-only update count (updates_pending).
	Security int `json:"security,omitempty"`
}

// Container is one container in the latest report.
type Container struct {
	ID      string `json:"id"`   // the full container ID
	Name    string `json:"name"` // without the leading slash
	Image   string `json:"image"`
	Project string `json:"project,omitempty"` // the Compose project, when there is one
	// State is created, running, paused, restarting, removing, exited or dead.
	State string `json:"state"`
	// Health is healthy, unhealthy or starting; empty without a health check.
	Health   string `json:"health,omitempty"`
	Restarts int    `json:"restarts"` // restarts by the restart policy since created
	// ExitCode is the last exit code, nil while the container never exited.
	ExitCode   *int    `json:"exit_code,omitempty"`
	OOMKilled  bool    `json:"oom_killed,omitempty"` // the last exit was an OOM kill
	StartedAt  string  `json:"started_at,omitempty"`
	FinishedAt string  `json:"finished_at,omitempty"`
	CPULimit   float64 `json:"cpu_limit,omitempty"`    // cores; 0 is no limit
	MemLimitMB float64 `json:"mem_limit_mb,omitempty"` // 0 is no limit
	Ports      string  `json:"ports,omitempty"`        // published ports, e.g. "0.0.0.0:8080->80/tcp"
	ImageID    string  `json:"image_id,omitempty"`     // without the sha256: prefix
	// Details is nil when the container could not be inspected.
	Details *ContainerDetails `json:"details,omitempty"`
	// Processes are the container's busiest and largest, at report time.
	Processes []Process `json:"processes,omitempty"`
}

// ContainerDetails is how a container is set up. Environment variables are
// sent by name only, and secrets in the command are masked.
type ContainerDetails struct {
	Created       string             `json:"created,omitempty"`
	RestartPolicy string             `json:"restart_policy,omitempty"` // no, always, unless-stopped, on-failure[:max]
	Command       string             `json:"command,omitempty"`
	User          string             `json:"user,omitempty"`
	Mounts        []ContainerMount   `json:"mounts,omitempty"`
	Networks      []ContainerNetwork `json:"networks,omitempty"`
	Env           []string           `json:"env,omitempty"`
	// Risks are why the container is dangerous to its host, e.g.
	// "privileged", "docker socket mounted", "runs as root". RisksOff is set
	// when the agent does not look.
	Risks    []string `json:"risks,omitempty"`
	RisksOff bool     `json:"risks_off,omitempty"`
	// Agent marks the agent's own container, which needs the host by design.
	Agent bool `json:"agent,omitempty"`
	// Health is the last health check, nil without one.
	Health *ContainerHealth `json:"health,omitempty"`
}

type ContainerMount struct {
	Type     string `json:"type"` // bind, volume or tmpfs
	Source   string `json:"source,omitempty"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

type ContainerNetwork struct {
	Name string `json:"name"`
	IP   string `json:"ip,omitempty"`
}

type ContainerHealth struct {
	Status        string `json:"status"`
	FailingStreak int    `json:"failing_streak,omitempty"`
	ExitCode      int    `json:"exit_code"`
	Output        string `json:"output,omitempty"`
}

// ContainerImage is one image in use on the host.
type ContainerImage struct {
	ID      string `json:"id"`   // without the sha256: prefix
	Name    string `json:"name"` // as the container names it, e.g. "nginx:1.27"
	Bytes   int64  `json:"bytes,omitempty"`
	Created string `json:"created,omitempty"`
	OS      string `json:"os,omitempty"` // the distribution, e.g. "Debian GNU/Linux 12 (bookworm)"
	Arch    string `json:"arch,omitempty"`
	// Update tells whether the registry has another image behind the same
	// tag: current, newer, pinned (named by digest), local (never pulled),
	// off, or unknown, with UpdateNote saying why.
	Update     string `json:"update"`
	UpdateNote string `json:"update_note,omitempty"`
	// Ecosystem is the OSV name of the distribution, e.g. "Debian:12".
	// Packages are its source packages; PackagesNote says why there are none.
	Ecosystem    string         `json:"ecosystem,omitempty"`
	Packages     []ImagePackage `json:"packages,omitempty"`
	PackagesNote string         `json:"packages_note,omitempty"`
}

type ImagePackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ContainerColumns are the values a ContainerSample may carry, the
// container_metrics columns after created_at, host and container:
//
//   - cpu_percent: CPU used as a percent of the container's CPU limit, or of
//     the host's CPUs when it has none; cpu_cores: cores used.
//   - cpu_throttled_percent: share of CFS periods in which it was throttled.
//   - mem_used_mb (without page cache, as docker stats), mem_limit_mb (the
//     host's memory when it has no limit), mem_percent.
//   - net_rx_kbps, net_tx_kbps, blk_read_kbps, blk_write_kbps: rates since
//     the previous sample; pids: processes and threads now.
//   - mem_anon_mb: memory the processes allocated; mem_cache_mb: files the
//     kernel caches for them, which it can take back.
//   - net_errors, net_dropped: packets since the previous sample, both ways.
var ContainerColumns = []string{
	"cpu_percent", "cpu_cores", "cpu_throttled_percent",
	"mem_used_mb", "mem_limit_mb", "mem_percent",
	"net_rx_kbps", "net_tx_kbps", "blk_read_kbps", "blk_write_kbps", "pids",
	"mem_anon_mb", "mem_cache_mb", "net_errors", "net_dropped",
}

// ContainerSample is one container_metrics row of a running container.
type ContainerSample struct {
	At        string             `json:"at"`
	Container string             `json:"container"` // the name
	Values    map[string]float64 `json:"values"`
}

// ContainerEvent is something that happened to a container between two
// reports. The server sets the severity.
type ContainerEvent struct {
	// Kind is restarted, oom_killed, exited, unhealthy, healthy, deployed
	// (replaced by one on another image) or recreated (same image).
	Kind      string `json:"kind"`
	Container string `json:"container"`
	Image     string `json:"image,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Count     int    `json:"count"` // restarted: restarts since the previous report
	// At is when it happened, when the engine says; else the report's time.
	At string `json:"at,omitempty"`
}
