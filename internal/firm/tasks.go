package firm

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/model"
)

// assignTask records a task from a superior to someone below them. Any
// assignment that does not run down the reporting line is denied.
func (f *Firm) assignTask(cycle int64, from, to, instruction, context, origin, coin string) *model.Task {
	t := &model.Task{CycleID: cycle, CreatedAt: time.Now(), From: from, To: to, Origin: origin, Instruction: instruction,
		Context: context, Coin: coin, Status: "queued"}
	target := f.org.Get(to)
	switch {
	case target == nil:
		t.Status, t.Error = "denied", "no such agent"
	case !f.org.IsAbove(from, to):
		t.Status, t.Error = "denied", fmt.Sprintf("%s is not above %s in the reporting line", from, to)
	case target.Kind != "llm":
		t.Status, t.Error = "denied", "system agents cannot take free-form tasks"
	}
	f.store.CreateTask(t)
	f.bus.Publish("task", t)
	if t.Status == "denied" {
		f.log("warn", "access", from, cycle, fmt.Sprintf("Task to %s denied: %s", to, t.Error), map[string]any{"task_id": t.ID})
		return t
	}
	f.log("info", "task", from, cycle, fmt.Sprintf("%s assigned a task to %s: %s", f.agentName(from), f.agentName(to), truncate(instruction, 160)), map[string]any{"task_id": t.ID})
	f.memo(cycle, from, to, "task", "New task", instruction, coin, fmt.Sprintf("task:%d", t.ID))
	return t
}

func (f *Firm) queueFollowUp(cycle int64, from, to, instruction, origin string) {
	if strings.TrimSpace(instruction) == "" || to == "" {
		return
	}
	t := f.assignTask(cycle, from, to, instruction, "Follow-up requested during: "+origin, "follow_up", "")
	if t.Status != "queued" {
		return
	}
	f.mu.Lock()
	f.followUps = append(f.followUps, t)
	f.mu.Unlock()
}

// runTask executes a task with the assignee's own clearance and reports the
// answer back to the superior who assigned it.
func (f *Firm) runTask(ctx context.Context, t *model.Task, focus []string, extra func(p *Pack)) error {
	t.Status = "running"
	f.store.SaveTask(t)
	f.bus.Publish("task", t)
	var out struct {
		Answer     string   `json:"answer"`
		Evidence   []string `json:"evidence"`
		Confidence int      `json:"confidence"`
	}
	boss := f.agentName(t.From)
	res, err := f.callAgent(ctx, callSpec{
		Agent: t.To, Stage: "followups", Task: "Task from " + boss, CycleID: t.CycleID, Focus: focus,
		Instructions: fmt.Sprintf("Your superior %s assigned you this task:\n\n> %s\n\nContext: %s\n\nAnswer from your own specialty using only the data you were given. If your data cannot answer it, say so plainly.", boss, t.Instruction, t.Context),
		Schema:       followUpSchema(),
		Sections: func(p *Pack) {
			f.marketSections(p, focus)
			f.mathSections(p, focus)
			if extra != nil {
				extra(p)
			}
		},
		Mock: func() any {
			return map[string]any{"answer": "Based on the data available to my role, the evidence is mixed; momentum is positive but volume confirmation is weak.", "evidence": []string{"RSI mid-range", "volume z-score below 1"}, "confidence": 55}
		},
	}, &out)
	now := time.Now()
	t.CompletedAt = &now
	if res != nil {
		t.LLMCallID = res.CallID
	}
	if err != nil {
		t.Status, t.Error = "failed", err.Error()
		f.store.SaveTask(t)
		f.bus.Publish("task", t)
		return err
	}
	t.Status, t.Answer, t.Evidence, t.Confidence = "done", out.Answer, out.Evidence, out.Confidence
	f.store.SaveTask(t)
	f.bus.Publish("task", t)
	f.memo(t.CycleID, t.To, t.From, "task_result", "Task result: "+truncate(t.Instruction, 60), t.Answer, t.Coin, res.Evidence)
	return nil
}

// marketSections attaches whatever market data the agent's clearance allows
// for the focus coins.
func (f *Firm) marketSections(p *Pack, focus []string) {
	snap := f.Snapshot()
	if snap == nil {
		return
	}
	coins := focus
	if len(coins) == 0 {
		coins = topCoins(snap, 5)
	}
	p.Add(ScopeMarketOverview, "Market overview", func() any { return overview(snap) })
	p.Add(ScopeMarketSnapshot, "Market data", func() any { return coinPackets(snap, coins) })
	p.Add(ScopeMarketOrderbook, "Order-book liquidity", func() any { return bookPackets(snap, coins) })
	p.Add(ScopeQuantScreen, "Quant screen", func() any { return screenPackets(snap, coins) })
}

// mathSections adds the math engine's sheets for the coins, for calls that
// do not add their own.
func (f *Firm) mathSections(p *Pack, coins []string) {
	if r := f.currentRun(); r != nil {
		if sheets := r.sheetsFor(coins); len(sheets) > 0 {
			p.Add(ScopeMathSheets, "Math engine sheets", sheets)
		}
	}
}

// followUpMaxAge is how long a follow-up task may wait before its question is stale.
const followUpMaxAge = 6 * time.Hour

// restoreFollowUps re-queues the follow-up tasks a restart left queued or
// running (the queue lives in memory) and expires those older than
// followUpMaxAge.
func (f *Firm) restoreFollowUps() {
	var queue []*model.Task
	expired := 0
	for _, status := range []string{"queued", "running"} {
		ts, err := f.store.ListTasks("", status, 0, 1000)
		if err != nil {
			f.log("warn", "task", "ceo", 0, "Could not reload queued follow-up tasks: "+err.Error(), nil)
			continue
		}
		for i := range ts {
			t := &ts[i]
			if t.Origin != "follow_up" {
				continue
			}
			if time.Since(t.CreatedAt) > followUpMaxAge {
				now := time.Now()
				t.Status, t.Error, t.CompletedAt = "expired", fmt.Sprintf("not run before a restart and older than %s", followUpMaxAge), &now
				f.store.SaveTask(t)
				expired++
				continue
			}
			if t.Status != "queued" {
				t.Status = "queued"
				f.store.SaveTask(t)
			}
			queue = append(queue, t)
		}
	}
	sort.Slice(queue, func(i, j int) bool { return queue[i].ID < queue[j].ID })
	f.mu.Lock()
	f.followUps = append(queue, f.followUps...)
	f.mu.Unlock()
	if len(queue) > 0 || expired > 0 {
		f.log("info", "task", "ceo", 0, fmt.Sprintf("Follow-up tasks after the restart: %d re-queued, %d expired (older than %s)", len(queue), expired, followUpMaxAge), nil)
	}
}

// runFollowUps executes queued follow-up tasks (bounded per cycle).
func (f *Firm) runFollowUps(ctx context.Context, cycle int64) (done, failed, deferred int) {
	f.mu.Lock()
	queue := f.followUps
	n := len(queue)
	if n > f.cfg.MaxFollowUps {
		n = f.cfg.MaxFollowUps
	}
	batch := queue[:n]
	f.followUps = append([]*model.Task{}, queue[n:]...)
	f.mu.Unlock()
	deferred = len(queue) - n
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, t := range batch {
		wg.Add(1)
		go func(t *model.Task) {
			defer wg.Done()
			err := f.runTask(ctx, t, coinsIn(t.Instruction, f.cfg.Universe), nil)
			mu.Lock()
			if err != nil {
				failed++
			} else {
				done++
			}
			mu.Unlock()
		}(t)
	}
	wg.Wait()
	return
}

// coinsIn finds universe coins mentioned in text.
func coinsIn(text string, universe []string) []string {
	up := " " + strings.ToUpper(text) + " "
	var out []string
	for _, c := range universe {
		for _, sep := range []string{" ", ",", ".", "(", "/", ":"} {
			if strings.Contains(up, " "+c+sep) || strings.Contains(up, "("+c+sep) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}
