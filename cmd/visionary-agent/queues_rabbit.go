package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// RabbitMQ through its management API (the monitoring tag is enough):
// /api/overview for the version and totals, /api/nodes for memory and
// alarms, /api/queues for every queue's counts, rates and head message.

type rabbitReader struct {
	t     queueTarget
	base  string
	user  string
	pass  string
	http  *http.Client
	notes *noteSet
}

func newRabbitReader(t queueTarget, notes *noteSet) *rabbitReader {
	scheme := "http"
	if t.u.Scheme == "rabbitmqs" || t.opts.Get("tls") == "true" {
		scheme = "https"
	}
	host := t.u.Host
	if t.u.Port() == "" {
		host += ":15672"
	}
	pass, _ := t.u.User.Password()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: t.opts.Get("insecure") == "true"} //nolint:gosec // only when asked
	return &rabbitReader{t: t, base: scheme + "://" + host + strings.TrimRight(t.u.Path, "/"), user: t.u.User.Username(), pass: pass,
		http: &http.Client{Timeout: queueReadTimeout, Transport: tr}, notes: notes}
}

func (r *rabbitReader) close() { r.http.CloseIdleConnections() }

func (r *rabbitReader) get(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+path, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(r.user, r.pass)
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Errorf("%s: HTTP %d %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(into)
}

type rabbitQueue struct {
	Name          string `json:"name"`
	VHost         string `json:"vhost"`
	Ready         *int64 `json:"messages_ready"`
	Unacked       *int64 `json:"messages_unacknowledged"`
	Consumers     *int64 `json:"consumers"`
	HeadTimestamp *int64 `json:"head_message_timestamp"`
	Arguments     map[string]any
	MessageStats  struct {
		Publish    struct{ Rate *float64 } `json:"publish_details"`
		DeliverGet struct{ Rate *float64 } `json:"deliver_get_details"`
		Ack        struct{ Rate *float64 } `json:"ack_details"`
	} `json:"message_stats"`
}

func (r *rabbitReader) read(ctx context.Context) (agentapi.BrokerSample, string, error) {
	var s agentapi.BrokerSample
	var ov struct {
		Version string `json:"rabbitmq_version"`
		Totals  struct {
			Connections *int64 `json:"connections"`
			Channels    *int64 `json:"channels"`
		} `json:"object_totals"`
	}
	if err := r.get(ctx, "/api/overview", &ov); err != nil {
		return s, "", err
	}
	s.Connections, s.Channels = ov.Totals.Connections, ov.Totals.Channels
	var nodes []struct {
		MemUsed   *int64 `json:"mem_used"`
		MemAlarm  bool   `json:"mem_alarm"`
		DiskAlarm bool   `json:"disk_free_alarm"`
	}
	if err := r.get(ctx, "/api/nodes", &nodes); err != nil {
		r.notes.set("nodes", "memory and alarms unreadable: "+r.t.scrub(err))
	} else {
		r.notes.clear("nodes")
		var mem int64
		alarms := map[string]bool{}
		for _, n := range nodes {
			if n.MemUsed != nil {
				mem += *n.MemUsed
			}
			alarms["memory"] = alarms["memory"] || n.MemAlarm
			alarms["disk"] = alarms["disk"] || n.DiskAlarm
		}
		s.MemoryBytes = &mem
		for _, a := range []string{"memory", "disk"} {
			if alarms[a] {
				s.Alarms = append(s.Alarms, a)
			}
		}
	}
	cols := "name,vhost,messages_ready,messages_unacknowledged,consumers,head_message_timestamp,arguments," +
		"message_stats.publish_details.rate,message_stats.deliver_get_details.rate,message_stats.ack_details.rate"
	var qs []rabbitQueue
	if err := r.get(ctx, "/api/queues?columns="+url.QueryEscape(cols), &qs); err != nil {
		return s, ov.Version, err
	}
	dead := deadLetterTargets(qs)
	now := time.Now()
	for _, q := range qs {
		qs := agentapi.QueueSample{Name: q.Name, VHost: q.VHost, Ready: q.Ready, Unacked: q.Unacked, Consumers: q.Consumers,
			PublishRate: q.MessageStats.Publish.Rate, DeliverRate: q.MessageStats.DeliverGet.Rate, AckRate: q.MessageStats.Ack.Rate}
		if q.HeadTimestamp != nil && *q.HeadTimestamp > 0 {
			qs.OldestAgeS = f64(max(now.Sub(time.Unix(*q.HeadTimestamp, 0)).Seconds(), 0))
		}
		if dead[q.VHost+"/"+q.Name] || isDeadLetterName(q.Name) {
			qs.Dead, qs.Ready = q.Ready, i64(0)
		}
		s.Queues = append(s.Queues, qs)
	}
	return s, ov.Version, nil
}

// deadLetterTargets are the queues other queues dead-letter into, found from
// their x-dead-letter-routing-key; with only an exchange set the name
// conventions below decide.
func deadLetterTargets(qs []rabbitQueue) map[string]bool {
	out := map[string]bool{}
	for _, q := range qs {
		if key, ok := q.Arguments["x-dead-letter-routing-key"].(string); ok && key != "" {
			out[q.VHost+"/"+key] = true
		}
	}
	return out
}

// isDeadLetterName follows the usual names: orders.dlq, orders-dlq,
// orders.dead, dead-letter, orders_dlx.
func isDeadLetterName(name string) bool {
	n := strings.ToLower(name)
	for _, s := range []string{".dlq", "-dlq", "_dlq", ".dlx", "-dlx", "_dlx", ".dead", "-dead", "_dead"} {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return strings.Contains(n, "dead-letter") || strings.Contains(n, "dead_letter") || strings.HasPrefix(n, "dlq.")
}
