package main

import (
	"sort"
	"strconv"
	"strings"

	"github.com/styropyr0/visionary/internal/agentapi"
)

// containerDetails is how a container is set up, from its inspect data
func containerDetails(in inspected, risks, agent bool) *agentapi.ContainerDetails {
	d := &agentapi.ContainerDetails{
		Created:       dockerTime(in.Created),
		RestartPolicy: fallbackStr(in.HostConfig.RestartPolicy.Name, "no"),
		Command:       clipRunes(redact(strings.Join(append([]string{in.Path}, in.Args...), " ")), 500),
		User:          in.Config.User,
		RisksOff:      !risks || agent,
		Agent:         agent,
	}
	if n := in.HostConfig.RestartPolicy.MaximumRetryCount; n > 0 {
		d.RestartPolicy += ":" + strconv.Itoa(n)
	}
	for _, m := range in.Mounts {
		src := m.Source
		if m.Type == "volume" && m.Name != "" {
			src = m.Name
		}
		d.Mounts = append(d.Mounts, agentapi.ContainerMount{Type: m.Type, Source: src, Target: m.Destination, ReadOnly: !m.RW})
	}
	sort.Slice(d.Mounts, func(i, j int) bool { return d.Mounts[i].Target < d.Mounts[j].Target })
	for name, n := range in.NetworkSettings.Networks {
		d.Networks = append(d.Networks, agentapi.ContainerNetwork{Name: name, IP: n.IPAddress})
	}
	sort.Slice(d.Networks, func(i, j int) bool { return d.Networks[i].Name < d.Networks[j].Name })
	// Names only: the values often hold secrets
	for _, e := range in.Config.Env {
		if name, _, _ := strings.Cut(e, "="); name != "" {
			d.Env = append(d.Env, name)
		}
	}
	sort.Strings(d.Env)
	if risks && !agent {
		d.Risks = containerRisks(in)
		if runsAsRoot(in.Config.User) {
			d.Risks = append(d.Risks, "runs as root")
		}
	}
	if h := in.State.Health; h != nil && h.Status != "none" {
		d.Health = &agentapi.ContainerHealth{Status: h.Status, FailingStreak: h.FailingStreak}
		if n := len(h.Log); n > 0 {
			d.Health.ExitCode = h.Log[n-1].ExitCode
			// A passing check's output can change every time and says little
			if h.Log[n-1].ExitCode != 0 {
				d.Health.Output = healthText(h.Log[n-1].Output)
			}
		}
	}
	return d
}

func healthText(out string) string {
	return clipRunes(redact(strings.ToValidUTF8(out, "")), 400)
}

// lastHealth is the last check's output, when it failed, and its time
func lastHealth(in inspected) (string, string) {
	h := in.State.Health
	if h == nil || len(h.Log) == 0 {
		return "", ""
	}
	last := h.Log[len(h.Log)-1]
	if last.ExitCode == 0 {
		return "", dockerTime(last.End)
	}
	out := "exit code " + strconv.Itoa(last.ExitCode)
	if t := healthText(last.Output); t != "" {
		out += ": " + t
	}
	return out, dockerTime(last.End)
}
