package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// Kafka has no queues, so each consumer group on each topic it reads is one:
// lag is the messages between the group's committed offsets and the end of
// the topic's partitions, consumers are the members assigned partitions of
// that topic, and the rates come from how far the end offsets and the
// committed offsets moved since the previous read. Options: groups= (names,
// or /regex/, to read only some), tls=true, sasl=plain with the URL's user
// and password.

type kafkaReader struct {
	t      queueTarget
	client *kafka.Client
	notes  *noteSet
	groups []*regexp.Regexp
	names  map[string]bool

	prevAt        time.Time
	prevEnd       map[string]int64 // topic -> sum of end offsets
	prevCommitted map[string]int64 // topic/group -> sum of committed offsets
}

func newKafkaReader(t queueTarget, notes *noteSet) *kafkaReader {
	tr := &kafka.Transport{DialTimeout: 5 * time.Second, ClientID: "visionary-agent"}
	if t.u.Scheme == "kafkas" || t.opts.Get("tls") == "true" {
		tr.TLS = &tls.Config{InsecureSkipVerify: t.opts.Get("insecure") == "true"} //nolint:gosec // only when asked
	}
	switch strings.ToLower(t.opts.Get("sasl")) {
	case "":
	case "plain":
		tr.SASL = plain.Mechanism{Username: t.u.User.Username(), Password: t.secret}
	default:
		notes.set("sasl", fmt.Sprintf("sasl=%s is not supported; use plain over TLS", t.opts.Get("sasl")))
	}
	var addrs []string
	for _, h := range strings.Split(t.u.Host, ",") {
		if h = strings.TrimSpace(h); h != "" {
			if !strings.Contains(h, ":") {
				h += ":9092"
			}
			addrs = append(addrs, h)
		}
	}
	r := &kafkaReader{t: t, notes: notes, names: map[string]bool{},
		client: &kafka.Client{Addr: kafka.TCP(addrs...), Timeout: queueReadTimeout, Transport: tr}}
	for _, g := range t.optList("groups") {
		if len(g) > 2 && strings.HasPrefix(g, "/") && strings.HasSuffix(g, "/") {
			if re, err := regexp.Compile(g[1 : len(g)-1]); err == nil {
				r.groups = append(r.groups, re)
				continue
			}
			notes.set("groups", "groups= has a bad pattern: "+g)
		}
		r.names[g] = true
	}
	return r
}

func (r *kafkaReader) close() {
	if tr, ok := r.client.Transport.(*kafka.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func (r *kafkaReader) wanted(group string) bool {
	if len(r.names) == 0 && len(r.groups) == 0 {
		return true
	}
	if r.names[group] {
		return true
	}
	for _, re := range r.groups {
		if re.MatchString(group) {
			return true
		}
	}
	return false
}

// groupState is one consumer group's committed offsets and members' topics.
type groupState struct {
	committed map[string]map[int]int64 // topic -> partition -> offset
	members   map[string]int64         // topic -> members assigned to it
}

func (r *kafkaReader) read(ctx context.Context) (agentapi.BrokerSample, string, error) {
	var s agentapi.BrokerSample
	meta, err := r.client.Metadata(ctx, &kafka.MetadataRequest{})
	if err != nil {
		return s, "", err
	}
	s.Connections = i64(int64(len(meta.Brokers))) // brokers in the cluster
	partitions := map[string][]int{}
	for _, t := range meta.Topics {
		if t.Error != nil || t.Internal {
			continue
		}
		for _, p := range t.Partitions {
			partitions[t.Name] = append(partitions[t.Name], p.ID)
		}
	}
	lg, err := r.client.ListGroups(ctx, &kafka.ListGroupsRequest{})
	if err != nil {
		return s, "", err
	}
	var ids []string
	for _, g := range lg.Groups {
		if g.ProtocolType != "" && g.ProtocolType != "consumer" {
			continue
		}
		if r.wanted(g.GroupID) {
			ids = append(ids, g.GroupID)
		}
	}
	sort.Strings(ids)
	groups := map[string]groupState{}
	if len(ids) > 0 {
		dg, err := r.client.DescribeGroups(ctx, &kafka.DescribeGroupsRequest{GroupIDs: ids})
		if err != nil {
			r.notes.set("describe", "could not describe groups: "+r.t.scrub(err))
		} else {
			r.notes.clear("describe")
		}
		members := map[string]map[string]int64{}
		if dg != nil {
			for _, g := range dg.Groups {
				m := map[string]int64{}
				for _, mem := range g.Members {
					for _, t := range mem.MemberAssignments.Topics {
						if len(t.Partitions) > 0 {
							m[t.Topic]++
						}
					}
				}
				members[g.GroupID] = m
			}
		}
		failed := 0
		for _, id := range ids {
			of, err := r.client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{GroupID: id})
			if err != nil || of.Error != nil {
				failed++
				continue
			}
			st := groupState{committed: map[string]map[int]int64{}, members: members[id]}
			for topic, ps := range of.Topics {
				for _, p := range ps {
					if p.Error == nil && p.CommittedOffset >= 0 {
						if st.committed[topic] == nil {
							st.committed[topic] = map[int]int64{}
						}
						st.committed[topic][p.Partition] = p.CommittedOffset
					}
				}
			}
			groups[id] = st
		}
		if failed > 0 {
			r.notes.set("offsets", fmt.Sprintf("could not read the committed offsets of %d groups", failed))
		} else {
			r.notes.clear("offsets")
		}
	}
	// end offsets only for the topics some group reads
	req := map[string][]kafka.OffsetRequest{}
	for _, st := range groups {
		for topic := range st.committed {
			if _, done := req[topic]; done {
				continue
			}
			for _, p := range partitions[topic] {
				req[topic] = append(req[topic], kafka.LastOffsetOf(p))
			}
		}
	}
	ends := map[string]map[int]int64{}
	if len(req) > 0 {
		lo, err := r.client.ListOffsets(ctx, &kafka.ListOffsetsRequest{Topics: req})
		if err != nil {
			return s, "", err
		}
		for topic, ps := range lo.Topics {
			for _, p := range ps {
				if p.Error == nil {
					if ends[topic] == nil {
						ends[topic] = map[int]int64{}
					}
					ends[topic][p.Partition] = p.LastOffset
				}
			}
		}
	}
	now := time.Now()
	s.Queues = r.lagSamples(groups, ends, now)
	return s, "", nil
}

// lagSamples turns offsets into one queue per topic and group, with rates
// from the previous read.
func (r *kafkaReader) lagSamples(groups map[string]groupState, ends map[string]map[int]int64, now time.Time) []agentapi.QueueSample {
	dt := now.Sub(r.prevAt)
	prevEnd, prevCommitted := r.prevEnd, r.prevCommitted
	r.prevAt, r.prevEnd, r.prevCommitted = now, map[string]int64{}, map[string]int64{}
	for topic, ps := range ends {
		var n int64
		for _, o := range ps {
			n += o
		}
		r.prevEnd[topic] = n
	}
	var out []agentapi.QueueSample
	for group, st := range groups {
		for topic, committed := range st.committed {
			end, ok := ends[topic]
			if !ok {
				continue
			}
			var lag, sumCommitted int64
			for p, e := range end {
				c, ok := committed[p]
				if !ok {
					continue // the group never committed on this partition
				}
				lag += max(e-c, 0)
				sumCommitted += c
			}
			key := topic + "/" + group
			r.prevCommitted[key] = sumCommitted
			q := agentapi.QueueSample{Name: key, Lag: i64(lag), Consumers: i64(st.members[topic])}
			if prev, ok := prevEnd[topic]; ok && prevEnd != nil {
				q.PublishRate = rateOf(i64(prev), i64(r.prevEnd[topic]), dt)
			}
			if prev, ok := prevCommitted[key]; ok {
				q.DeliverRate = rateOf(i64(prev), i64(sumCommitted), dt)
			}
			out = append(out, q)
		}
	}
	return out
}
