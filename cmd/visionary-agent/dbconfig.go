package main

import (
	"context"
	"net/http"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// The databases added in Visionary's Databases page for this host. The agent
// asks for them every poll_s seconds and starts, restarts or stops monitors to
// match. They are reached from this machine, like the ones in
// VISIONARY_AGENT_DATABASES, so a database that is only reachable here
// (localhost, a private address, a unix socket, a container network) works.

const dbPollDefault = 30 * time.Second

func (c *dbCollector) pollConfig(ctx context.Context) {
	client := &http.Client{Timeout: 30 * time.Second}
	var version string
	var wait, backoff time.Duration
	retry := func() {
		backoff = min(max(backoffMin, backoff*2), backoffMax)
		wait = backoff
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		var resp agentapi.Databases
		status, msg, err := postJSON(ctx, client, c.a.cfg, agentapi.DatabasesPath, agentapi.DatabasesPoll{Host: c.a.cfg.host, Version: version}, &resp)
		switch {
		case err != nil:
			c.a.log.Warn("databases poll failed; will retry", "err", err)
			retry()
			continue
		case status == http.StatusNotFound:
			c.a.once("db-poll-old", "the server does not hand out databases yet; asking again every 5 minutes")
			wait = 5 * time.Minute
			continue
		case status >= 300:
			c.a.log.Warn("databases poll failed; will retry", "status", status, "error", msg)
			retry()
			continue
		}
		backoff = 0
		wait = dbPollDefault
		if resp.PollS > 0 {
			wait = time.Duration(min(max(resp.PollS, 5), 300)) * time.Second
		}
		if resp.Version == version {
			continue
		}
		var targets []dbTarget
		for _, d := range resp.Databases {
			t, err := parseDBURL(d.URL)
			if err != nil {
				c.a.log.Warn("a database added in Visionary can't be used", "database", d.Name, "err", err)
				continue
			}
			t.name, t.managed = d.Name, true
			if d.ErrorLog != "" {
				t.errorLog = d.ErrorLog
			}
			targets = append(targets, t)
		}
		version = resp.Version
		c.sync(targets)
		c.a.log.Info("databases from Visionary", "count", len(targets))
	}
}
