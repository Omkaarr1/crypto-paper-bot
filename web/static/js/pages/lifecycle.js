import { html, api, icon, card, avatar, agentLink, agentName, statusBadge, sideBadge, chainView, checksList, inr, inr2, sinr, pct, price, qty, dur,
  dateTime, ago, empty, debounce, titleCase, cls, org, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { evidenceLink } from "./common.js";

const STEPS = [
  ["researcher", "Researcher", "Finds evidence that the price could rise to a target.", ["technical_analyst", "market_structure_analyst", "macro_analyst", "sentiment_analyst", "head_research", "forecast_aggregator"]],
  ["quant", "Quant", "Tests whether similar opportunities have worked historically.", ["quant_researcher", "math_engine", "math_analyst", "confirmation_engine"]],
  ["risk", "Risk analyst", "Calculates the possible loss and checks the impact on the rest of the portfolio.", ["market_risk", "liquidity_risk", "risk_engine"]],
  ["pm", "Portfolio manager", "Decides whether the trade is worthwhile and sets the proposed investment size.", ["portfolio_analyst", "pm", "systematic_trader"]],
  ["controls", "Risk controls & approvals", "Check that the proposed trade meets the firm's limits; the approval chain authorises it.", ["risk_engine", "compliance_monitor", "desk_head", "cro", "cco", "cio"]],
  ["trader", "Trader", "Executes the approved order.", ["execution_trader", "execution_engine", "tca_analyst"]],
  ["ops", "Operations", "Verifies the transaction and its records.", ["trade_capture", "settlement", "reconciliation"]],
  ["finance", "Finance & performance", "Check the profit or loss and analyse what happened.", ["pnl_controller", "performance_analyst", "post_trade_reviewer"]],
];

const kv = (rows) => html`<dl class="kv small">${rows.filter(Boolean).map(([k, v]) => html`<dt>${k}</dt><dd class="num">${v}</dd>`)}</dl>`;
const pp = (x, d = 1) => (x == null ? "—" : `${(x * 100).toFixed(d)}%`);

function stepState(key, d) {
  const p = d.proposal, o = d.orders?.[0];
  switch (key) {
    case "researcher": return p.research || d.idea || d.analyst_views ? "done" : p.action === "SELL" ? "na" : "missing";
    case "quant": return p.math ? "done" : p.action === "SELL" ? "na" : "missing";
    case "risk": return p.risk_impact ? "done" : (p.checks || []).some((c) => c.result === "fail") ? "blocked" : "missing";
    case "pm": return "done";
    case "controls": return ["approved", "executed"].includes(p.status) ? "done" : ["rejected", "expired", "failed"].includes(p.status) ? "blocked" : "pending";
    case "trader": return o && o.status !== "rejected" ? "done" : p.status === "expired" || p.status === "failed" ? "blocked" : ["rejected"].includes(p.status) ? "na" : "pending";
    case "ops": return o?.settled ? "done" : o?.confirmed === false && o?.confirm_note ? "blocked" : o ? "pending" : "na";
    case "finance": return d.trades?.length ? "done" : d.position ? "pending" : o ? "pending" : "na";
  }
}
const STATE = { done: ["success", "Done"], blocked: ["danger", "Stopped here"], pending: ["warn", "In progress"], na: ["", "Not applicable"], missing: ["warn", "No data"] };

function researcher(d) {
  const p = d.proposal, rc = p.research, m = p.math, idea = d.idea;
  const views = d.analyst_views || {};
  return html`<div class="grid g2">
    <div><div class="section-title" style="margin-top:0">Business: the research case</div>
      ${rc || idea ? html`<p class="small" style="margin:0 0 8px">${rc?.thesis || idea?.thesis}</p>
        ${kv([
          ["Research target", rc?.target_usdt ? html`<b>${price(rc.target_usdt)} USDT</b> (${inr(rc.target_inr)})` : "—"],
          ["Upside from entry", rc?.upside_pct != null ? pct(rc.upside_pct) : "—"],
          ["Expected horizon", rc?.horizon_hours ? rc.horizon_hours + " hours" : "—"],
          ["Conviction", rc?.conviction ?? idea?.conviction ?? "—"],
          ["Invalidation", rc?.invalidation || idea?.invalidation || "—"],
        ])}
        ${(rc?.evidence || idea?.evidence || []).length ? html`<div class="section-title">Evidence</div><ul class="list-plain small">${(rc?.evidence || idea.evidence).map((e) => html`<li>${e}</li>`)}</ul>` : ""}` : html`<div class="muted small">No research case recorded.</div>`}
      ${d.forecast ? html`<div class="section-title">Forecast panel</div><a class="small" href="#/panel/${d.forecast.id}">Forecast #${d.forecast.id}</a>:
        base ${Math.round(d.forecast.base.p_target * 100)}% → panel ${Math.round(d.forecast.panel_p_target * 100)}% → <b>consensus ${Math.round(d.forecast.consensus.p_target * 100)}%</b> target-first,
        EV ${pct(d.forecast.consensus.ev_pct)}, ${d.forecast.confirm_passed}/${d.forecast.confirm_total} confirmations, ${statusBadge({ buy: "approve", watch: "hold", avoid: "reject", hold: "hold", exit: "reject" }[d.forecast.recommendation] || "", d.forecast.recommendation)}
        <div class="tiny muted mt-s">${d.forecast.panel.length} independent forecasters, dispersion ${d.forecast.dispersion}</div>` : ""}
    </div>
    <div><div class="section-title" style="margin-top:0">Maths: is the target plausible?</div>
      ${m?.research_target_usdt ? kv([
        ["Target move", `${pct(m.target_upside_pct)} in ${m.target_horizon_hours}h`],
        ["Size of the move", `${m.target_in_sigmas}σ of hourly volatility over the horizon`],
        ["Monte Carlo P(reach target)", pp(m.mc_prob_reach_research_target)],
        ["Historical P(reach target)", pp(m.hist_prob_reach_research_target)],
      ]) : html`<div class="muted small">No research target to test.</div>`}
      ${Object.keys(views).length ? html`<div class="section-title">Each analyst's view on ${p.coin}</div>
        <table class="t"><thead><tr><th>Analyst</th><th>Stance</th><th class="num">Conf.</th><th class="num">Target</th></tr></thead>
        <tbody>${Object.entries(views).map(([n, v]) => html`<tr title="${(v.key_points || []).join(" · ")}"><td class="small">${n}</td><td>${statusBadge(v.stance === "bullish" ? "approve" : v.stance === "bearish" ? "reject" : "hold", v.stance)}</td><td class="num">${v.confidence}</td><td class="num">${v.price_target_usdt ? price(v.price_target_usdt) : "—"}</td></tr>`)}</tbody></table>` : ""}
    </div></div>`;
}

function quant(d) {
  const m = d.proposal.math;
  if (!m) return html`<div class="muted small">Sell orders reduce risk; no entry back-test is needed.</div>`;
  return html`<div class="grid g2">
    <div><div class="section-title" style="margin-top:0">Business: did similar opportunities work?</div>
      <div class="row">${statusBadge(m.mechanical_signal, "Mechanical: " + titleCase(m.mechanical_signal))}</div>
      <p class="small text-2">${m.mechanical_reason}</p>
      ${kv([
        ["Pattern matched", m.setup_match],
        ["Similar past setups", `${m.setup_samples} (of ${m.history_hours}h of history)`],
        ["Target hit first (similar)", pp(m.setup_prob_target_first)],
        ["Target hit first (all hours)", pp(m.baseline_prob_target_first)],
        ["Expected value (similar)", pct(m.setup_ev_pct)],
        ["Next-24h return (similar vs all)", `${pct(m.setup_fwd24_mean_pct)} vs ${pct(m.baseline_fwd24_mean_pct)} (edge ${pct(m.setup_edge_vs_baseline_pct)})`],
      ])}
    </div>
    <div><div class="section-title" style="margin-top:0">Maths: probability engine</div>
      ${kv([
        ["Break-even win rate (stop-only, after fees)", m.break_even_stop_only ? pp(m.break_even_stop_only, 0) : "—"],
        [`Monte Carlo (${m.mc_paths} paths, ${m.horizon_hours}h)`, `target ${pp(m.mc_prob_target_first)} · stop ${pp(m.mc_prob_stop_first)} · neither ${pp(m.mc_prob_neither)}`],
        ["Driftless Monte Carlo", `target ${pp(m.mc_prob_target_first_driftless)}`],
        ["Historical back-test", `target ${pp(m.hist_prob_target_first)} · stop ${pp(m.hist_prob_stop_first)} (${m.hist_samples} starts)`],
        ["Expected value", `simulated ${pct(m.ev_pct_mc)} · historical ${pct(m.ev_pct_hist)}`],
        ["Kelly fraction", `${m.kelly_fraction} (half ${m.half_kelly})`],
        ["Volatility", `${m.hourly_vol_pct}%/h · ${m.daily_vol_pct}%/day`],
        ["ATR geometry", `stop ${m.stop_in_atr}× · target ${m.target_in_atr}× ATR`],
      ])}
    </div></div>`;
}

function risk(d) {
  const r = d.proposal.risk_impact, p = d.proposal;
  if (!r) return html`<div class="muted small">Stopped before the quantitative risk assessment.</div>${checksList((p.checks || []).filter((c) => c.agent === "risk_engine"))}`;
  return html`<div class="grid g2">
    <div><div class="section-title" style="margin-top:0">Maths: what this trade alone can lose</div>
      ${kv([
        ["Size assessed", inr(r.size_inr)],
        p.action === "BUY" && ["Loss at the stop (incl. fees)", html`<b>${inr2(r.loss_at_stop_inr)}</b> (${r.loss_at_stop_pct_equity}% of equity)`],
        p.action === "BUY" && ["If the stop gaps 50% further", inr2(r.gap_loss_inr)],
        ["1-day VaR95 / ES95 of the position", `${inr2(r.position_var95_1d_inr)} / ${inr2(r.position_es95_1d_inr)}`],
        ["Beta to BTC", r.beta_to_btc],
      ])}
    </div>
    <div><div class="section-title" style="margin-top:0">Maths: impact on the rest of the portfolio</div>
      ${kv([
        ["Book 1-day VaR95", html`${inr(r.book_var95_before_inr)} → <b>${inr(r.book_var95_after_inr)}</b> (${r.book_var95_after_pct_equity}% of equity)`],
        ["Marginal VaR", sinr(r.marginal_var_inr)],
        ["Book ES95 after", inr(r.book_es95_after_inr)],
        ["Correlation with the book", r.corr_with_book],
        ["Stress: BTC −10%", `${inr(r.stress_btc_minus10_inr)} (${r.stress_btc_minus10_pct_equity}% of equity)`],
        ["Stress: every coin −20%", inr(r.stress_all_minus20_inr)],
        ["Weight / gross exposure after", `${r.weight_after_pct}% / ${r.exposure_after_pct}%`],
        ["Observations", `${r.observations} rolling 24h windows`],
      ])}
    </div></div>
    ${p.risk_notes?.length ? html`<div class="section-title">Business: risk analysts' opinions</div><ul class="list-plain small">${p.risk_notes.map((n) => html`<li>${n}</li>`)}</ul>` : ""}`;
}

function pm(d) {
  const p = d.proposal, s = p.sizing;
  return html`<div class="grid g2">
    <div><div class="section-title" style="margin-top:0">Business: is it worthwhile?</div>
      <p class="small">${p.rationale}</p>
      ${p.action === "BUY" ? kv([
        ["Entry / stop / target", `${price(p.entry_usdt)} / ${price(p.stop_usdt)} / ${price(p.target_usdt)} USDT`],
        ["Reward : risk", p.reward_risk],
        ["Target-first probability", `${Math.round(p.win_probability * 100)}% · break-even ${Math.round(p.break_even_prob * 100)}% with time exits / ${Math.round((p.break_even_stop_only || 0) * 100)}% stop-only (after fees)`],
        ["Expected value", `${pct(p.ev_pct)} per trade = p(target)×gain − p(stop)×loss + p(time exit)×return − fees`],
        ["Horizon", p.time_horizon],
      ]) : kv([["Sell", `${Math.round(p.sell_fraction * 100)}% of the holding`], ["Horizon", p.time_horizon]])}
    </div>
    <div><div class="section-title" style="margin-top:0">Maths: position sizing</div>
      ${s ? kv([
        ["Equity", inr(s.equity_inr)],
        ["Risk budget", inr(s.risk_budget_inr)],
        ["Planned loss per unit", inr2(s.loss_per_unit_inr)],
        ["Quantity = budget ÷ loss/unit", html`<b>${qty(s.qty_by_risk)} ${p.coin}</b> = ${inr(s.size_by_risk_inr)}`],
        ["Half-Kelly size", inr(s.size_half_kelly_inr)],
        ["Volatility-target size", inr(s.size_vol_target_inr)],
        ["Position cap", inr(s.position_cap_inr)],
        ["Calculator recommends", html`<b>${inr(s.recommended_inr)}</b> <span class="muted">(${s.binding_constraint})</span>`],
        ["PM proposed → final", html`${inr(s.proposed_inr)} → <b>${p.status === "rejected" ? "—" : inr(p.final_size_inr || p.current_size_inr)}</b>`],
      ]) : html`<div class="muted small">No sizing for sells.</div>`}
    </div></div>`;
}

function controls(d) {
  const p = d.proposal;
  return html`<div>${chainView(p.approvals, { showPending: p.status === "proposed" })}</div>
    <div class="grid g2 mt">
      <div><div class="section-title" style="margin-top:0">Hard limits & policy (deterministic)</div>${checksList(p.checks)}</div>
      <div><div class="section-title" style="margin-top:0">Approvers' rulings</div>
        ${(p.approvals || []).map((a) => html`<div class="memo" style="padding:8px 0;grid-template-columns:auto 1fr">${avatar(a.agent_id, "sm")}<div>
          <div class="m-head"><b>${a.step}. ${a.role}</b>${statusBadge(a.decision)}${p.action === "BUY" && a.size_inr ? html`<span class="num small">${inr(a.size_inr)}</span>` : ""}</div>
          <div class="m-body small">${a.comment}</div></div></div>`)}</div>
    </div>`;
}

function trader(d) {
  const o = d.orders?.[0];
  if (!o) return html`<div class="muted small">${d.proposal.status === "expired" ? d.proposal.status_reason : "No order was sent."}</div>`;
  return html`<div class="grid g2">
    <div><div class="section-title" style="margin-top:0">Business: the fill</div>
      ${kv([
        ["Order", html`${sideBadge(o.side)} #${o.id} ${statusBadge(o.status)} · ${o.style || "—"}`],
        ["Quantity", `${qty(o.filled_qty)} ${o.coin}`],
        ["Average price", `${inr2(o.avg_price_inr)} (${price(o.avg_price_usdt)} USDT)`],
        ["Notional / fee", `${inr2(o.notional_inr)} / ${inr2(o.fee_inr)}`],
        ["Book levels walked", o.levels],
        ["Note", o.note || "—"],
      ])}
    </div>
    <div><div class="section-title" style="margin-top:0">Maths: transaction-cost analysis</div>
      ${kv([
        ["Decision → arrival → fill", `${price(o.decision_price_usdt)} → ${price(o.arrival_mid_usdt)} → ${price(o.avg_price_usdt)} USDT`],
        ["Delay cost (decision → arrival)", inr2(o.delay_cost_inr)],
        ["Slippage (arrival → fill)", `${inr2(o.slippage_cost_inr)} (${o.slippage_bps.toFixed(2)} bps, limit ${o.max_slippage_bps} bps)`],
        ["Fees", inr2(o.fee_inr)],
        ["Implementation shortfall", html`<b>${inr2(o.implementation_shortfall_inr)}</b> = delay + slippage + fees`],
      ])}
    </div></div>`;
}

function ops(d) {
  const all = [...(d.orders || []), ...(d.exit_orders || [])];
  if (!all.length) return html`<div class="muted small">Nothing to process.</div>`;
  return html`<table class="t"><thead><tr><th>Order</th><th>Side</th><th>Confirmation (arithmetic checks)</th><th>Settled</th></tr></thead>
    <tbody>${all.map((o) => html`<tr><td>#${o.id} <span class="muted small">${dateTime(o.ts)}</span></td><td>${sideBadge(o.side)}</td>
      <td class="small">${o.confirm_note ? html`${statusBadge(o.confirmed ? "approve" : "reject", o.confirmed ? "Confirmed" : "Break")} ${o.confirm_note}` : html`<span class="muted">awaiting the next settlement run</span>`}</td>
      <td>${o.settled ? statusBadge("done", "Settled T+0") : statusBadge("pending", "Pending")}</td></tr>`)}</tbody></table>
    <div class="small muted mt-s">Reconciliation rebuilds cash and positions from every execution each cycle and reports breaks to the COO.</div>`;
}

function finance(d) {
  const ps = d.position, trades = d.trades || [];
  return html`
    ${ps ? html`<div class="section-title" style="margin-top:0">Open position (marked to market)</div>
      ${kv([["Quantity", `${qty(ps.qty)} ${ps.coin}`], ["Cost basis → value", `${inr2(ps.cost_basis_inr)} → ${inr2(ps.value_inr)}`],
        ["Unrealised", html`<span class="${cls(ps.unrealized_inr)}">${sinr(ps.unrealized_inr)} (${pct(ps.unrealized_pct)})</span>`], ["Stop / target", `${price(ps.stop_usdt)} / ${price(ps.target_usdt)}`]])}` : ""}
    ${trades.map((t) => html`<div class="section-title">Closed ${dateTime(t.closed_at)} · ${titleCase(t.exit_reason)}</div>
      <div class="grid g2">
        ${kv([["Realised P&L", html`<b class="${cls(t.pnl_inr)}">${sinr(t.pnl_inr)} (${pct(t.pnl_pct)})</b>`], ["Held", dur(new Date(t.closed_at) - new Date(t.opened_at))],
          ["Target hit?", t.target_hit ? "yes" : "no"], ["Forecast at entry", `PM ${Math.round((t.pm_win_prob || 0) * 100)}% · mechanical ${Math.round((t.mech_win_prob || 0) * 100)}%`]])}
        ${kv([["Market move (mid to mid)", sinr(t.market_pnl_inr)], ["− Execution cost", sinr(-t.execution_cost_inr)], ["− Fees", sinr(-t.fees_inr)],
          ["= Realised P&L", html`<b>${sinr(t.market_pnl_inr - t.execution_cost_inr - t.fees_inr)}</b>`]])}
      </div>`)}
    ${(d.reviews || []).map((r) => html`<div class="card mt" style="padding:12px 14px;background:var(--surface-2)"><div class="row">${avatar(r.agent_id, "sm")}<b>${r.title}</b>${r.rating ? statusBadge(r.rating <= "B" ? "approve" : "hold", "Grade " + r.rating) : ""}</div>
      <div class="small mt-s"><b>Lesson:</b> ${r.headline}</div><ul class="list-plain small text-2">${(r.bullets || []).map((b) => html`<li>${b}</li>`)}</ul></div>`)}
    ${!ps && !trades.length ? html`<div class="muted small">No P&amp;L yet${d.orders?.length ? ": position closed by a later order or still pending." : "."}</div>` : ""}`;
}

const RENDER = { researcher, quant, risk, pm, controls, trader, ops, finance };

function detail(d) {
  const p = d.proposal;
  return html`
  <div class="card anim" style="padding:18px 20px">
    <div class="row wrap">${sideBadge(p.action)}<h2 style="margin:0;font-size:19px">${p.coin}</h2><span class="muted">Proposal #${p.id}</span>${statusBadge(p.status)}
      <span class="spacer"></span><a class="badge outline" href="#/cycles/${p.cycle_id}">Cycle #${p.cycle_id}</a>${d.forecast ? html`<a class="badge outline" href="#/panel/${d.forecast.id}">Forecast #${d.forecast.id}</a>` : ""}<span class="small muted">${dateTime(p.created_at)}</span></div>
    ${p.status_reason ? html`<div class="small mt-s ${["rejected", "expired", "failed"].includes(p.status) ? "down" : "text-2"}">${p.status_reason}</div>` : ""}
    <div class="row wrap mt" style="gap:6px">${STEPS.map(([k, name], i) => {
      const st = stepState(k, d);
      return html`<a class="chip" href="#step-${k}" style="border-color:var(--border)">${statusBadge(STATE[st][0] || "pending", String(i + 1))} ${name}</a>${i < STEPS.length - 1 ? html`<span class="muted">›</span>` : ""}`;
    })}</div>
  </div>
  <div class="stack mt anim">${STEPS.map(([k, name, desc, roles], i) => {
    const st = stepState(k, d);
    const agents = org.list.filter((a) => roles.includes(a.role));
    return html`<div class="card" id="step-${k}">
      <div class="card-h"><span class="flow-num" style="width:32px;height:32px;font-size:13px;border-radius:9px;background:${st === "done" ? "var(--success)" : st === "blocked" ? "var(--danger)" : "var(--muted)"}">${i + 1}</span>
        <div><h3>${name}</h3><div class="sub">${desc}</div></div>
        <div class="actions"><span class="row" style="gap:3px">${agents.slice(0, 8).map((a) => html`<a href="#/agents/${a.id}" title="${a.name}">${avatar(a.id, "sm")}</a>`)}</span>${statusBadge(STATE[st][0] || "pending", STATE[st][1])}</div></div>
      <div class="card-b">${RENDER[k](d)}</div></div>`;
  })}</div>`;
}

function list(props) {
  if (!props.length) return card(null, empty("No trades yet", "Every proposal appears here with its full journey through the firm.", "layers"));
  return card("Every proposal, end to end", html`<div class="table-wrap"><table class="t">
    <thead><tr><th>#</th><th>When</th><th>Side</th><th>Coin</th><th>Status</th><th class="num">Size</th><th class="num">Research target</th><th>Mechanical</th><th class="num">Loss at stop</th><th>Journey</th></tr></thead>
    <tbody>${props.map((p) => html`<tr class="clickable" data-href="#/lifecycle/${p.id}"><td class="muted">${p.id}</td><td class="nowrap">${dateTime(p.created_at)}</td><td>${sideBadge(p.action)}</td><td><b>${p.coin}</b></td>
      <td>${statusBadge(p.status)}</td><td class="num">${p.action === "BUY" ? inr(p.final_size_inr || p.current_size_inr) : Math.round(p.sell_fraction * 100) + "%"}</td>
      <td class="num">${p.research?.target_usdt ? html`${price(p.research.target_usdt)} <span class="muted small">(${pct(p.research.upside_pct)})</span>` : "—"}</td>
      <td>${p.math ? statusBadge(p.math.mechanical_signal) : "—"}</td><td class="num">${p.risk_impact?.loss_at_stop_inr ? inr(p.risk_impact.loss_at_stop_inr) : "—"}</td>
      <td style="min-width:240px">${chainView(p.approvals, { showPending: p.status === "proposed" })}</td></tr>`)}</tbody></table></div>`, { flush: true, sub: "click a row to follow the trade through all eight roles" });
}

export async function render(ctx) {
  const id = ctx.params[0];
  const props = pager((before) => pageQuery("/proposals", before));
  const show = (animate) => {
    ctx.set(html`${list(props.items)}${moreButton(props)}`, { animate });
    ctx.el.querySelectorAll("[data-href]").forEach((r) => (r.onclick = () => (location.hash = r.dataset.href)));
    bindMore(ctx.el, props, () => show(false));
  };
  const load = async (animate) => {
    if (!id) {
      await (props.items.length ? props.refresh() : props.first());
      show(animate);
      return;
    }
    const d = await api(`/lifecycle/${id}`);
    ctx.setTitle(`Trade lifecycle · #${id} ${d.proposal.action} ${d.proposal.coin}`, html`<a href="#/lifecycle">Trade lifecycle</a>`);
    ctx.set(detail(d), { animate });
    ctx.el.querySelectorAll('a[href^="#step-"]').forEach((a) => (a.onclick = (e) => { e.preventDefault(); ctx.el.querySelector(a.getAttribute("href")).scrollIntoView({ behavior: "smooth", block: "start" }); }));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => { if (["proposal", "trade", "report"].includes(m.type)) refresh(); });
}
