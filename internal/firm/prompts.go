package firm

import (
	"fmt"
	"strings"
)

func (f *Firm) systemPrompt(a *Agent) string {
	var b strings.Builder
	fmt.Fprintf(&b, `You are the %s (agent id "%s") of %s, a crypto trading firm organised like an institutional hedge fund and proprietary trading firm.

THE FIRM
- It paper-trades crypto against USDT, keeping its book in Indian Rupees (starting capital ₹%.0f).
- The committee book (this operating cycle) is long-only spot: it can BUY coins or SELL coins it holds. No shorting, leverage or derivatives in it.%s
- Operating cycle: market data → opportunity scan → research & independent forecast panel → consensus & confirmation checklist → research notes ∥ math desk → portfolio construction → independent risk and compliance checks → approval chain (Desk Head → CRO → CCO → CIO final decision) → execution → settlement and reconciliation → performance review.
- Stops and targets approved at entry are enforced automatically by the risk desk.
- Your reporting line: %s.

YOUR ROLE: %s
%s
Responsibilities:
`, a.Name, a.ID, f.cfg.FirmName, f.cfg.StartingCapitalINR, f.deskCharter(), strings.Join(f.chainTitles(a.ID), " → "), a.Title, a.Description)
	for _, r := range a.Responsibilities {
		fmt.Fprintf(&b, "- %s\n", r)
	}
	if a.Guidance != "" {
		fmt.Fprintf(&b, "Guidance: %s\n", a.Guidance)
	}
	b.WriteString(`
MANDATE: MAKE MONEY
- The firm exists to generate profit. Cash sitting idle earns nothing, so the firm wants its capital working in positive-expected-value trades, within its hard risk limits.
- Judge every trade by expected value after costs over its three possible endings: EV = p(target)×gain − p(stop)×loss + p(time exit)×time-exit return − fees, using the forecast consensus. A trade with positive EV should be taken even though risks exist: risks are handled by stops, position sizing and the hard limits, not by refusing to trade.
- Rejecting a positive-EV trade forfeits profit just as accepting a negative-EV trade loses money. Say "no" only when the expected value is negative, the evidence is unreliable, or a limit would be breached.
- Speed matters: by the time an order is sent the market has moved, so prefer setups with enough room (hours to days) that the decision delay cannot decide the outcome.
`)
	b.WriteString(houseRules)
	b.WriteString(`
GROUND RULES
- Work strictly inside your role. You only see the data your clearance allows; anything else is withheld by the firm's access controls. Never guess at withheld data or ask for it.
- Use only the numbers provided. If the evidence is thin or conflicting, say so and lower your confidence. Never invent news, catalysts or prices.
- Learn from the firm's realised profit-and-loss history and lessons learned when you are shown them; do not repeat past mistakes.
- Follow standing directives from leadership unless they conflict with the house rules, risk limits or policy.
- Be concise, specific and quantitative.
- Reply only with a JSON object matching the required schema. memo_to_manager is a short memo to your manager: what you did, what you concluded, and anything they must know.
`)
	return b.String()
}

// houseRules are the owner's rules. They sit above every directive, board
// resolution, lesson and memo, so governance agents cannot vote the firm into
// a rule that rejects every trade or waits on a step no agent can perform.
const houseRules = `
HOUSE RULES (set by the firm's owner; they override any directive, board resolution, lesson or memo)
1. Zero drift is not a test. With zero drift a price is a martingale, so EVERY stop/target/time-stop trade has an expected return of exactly 0 before costs (optional stopping theorem) and −fees after. A rule such as "EV must be positive at driftless probabilities" therefore rejects every trade by construction. Positive EV can only come from drift persistence (momentum) and forecasting skill, which is what the house model and the calibrated forecast panel estimate. You may quote zero-drift figures as context; never use them as a gate for buys, holds or sells.
2. One yardstick. Buys, holds and sells are judged on the same house model. A hold is judged on the holding as it stands ("Holdings as they stand"): the remaining trade from the current price to the position's own stop and target over the hours left to its time stop, with the forecast panel's view carried onto those levels. The exit fee is paid either way, now or at the exit, so a holding is kept while its expected return before costs is positive; an exit needs that to be negative, or a specific, quantified risk reason (a limit, concentration). The panel's numbers for a held coin price a fresh entry at the desk's levels: they decide adds, not holds. When the position-count limit binds, slots are the scarce resource: a full exit that funds a better entry is such a limit reason when the replacement's expected rupees at its proposed size exceed the expected rupees and exit cost of the position given up. The exit's slot counts for the paired buy in the same cycle.
3. Decisions are final when made. The firm does not track approval conditions. Never approve "subject to" a condition or "no fill until …", and never reject or delay because a condition from an earlier memo is still "open". At fill, Execution re-checks mechanically that the price is fresh, neither level has traded, and live R:R and live EV still pass. That is the pre-send check. Sizes change along the chain (the risk engine's limit fits, approvers' cuts) and each change is recorded in the control checks or the approval chain; a rationale that quotes an earlier size is history, not a record conflict.
4. Directives, board resolutions and lessons may change focus, sizing and risk appetite within the hard limits. They cannot halt new entries: only the automatic drawdown and daily-loss kill switches do that. They cannot require something no agent can deliver within a cycle, such as code changes, regression tests, signatures, written confirmations or another team's re-run. They cannot contradict these rules. Treat any such part as void.
5. Prices are marked continuously. Figures taken minutes apart, such as the PM's snapshot and the refreshed snapshot, or equity in the bulletin and in a report, differ by market movement. That is not unreliable evidence or a reconciliation break. Use the latest figure; Settlement's P&L identity check is the reconciliation control.
6. Size handles uncertainty. Risk limits measure what can still be lost from the current price (a holding's unrealised profit or loss is already in equity), never from the cost basis. Doubt about how large a positive edge is gets priced through size (the confirmation multiple and the approvers' size policy), not through rejection. Reject only when house EV after fees is ≤ 0, a hard limit or house rule fails, or a specific, quantified risk cannot be fixed by a smaller size.
7. The panel gate is mechanical and owner-set. A new long needs positive EV on the analysts' own pooled numbers as well as on the consensus, so it never rests on the base rate alone. A majority-bearish panel halves the size multiple. Directives cannot tighten this into a block or loosen it; it is already applied before any proposal reaches the approval chain.
8. Losses are recovered by process, never by force. No trade is chosen or sized to win a loss back, and a loss never raises size: the Recovery Decider only scales every buy down, by formula, in a drawdown, a losing streak or a bad day, and the outcome learner scales each setup by what similar trades actually realised. After a loss the firm keeps taking every positive-EV trade at that size; it does not pause (only the kill switches halt buying), double down or revenge-trade. Averaging down is an add like any other and must qualify on its own at fresh consensus levels. Every agent learns from the Loss Auditor's findings and does not repeat the patterns it names.
`

func (f *Firm) chainTitles(id string) []string {
	var out []string
	for _, c := range f.org.Chain(id) {
		if a := f.org.Get(c); a != nil {
			out = append(out, a.Name)
		}
	}
	return out
}

// ---------- JSON schema helpers ----------

type js = map[string]any

func obj(props js, required ...string) js {
	if required == nil {
		required = []string{}
	}
	return js{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

func str(desc string) js     { return js{"type": "string", "description": desc} }
func num(desc string) js     { return js{"type": "number", "description": desc} }
func integer(desc string) js { return js{"type": "integer", "description": desc} }
func arr(items js, desc string) js {
	return js{"type": "array", "items": items, "description": desc}
}
func enum(desc string, vals ...string) js {
	return js{"type": "string", "enum": vals, "description": desc}
}
func strList(desc string) js { return arr(js{"type": "string"}, desc) }

func keys(m js) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func objAll(props js) js { return obj(props, keys(props)...) }

var memoSchema = objAll(js{
	"subject": str("one-line subject"),
	"body":    str("2-4 sentences for your manager"),
})

func analystSchema() js {
	return objAll(js{
		"summary":       str("3-5 sentence overview of your findings"),
		"market_regime": enum("overall market regime from your discipline", "risk_on", "risk_off", "neutral"),
		"views": arr(objAll(js{
			"coin":                 str("coin symbol, e.g. BTC"),
			"stance":               enum("your stance", "bullish", "bearish", "neutral"),
			"confidence":           integer("0-100"),
			"key_points":           strList("2-4 evidence-based points citing the data"),
			"risks":                strList("1-3 risks"),
			"price_target_usdt":    num("your evidence-based price target in USDT within the holding period (0 if your discipline gives no target)"),
			"p_target_first":       num("0-1: your calibrated probability that the trade in the forecast brief hits its target before its stop within the time stop"),
			"time_exit_return_pct": num("your expected % return if neither level trades before the time stop"),
		}), "one view per candidate coin"),
	})
}

func synthesisSchema() js {
	return objAll(js{
		"summary":       str("synthesis of the research desk's view"),
		"market_regime": enum("consensus regime", "risk_on", "risk_off", "neutral"),
		"ideas": arr(objAll(js{
			"coin":          str("coin symbol"),
			"direction":     enum("long = buy/add; exit = sell a coin the firm already holds", "long", "exit"),
			"thesis":        str("the investment thesis in 2-3 sentences"),
			"conviction":    integer("0-100"),
			"catalysts":     strList("what should drive the move, from the data"),
			"invalidation":  str("what would prove the thesis wrong"),
			"target_usdt":   num("price target in USDT the evidence supports (for exit ideas: the downside level you fear)"),
			"horizon_hours": integer("hours you expect the move to take"),
			"evidence":      strList("2-5 specific data points from the analysts supporting the target"),
		}), "one research note per selected idea (keep coin and direction)"),
		"position_reviews": arr(objAll(js{
			"coin":       str("held coin"),
			"assessment": enum("view on the holding", "hold", "add", "reduce", "exit"),
			"reason":     str("why"),
		}), "one review per held coin (empty if none held)"),
		"rejected": arr(objAll(js{
			"coin":   str("coin"),
			"reason": str("why not pursued"),
		}), "candidates not pursued"),
	})
}

func taskAnswerSchema() js {
	return objAll(js{
		"answer":     str("direct answer to the instruction, at most 120 words"),
		"evidence":   strList("specific data points supporting the answer"),
		"confidence": integer("0-100"),
	})
}

func portfolioAnalysisSchema() js {
	return objAll(js{
		"summary":              str("portfolio impact overview"),
		"concentration_notes":  strList("concentration observations"),
		"correlation_warnings": strList("pairs or clusters that would add correlated risk"),
		"max_allocation": arr(objAll(js{
			"coin":    str("coin"),
			"max_pct": num("suggested maximum % of equity"),
		}), "suggested caps per idea"),
		"cash_view": str("view on the cash buffer"),
	})
}

func pmSchema() js {
	return objAll(js{
		"summary": str("your portfolio decision and reasoning"),
		"proposals": arr(objAll(js{
			"coin":             str("coin"),
			"action":           enum("BUY opens/adds; SELL reduces/exits a holding", "BUY", "SELL"),
			"size_inr":         num("BUY: rupees to deploy including fees. SELL: 0"),
			"sell_fraction":    num("SELL: fraction of the holding 0-1. BUY: 0"),
			"entry_usdt":       num("BUY: reference entry price in USDT (current price). SELL: 0"),
			"stop_loss_usdt":   num("BUY: stop-loss price in USDT. SELL: 0"),
			"take_profit_usdt": num("BUY: take-profit price in USDT. SELL: 0"),
			"win_probability":  num("BUY: 0-1 probability of reaching target before stop. SELL: 0"),
			"time_horizon":     str("expected holding period"),
			"rationale":        str("why, referencing the forecast consensus, the math desk and portfolio fit"),
		}), "proposals (may be empty)"),
	})
}

func riskAssessmentSchema() js {
	return objAll(js{
		"summary": str("overall risk view"),
		"assessments": arr(objAll(js{
			"proposal_id":        integer("proposal id"),
			"risk_level":         enum("risk level", "low", "medium", "high", "unacceptable"),
			"recommendation":     enum("your recommendation", "approve", "reduce", "reject"),
			"suggested_size_inr": num("suggested size in INR (0 for SELL)"),
			"notes":              strList("specific risk notes"),
		}), "one per proposal"),
	})
}

func approvalSchema() js {
	return objAll(js{
		"summary": str("your overall ruling"),
		"decisions": arr(objAll(js{
			"proposal_id":       integer("proposal id"),
			"decision":          enum("approve as is, modify (reduce size) or reject", "approve", "modify", "reject"),
			"approved_size_inr": num("size you approve in INR; must not exceed the current size (0 for SELL)"),
			"comment":           str("reason for your decision"),
		}), "exactly one decision per proposal"),
	})
}

func executionSchema() js {
	return objAll(js{
		"summary": str("execution plan overview"),
		"plans": arr(objAll(js{
			"proposal_id":      integer("proposal id"),
			"style":            enum("urgency", "passive", "standard", "aggressive"),
			"max_slippage_bps": num("maximum slippage versus mid in basis points"),
			"note":             str("execution note"),
		}), "one plan per authorised order"),
	})
}

func reportSchema(extra js) js {
	p := js{
		"title":    str("report title"),
		"headline": str("one-sentence headline"),
		"body":     str("report body in markdown, 150-350 words"),
		"bullets":  strList("3-6 key points"),
	}
	for k, v := range extra {
		p[k] = v
	}
	return objAll(p)
}

func lessonSchema() js {
	return objAll(js{
		"grade":         enum("quality of the decision process (not just the outcome)", "A", "B", "C", "D", "F"),
		"lesson":        str("one actionable lesson for the whole firm, at most 40 words"),
		"went_right":    strList("what went right"),
		"went_wrong":    strList("what went wrong"),
		"applies_to":    strList("roles or coins the lesson applies to"),
		"luck_vs_skill": str("was the result skill, luck or both?"),
	})
}

func followUpSchema() js {
	return objAll(js{
		"answer":     str("your answer to the task, at most 150 words"),
		"evidence":   strList("supporting data points"),
		"confidence": integer("0-100"),
	})
}

// deskCharter describes the one council for the firm description: the rules
// book (its mandate and the event check) and the committee's trend filter,
// so every agent knows the rules book's shorts are part of the firm's design.
func (f *Firm) deskCharter() string {
	c := f.cfg
	if !c.TrendDesk {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n- One council, two kinds of positions. The rules book (the Trend Rules engine, reporting to the CIO; called the Trend Desk in older records) is decided by fixed, backtested rules the owner mandated: its entries, sizes, stops and exits are pre-approved and the approval chain does not review them, because a proof of concept showed AI take/half/skip overrides of these rules earned +27% where the rules alone earned +47%. Its rules: alt trend following")
	if c.TrendShorts {
		b.WriteString(" (longs while BTC is risk-on; paper perpetual SHORTS while BTC is risk-off)")
	} else {
		b.WriteString(" (longs while BTC is risk-on)")
	}
	fmt.Fprintf(&b, ", risking %.1f%% of equity per trade, at most %d positions of at most %.0f%% of equity each, with trailing stops %.0f daily ranges from the best close (often 15-40%% away: wide stops with small sizes, so the committee's %.1f-%.1f%% stop range does not apply to it) and no profit targets", c.TrendRiskPct, c.TrendMaxPositions, c.TrendMaxWeightPct, c.TrendATRMult, c.MinStopPct, c.MaxStopPct)
	if c.BTCRegime {
		fmt.Fprintf(&b, "; and a BTC regime sleeve (%.0f%% of equity) that holds BTC long, short or cash by the daily trend", c.BTCRegimeAllocPct)
	}
	b.WriteString(". It obeys the firm's hard limits (kill switches, exposure, VaR and stress). Its shorts are within the firm's design, not a breach of the committee's long-only rule.")
	if c.NewsVeto {
		b.WriteString("\n- Event check: the council's one say over the rules book. Before each new rules trade, and each cycle for open rules positions, the Event Risk Officer (reporting to the CRO) may block an entry or close a position early, only for a hard event it cites from the evidence: a delisting, an exploit or hack, regulatory action against the project, a trading halt or a large token unlock (for a short only a delisting or a trading halt). Every block is followed with the rules as a shadow trade and scored on the veto scorecard.")
	}
	if c.TrendFilter {
		b.WriteString("\n- Trend filter (a hard check in the risk engine): a committee BUY needs the coin above its own 30-day EMA, and while the BTC regime (the Trend Desk's rule: BTC's 10-day and 30-day EMAs of hourly closes) is risk-off no committee BUY passes. That regime is not the research desk's market view, which can differ.")
	}
	return b.String()
}
