# Fixes from the debug session of 2026-10-24

A read-only, multi-agent debug session investigated two questions: why recent trades were rejected and why losses continued. The investigators read the agents' transcripts, evidence files and memos and re-ran every query behind their numbers.

**Not bugs** (unchanged):
- The rejections came from the trend filter working as designed, with BTC risk-off.
- The ledger reconciles exactly, and position marking is correct.
- Desk entries, sizes, stops and the BTC regime decision are correct.
- The loss since the start equals trading costs; market moves net to about zero.

The real gaps below were fixed in one batch and deployed on 2026-10-25 00:40 IST.

| # | Gap | Fix |
|---|---|---|
| 1 | Every agent was told the firm is long-only, so the board, CRO and auditor called the Trend Desk's shorts off-charter | The firm description covers both books, the desk's mandate and limits, and the trend filter |
| 2 | Desk trades were flagged "EXECUTED WITHOUT CIO APPROVAL"; the risk limits omitted the desk and the filter | Desk-origin proposals are labelled as the desk's mandate; the limits show the mandate and the filter with the live regime |
| 3 | The loss audit called the research desk's market label "the regime" | `research_regime` and the proposal's actual trend-filter result are reported separately |
| 4 | The PM and the systematic sleeve were offered buys the trend filter must reject | The filter runs before sizing; blocked coins are named to the PM, and the PM step is skipped when no buy can pass |
| 5 | Forecast consensus was over-confident (31% predicted vs 17.5% target hits; EV>0 trades realised −3.05%) | Recency-weighted recalibration of p(target) and the time-exit return on the resolved record, fitted on the pre-recalibration forecast (`FORECAST_RECALIBRATE`); out of sample the Brier score fell from 0.148 to 0.110 |
| 6 | "Trades to recover" did not reproduce from the published figure | The at-scale expectancy it divides by is published |
| 7 | The settlement line's "invested" left out the desk | Invested shows both books, so cash + invested = equity |
| 8 | The macro analyst had no live BTC price; analysts got the forecast history twice | BTC price and 24h change in the market overview; one track record |
| 9 | An unreadable pair-removal notice looked like "no pairs removed", re-flagged for 62 cycles | Unreadable notices are listed as such, with each pair's live Binance status |
| 10 | Follow-up tasks were held in memory and lost on restarts (13 stuck) | Recent queued tasks are re-queued at startup; older ones are expired |
| 11 | An interrupted reporting cycle skipped the CEO, board and audit reports (none since cycle 80) | Reporting runs whenever a report is overdue |
| 12 | Funding on shorts used the previous period's rate and missed 4-hour schedules (+₹0.42 booked, −₹0.36 actually settled) | Funding is settled from Binance's own records per position at each settlement's rate and mark; the first run replaced the old estimate |
| 13 | The BTC regime position took one of the alt sleeve's 10 slots | Only alt positions count against that cap |
| 14 | Database write errors were ignored | Logged (rate-limited); a failed ledger save is retried, not dropped |
| 15 | The post-trade reviewer could not see what closed a trade | It gets the exit order (source, reason, note, prices) |
| 16 | "$5M below the $5M minimum"; the staff scorecard mixed counts | Two decimals; system agents' runs are labelled "since the last restart" |
| 17 | Tests could reach the production database | Postgres tests skip on the production URL; a schema-only Neon branch `test` was the test database (deleted on 2026-10-25) |
| 18 | `pg_stat_statements` held Neon's provisioning statement with a password | Statistics reset |
| 19 | (seen after the deploy, cycles 91–92) The board and the auditor called the rules book's wide stops a breach of the "0.5–15% stop" limit, which applies only to committee proposals | The limit is labelled committee-only; the mandate and the charter state the rules book's trailing stops (4 daily ranges, sized so the loss at the stop is 1% of equity) |

After the deploy, the production database role's password was rotated, because a session had printed it.
