# visionary-agent: the host agent

**This is not Visionary itself.** `visionary-agent` is a small helper you
install on a machine you want to watch. It sends that machine's numbers to a
Visionary server you already run. It has no dashboard, stores nothing, and
does nothing without a server to send to.

| You want | Use |
|---|---|
| The Visionary server and dashboard | the Docker image `ghcr.io/styropyr0/visionary` ([Run the server](../../Readme.md#2-run-the-server)) |
| To watch a whole machine: its drives, processes, services, Docker containers and SSH logins | this agent, installed on that machine |
| To watch your app (requests, errors, its own CPU and memory) | an SDK in the app ([SDKs](../../Readme.md)) |

The usual install runs it on the machine itself as a systemd service. It can
also [run in a container](#run-it-in-a-container) from the
`ghcr.io/styropyr0/visionary-agent` image.

## What it reports

Every 15 s it samples CPU, memory, swap, disks, network and load, and on
Linux pressure stall information, page faults, swapping and reclaim, dirty and
committed memory, file handles, sockets, connection tracking, UDP errors, the
hottest CPU sensor, clock speed and thermal throttling. With an NVIDIA GPU
(nvidia-smi on PATH or in the driver's usual place, Linux and Windows) or an
AMD one (amdgpu sysfs, Linux) it reads each GPU's use, memory, temperature,
power, fan and clock with every sample, running nvidia-smi once per sample
with a 5 s timeout and backing off when it fails. Once a minute it sends them
with:

- the machine's details, every drive, the top processes and failed systemd
  services, every temperature and fan sensor, and the processes holding GPU
  memory (a second nvidia-smi call per report; shown in **System**);
- every Docker or Podman container: state, health, restarts, CPU and memory
  against its limits, network, disk, and OOM kills, crashes and failed health
  checks (shown in **Containers**);
- SSH logins, sudo, newly opened ports, pending updates and reboots (shown in
  **Security**, Linux only), and:
  - SSH keys added to or removed from any `authorized_keys` file
    (`ssh_key_added`, `ssh_key_removed`; the type, `SHA256:` fingerprint and
    comment, never the key);
  - changes to accounts, sudoers, cron, PAM, `sshd_config`,
    `ld.so.preload`, `rc.local` and systemd units in `/etc/systemd/system`
    (`file_changed`: created, modified, deleted or permissions changed, and
    any new UID 0 account in `/etc/passwd`; never the contents);
  - processes run from `/tmp`, `/var/tmp` or `/dev/shm` or from a deleted
    file, known miners, shells wired to a network socket and netcat running a
    program (`suspicious_process`);
  - running containers that are privileged, share the host's network or PIDs,
    mount the Docker socket or add `SYS_ADMIN` (`container_privileged`), run
    as root (`container_root`), or run an image the machine had not run
    before (`container_new_image`).

  Keys, files and new images are compared with what the agent saw at start,
  so starting it reports none of them; it keeps nothing on disk. Each finding
  about a process or container is sent once. Without root the agent sees
  only what its user can read.

## Install

On the machine to watch, with your server's URL and a **server** ingest key
(Settings → API keys):

```sh
curl -fsSL https://raw.githubusercontent.com/styropyr0/Visionary/main/deploy/agent/install.sh \
  | sudo VISIONARY_URL=https://visionary.example.com VISIONARY_KEY=<server key> VISIONARY_ENVIRONMENT=production sh
```

`VISIONARY_ENVIRONMENT` (`-environment`) is required: where this machine
runs, such as `production` or `stage`. It is sent with every report and with
the logs the agent ships, and it is what the environment switcher in the
dashboard filters machines, containers and databases by. Use up to 63
lowercase letters, digits, dots, dashes or underscores. Without it the agent
says what to set and exits; a reinstall keeps the value already in
`/etc/visionary-agent.env`. An agent run as an uptime location
(`VISIONARY_AGENT_LOCATION`) needs none.

The installer downloads `visionary-agent-linux-amd64` or `-arm64` from the
latest GitHub Release. Its settings are in
[the main README](../../Readme.md#host-agent).

Each security check can be turned off on its own (all are on by default, and
none runs when `VISIONARY_AGENT_SECURITY` is off):

| Setting | Flag | Turns off |
|---|---|---|
| `VISIONARY_AGENT_SSH_KEYS=off` | `-ssh-keys=false` | `authorized_keys` changes |
| `VISIONARY_AGENT_FILE_INTEGRITY=off` | `-file-integrity=false` | system file changes |
| `VISIONARY_AGENT_PROCESS_CHECKS=off` | `-process-checks=false` | suspicious processes |
| `VISIONARY_AGENT_CONTAINER_RISKS=off` | `-container-risks=false` | privileged, root and new-image containers |

With Docker or Podman, each report also carries every container's setup (its
environment variables by name only), its busiest processes and the last failed
health check's output. About once a day the agent looks at each image in use:

| Setting | Flag | Turns off |
|---|---|---|
| `VISIONARY_AGENT_IMAGE_UPDATES=off` | `-image-updates=false` | asking the registry, through the engine, whether the image's tag moved |
| `VISIONARY_AGENT_IMAGE_PACKAGES=off` | `-image-packages=false` | listing its Debian, Ubuntu or Alpine packages, which the server looks up on osv.dev |

Every 6 hours the agent finds what fills each disk: the biggest directories
two levels deep, and what Docker's images, containers, volumes and build
cache take (from the engine's `/system/df`). The walk runs on one thread at
nice 19 in the idle I/O class, paced to about 50,000 files a second, and
stops after 10 minutes or 2 million files. It skips `/proc`, `/sys`, `/dev`,
`/run` and the container runtimes' directories, and stays on each mount's own
filesystem. `VISIONARY_AGENT_STORAGE_SCAN=12h` (`-storage-scan=12h`) changes
how often, `off` stops it.

`VISIONARY_AGENT_GPU=off` (`-gpu=false`) stops GPU readings, so nvidia-smi
never runs. Counting sockets in CLOSE_WAIT walks `/proc/net/tcp`, so it is
skipped on hosts with more than 20,000 sockets in use.

The agent blocks the IP addresses and ranges the server lists. It polls
`/api/agent/v1/blocks` every 15 s and keeps them in a table of its own,
`inet visionary` with nftables (`nft`), or else the ipsets `visionary4` and
`visionary6` with `iptables` and `ip6tables`, dropping their packets at
prerouting in the raw table, so ports Docker publishes are covered too. It
never blocks loopback, link-local, multicast or private ranges, ranges wider
than /8 (IPv4) or /32 (IPv6), the Visionary server, or the address of a live
SSH session; those show as skipped. The rules stay when the agent stops and
are put back if a firewall reload removes them.
`VISIONARY_AGENT_FIREWALL=off` (`-firewall=false`) stops it, and
`visionary-agent -firewall-clear` removes the rules.

It also applies the country rules made on the Access page, to the whole machine
or to the ports a container publishes, in a second table (`inet
visionary_access`, or the `VISIONARY_ACCESS` iptables chain). To keep you from
being locked out:

- A new rule is lifted after 5 minutes unless someone keeps it on the page, even
  when Visionary can't be reached by then.
- A rule on trial that would refuse someone signed in over SSH isn't applied.
- Open connections, private addresses, the Visionary server and the Always
  allowed addresses are never refused.
- The rules are lifted when the agent stops, or when Visionary hasn't answered
  for 15 minutes.

If you need them gone at once, run `sudo systemctl stop visionary-agent` and
then `sudo visionary-agent -firewall-clear` from the machine's console.

## Databases

The agent can watch PostgreSQL and MySQL or MariaDB servers too: what runs
in them now, who blocks whom, and which statements take the time. It reads
only the servers' statistics views, never your tables, and needs a user that
can do nothing else. Name the servers with URLs:

```sh
VISIONARY_AGENT_DATABASES="postgres://visionary:<password>@db1:5432/app?sslmode=require&name=main mysql://visionary:<password>@db2:3306/?name=shop"
```

Separate URLs with spaces or commas. `name=` labels a server on the
**Databases** page (default `host:port/database`). Connect straight to the
server, not through PgBouncer or ProxySQL, which would show their own
connections. The agent can run anywhere that reaches the server, such as a
bastion next to a managed database.

Every 15 s (`VISIONARY_AGENT_DB_INTERVAL`, `-db-interval`, at least 5 s) it
reads each server's connections against `max_connections`, the sessions
running a statement or idle inside a transaction, how long each has run,
what it waits on and which sessions block it. Once per report it reads
`pg_stat_statements` or performance_schema's statement digests and sends
what the 50 busiest statements did since the previous read: calls, time,
rows. Each server is read on its own over one connection, each query with a
5 s timeout, so it costs the server a few cheap catalog reads a sample.
Statement text has every literal replaced with `?` on the agent, before it is
sent, as the SDKs do for spans; the server checks again.

The smallest grants that show everything:

```sql
-- PostgreSQL 10 or later
CREATE ROLE visionary LOGIN PASSWORD '<password>';
GRANT pg_monitor TO visionary;         -- every session, lock and statement
-- statement stats, once, in the database the URL names:
--   shared_preload_libraries = 'pg_stat_statements' in postgresql.conf, restart, then
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

-- MySQL 5.7 or later, MariaDB 10.3 or later
CREATE USER 'visionary'@'%' IDENTIFIED BY '<password>';
GRANT PROCESS ON *.* TO 'visionary'@'%';                  -- every connection, InnoDB transactions and lock waits
GRANT SELECT ON performance_schema.* TO 'visionary'@'%';  -- statement digests, MySQL 8 lock waits
```

On PostgreSQL the agent's session is also read-only
(`default_transaction_read_only`) with a 5 s `statement_timeout`.
performance_schema is off by default on MariaDB; without it there are no
statement stats there. What a server does not allow shows as a note on its
card in Visionary, with the grant that fixes it.

## Message brokers

The agent can read your message brokers' own statistics for the **Queues**
page: each queue's waiting, in-progress, scheduled and dead messages,
consumers, rates in and out and its oldest message, and each broker's health.
Name them with URLs of a read-only user:

```sh
VISIONARY_AGENT_QUEUES="rabbitmq://monitor:<password>@mq:15672?name=orders redis://:<password>@redis:6379/0?name=jobs kafka://k1:9092,k2:9092?name=events"
```

Separate URLs with spaces or commas; `name=` labels a broker (default the
first `host:port`). Every 15 s (`VISIONARY_AGENT_QUEUE_INTERVAL`,
`-queue-interval`, at least 5 s) each broker is read on its own with a 10 s
limit. Every reading is also a metric (`queue_depth`, `queue_in_progress`,
`queue_dead`, `queue_lag`, `queue_consumers`, `queue_oldest_seconds`,
`queue_published_per_second`, `queue_delivered_per_second`, `broker_up`,
`broker_connections`, labelled `broker`, `kind` and `queue`).

- **RabbitMQ** (`rabbitmq://`, `rabbitmqs://` or `tls=true` for HTTPS) uses
  the management API on port 15672; a user with the `monitoring` tag and no
  permissions is enough. Queues that others dead-letter into, and names
  ending in `.dlq`, `-dlx`, `.dead` and the like, count as dead letters.
- **Redis** (`redis://`, `rediss://`) has no queues of its own, so the agent
  finds the layouts job libraries keep there: Sidekiq (`namespace=` for a
  namespace), BullMQ (`bull_prefix=`, default `bull`), RQ, Celery's `celery`
  list, every stream's consumer groups, and any list, sorted set or set named
  in `queues=`. It reads lengths only, and finds BullMQ queues and streams
  with a bounded `SCAN` every 5 minutes (`scan=false` turns that off). A
  user that may run `INFO`, `SCAN`, `TYPE`, `LLEN`, `ZCARD`, `SCARD`, `HLEN`,
  `LINDEX`, `HGET`, `SMEMBERS` and `XINFO` is enough:
  `ACL SETUSER visionary on >password ~* +info +scan +type +llen +zcard +scard +hlen +lindex +hget +smembers +xinfo`.
- **Kafka** (`kafka://`, `kafkas://` or `tls=true`) treats each consumer
  group on each topic as a queue: its lag behind the end of the topic, the
  members reading it, and how fast messages arrive and are committed.
  `groups=billing,/^etl-/` reads only some groups; `sasl=plain` uses the
  URL's user and password (over TLS).

What the agent could not read shows as a note on the broker's card.

## Run it in a container

The host install above is still the recommended way. Where a container is
easier, the `ghcr.io/styropyr0/visionary-agent` image (built from
[`Dockerfile.agent`](../../Dockerfile.agent) on every release) does the same
job if it is given the host:

```sh
docker run -d --name visionary-agent --restart unless-stopped \
  --pid=host --net=host --cap-add NET_ADMIN -v /:/host:ro \
  -v visionary-agent:/var/lib/visionary-agent \
  -e HOST_ROOT=/host -e HOST_PROC=/host/proc -e HOST_SYS=/host/sys -e HOST_ETC=/host/etc \
  -e VISIONARY_URL=https://visionary.example.com -e VISIONARY_KEY=<server key> \
  -e VISIONARY_ENVIRONMENT=production \
  ghcr.io/styropyr0/visionary-agent
```

`--pid=host` shows the host's processes, `--net=host` its interfaces and
listening ports, and `/:/host` its drives, `/etc`, home directories and logs.
With `HOST_ROOT` set the agent reads host files under it, takes the machine's
name from `/host/etc/hostname`, finds the Docker or Podman socket under
`/host/run` (or one mounted at `/var/run/docker.sock`), and runs `systemctl`,
`journalctl` and the package manager of the host through `chroot /host`, so
systemd units, the journal, SSH logins and pending updates work as on the
host. Paths in `VISIONARY_AGENT_LOGS` are host paths. The volume keeps log
positions across restarts.

What differs from the host install:

- Blocking addresses from Security needs `--cap-add NET_ADMIN`, which lets it
  change the host's firewall. Without it everything else works and Security
  says the agent may not block on that machine.

- GPUs need the NVIDIA container toolkit and `--gpus all`. Without it the
  agent tries the host's nvidia-smi through the chroot, which only works when
  the container can open the GPU devices.
- It runs as root in the container, and with `/` mounted read-only it sees
  every file the host's root can read.
- The agent's own container shows up in the container list with host network
  and host PID findings.
- Uptime location mode has no Chromium in this image, so browser checks are
  skipped.

## Logs

The agent sends the machine's logs to Logs when you name the sources. It
sends none by default:

```sh
VISIONARY_AGENT_LOGS=journald,docker,/var/log/nginx/*.log
```

| Source | What it sends |
|---|---|
| `journald` | the systemd journal, with each entry's unit, priority as the level, and identifier as the service |
| `docker` | the output of every running Docker or Podman container (stdout and stderr), named by its compose service or name |
| a file glob | lines appended to matching files, following rotation (rename or truncate); the service is the file's directory, or its name under `/var/log` |

Lines are sent in gzipped batches every 2 seconds to `/api/ingest/logs` with
the server key; the server reads JSON, logfmt and access-log lines, scrubs
secrets and applies Settings → Logs. Where each source got to is kept in
`VISIONARY_AGENT_STATE` (default `/var/lib/visionary-agent`), so a restart
neither repeats nor loses lines; a source seen for the first time starts at
its end.

## Uptime locations

Started with `VISIONARY_AGENT_LOCATION`, the agent stops reporting the host and
becomes an uptime location: it runs the checks Visionary assigns to that
location, from this machine, with the same code the server runs its own
checks with. Use it to see a check from another region, or from inside a
private network.

1. In Visionary, open **Uptime → Locations**, add a location (say
   `frankfurt-vps`) and copy its key. It is shown once; **New key** replaces it.
2. Run the agent with that key and name:

   ```sh
   VISIONARY_URL=https://visionary.example.com VISIONARY_KEY=<location key> \
   VISIONARY_AGENT_LOCATION=frankfurt-vps visionary-agent
   ```

   Or in Docker, from this repository: `deploy/location/compose.yaml`, or
   `docker build --target location` (`--target location-browser` adds
   Chromium).
3. Pick the location in a check's form, next to or instead of **server**.

Every 15 s the agent polls `/api/agent/v1/location/poll` for the location's
checks, runs them on their schedule, and posts results to
`/api/agent/v1/location/results` in batches every 5 s. HTTP checks always
run; browser checks run when a Chrome or Chromium is found on the machine
(`VISIONARY_CHROME` points at one), which the poll reports, and the form
greys out browser checks for locations without one. Only one runner per
location runs checks: a second one started with the same key stands by
until the first stops. Whether checks may reach private and loopback addresses follows the
server's setting for its own checks, unless `VISIONARY_AGENT_ALLOW_PRIVATE`
says `true` or `false` for this location.

| Variable | Default | |
|---|---|---|
| `VISIONARY_AGENT_LOCATION` | none | The location's name; turns location mode on. |
| `VISIONARY_AGENT_ALLOW_PRIVATE` | the server's setting | `true` or `false`: may checks reach private, loopback and link-local addresses. |
| `VISIONARY_AGENT_BROWSER_WORKERS` | `1` | Browser checks run at once. |
| `VISIONARY_CHROME` | auto | The browser for browser checks. |

## Build

```sh
go build ./cmd/visionary-agent
```
