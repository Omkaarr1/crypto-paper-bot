import { html, api, kpi, card, inr, inr2, sinr, pct, pctPlain, cls, price, ago, empty, debounce, qty, statusBadge } from "../ui.js";
import { donut } from "../charts.js";
import { livePnL } from "../livepnl.js";

let live; // the pinned live P&L card

const PALETTE = ["#4f46e5", "#0ea5e9", "#10b981", "#f59e0b", "#ec4899", "#8b5cf6", "#14b8a6", "#f97316", "#64748b"];

function limitBar(label, value, max, fmt, invert = false) {
  const p = max > 0 ? Math.min(100, (Math.abs(value) / max) * 100) : 0;
  const kind = p > 85 ? "danger" : p > 60 ? "warn" : "success";
  return html`<div style="margin-bottom:14px"><div class="row small"><span>${label}</span><span class="spacer"></span><span class="num text-2">${fmt(value)} / ${fmt(max)}</span></div>
    <div class="progress ${kind} mt-s"><span style="width:${p}%"></span></div></div>`;
}

function rangeBar(p) {
  if (!(p.stop_usdt > 0 && p.target_usdt > p.stop_usdt)) return html`<span class="muted">—</span>`;
  const pos = Math.max(0, Math.min(100, ((p.last_usdt - p.stop_usdt) / (p.target_usdt - p.stop_usdt)) * 100));
  return html`<div style="min-width:160px"><div class="range"><span class="mark" style="left:${pos}%"></span></div>
    <div class="row tiny muted mt-s" style="justify-content:space-between"><span>${price(p.stop_usdt)}</span><span>${price(p.target_usdt)}</span></div></div>`;
}

function deskCard(d, equity) {
  if (!d) return "";
  const st = d.state || {}, pos = d.positions || [], stats = d.stats || {};
  const regime = { risk_on: ["approve", "Risk-on: longs"], risk_off: ["reject", "Risk-off: shorts"], neutral: ["hold", "Neutral: no new trades"] }[st.regime] || ["hold", st.regime || "not run yet"];
  const signals = (st.signals || []).filter((s) => s.side !== "none");
  const cn = d.council || {}, chk = cn.last_check, sc = cn.scorecard || {};
  const blocks = (chk?.results || []).filter((x) => x.decision === "veto" || x.decision === "exit");
  return card("Rules book (Trend Rules, event-checked)", html`
    <div class="row wrap" style="gap:10px"><span class="small bold">Alt trend sleeve</span>${statusBadge(regime[0], regime[1])}<span class="small text-2">${st.regime_text || "Runs in the next cycle."}</span></div>
    ${st.btc_regime ? html`<div class="row wrap mt-s" style="gap:10px"><span class="small bold">BTC regime sleeve</span>${statusBadge({ long: "approve", short: "reject", cash: "hold" }[st.btc_regime.holding] || "hold", st.btc_regime.holding)}<span class="small text-2">${st.btc_regime.why}${st.btc_regime.sleeve_inr ? ` · sleeve ${inr(st.btc_regime.sleeve_inr)} (${st.btc_regime.alloc_pct}% of equity)` : ""}</span></div>` : ""}
    <div class="row wrap mt small text-2" style="gap:18px">
      <span>Closed trades <b>${stats.closed_trades || 0}</b> (${stats.wins || 0} won${stats.profit_factor ? `, profit factor ${stats.profit_factor}` : ""})</span>
      <span>Realised <b class="${cls(stats.realized_inr || 0)}">${sinr(stats.realized_inr || 0)}</b></span>
      <span>Funding <b class="${cls(d.funding_inr || 0)}">${sinr(d.funding_inr || 0)}</b></span>
      <span>Gross exposure <b>${inr(d.gross_exposure_inr || 0)}</b></span>
      ${st.params ? html`<span>Stop ${st.params.ATRMult} ATR · risk ${st.params.RiskPct}% · max ${st.params.MaxPos} positions${st.shorts_enabled ? " · shorts on" : " · shorts off"}</span>` : ""}
    </div>
    ${pos.length ? html`<div class="table-wrap mt"><table class="t">
      <thead><tr><th>Coin</th><th>Side</th><th class="num">Entry (USDT)</th><th class="num">Last (USDT)</th><th class="num">Trailing stop</th><th class="num">Initial stop</th><th class="num">Exposure</th><th class="num">Unrealised</th><th class="num">Funding</th><th>Opened</th></tr></thead>
      <tbody>${pos.map((p) => html`<tr><td><b>${p.coin}</b></td><td>${statusBadge(p.side === "short" ? "reject" : "approve", p.side === "short" ? "short" : "long")}<div class="tiny muted">${p.strategy === "btc_regime" ? "BTC regime" : "trend"}</div></td>
        <td class="num">${price(p.avg_entry_usdt)}</td><td class="num">${price(p.last_usdt)}</td><td class="num">${price(p.stop_usdt)}</td><td class="num text-2">${price(p.initial_stop_usdt)}</td>
        <td class="num">${inr2(p.qty * p.last_inr)}<div class="tiny">${pctPlain(((p.qty * p.last_inr) / equity) * 100)}</div></td>
        <td class="num ${cls(p.unrealized_inr)}">${sinr(p.unrealized_inr)}<div class="tiny">${pct(p.unrealized_pct)}</div></td>
        <td class="num ${cls(p.funding_inr || 0)}">${p.side === "short" ? sinr(p.funding_inr || 0) : "—"}</td>
        <td class="small text-2">${ago(p.opened_at)}<div class="tiny" title="${p.entry_reason || ""}">proposal #${p.proposal_id}</div></td></tr>`)}</tbody></table></div>`
      : html`<div class="small muted mt">No rules-book positions open.</div>`}
    ${st.actions?.length ? html`<div class="section-title">Last run (cycle #${st.cycle_id})</div>${st.actions.map((a) => html`<div class="small">${a}</div>`)}` : ""}
    ${signals.length ? html`<div class="section-title">Coins in a trend now</div><div class="row wrap" style="gap:5px">${signals.map((s) => html`<span class="chip" title="${s.why}">${s.coin} ${statusBadge(s.side === "long" ? "approve" : "reject", s.side)}</span>`)}</div>` : ""}
    <div class="section-title">Event check ${cn.enabled === false ? statusBadge("hold", "off") : ""}</div>
    <div class="small text-2">${cn.rule || ""}</div>
    ${chk ? html`<div class="small mt-s">Last check (cycle #${chk.cycle_id}, ${ago(chk.at)}): ${chk.summary}${chk.ai_called ? "" : " · no AI call needed"}</div>` : html`<div class="small muted mt-s">No check yet.</div>`}
    ${blocks.map((x) => html`<div class="small mt-s">${statusBadge("reject", x.decision)} <b>${x.coin}</b> ${x.side} · ${(x.category || "").replaceAll("_", " ")} · <span class="text-2">${(x.evidence || [])[0] || ""}</span></div>`)}
    <div class="row wrap mt small text-2" style="gap:18px">
      <span>Blocks <b>${(sc.vetoes || 0) + (sc.early_exits || 0)}</b> (${sc.vetoes || 0} vetoes, ${sc.early_exits || 0} early exits)</span>
      <span>Settled <b>${sc.closed || 0}</b>, open <b>${sc.open || 0}</b></span>
      <span>Saved vs the rules <b class="${cls(sc.saved_inr || 0)}">${sinr(sc.saved_inr || 0)}</b> settled, <b class="${cls(sc.open_saved_inr || 0)}">${sinr(sc.open_saved_inr || 0)}</b> open</span>
    </div>
    ${sc.verdict ? html`<div class="tiny muted mt-s">${sc.verdict}</div>` : ""}`,
    { sub: "One council: the rules decide entries, sizes, stops and exits; the Event Risk Officer may block only for a cited hard event, and every block is scored" });
}

function view(pf) {
  const m = pf.metrics, l = pf.limits, pos = pf.positions || [];
  const segs = pos.map((p, i) => ({ label: `${p.coin} ${inr(p.value_inr)}`, value: p.value_inr, color: PALETTE[i % PALETTE.length] }));
  (pf.desk?.positions || []).forEach((p, i) => segs.push({ label: `${p.coin} ${p.side === "short" ? "short" : "long"} (rules) ${inr(p.value_inr)}`, value: Math.max(0, p.value_inr), color: PALETTE[(pos.length + i) % PALETTE.length] }));
  segs.push({ label: `Cash ${inr(m.cash)}`, value: m.cash, color: "#e2e8f0" });
  return html`
  <div class="kpis anim">
    ${kpi({ label: "Equity", value: inr(m.equity), tween: m.equity, delta: pct(m.total_return_pct), deltaCls: cls(m.total_return_pct), ico: "wallet" })}
    ${kpi({ label: "Cash", value: inr(m.cash), tween: m.cash, delta: `${pctPlain(100 - m.exposure_pct)} of equity`, ico: "layers", color: "#0ea5e9" })}
    ${kpi({ label: "Invested", value: inr(m.invested), tween: m.invested, delta: `exposure ${pctPlain(m.exposure_pct)}`, ico: "target", color: "#8b5cf6" })}
    ${kpi({ label: "Unrealised P&L", value: sinr(m.unrealized), deltaCls: cls(m.unrealized), delta: `${m.open_positions} open`, ico: "chart", color: m.unrealized >= 0 ? "var(--success)" : "var(--danger)" })}
    ${kpi({ label: "Realised P&L", value: sinr(m.realized), delta: `fees paid ${inr2(m.fees)}`, deltaCls: cls(m.realized), ico: "checkCircle", color: "#10b981" })}
    ${kpi({ label: "Drawdown", value: pctPlain(m.current_drawdown_pct, 2), delta: `max ${pctPlain(m.max_drawdown_pct, 2)} · today ${pct(m.today_pnl_pct)}`, ico: "alert", color: "var(--warn)" })}
  </div>
  <div class="grid g3 mt anim">
    ${card("Allocation", html`<div class="row" style="gap:20px;flex-wrap:wrap;justify-content:center">${donut(segs, { center: inr(m.equity), sub: "equity" })}
      <div class="stack" style="gap:6px">${segs.map((s) => html`<div class="row small"><span class="dot" style="background:${s.color}"></span>${s.label}</div>`)}</div></div>`)}
    ${card("Risk limits (hard, enforced by the risk engine)", html`
      ${limitBar("Gross exposure", l.current_exposure_pct, l.max_exposure_pct, (v) => pctPlain(v))}
      ${limitBar("Drawdown from peak", l.current_drawdown_pct, l.max_drawdown_pct, (v) => pctPlain(v, 2))}
      ${limitBar("Today's loss", Math.max(0, -l.today_pnl_pct), l.daily_loss_limit_pct, (v) => pctPlain(v, 2))}
      ${limitBar("Open positions", l.open_positions, l.max_open_positions, (v) => String(v))}
      ${l.max_trades_per_day > 0 ? limitBar("Trades today", l.trades_today, l.max_trades_per_day, (v) => String(v)) : html`<div class="row small"><span>Trades today</span><span class="spacer"></span><span class="num text-2">${l.trades_today} · no daily limit</span></div>`}`)}
    ${card("Performance", html`<dl class="kv">
      <dt>Closed trades</dt><dd class="num">${m.closed_trades} (${m.wins} won / ${m.losses} lost)</dd>
      <dt>Win rate</dt><dd class="num">${m.closed_trades ? pctPlain(m.win_rate_pct, 1) : "—"}</dd>
      <dt>Average win / loss</dt><dd class="num"><span class="up">${pct(m.avg_win_pct)}</span> / <span class="down">${pct(m.avg_loss_pct)}</span></dd>
      <dt>Profit factor</dt><dd class="num">${m.profit_factor || "—"}</dd>
      <dt>Expectancy</dt><dd class="num">${sinr(m.expectancy_inr)} per trade</dd>
      <dt>Best / worst trade</dt><dd class="num"><span class="up">${sinr(m.best_trade_inr)}</span> / <span class="down">${sinr(m.worst_trade_inr)}</span></dd>
      <dt>Sharpe (approx.)</dt><dd class="num">${m.sharpe_annualised_approx || "—"}</dd>
      <dt>Executions</dt><dd class="num">${m.executions}</dd>
      <dt>USDT/INR</dt><dd class="num">${pf.usdt_inr || "—"}</dd></dl>
      <div class="section-title">P&amp;L attribution (closed trades)</div><dl class="kv">
      <dt>Market move</dt><dd class="num ${cls(m.attr_market_pnl)}">${sinr(m.attr_market_pnl)}</dd>
      <dt>− Execution cost</dt><dd class="num down">${sinr(-m.attr_execution_cost)}</dd>
      <dt>− Fees</dt><dd class="num down">${sinr(-m.attr_fees)}</dd>
      <dt>= Realised</dt><dd class="num bold ${cls(m.realized)}">${sinr(m.realized)}</dd></dl>
      <div class="section-title">Forecast calibration</div><dl class="kv">
      <dt>Trades scored</dt><dd class="num">${m.calibration_trades}</dd>
      <dt>Predicted hit rate (PM / maths)</dt><dd class="num">${m.calibration_trades ? `${m.pm_predicted_win_pct}% / ${m.mechanical_predicted_win_pct}%` : "—"}</dd>
      <dt>Actual target-hit rate</dt><dd class="num">${m.calibration_trades ? m.actual_target_hit_pct + "%" : "—"}</dd>
      <dt>Brier score (PM / maths)</dt><dd class="num">${m.calibration_trades ? `${m.brier_pm} / ${m.brier_mechanical}` : "—"}</dd></dl>`)}
  </div>
  <div class="mt anim">${deskCard(pf.desk, m.equity)}</div>
  <div class="mt anim">
    ${card("Open positions (committee book)", pos.length ? html`<div class="table-wrap"><table class="t">
      <thead><tr><th>Coin</th><th class="num">Quantity</th><th class="num">Avg entry (USDT)</th><th class="num">Last (USDT)</th><th class="num">Cost basis</th><th class="num">Value</th><th class="num">Unrealised</th><th class="num">Weight</th><th>Stop ← price → target</th><th>Time stop</th><th>Opened</th></tr></thead>
      <tbody>${pos.map((p) => html`<tr><td><b>${p.coin}</b></td><td class="num">${qty(p.qty)}</td><td class="num">${price(p.avg_entry_usdt)}</td><td class="num">${price(p.last_usdt)}</td>
        <td class="num">${inr2(p.cost_basis_inr)}</td><td class="num">${inr2(p.value_inr)}</td><td class="num ${cls(p.unrealized_inr)}">${sinr(p.unrealized_inr)}<div class="tiny">${pct(p.unrealized_pct)}</div></td>
        <td class="num">${pctPlain((p.value_inr / m.equity) * 100)}</td><td>${rangeBar(p)}</td><td class="small">${p.time_stop_at && !p.time_stop_at.startsWith("0001") ? ago(p.time_stop_at) : "—"}</td><td class="small text-2">${ago(p.opened_at)}<div class="tiny"><a href="#/approvals">proposal #${p.proposal_id}</a></div></td></tr>`)}</tbody></table></div>`
      : empty("No open positions", "The firm is fully in cash. Positions appear once the CIO approves a buy.", "wallet"), { flush: true, sub: `marked ${ago(pf.marked_at)} · stops and targets are enforced every 15s` })}
  </div>`;
}

export async function render(ctx) {
  live = livePnL();
  ctx.pin(live.node);
  const load = async (animate) => ctx.set(view(await api("/portfolio")), { animate });
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => { if (m.type === "portfolio" || m.type === "trade") refresh(); });
}
export function destroy() { live?.destroy(); }
