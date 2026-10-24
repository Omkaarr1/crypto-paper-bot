# One council: rules trade, the council checks for hard news

Status: implemented on 2026-10-25. This document is the plan and the design record.

## 1. Decision

The firm used to run two decision-making bodies:

- the **committee**: AI agents that research, forecast and approve long-only spot trades;
- the **Trend Desk**: fixed, backtested rules that trade long and short (paper perpetuals), pre-approved and outside the committee.

The owner asked to merge them into one council and to let the AI agents decide what to do with each coin, using the desk's calculators. Before building that, a proof of concept measured whether AI decisions on top of the rules beat the rules alone. They did not (section 2). The design adopted is therefore **option 2**:

- **The rules decide the rules book's trades**: which coin, which side, when, how much, where the stop sits and when to exit.
- **The council checks every rules trade for hard news.** The Event Risk Officer (reporting to the CRO) may block a new rules trade, or close an open rules position early, **only** for a hard, checkable event that it cites from the evidence: a delisting, an exploit or hack, regulatory action, a trading halt or a large token unlock.
- **Every block is scored.** Each blocked entry and each early exit is followed with the exact rules until the rules would have closed it, and the result is booked as money saved or money lost (the veto scorecard). If the vetoes cost money, switch them off (`NEWS_VETO=false`).
- **One chain of command.** The rules engine reports to the CIO, the event check to the CRO, and the committee's discretionary long-only book carries on unchanged under its filters. Reports, the dashboard and every agent's charter describe one council.

## 2. Proof of concept (2026-10-25)

Question: does an AI portfolio manager, given the Trend Desk's calculators, make better decisions than the rules?

Method (`cmd/backtest -poc`, `cmd/backtest/poc_override.go`):

1. Replay the live desk rules on 41 coins, hourly, 1 Jul 2025 to 24 Oct 2026 (test from 30 Aug 2025), with 0.1% fees and 5 bps slippage per side. The rules took 277 trades.
2. For every trade, show the firm's production model (Claude Haiku 5.5, effort high) exactly what the desk's calculators showed at entry: BTC regime and distances from its 10-day and 30-day averages, the coin's trend readings (distance from its averages, 24h/7d/14d returns, trend strength, volatility, average daily range, volume against its 30-day average, how long the trend has held), 30 daily and 48 hourly closes, the rule's stop, size and risk, and the rule's long-run track record.
3. Hide the coin names and the dates and rescale prices to 100 = now, so the model cannot recall what happened next.
4. Ask: TAKE (full size), HALF or SKIP.
5. Score each choice on what the trade actually returned, against the rules (take everything) and against 20,000 random choices at the same take/half/skip rates. Replay the whole portfolio with the agent's choices (`-poc-replay`) so freed slots, compounding and drawdown are counted.

Results:

| Setup | Return | Max drawdown | Sharpe |
|---|---|---|---|
| Rules alone (live desk) | **+47.3%** | 17.2% | **1.26** |
| Rules + AI take/half/skip | +27.4% | 11.0% | 1.17 |
| Rules, every trade at half size (no AI) | +24.4% | 9.8% | 1.24 |

- The agent took 71 trades in full, halved 200 and skipped 6.
- Trades it took in full averaged +0.08R; trades it halved averaged +0.19R (R = the loss at the initial stop, 1% of equity).
- Random choices at the same rates did as well or better in 46.9% of draws: no selection skill.
- It halved the best trade of the period (ZEC long, Sep–Nov 2025, +31.7R, 73% of all the rules' profit), calling the move "already extended". That is what the start of a big trend looks like.
- Its smaller drawdown came from smaller sizes, not skill. Halving every trade gives the same result without AI.

What the test could not measure: news. The agent saw prices only. Hard events (delistings, hacks, regulatory action) are information the rules cannot see, so that is the only job the AI keeps in the rules book, and it is scored.

A second arm with Claude Sonnet 5.5 was started and stopped at the owner's request.

Reproduce:

```sh
go run ./cmd/backtest -cache <candle cache> -offline -since 2025-07-01 -poc 277 -poc-out poc.jsonl   # needs the claude CLI
go run ./cmd/backtest -cache <candle cache> -offline -since 2025-07-01 -poc-replay poc.jsonl
```

## 3. Design

### 3.1 Roles

| Role | Agent | Kind | Reports to | Decides |
|---|---|---|---|---|
| Trend Rules engine | `trend_trader` | deterministic | CIO | the rules book's entries, sizes, stops and exits (alt trend sleeve and BTC regime sleeve) |
| Event Risk Officer | `event_risk_officer` | AI | CRO | may block a rules entry or close a rules position early, for a cited hard event only |
| Portfolio Manager and the committee | `pm`, approvers | AI | CIO | the long-only spot book, through the approval chain, unchanged |

### 3.2 The event check, each cycle

Runs inside the rules-book stage, after open positions' trailing stops are updated and broken trends are exited, before any new rules trade:

1. **Items.** New rules entries the rules want this cycle (the top candidates for the free slots plus three spares, so a blocked entry's slot can go to the next one), the BTC regime sleeve's new position if the regime changed, and every open rules position.
2. **Evidence.** Each item's coin gets numbered evidence items (E1, E2, …) from:
   - crypto-press headlines from the last 24 hours that name the coin (its ticker as a word, or its project name);
   - Binance announcements from the last 30 days that name it;
   - Binance spot delistings and pair-removal notices that list it;
   - Binance's live trading status of its USDT pair (exchangeInfo), when it is not TRADING;
   - the News Officer's coin events for it (latest report, at most 6 hours old).
3. **Automatic blocks (no AI).** A coin Binance is delisting, or whose pair is not trading, cannot be entered.
4. **AI check.** If any item has evidence, the Event Risk Officer answers for each item: `allow` or `veto` for an entry, `hold` or `exit` for a position, with a category and the IDs of the evidence it relies on.
5. **Validation in code.** A veto or exit stands only if its category is allowed for the item's side and it cites at least one evidence ID that belongs to that coin. Anything else is voided (logged, the rules trade goes ahead):

| Side | Categories that may block or close it |
|---|---|
| long | delisting, exploit_or_hack, regulatory_action, trading_halt, token_unlock |
| short | delisting, trading_halt |

   A hack or a regulatory blow helps a short, so it is never a reason to block or close one. Price action, sentiment, valuation and opinion are never reasons.
6. **Actions.** Vetoed entries are recorded as rejected proposals ("Event check veto (Event Risk Officer): …"); early exits are executed at market with source `news_exit`.
7. **No evidence → no AI call.** Most cycles cost nothing extra.

### 3.3 The veto scorecard (shadow trades)

Every veto and every early exit opens a **shadow trade** that follows the exact rules with no money:

- a vetoed alt entry: from the live price at the veto, with the rule's initial stop and size, trailing the stop on every closed hourly bar exactly as the live desk does, until the stop is hit (at the stop, or the open if the bar gaps through it) or the trend breaks (close back across the 30-day average);
- a vetoed BTC regime entry: until the daily regime no longer wants that side;
- an early exit: the position continued from the exit price with its stop and best close, under the same rules.

Each shadow's result after round-trip costs (0.1% fee and 5 bps slippage per side; an early exit's continuation costs nothing extra, as the exit fee is paid either way) is booked when it closes. **Saved = − (what the shadow made).** The scorecard (vetoes, exits, open, closed, saved so far, open marks) is shown on the dashboard's rules-book card, in the risk limits every senior agent reads, and to the board and CEO.

Switch-off rule: after 10 closed shadows, if the net saving is negative, set `NEWS_VETO=false` (the board is told the numbers each report).

### 3.4 Guardrails

- The AI cannot pick, size or time rules trades, open shorts the rules did not signal, or loosen a stop.
- Vetoes need a cited, validated, side-appropriate hard event.
- The firm's hard limits still apply to every rules trade: kill switches, exposure, VaR, stress, cash and position caps.
- `NEWS_VETO=false` restores the rules book exactly as it traded before this change.

### 3.5 Configuration

| Setting | Default | Meaning |
|---|---|---|
| `NEWS_VETO` | `true` | Run the event check on the rules book |

## 4. Implementation

- `internal/firm/council.go`: evidence gathering (coin names for the universe), automatic blocks, the Event Risk Officer's check and its validation, shadow trades and the scorecard.
- `internal/firm/trenddesk.go`, `btcregime.go`: the rules-book stage runs the check before new trades; the BTC regime decision is split from its execution so its entry is checked too; vetoes and early exits open shadows; shadows are updated every cycle.
- `internal/firm/officers.go`: the News Officer's raw feeds (headlines, announcements, pair status) are kept for the check as soon as they are fetched.
- `internal/firm/org.go`, `prompts.go`, `reports.go`, `risk.go`: the Event Risk Officer; the rules engine reports to the CIO; one-council charter, labels and limits.
- `web/static/js/pages/portfolio.js`: the rules-book card shows the last event check and the scorecard.
- `internal/config`: `NEWS_VETO`.
- `cmd/backtest/poc_override.go`: the proof-of-concept tool, kept for re-testing new models or prompts.

## 5. Tests

- Evidence matching by ticker and project name; IDs per coin.
- Validation: categories by side, evidence must belong to the coin, unknown coins and decisions ignored.
- Automatic blocks for a delisting and a halted pair.
- A full check with a stubbed model: a cited veto blocks the entry and the next candidate takes the slot; an uncited veto is voided.
- Shadow trades: long and short trailing, stop and trend exits, gap fills, costs, BTC regime shadows, the scorecard's sign.

## 6. Rollout and live test

1. Unit tests on SQLite and the Neon `test` branch.
2. A local cycle in simulated-AI mode, then one with the real model on a fresh paper book (local SQLite, never the production database), so new rules entries are checked against live news.
3. Build, deploy with Dokploy, watch production cycles.
4. Commit, push.

## 7. Risks

- **Over-blocking.** A model that sees a scary headline may cite it for a weak event. Mitigated by the category list, side rules, evidence validation and the scorecard.
- **Missed events.** Evidence comes from a fixed set of feeds; an event they do not carry is invisible. The rules' stops still limit the loss.
- **Shadow accuracy.** Shadows use hourly bars and ignore funding; the live desk checks stops every 15 seconds. Differences are small against the sizes involved.
