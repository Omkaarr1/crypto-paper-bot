import { html, api, icon, card, inr, inr2, sinr, pct, cls, price, dateTime, empty, debounce, statusBadge, sideBadge, qty, dur, download, toCSV, titleCase, pager, pageQuery, moreButton, bindMore, PAGE } from "../ui.js";
import { openProposal } from "./common.js";

let tab = "orders";

// The header totals cover every order and trade (summed by the database);
// the rows come 50 at a time.
function ordersView(orders, tot, p) {
  return card(null, orders.length ? html`
    <div class="row wrap" style="padding:12px 18px;gap:28px;border-bottom:1px solid var(--border)">
      <div class="stat-mini"><span class="v">${tot.executions}</span><span class="l">executions</span></div>
      <div class="stat-mini"><span class="v">${inr2(tot.turnover_inr)}</span><span class="l">turnover</span></div>
      <div class="stat-mini"><span class="v">${inr2(tot.fees_inr)}</span><span class="l">fees (0.1%)</span></div>
      <div class="stat-mini"><span class="v">${tot.avg_slippage_bps.toFixed(2)} bps</span><span class="l">avg slippage vs mid</span></div>
    </div>
    <div class="table-wrap"><table class="t"><thead><tr><th>#</th><th>Time</th><th>Side</th><th>Coin</th><th class="num">Quantity</th><th class="num">Avg price</th><th class="num">USDT</th><th class="num">Notional</th><th class="num">Fee</th><th class="num">Slippage</th><th class="num">Impl. shortfall</th><th class="num">Realised</th><th>Source</th><th>Status</th><th>Settled</th></tr></thead>
    <tbody>${orders.map((o) => html`<tr ${o.proposal_id ? html`class="clickable" data-pid="${o.proposal_id}"` : ""}><td class="muted">${o.id}</td><td class="nowrap">${dateTime(o.ts)}</td><td>${sideBadge(o.side)}</td><td><b>${o.coin}</b></td>
      <td class="num">${qty(o.filled_qty)}</td><td class="num">${inr2(o.avg_price_inr)}</td><td class="num">${price(o.avg_price_usdt)}</td><td class="num">${inr2(o.notional_inr)}</td><td class="num">${inr2(o.fee_inr)}</td>
      <td class="num">${o.slippage_bps.toFixed(2)} bps</td><td class="num" title="delay ${inr2(o.delay_cost_inr)} + slippage ${inr2(o.slippage_cost_inr)} + fees ${inr2(o.fee_inr)}">${inr2(o.implementation_shortfall_inr)}</td><td class="num ${cls(o.realized_inr)}">${o.side === "SELL" ? sinr(o.realized_inr) : "—"}</td>
      <td>${statusBadge(o.source === "committee" ? "approved" : o.source === "stop_loss" ? "reject" : "approve", titleCase(o.source))}</td><td>${statusBadge(o.status)}${o.reason ? html`<div class="tiny muted">${o.reason}</div>` : ""}</td><td>${o.settled ? icon("check", 'style="width:15px;height:15px;color:var(--success)"') : html`<span class="muted">—</span>`}</td></tr>`)}</tbody></table></div>${moreButton(p)}`
    : empty("No executions yet", "Every fill — committee orders, stop-losses and take-profits — is recorded here.", "list"), { flush: true });
}

function tradesView(trades, tot, p) {
  const wins = tot.wins, n = tot.trades;
  return card(null, trades.length ? html`
    <div class="row wrap" style="padding:12px 18px;gap:28px;border-bottom:1px solid var(--border)">
      <div class="stat-mini"><span class="v ${cls(tot.pnl_inr)}">${sinr(tot.pnl_inr)}</span><span class="l">realised P&L</span></div>
      <div class="stat-mini"><span class="v">${wins} / ${n - wins}</span><span class="l">wins / losses</span></div>
      <div class="stat-mini"><span class="v">${n ? Math.round((wins / n) * 100) : 0}%</span><span class="l">win rate</span></div>
    </div>
    <div class="table-wrap"><table class="t"><thead><tr><th>#</th><th>Closed</th><th>Coin</th><th class="num">Quantity</th><th class="num">Entry</th><th class="num">Exit</th><th class="num">Cost basis</th><th class="num">Proceeds</th><th class="num">P&L</th><th class="num">Market move</th><th class="num">Execution</th><th class="num">Fees</th><th>Held</th><th>Exit reason</th><th>Reviewed</th></tr></thead>
    <tbody>${trades.map((t) => html`<tr><td class="muted">${t.id}</td><td class="nowrap">${dateTime(t.closed_at)}</td><td><b>${t.coin}</b></td><td class="num">${qty(t.qty)}</td>
      <td class="num">${inr2(t.entry_price_inr)}</td><td class="num">${inr2(t.exit_price_inr)}</td><td class="num">${inr2(t.cost_basis_inr)}</td><td class="num">${inr2(t.proceeds_inr)}</td>
      <td class="num ${cls(t.pnl_inr)}"><b>${sinr(t.pnl_inr)}</b><div class="tiny">${pct(t.pnl_pct)}</div></td>
      <td class="num ${cls(t.market_pnl_inr)}">${sinr(t.market_pnl_inr)}</td><td class="num down">${sinr(-t.execution_cost_inr)}</td><td class="num down">${sinr(-t.fees_inr)}</td><td>${dur(new Date(t.closed_at) - new Date(t.opened_at))}</td>
      <td>${statusBadge(t.exit_reason === "take_profit" ? "approve" : t.exit_reason === "stop_loss" ? "reject" : "hold", titleCase(t.exit_reason))}</td><td>${t.reviewed ? html`<a href="#/reports">lesson ✓</a>` : html`<span class="muted small">pending</span>`}</td></tr>`)}</tbody></table></div>${moreButton(p)}`
    : empty("No closed trades yet", "Realised round trips appear here when positions are sold.", "list"), { flush: true });
}

// all walks every page of a list (for the CSV export, on request only).
async function all(path) {
  let out = [], before = 0;
  for (;;) {
    const page = await api(pageQuery(path, before));
    out = out.concat(page);
    if (page.length < PAGE) return out;
    before = page[page.length - 1].id;
  }
}

export async function render(ctx) {
  const orders = pager((before) => pageQuery("/orders", before));
  const trades = pager((before) => pageQuery("/trades", before));
  let ot = { executions: 0, turnover_inr: 0, fees_inr: 0, avg_slippage_bps: 0 }, tt = { trades: 0, wins: 0, pnl_inr: 0 };
  const load = async (animate) => {
    [ot, tt] = await Promise.all([api("/orders/totals"), api("/trades/totals"),
      orders.items.length ? orders.refresh() : orders.first(), trades.items.length ? trades.refresh() : trades.first()]);
    show(animate);
  };
  const show = (animate) => {
    const p = tab === "orders" ? orders : trades;
    ctx.set(html`
      <div class="row wrap" style="margin-bottom:14px">
        <div class="tabs"><button class="tab ${tab === "orders" ? "active" : ""}" data-tab="orders">Executions <span class="muted">${ot.executions}</span></button>
          <button class="tab ${tab === "trades" ? "active" : ""}" data-tab="trades">Closed trades <span class="muted">${tt.trades}</span></button></div>
        <span class="spacer"></span><button class="btn sm" id="csv">${icon("download")} Export CSV</button></div>
      <div class="anim">${tab === "orders" ? ordersView(orders.items, ot, orders) : tradesView(trades.items, tt, trades)}</div>`, { animate });
    ctx.el.querySelectorAll("[data-tab]").forEach((b) => (b.onclick = () => { tab = b.dataset.tab; show(true); }));
    ctx.el.querySelector("#csv").onclick = async (e) => {
      e.currentTarget.disabled = true;
      download(`${tab}.csv`, toCSV(await all(tab === "orders" ? "/orders" : "/trades")));
      show(false);
    };
    ctx.el.querySelectorAll("[data-pid]").forEach((r) => (r.onclick = async () => openProposal(await api(`/proposals/${r.dataset.pid}`))));
    bindMore(ctx.el, p, () => show(false));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1200);
  ctx.on((m) => { if (m.type === "trade") refresh(); });
}
