package firm

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

// brief adds the standard briefing every agent receives, filtered by the
// access gate: who they are, what the firm is doing, leadership directives,
// their inbox, their team's work, and the firm's P&L memory.
func (f *Firm) brief(p *Pack, a *Agent, cycle int64, focus []string) {
	p.Add("", "Who you are", f.identity(a))
	p.Add(ScopeBulletin, "Firm status and bulletin", func() any { return f.bulletinView(cycle) })
	p.Add(ScopeDirectives, "Standing directives from leadership", func() any { return f.directivesView(cycle) })
	p.Add(ScopeInbox, "Your inbox", func() any { return f.inboxView(a.ID) })
	if len(f.org.DirectReports(a.ID)) > 0 {
		p.Add(ScopeTeamDigest, "Your team's latest work (evidence in your folder)", func() any { return f.teamDigest(a.ID) })
	}
	p.Add(ScopeTradeHistory, "Realised profit & loss history", func() any { return f.trackRecord(focus) })
	p.Add(ScopeLessons, "Lessons learned from past trades", func() any { return f.lessonsView(8) })
	p.Add(ScopeLearningDigest, "What the firm is learning: recovery mode and the latest loss audit", func() any { return f.learningDigest() })
	p.Add(ScopeLossAudit, "Loss audit, recovery plan, outcome learner and approver track records", func() any { return f.learningBrief(a.ID) })
	p.Add(ScopeMarketPositioning, "Derivatives positioning (Positioning Officer)", func() any { return f.positioningView(focus) })
	p.Add(ScopeMarketNews, "News & incidents (News & Incident Officer)", func() any { return f.newsView(focus) })
	p.Add(ScopeRiskAllocation, "Risk allocation plan (Portfolio Risk Allocator)", func() any { return f.allocationView() })
	if !p.Add(ScopeBook, "Portfolio book", func() any { return f.bookView() }) {
		p.Add(ScopeHoldings, "Current holdings", func() any { return f.holdingsView() })
	}
	if !p.Add(ScopeBook, "Holdings as they stand (math engine): each position's remaining trade at its own stop, target and time left", func() any { return f.holdingsAsTheyStand() }) {
		p.Add(ScopeHoldings, "Holdings as they stand (math engine): each position's remaining trade at its own stop, target and time left", func() any { return f.holdingsAsTheyStand() })
	}
	p.Add(ScopeRiskLimits, "Risk limits and utilisation", func() any { return f.limitsView(f.book()) })
	p.Add(ScopePerformance, "Performance metrics", func() any { return f.Metrics() })
	p.Add(ScopeDecisionHistory, "Decision history: past proposals and outcomes", func() any { return f.decisionHistory(12) })
	p.Add(ScopeForecastHistory, "Forecast track record and calibration", func() any { return f.forecastHistory(8) })
}

func (f *Firm) identity(a *Agent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are **%s** (`%s`), %s, in the %s department.", a.Name, a.ID, a.Title, f.deptName(a.Dept))
	if a.Specialty != "" {
		fmt.Fprintf(&b, " Your specialty: %s.", a.Specialty)
	}
	if m := f.org.Get(a.ReportsTo); m != nil {
		fmt.Fprintf(&b, " You report to %s (`%s`).", m.Name, m.ID)
	} else {
		b.WriteString(" You sit at the top of the firm.")
	}
	if dr := f.org.DirectReports(a.ID); len(dr) > 0 {
		var names []string
		for _, id := range dr {
			names = append(names, f.org.Get(id).Name)
		}
		fmt.Fprintf(&b, " Your direct reports: %s.", strings.Join(names, ", "))
	}
	fmt.Fprintf(&b, " Current time: %s IST.", time.Now().In(ist).Format("Mon 02 Jan 2006 15:04"))
	return b.String()
}

func (f *Firm) deptName(id string) string {
	for _, d := range f.org.Departments {
		if d.ID == id {
			return d.Name
		}
	}
	return id
}

// bulletinView is the public channel: headline numbers and what each stage
// produced, without confidential detail.
func (f *Firm) bulletinView(cycle int64) any {
	l := f.book()
	eq := l.Equity()
	st := f.Status()
	items, _ := f.store.ListMemos(store.MemoFilter{To: "all", Limit: 30})
	var news []string
	for _, m := range items {
		if m.Kind != "bulletin" && m.Kind != "alert" {
			continue
		}
		if cycle > 0 && m.CycleID != cycle && m.CycleID != cycle-1 && m.CycleID != 0 {
			continue
		}
		news = append(news, fmt.Sprintf("[%s %s] %s: %s", m.TS.In(ist).Format("15:04"), f.agentName(m.From), m.Subject, truncate(m.Body, 220)))
		if len(news) >= 14 {
			break
		}
	}
	for i, j := 0, len(news)-1; i < j; i, j = i+1, j-1 {
		news[i], news[j] = news[j], news[i]
	}
	return map[string]any{
		"cycle":            cycle,
		"stage":            st.StageName,
		"equity_inr":       round2(eq),
		"marked_at":        markedAt(l),
		"total_return_pct": round2((eq - l.StartingCapital) / l.StartingCapital * 100),
		"open_positions":   l.openPositions(),
		"news":             news,
	}
}

func (f *Firm) agentName(id string) string {
	if a := f.org.Get(id); a != nil {
		return a.Name
	}
	return id
}

// directivesView lists the leadership directives still in force: each lapses
// DirectiveTTL cycles after the cycle that issued it unless it is re-issued.
func (f *Firm) directivesView(cycle int64) any {
	if cycle == 0 {
		cycle = f.Status().CycleID
	}
	ttl := int64(f.cfg.DirectiveTTL)
	ms, _ := f.store.ListMemos(store.MemoFilter{Kind: "directive", Limit: 12})
	var out []string
	for _, m := range ms {
		if m.To != "all" || (ttl > 0 && m.CycleID > 0 && m.CycleID+ttl < cycle) {
			continue
		}
		line := fmt.Sprintf("%s (%s): %s", f.agentName(m.From), m.TS.In(ist).Format("02 Jan 15:04"), m.Body)
		if ttl > 0 && m.CycleID > 0 {
			line += fmt.Sprintf(" [in force through cycle %d]", m.CycleID+ttl)
		}
		out = append(out, line)
		if len(out) >= 6 {
			break
		}
	}
	if len(out) == 0 {
		return "No standing directives in force."
	}
	return out
}

func (f *Firm) inboxView(agent string) any {
	// Officers report every cycle, so only the latest memo per sender and
	// subject is shown: their reports never push other mail out.
	ms, _ := f.store.ListMemos(store.MemoFilter{To: agent, Limit: 60})
	var out []map[string]string
	seen := map[string]bool{}
	for _, m := range ms {
		if time.Since(m.TS) > 72*time.Hour || seen[m.From+"|"+m.Subject] || len(out) >= 8 {
			continue
		}
		seen[m.From+"|"+m.Subject] = true
		out = append(out, map[string]string{"from": f.agentName(m.From), "kind": m.Kind, "when": m.TS.In(ist).Format("02 Jan 15:04"), "subject": m.Subject, "body": truncate(m.Body, 500)})
	}
	if len(out) == 0 {
		return "Inbox empty."
	}
	return out
}

// teamDigest is every agent below a manager, up the whole reporting line:
// each one's latest work, direct reports first and in full, then each level
// further down more briefly.
func (f *Firm) teamDigest(agent string) any {
	depth := map[string]int{}
	var walk func(id string, d int)
	walk = func(id string, d int) {
		for _, c := range f.org.DirectReports(id) {
			depth[c] = d
			walk(c, d+1)
		}
	}
	walk(agent, 1)
	f.mu.RLock()
	var notes []workNote
	for id := range depth {
		if n, ok := f.lastWork[id]; ok {
			if depth[id] > 1 {
				n.Summary = truncate(n.Summary, 240)
			}
			notes = append(notes, n)
		}
	}
	f.mu.RUnlock()
	sort.Slice(notes, func(i, j int) bool {
		if di, dj := depth[notes[i].Agent], depth[notes[j].Agent]; di != dj {
			return di < dj
		}
		return notes[i].TS.After(notes[j].TS)
	})
	var out []map[string]string
	for _, n := range notes {
		out = append(out, map[string]string{"agent": f.agentName(n.Agent), "level": fmt.Sprintf("%d below you", depth[n.Agent]), "when": n.TS.In(ist).Format("02 Jan 15:04"), "task": n.Task, "summary": n.Summary, "evidence_file": n.Evidence})
	}
	if len(out) == 0 {
		return "No work recorded by your team yet."
	}
	return out
}

// trackRecord is the firm's realised P&L memory, highlighting focus coins.
func (f *Firm) trackRecord(focus []string) any {
	trades, _ := f.store.ListTrades(1000)
	if len(trades) == 0 {
		return "No closed trades yet: the firm has no realised P&L history. Rely on the math desk's historical and simulated statistics."
	}
	var wins, losses int
	var pnl, winPct, lossPct float64
	byCoin := map[string]*coinRecord{}
	l := f.book()
	for _, t := range trades {
		pnl += t.PnLINR
		if t.PnLINR > 0 {
			wins++
			winPct += t.PnLPct
		} else {
			losses++
			lossPct += t.PnLPct
		}
		cr := byCoin[t.Coin]
		if cr == nil {
			cr = &coinRecord{}
			byCoin[t.Coin] = cr
		}
		cr.Trades++
		cr.PnL += t.PnLINR
		if t.PnLINR > 0 {
			cr.Wins++
		}
		if cr.Last == "" {
			cr.Last = fmt.Sprintf("%+.2f%% via %s on %s", t.PnLPct, t.ExitReason, t.ClosedAt.In(ist).Format("02 Jan"))
			if pos := l.Positions[t.Coin]; pos != nil && pos.ProposalID == t.ProposalID {
				cr.Last += " (a partial exit: the rest of that position is still held)"
			}
		}
	}
	out := map[string]any{
		"closed_trades":    len(trades),
		"wins":             wins,
		"losses":           losses,
		"win_rate_pct":     round2(float64(wins) / float64(len(trades)) * 100),
		"realized_pnl_inr": round2(pnl),
	}
	if wins > 0 {
		out["avg_win_pct"] = round2(winPct / float64(wins))
	}
	if losses > 0 {
		out["avg_loss_pct"] = round2(lossPct / float64(losses))
	}
	var recent []string
	for i, t := range trades {
		if i >= 10 {
			break
		}
		recent = append(recent, fmt.Sprintf("%s %s: %+.0f INR (%+.2f%%), exit %s, held %s", t.ClosedAt.In(ist).Format("02 Jan 15:04"), t.Coin, t.PnLINR, t.PnLPct, t.ExitReason, t.ClosedAt.Sub(t.OpenedAt).Round(time.Minute)))
	}
	out["recent_trades"] = recent
	coins := map[string]any{}
	for _, c := range focus {
		if cr := byCoin[c]; cr != nil {
			coins[c] = map[string]any{"trades": cr.Trades, "wins": cr.Wins, "pnl_inr": round2(cr.PnL), "last": cr.Last}
		} else {
			coins[c] = "never traded"
		}
	}
	if len(coins) > 0 {
		out["history_for_coins_under_review"] = coins
	}
	return out
}

type coinRecord struct {
	Trades, Wins int
	PnL          float64
	Last         string
}

func (f *Firm) lessonsView(n int) any {
	ms, _ := f.store.ListMemos(store.MemoFilter{Kind: "lesson", Limit: n})
	if len(ms) == 0 {
		return "No lessons recorded yet."
	}
	var out []string
	for _, m := range ms {
		tag := m.Coin
		if tag == "" {
			tag = f.agentName(m.From)
		}
		out = append(out, fmt.Sprintf("%s [%s]: %s", m.TS.In(ist).Format("02 Jan"), tag, m.Body))
	}
	return out
}

func (f *Firm) bookView() any {
	l := f.book()
	eq := l.Equity()
	lots := f.lotTraces()
	var pos []map[string]any
	for _, p := range l.sortedPositions() {
		pos = append(pos, map[string]any{"lots": lots[p.Coin],
			"coin": p.Coin, "qty": p.Qty, "avg_entry_usdt": p.AvgEntryUSDT, "last_usdt": p.LastUSDT,
			"value_inr": round2(p.ValueINR), "cost_basis_inr": round2(p.CostBasisINR), "unrealized_inr": round2(p.UnrealizedINR),
			"unrealized_pct": round2(p.UnrealizedPct), "stop_usdt": p.StopUSDT, "target_usdt": p.TargetUSDT,
			"weight_pct": round2(p.ValueINR / eq * 100), "held_for": time.Since(p.OpenedAt).Round(time.Minute).String(),
		})
	}
	return map[string]any{
		"equity_inr": round2(eq), "marked_at": markedAt(l), "cash_inr": round2(l.Cash), "invested_inr": round2(l.invested()),
		"cash_pct":         round2(l.Cash / eq * 100),
		"starting_capital": l.StartingCapital, "realized_pnl_inr": round2(l.RealizedINR), "unrealized_pnl_inr": round2(l.unrealized()),
		"fees_paid_inr": round2(l.FeesINR), "drawdown_pct": round2(l.drawdownPct()), "today_pnl_pct": round2(l.dailyPnLPct()),
		"usdt_inr": l.USDTINR, "positions": pos,
		"trend_desk": f.deskSummary(l),
	}
}

// markedAt is when the book's prices were last marked to market.
func markedAt(l *Ledger) string {
	if l.MarkedAt.IsZero() {
		return "not yet marked"
	}
	return l.MarkedAt.In(ist).Format("02 Jan 15:04:05") + " IST"
}

func (f *Firm) holdingsView() any {
	l := f.book()
	if len(l.Positions) == 0 {
		return "The firm holds no coins."
	}
	var out []map[string]any
	for _, p := range l.sortedPositions() {
		out = append(out, map[string]any{"coin": p.Coin, "unrealized_pct": round2(p.UnrealizedPct), "held_for": time.Since(p.OpenedAt).Round(time.Minute).String()})
	}
	return out
}

func (f *Firm) heldCoins() []string {
	l := f.book()
	var out []string
	for c := range l.Positions {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// markCoins lists the coins held in either book (the Trend Desk's too).
func (f *Firm) markCoins() []string {
	l := f.book()
	out := f.heldCoins()
	for c := range l.Desk {
		if l.Positions[c] == nil {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// decisionHistory shows past proposals, the chain's rulings and outcomes.
func (f *Firm) decisionHistory(n int) any {
	props, _ := f.store.ListProposals(0, "", n)
	if len(props) == 0 {
		return "No past proposals."
	}
	trades, _ := f.store.ListTrades(2000)
	outcome := map[int64]float64{}
	closed := map[int64]bool{}
	for _, t := range trades {
		outcome[t.ProposalID] += t.PnLINR
		closed[t.ProposalID] = true
	}
	l := f.book()
	var out []string
	for _, p := range props {
		var chain []string
		for _, ap := range p.Approvals {
			chain = append(chain, ap.Role+":"+ap.Decision)
		}
		line := fmt.Sprintf("#%d %s %s %s, status %s", p.ID, p.CreatedAt.In(ist).Format("02 Jan 15:04"), p.Action, p.Coin, p.Status)
		if p.Action == "BUY" {
			size := p.FinalINR
			if size == 0 {
				size = p.CurrentINR
			}
			line += fmt.Sprintf(", ₹%.0f, R:R %.2f, PM win prob %.0f%%", size, p.RewardRisk, p.WinProb*100)
		} else if p.SellFraction > 0 {
			line += fmt.Sprintf(" %.0f%% of the holding", p.SellFraction*100)
		}
		if len(chain) > 0 {
			line += " [" + strings.Join(chain, " → ") + "]"
		}
		if p.StatusReason != "" {
			line += " — " + truncate(p.StatusReason, 120)
		}
		if closed[p.ID] {
			line += fmt.Sprintf(" ⇒ realised %+.0f INR", outcome[p.ID])
		} else if pos := l.Positions[p.Coin]; pos != nil && pos.ProposalID == p.ID {
			line += fmt.Sprintf(" ⇒ open, unrealised %+.2f%%", pos.UnrealizedPct)
		}
		out = append(out, line)
	}
	return out
}

// memosFor is used by the API to show an agent's communications.
func (f *Firm) memosFor(agent string, n int) []model.Memo {
	ms, _ := f.store.ListMemos(store.MemoFilter{Agent: agent, Limit: n})
	return ms
}
