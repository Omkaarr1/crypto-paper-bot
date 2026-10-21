package firm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Gate enforces each agent's data scopes. Agents run with every Claude Code
// tool disabled inside an empty per-agent sandbox, so the gated prompt is the
// only information an agent ever receives: what the gate withholds, the
// agent cannot see.
type Gate struct {
	org *Org

	mu    sync.Mutex
	stats map[string]map[string]*AccessStat
	log   []AccessEntry
}

type AccessStat struct {
	Granted int       `json:"granted"`
	Denied  int       `json:"denied"`
	Last    time.Time `json:"last"`
}

type AccessEntry struct {
	TS      time.Time `json:"ts"`
	Agent   string    `json:"agent"`
	Scope   string    `json:"scope"`
	Granted bool      `json:"granted"`
	Purpose string    `json:"purpose"`
	CycleID int64     `json:"cycle_id"`
}

const accessLogSize = 2000

func newGate(org *Org) *Gate {
	return &Gate{org: org, stats: map[string]map[string]*AccessStat{}}
}

func (g *Gate) Allowed(agent, scope string) bool {
	a := g.org.Get(agent)
	if a == nil {
		return false
	}
	for _, s := range a.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Check decides and records one access attempt.
func (g *Gate) Check(agent, scope, purpose string, cycle int64) bool {
	ok := g.Allowed(agent, scope)
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.stats[agent]
	if m == nil {
		m = map[string]*AccessStat{}
		g.stats[agent] = m
	}
	st := m[scope]
	if st == nil {
		st = &AccessStat{}
		m[scope] = st
	}
	if ok {
		st.Granted++
	} else {
		st.Denied++
	}
	st.Last = time.Now()
	g.log = append(g.log, AccessEntry{TS: time.Now(), Agent: agent, Scope: scope, Granted: ok, Purpose: purpose, CycleID: cycle})
	if len(g.log) > accessLogSize {
		g.log = g.log[len(g.log)-accessLogSize:]
	}
	return ok
}

func (g *Gate) Stats() map[string]map[string]AccessStat {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]map[string]AccessStat{}
	for a, m := range g.stats {
		out[a] = map[string]AccessStat{}
		for s, st := range m {
			out[a][s] = *st
		}
	}
	return out
}

// Log returns recent access attempts, newest first.
func (g *Gate) Log(onlyDenied bool, agent string, n int) []AccessEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []AccessEntry{}
	for i := len(g.log) - 1; i >= 0 && len(out) < n; i-- {
		e := g.log[i]
		if onlyDenied && e.Granted {
			continue
		}
		if agent != "" && e.Agent != agent {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Pack assembles the gated context for one agent call.
type Pack struct {
	gate     *Gate
	agent    string
	cycle    int64
	purpose  string
	sections []packSection
	Granted  []string
	Denied   []string
}

type packSection struct {
	Scope string
	Title string
	Body  string
}

func (g *Gate) NewPack(agent string, cycle int64, purpose string) *Pack {
	return &Pack{gate: g, agent: agent, cycle: cycle, purpose: purpose}
}

// Add includes data under scope if the agent is entitled to it. data may be a
// string, any JSON-serialisable value, or a func() any evaluated only when
// access is granted. It reports whether the section was included.
func (p *Pack) Add(scope, title string, data any) bool {
	if scope != "" && !p.gate.Check(p.agent, scope, p.purpose, p.cycle) {
		p.Denied = appendUnique(p.Denied, scope)
		return false
	}
	if scope != "" {
		p.Granted = appendUnique(p.Granted, scope)
	}
	if fn, ok := data.(func() any); ok {
		data = fn()
	}
	var body string
	switch v := data.(type) {
	case nil:
		return true
	case string:
		body = v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			body = fmt.Sprint(v)
		} else {
			body = "```json\n" + string(b) + "\n```"
		}
	}
	if strings.TrimSpace(body) == "" {
		return true
	}
	p.sections = append(p.sections, packSection{Scope: scope, Title: title, Body: body})
	return true
}

func (p *Pack) Render() string {
	var b strings.Builder
	for _, s := range p.sections {
		tag := ""
		if s.Scope != "" {
			tag = " [" + s.Scope + "]"
		}
		fmt.Fprintf(&b, "## %s%s\n%s\n\n", s.Title, tag, s.Body)
	}
	if len(p.Denied) > 0 {
		sort.Strings(p.Denied)
		fmt.Fprintf(&b, "## Access control notice\nThe following data exists but is outside your role's clearance and was withheld: %s. Do not speculate about it.\n\n", strings.Join(p.Denied, ", "))
	}
	return b.String()
}

func appendUnique(xs []string, v string) []string {
	for _, x := range xs {
		if x == v {
			return xs
		}
	}
	return append(xs, v)
}
