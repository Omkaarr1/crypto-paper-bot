package firm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"cryptofirm/internal/llm"
	"cryptofirm/internal/model"
)

type callSpec struct {
	Agent        string
	Stage        string
	Task         string
	CycleID      int64
	Focus        []string // coins whose P&L history should be highlighted
	Instructions string
	Schema       js
	Sections     func(p *Pack)
	Mock         func() any
	AllowTasks   bool
}

type callResult struct {
	CallID   int64
	Output   json.RawMessage
	Evidence string
	Memo     struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
}

type memoEnvelope struct {
	Memo struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	} `json:"memo_to_manager"`
	Tasks []struct {
		To          string `json:"to"`
		Instruction string `json:"instruction"`
	} `json:"tasks_for_reports"`
	Notes []struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
		Note    string `json:"note"`
	} `json:"notes_for_colleagues"`
}

// llmSubtree returns the LLM agents below id, the people id may task.
func (f *Firm) llmSubtree(id string) []string {
	var out []string
	for _, s := range f.org.Subtree(id)[1:] {
		if a := f.org.Get(s); a != nil && a.Kind == "llm" {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// callAgent runs one LLM agent turn: gated context → Claude Code → parsed,
// recorded, evidenced output, plus the agent's upward memo and any tasks it
// assigns to its own reports.
func (f *Firm) callAgent(ctx context.Context, s callSpec, out any) (*callResult, error) {
	a := f.org.Get(s.Agent)
	if a == nil || a.Kind != "llm" {
		return nil, fmt.Errorf("%s is not an LLM agent", s.Agent)
	}
	if !f.budgetOK() {
		return nil, errBudget
	}

	pack := f.gate.NewPack(a.ID, s.CycleID, s.Task)
	f.brief(pack, a, s.CycleID, s.Focus)
	if s.Sections != nil {
		s.Sections(pack)
	}

	schema := js{}
	for k, v := range s.Schema {
		schema[k] = v
	}
	props := js{}
	for k, v := range s.Schema["properties"].(js) {
		props[k] = v
	}
	props["memo_to_manager"] = memoSchema
	req := append([]string{}, s.Schema["required"].([]string)...)
	req = append(req, "memo_to_manager")
	assignees := f.llmSubtree(a.ID)
	if s.AllowTasks && len(assignees) > 0 {
		props["tasks_for_reports"] = js{"type": "array", "maxItems": 2, "description": "optional follow-up tasks for agents below you in the reporting line (use sparingly; empty if none)",
			"items": objAll(js{"to": enum("agent id", assignees...), "instruction": str("precise task")})}
		req = append(req, "tasks_for_reports")
	}
	// Any agent may pass a finding to any colleague, as in a real firm.
	var colleagues []string
	for _, o := range f.org.Agents {
		if o.Kind == "llm" && o.ID != a.ID {
			colleagues = append(colleagues, o.ID)
		}
	}
	sort.Strings(colleagues)
	props["notes_for_colleagues"] = js{"type": "array", "maxItems": 2, "description": "optional notes to any colleague when a finding or number you have would save them work or change their decision; empty if none",
		"items": objAll(js{"to": enum("colleague's agent id", colleagues...), "subject": str("one line"), "note": str("the finding, with its numbers")})}
	req = append(req, "notes_for_colleagues")
	schema["properties"], schema["required"] = props, req

	var prompt strings.Builder
	prompt.WriteString(pack.Render())
	prompt.WriteString("# Your task\n")
	prompt.WriteString(s.Instructions)
	if s.AllowTasks && len(assignees) > 0 {
		prompt.WriteString("\n\nYou may assign up to two follow-up tasks to agents below you in the reporting line (" + strings.Join(assignees, ", ") + ") via tasks_for_reports. Use this only when you genuinely need more evidence; results arrive in your inbox.")
	}
	prompt.WriteString("\n\nYou may send up to two notes to any colleague in notes_for_colleagues when a finding or number you have would save them work or change their decision; it lands in their inbox. Leave it empty otherwise.")
	prompt.WriteString("\n\nRespond with the JSON object only.")

	mock := s.Mock
	req2 := llm.Request{AgentID: a.ID, CycleID: s.CycleID, Stage: s.Stage, Task: s.Task, Model: a.Model, Effort: a.Effort,
		System: f.systemPrompt(a), Prompt: prompt.String(), Schema: schema,
		Mock: func() any {
			var v any = map[string]any{}
			if mock != nil {
				v = mock()
			}
			b, _ := json.Marshal(v)
			var m map[string]any
			json.Unmarshal(b, &m)
			if m == nil {
				m = map[string]any{}
			}
			if _, ok := m["memo_to_manager"]; !ok {
				m["memo_to_manager"] = map[string]string{"subject": s.Task + " complete", "body": "Completed " + strings.ToLower(s.Task) + " (simulated AI output in mock mode)."}
			}
			if _, ok := m["tasks_for_reports"]; !ok {
				m["tasks_for_reports"] = []any{}
			}
			if _, ok := m["notes_for_colleagues"]; !ok {
				m["notes_for_colleagues"] = []any{}
			}
			return m
		}}

	f.setState(a.ID, "working", s.Task)
	if r := f.currentRun(); r != nil && r.c.ID == s.CycleID {
		r.touch(s.Stage, a.ID)
	}
	f.log("debug", "access", a.ID, s.CycleID, fmt.Sprintf("Access gate for “%s”: granted %d scope(s), withheld %d", s.Task, len(pack.Granted), len(pack.Denied)),
		map[string]any{"granted": pack.Granted, "denied": pack.Denied})

	// Retry at the agent level: transient failures, malformed output and
	// Claude Code's structured-output limit all get another attempt, with
	// backoff. The last attempt asks for plain-text JSON instead of structured
	// output mode, which sidesteps structured-output retries being exhausted.
	var res *llm.Result
	var err error
	attempts := max(1, f.cfg.LLMRetries)
	spent, used := 0.0, 0
	for attempt := 1; attempt <= attempts; attempt++ {
		try := req2
		if attempt == attempts && attempts > 1 && try.Schema != nil {
			b, _ := json.Marshal(try.Schema)
			try.SchemaInPrompt = true
			try.Prompt += "\n\nReturn ONLY one JSON object (no prose, no code fences) matching this JSON schema:\n" + string(b)
		}
		select {
		case f.sem <- struct{}{}:
		case <-ctx.Done():
			f.setState(a.ID, "idle", "")
			return nil, ctx.Err()
		}
		res, err = f.runner.Run(ctx, try)
		<-f.sem
		used = attempt
		if res != nil {
			spent += res.CostUSD
		}
		if err == nil && out != nil {
			if uerr := json.Unmarshal(res.Output, out); uerr != nil {
				err = fmt.Errorf("output did not match schema: %w", uerr)
			}
		}
		// Every agent must return its actual reasoning: template filler such
		// as "placeholder" in any field counts as a failed attempt.
		if err == nil {
			if paths := fillerPaths(res.Output); len(paths) > 0 {
				err = fmt.Errorf("output has placeholder text instead of content in %s", strings.Join(paths, ", "))
				if !strings.Contains(try.Prompt, fillerRetryNote) {
					try.Prompt += "\n\n" + fillerRetryNote + " Your previous answer left these fields as filler: " + strings.Join(paths, ", ") + "."
				}
			}
		}
		req2 = try
		if err == nil || ctx.Err() != nil {
			break
		}
		f.log("warn", "llm", a.ID, s.CycleID, fmt.Sprintf("%s: AI call attempt %d/%d failed: %v", s.Task, attempt, attempts, err), nil)
		if attempt < attempts {
			select {
			case <-time.After(time.Duration(attempt*attempt) * f.cfg.LLMRetryBackoff):
			case <-ctx.Done():
			}
		}
	}

	call := &model.LLMCall{TS: time.Now(), CycleID: s.CycleID, AgentID: a.ID, Model: a.Model, Effort: a.Effort, Stage: s.Stage, Task: s.Task,
		SystemPrompt: req2.System, Prompt: req2.Prompt, Status: "ok", Attempts: used}
	if res != nil {
		call.Response, call.Output = res.Raw, res.Output
		call.InputTokens, call.OutputTokens = res.InputTokens, res.OutputTokens
		call.CacheRead, call.CacheWrite, call.ThinkingTokens = res.CacheRead, res.CacheWrite, res.ThinkingTokens
		call.DurationMS = res.Duration.Milliseconds()
		if res.Model != "" {
			call.Model = res.Model
		}
	}
	call.CostUSD = spent
	if err != nil {
		call.Status, call.Error = "error", err.Error()
	}
	f.store.AddLLMCall(call)
	if r := f.currentRun(); r != nil && r.c.ID == s.CycleID {
		r.addCost(call.CostUSD)
	}

	cr := &callResult{CallID: call.ID}
	var env memoEnvelope
	if err == nil {
		cr.Output = res.Output
		json.Unmarshal(res.Output, &env)
		cr.Memo = env.Memo
	}
	cr.Evidence = f.ev.Write(a.ID, s.CycleID, s.Stage+"-"+s.Task, f.callEvidence(a, s, call, pack))
	f.bus.Publish("llm", call.Summary())

	if err != nil {
		f.setState(a.ID, "error", err.Error())
		f.log("error", "llm", a.ID, s.CycleID, fmt.Sprintf("%s failed: %v", s.Task, err), map[string]any{"llm_call_id": call.ID})
		return cr, err
	}
	f.log("info", "llm", a.ID, s.CycleID, fmt.Sprintf("%s completed in %.1fs ($%.4f)", s.Task, float64(call.DurationMS)/1000, call.CostUSD),
		map[string]any{"llm_call_id": call.ID, "evidence": cr.Evidence})
	summary := env.Memo.Subject
	if env.Memo.Body != "" {
		summary += " — " + env.Memo.Body
	}
	f.noteWork(a.ID, s.Task, summary, cr.Evidence)
	for _, n := range env.Notes {
		if c := f.org.Get(n.To); c != nil && c.ID != a.ID && strings.TrimSpace(n.Note) != "" {
			f.memo(s.CycleID, a.ID, c.ID, "note", n.Subject, n.Note, "", cr.Evidence)
		}
	}
	if mgr := a.ReportsTo; mgr != "" && env.Memo.Body != "" {
		f.memo(s.CycleID, a.ID, mgr, "memo", env.Memo.Subject, env.Memo.Body, "", cr.Evidence)
	} else if a.ID == "board" && env.Memo.Body != "" {
		f.memo(s.CycleID, a.ID, "ceo", "directive", env.Memo.Subject, env.Memo.Body, "", cr.Evidence)
	}
	if s.AllowTasks {
		for i, t := range env.Tasks {
			if i >= 2 {
				break
			}
			f.queueFollowUp(s.CycleID, a.ID, t.To, t.Instruction, s.Task)
		}
	}
	f.setState(a.ID, "idle", "")
	return cr, nil
}

func (f *Firm) callEvidence(a *Agent, s callSpec, c *model.LLMCall, p *Pack) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — %s\n\n", a.Name, s.Task)
	fmt.Fprintf(&b, "| Field | Value |\n|---|---|\n")
	fmt.Fprintf(&b, "| Agent | `%s` · %s |\n| Department | %s |\n| Reports to | %s |\n", a.ID, a.Title, a.Dept, a.ReportsTo)
	fmt.Fprintf(&b, "| Cycle / stage | %d / %s |\n| Model | %s (effort %s) |\n| Time | %s |\n", s.CycleID, s.Stage, c.Model, c.Effort, c.TS.Format(time.RFC1123))
	fmt.Fprintf(&b, "| Duration | %.1fs |\n| Cost | $%.5f |\n| Tokens in/out/thinking | %d / %d / %d |\n| Status | %s |\n\n",
		float64(c.DurationMS)/1000, c.CostUSD, c.InputTokens+c.CacheRead+c.CacheWrite, c.OutputTokens, c.ThinkingTokens, c.Status)
	fmt.Fprintf(&b, "**Data scopes granted:** %s\n\n**Data scopes withheld by the access gate:** %s\n\n", list(p.Granted), list(p.Denied))
	if c.Error != "" {
		fmt.Fprintf(&b, "## Error\n\n```\n%s\n```\n\n", c.Error)
	}
	if len(c.Output) > 0 {
		var pretty any
		json.Unmarshal(c.Output, &pretty)
		ob, _ := json.MarshalIndent(pretty, "", "  ")
		fmt.Fprintf(&b, "## Output\n\n```json\n%s\n```\n\n", ob)
	}
	fmt.Fprintf(&b, "## Prompt received (after access control)\n\n````markdown\n%s\n````\n\n## System prompt\n\n````\n%s\n````\n", c.Prompt, c.SystemPrompt)
	return b.String()
}

const fillerRetryNote = "Write your actual analysis in every field: never placeholder, TODO or template text."

var fillerText = regexp.MustCompile(`(?i)^\W*(placeholder|todo|tbd|xxx+|lorem ipsum\b.*)\W*$|^[\s.…]+$`)

// fillerPaths lists the fields of an agent's JSON output whose whole value
// is template filler rather than content.
func fillerPaths(raw json.RawMessage) []string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, x := range t {
				if path != "" {
					k = path + "." + k
				}
				walk(k, x)
			}
		case []any:
			for i, x := range t {
				walk(fmt.Sprintf("%s[%d]", path, i), x)
			}
		case string:
			if fillerText.MatchString(t) {
				out = append(out, path)
			}
		}
	}
	walk("", v)
	sort.Strings(out)
	return out
}

func list(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return "`" + strings.Join(xs, "`, `") + "`"
}
