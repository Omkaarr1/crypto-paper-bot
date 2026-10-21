import { html, api, icon, card, inr, inr2, sinr, pct, cls, price, dateTime, empty, debounce, statusBadge, sideBadge, qty, dur, download, toCSV, titleCase } from "../ui.js";
import { openProposal } from "./common.js";

let tab = "orders";

function ordersView(orders) {
  const filled = orders.filter((o) => o.status !== "rejected");
  const fees = filled.reduce((s, o) => s + o.fee_inr, 0);
  const avgSlip = filled.length ? filled.reduce((s, o) => s + o.slippage_bps, 0) / filled.length : 0;
  return card(null, orders.length ? html`
    <div class="row wrap" style="padding:12px 18px;gap:28px;border-bottom:1px solid var(--border)">
      <div class="stat-mini"><span class="v">${orders.length}</span><span class="l">executions</span></div>
      <div class="stat-mini"><span class="v">${inr2(filled.reduce((s, o) => s + o.notional_inr, 0))}</span><span class="l">turnover</span></div>
      <div class="stat-mini"><span class="v">${inr2(fees)}</span><span class="l">fees (0.1%)</span></div>
      <div class="stat-mini"><span class="v">${avgSlip.toFixed(2)} bps</span><span class="l">avg slippage vs mid</span></div>
    </div>
    <div class="table-wrap"><table class="t"><thead><tr><th>#</th><th>Time</th><th>Side</th><th>Coin</th><th class="num">Quantity</th><th class="num">Avg price</th><th class="num">USDT</th><th class="num">Notional</th><th class="num">Fee</th><th class="num">Slippage</th><th class="num">Impl. shortfall</th><th class="num">Realised</th><th>Source</th><th>Status</th><th>Settled</th></tr></thead>
    <tbody>${orders.map((o) => html`<tr ${o.proposal_id ? html`class="clickable" data-pid="${o.proposal_id}"` : ""}><td class="muted">${o.id}</td><td class="nowrap">${dateTime(o.ts)}</td><td>${sideBadge(o.side)}</td><td><b>${o.coin}</b></td>
      <td class="num">${qty(o.filled_qty)}</td><td class="num">${inr2(o.avg_price_inr)}</td><td class="num">${price(o.avg_price_usdt)}</td><td class="num">${inr2(o.notional_inr)}</td><td class="num">${inr2(o.fee_inr)}</td>
      <td class="num">${o.slippage_bps.toFixed(2)} bps</td><td class="num" title="delay ${inr2(o.delay_cost_inr)} + slippage ${inr2(o.slippage_cost_inr)} + fees ${inr2(o.fee_inr)}">${inr2(o.implementation_shortfall_inr)}</td><td class="num ${cls(o.realized_inr)}">${o.side === "SELL" ? sinr(o.realized_inr) : "—"}</td>
      <td>${statusBadge(o.source === "committee" ? "approved" : o.source === "stop_loss" ? "reject" : "approve", titleCase(o.source))}</td><td>${statusBadge(o.status)}${o.reason ? html`<div class="tiny muted">${o.reason}</div>` : ""}</td><td>${o.settled ? icon("check", 'style="width:15px;height:15px;color:var(--success)"') : html`<span class="muted">—</span>`}</td></tr>`)}</tbody></table></div>`
    : empty("No executions yet", "Every fill — committee orders, stop-losses and take-profits — is recorded here.", "list"), { flush: true });
}

function tradesView(trades) {
  const pnl = trades.reduce((s, t) => s + t.pnl_inr, 0);
  const wins = trades.filter((t) => t.pnl_inr > 0).length;
  return card(null, trades.length ? html`
    <div class="row wrap" style="padding:12px 18px;gap:28px;border-bottom:1px solid var(--border)">
      <div class="stat-mini"><span class="v ${cls(pnl)}">${sinr(pnl)}</span><span class="l">realised P&L</span></div>
      <div class="stat-mini"><span class="v">${wins} / ${trades.length - wins}</span><span class="l">wins / losses</span></div>
      <div class="stat-mini"><span class="v">${Math.round((wins / trades.length) * 100)}%</span><span class="l">win rate</span></div>
    </div>
    <div class="table-wrap"><table class="t"><thead><tr><th>#</th><th>Closed</th><th>Coin</th><th class="num">Quantity</th><th class="num">Entry</th><th class="num">Exit</th><th class="num">Cost basis</th><th class="num">Proceeds</th><th class="num">P&L</th><th class="num">Market move</th><th class="num">Execution</th><th class="num">Fees</th><th>Held</th><th>Exit reason</th><th>Reviewed</th></tr></thead>
    <tbody>${trades.map((t) => html`<tr><td class="muted">${t.id}</td><td class="nowrap">${dateTime(t.closed_at)}</td><td><b>${t.coin}</b></td><td class="num">${qty(t.qty)}</td>
      <td class="num">${inr2(t.entry_price_inr)}</td><td class="num">${inr2(t.exit_price_inr)}</td><td class="num">${inr2(t.cost_basis_inr)}</td><td class="num">${inr2(t.proceeds_inr)}</td>
      <td class="num ${cls(t.pnl_inr)}"><b>${sinr(t.pnl_inr)}</b><div class="tiny">${pct(t.pnl_pct)}</div></td>
      <td class="num ${cls(t.market_pnl_inr)}">${sinr(t.market_pnl_inr)}</td><td class="num down">${sinr(-t.execution_cost_inr)}</td><td class="num down">${sinr(-t.fees_inr)}</td><td>${dur(new Date(t.closed_at) - new Date(t.opened_at))}</td>
      <td>${statusBadge(t.exit_reason === "take_profit" ? "approve" : t.exit_reason === "stop_loss" ? "reject" : "hold", titleCase(t.exit_reason))}</td><td>${t.reviewed ? html`<a href="#/reports">lesson ✓</a>` : html`<span class="muted small">pending</span>`}</td></tr>`)}</tbody></table></div>`
    : empty("No closed trades yet", "Realised round trips appear here when positions are sold.", "list"), { flush: true });
}

export async function render(ctx) {
  let orders = [], trades = [], props = [];
  const load = async (animate) => {
    [orders, trades] = await Promise.all([api("/orders?limit=2000"), api("/trades?limit=2000")]);
    ctx.set(html`
      <div class="row wrap" style="margin-bottom:14px">
        <div class="tabs"><button class="tab ${tab === "orders" ? "active" : ""}" data-tab="orders">Executions <span class="muted">${orders.length}</span></button>
          <button class="tab ${tab === "trades" ? "active" : ""}" data-tab="trades">Closed trades <span class="muted">${trades.length}</span></button></div>
        <span class="spacer"></span><button class="btn sm" id="csv">${icon("download")} Export CSV</button></div>
      <div class="anim">${tab === "orders" ? ordersView(orders) : tradesView(trades)}</div>`, { animate });
    ctx.el.querySelectorAll("[data-tab]").forEach((b) => (b.onclick = () => { tab = b.dataset.tab; load(true); }));
    ctx.el.querySelector("#csv").onclick = () => download(`${tab}.csv`, toCSV(tab === "orders" ? orders : trades));
    ctx.el.querySelectorAll("[data-pid]").forEach((r) => (r.onclick = async () => {
      if (!props.length) props = await api("/proposals?limit=1000");
      const p = props.find((x) => x.id == r.dataset.pid);
      if (p) openProposal(p);
    }));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1200);
  ctx.on((m) => { if (m.type === "trade") { props = []; refresh(); } });
}
