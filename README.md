# Aurora Paper Capital

A multi-agent crypto **paper-trading** firm written in Go. A council of AI agents (Claude, through the Claude Code CLI) and deterministic engines runs an hourly trading cycle on Binance market data, keeps its book in Indian Rupees and trades no real money.

- Live dashboard (sign-in required): the Dokploy service `crypto-paper-firm` at https://portfolio.quwid.com
- Storage: Neon Postgres (with Realtime for the live P&L chart), or SQLite in `./data` without `DATABASE_URL`

## How the firm decides

The firm is **one council** with two kinds of positions ([docs/one-council.md](docs/one-council.md)).

### The rules book (Trend Rules)

Fixed, backtested rules decide these trades: which coin, which side, when, how much, where the stop sits and when to exit.

- **Alt trend sleeve.** While BTC is risk-on (above its 30-day average, with its 10-day average above the 30-day), it buys coins in their own uptrend. While BTC is risk-off, it shorts coins in a downtrend (paper perpetuals). Stops trail 4 daily ranges from the best close, with no profit target. Each trade risks 1% of equity; at most 10 positions of at most 20% each.
- **BTC regime sleeve.** A daily ADX regime switch decides long, short or cash for BTC, sized by a 30% volatility target within 50% of equity (capped by the position limit).
- **Evidence:** +47% in a 14-month backtest on 41 coins (max drawdown 17%). It lost 5% in the last, choppy 30 days. A proof of concept showed AI take/half/skip decisions on top of these rules earned only +27%, about the same as halving every trade, so the AI does not second-guess them.

### The event check

This is the council's one say over the rules book. Before each new rules trade, and each cycle for every open rules position, the **Event Risk Officer** (reporting to the CRO) reads numbered evidence for the coin:
- crypto-press headlines;
- Binance announcements, delistings and pair-removal notices;
- live pair status;
- the News Officer's events.

It may block an entry, or close a position early, **only** for a cited hard event:

| Side | Events that may block or close it |
|---|---|
| long | delisting, exploit or hack, regulatory action against the project, trading halt, large token unlock |
| short | delisting, trading halt |

The code voids any block without an allowed category and a cited evidence item about that coin. Binance's own delistings and halted pairs block entries automatically. Every block is followed with the exact rules as a **shadow trade**, and the **veto scorecard** shows what the blocks saved or cost. If they cost money, set `NEWS_VETO=false`.

### The committee (long-only spot)

1. Research analysts forecast each candidate independently.
2. A forecast panel pools them, recalibrated on its own resolved record (`FORECAST_RECALIBRATE`).
3. The Portfolio Manager proposes trades.
4. The risk engine applies the hard limits; risk analysts review.
5. The approval chain rules: Desk Head, CRO and CCO in parallel, then the CIO decides.

Guards on committee buys:
- **Trend filter** (`TREND_FILTER`): a committee BUY needs the coin above its 30-day average, and none passes while the BTC regime is risk-off. Blocked coins are not even offered to the PM.
- **Recalibrated expected value:** the forecasts used to predict the target about twice as often as it was hit. They are now corrected on the resolved record, so the committee buys only when the corrected expected value after costs is positive.

### Everywhere

- **Kill switches:** the drawdown and daily-loss limits halt new entries.
- **Hard limits:** exposure, VaR, stress, position, cash and liquidity caps apply to every trade.
- **Learning and review:** an outcome learner, a loss auditor and post-trade reviews feed the next cycle. Reports go to the CEO and the board every few cycles, catching up when a reporting cycle was interrupted.

## The cycle

Each hour, in order. Stages marked ∥ run together.

1. Market data
2. Learning and recovery plan
3. Reporting officers (positioning ∥ news)
4. **Rules book and event check**
5. Quant screen
6. Research and forecast panel
7. Consensus and confirmation
8. Research notes ∥ math desk
9. Portfolio construction (and the systematic sleeve)
10. Risk and compliance
11. Approval chain
12. Execution
13. Settlement and P&L
14. Loss audit ∥ follow-up tasks
15. Reporting

Between cycles, the position monitor marks the book every 15 seconds, enforces stops, targets and time stops, and settles perpetual funding on shorts from Binance's own funding records.

## Run it

```sh
# Simulated AI (no Claude calls), SQLite in ./data
LLM_MODE=mock go run ./cmd/firm            # dashboard on http://127.0.0.1:8080

# Real agents: needs the claude CLI logged in
go run ./cmd/firm
```

Settings are environment variables; `firm.env` documents every one with its default. The main ones:

| Setting | Default | Meaning |
|---|---|---|
| `STARTING_CAPITAL_INR` | 100000 | paper capital |
| `CYCLE_INTERVAL` | 1h | time between cycles |
| `MODEL_DEFAULT`, `AGENT_EFFORT` | claude-haiku-5-5, high | the agents' model and effort |
| `MAX_OPEN_POSITIONS` | 6 (production: 20) | coins held at once across both books |
| `MAX_TRADES_PER_DAY` | 20 (production: 0 = unlimited) | daily trade cap |
| `MAX_DRAWDOWN_PCT`, `DAILY_LOSS_LIMIT_PCT` | 15, 5 | kill switches |
| `TREND_DESK`, `TREND_SHORTS`, `TREND_RISK_PCT`, `TREND_MAX_POSITIONS` | true, true, 1, 10 | the rules book |
| `BTC_REGIME`, `BTC_REGIME_ALLOC_PCT` | true, 50 | the BTC regime sleeve |
| `NEWS_VETO` | true | the event check on the rules book |
| `TREND_FILTER` | true | the committee's trend filter |
| `FORECAST_RECALIBRATE` | true | correct the forecast consensus for its measured bias |
| `DATABASE_URL` | (empty: SQLite) | Neon Postgres |
| `NEON_REALTIME_URL`, `NEON_REALTIME_SECRET` | | live P&L chart over Neon Realtime |
| `NEON_AUTH_BASE_URL`, `AUTH_ALLOWED_EMAILS`, `SESSION_SECRET`, `AUTH_ORIGIN` | | dashboard sign-in through Neon Auth (off without the base URL) |

Secrets live in the gitignored `.env` (mode 600) and in the Dokploy service's environment, never in the repository.

## Deploy (production)

Production runs as the Dokploy compose service `crypto-paper-firm` (project "Portfolio"). Its settings and secrets live in that service's Environment; `firm.env` is not read there.

```sh
docker compose build    # rebuild crypto-paper-firm:latest on the server
# then Deploy in Dokploy (or POST /api/compose.deploy with the compose id)
```

Never run `docker compose up` on the server while Dokploy runs the firm: two firms would trade one book. A restart interrupts the running cycle (it is marked aborted) and starts a new one within seconds; the book, history and evidence persist.

## Test

```sh
go test ./...                                   # SQLite
TEST_DATABASE_URL=... DATABASE_URL=... go test ./internal/store   # also Postgres
```

Postgres tests run in throwaway schemas on `TEST_DATABASE_URL`, a separate Neon branch or database (use a direct endpoint: the pooler drops the per-connection search_path). No test branch exists at present, so they skip; they also skip when it points at the production database (`DATABASE_URL`). `DESK_LIVE=1` enables the tests that trade the live Binance order book on a test ledger.

## Backtest and research

```sh
# Strategy comparison on cached hourly candles (41 coins)
go run ./cmd/backtest -cache ./cache -since 2025-07-01

# BTC strategy tournament, scored per bull/bear swing
go run ./cmd/backtest -cache ./cache -suite btc

# Proof of concept: the AI decides take/half/skip on the rules' trades (anonymised), then the whole portfolio is replayed with its choices
go run ./cmd/backtest -cache ./cache -offline -since 2025-07-01 -poc 277 -poc-out poc.jsonl
go run ./cmd/backtest -cache ./cache -offline -since 2025-07-01 -poc-replay poc.jsonl
```

## Layout

| Path | What |
|---|---|
| `cmd/firm` | the firm: scheduler, agents, dashboard server |
| `cmd/backtest` | backtests, the BTC tournament suite and the AI proof of concept |
| `cmd/migrate` | SQLite → Postgres migration |
| `internal/firm` | the cycle, agents' prompts and briefings, rules book (`trenddesk.go`, `btcregime.go`), event check and scorecard (`council.go`), forecasts (`panel.go`), risk, ledger, learning, reports |
| `internal/strategy` | the rules (trend, BTC regime) shared by the live firm and the backtests |
| `internal/market` | Binance spot and futures data, news feeds, announcements |
| `internal/store` | SQLite and Postgres store, read cache, paged lists |
| `internal/llm` | the Claude Code CLI runner and the simulated runner |
| `internal/auth`, `internal/realtime`, `internal/server` | sign-in, Neon Realtime, HTTP API |
| `web` | the dashboard (plain ES modules) |
| `docs` | design records |

## Docs

- [docs/one-council.md](docs/one-council.md): one council; the proof of concept and the event check's design.
- [docs/debug-fixes-2026-10-24.md](docs/debug-fixes-2026-10-24.md): the fixes from the multi-agent debug session.
- `professional_trading_firm_complete_hierarchy.md`: the reference hierarchy the org chart was modelled on.
