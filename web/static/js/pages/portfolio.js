import { html, api, kpi, card, inr, inr2, sinr, pct, pctPlain, cls, price, ago, empty, debounce, qty } from "../ui.js";
import { donut } from "../charts.js";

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

function view(pf) {
  const m = pf.metrics, l = pf.limits, pos = pf.positions || [];
  const segs = pos.map((p, i) => ({ label: `${p.coin} ${inr(p.value_inr)}`, value: p.value_inr, color: PALETTE[i % PALETTE.length] }));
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
  <div class="mt anim">
    ${card("Open positions", pos.length ? html`<div class="table-wrap"><table class="t">
      <thead><tr><th>Coin</th><th class="num">Quantity</th><th class="num">Avg entry (USDT)</th><th class="num">Last (USDT)</th><th class="num">Cost basis</th><th class="num">Value</th><th class="num">Unrealised</th><th class="num">Weight</th><th>Stop ← price → target</th><th>Time stop</th><th>Opened</th></tr></thead>
      <tbody>${pos.map((p) => html`<tr><td><b>${p.coin}</b></td><td class="num">${qty(p.qty)}</td><td class="num">${price(p.avg_entry_usdt)}</td><td class="num">${price(p.last_usdt)}</td>
        <td class="num">${inr2(p.cost_basis_inr)}</td><td class="num">${inr2(p.value_inr)}</td><td class="num ${cls(p.unrealized_inr)}">${sinr(p.unrealized_inr)}<div class="tiny">${pct(p.unrealized_pct)}</div></td>
        <td class="num">${pctPlain((p.value_inr / m.equity) * 100)}</td><td>${rangeBar(p)}</td><td class="small">${p.time_stop_at && !p.time_stop_at.startsWith("0001") ? ago(p.time_stop_at) : "—"}</td><td class="small text-2">${ago(p.opened_at)}<div class="tiny"><a href="#/approvals">proposal #${p.proposal_id}</a></div></td></tr>`)}</tbody></table></div>`
      : empty("No open positions", "The firm is fully in cash. Positions appear once the CIO approves a buy.", "wallet"), { flush: true, sub: `marked ${ago(pf.marked_at)} · stops and targets are enforced every 15s` })}
  </div>`;
}

export async function render(ctx) {
  const load = async (animate) => ctx.set(view(await api("/portfolio")), { animate });
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => { if (m.type === "portfolio" || m.type === "trade") refresh(); });
}
