import { html, api, icon, card, avatar, agentLink, agentName, statusBadge, sideBadge, chainView, checksList, price, pct, dateTime, ago, empty, debounce, titleCase, kpi, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { openProposal } from "./common.js";

const REC = { buy: "approve", watch: "hold", avoid: "reject", hold: "hold", exit: "reject" };
const pp = (x) => (x == null ? "—" : `${Math.round(x * 100)}%`);

// Stacked bar of the three endings of a trade: target, stop, time exit.
export function outcomeBar(o, label) {
  if (!o) return "";
  const seg = (w, c, t) => html`<div title="${t}" style="width:${Math.max(0, w * 100)}%;background:${c};transition:width .8s var(--ease)"></div>`;
  return html`<div style="margin:6px 0"><div class="row small"><span class="text-2" style="width:92px">${label}</span>
    <div style="flex:1;display:flex;height:12px;border-radius:99px;overflow:hidden;background:var(--surface-3)">
      ${seg(o.p_target, "var(--success)", `target ${pp(o.p_target)}`)}${seg(o.p_timeout, "#cbd5e1", `time exit ${pp(o.p_timeout)} at ${pct(o.timeout_return_pct)}`)}${seg(o.p_stop, "var(--danger)", `stop ${pp(o.p_stop)}`)}
    </div><b class="num" style="width:56px;text-align:right">${pp(o.p_target)}</b></div></div>`;
}

function calibrationCard(cv) {
  const c = cv.calibration;
  return html`<div class="kpis anim" style="grid-template-columns:repeat(4,minmax(0,1fr))">
    ${kpi({ label: "Resolved forecasts", value: c.resolved, delta: c.resolved ? `target hit ${Math.round(c.target_hit_rate * 100)}% of the time` : "each resolves at its time stop", ico: "checkCircle" })}
    ${kpi({ label: "Consensus Brier", value: c.consensus.n ? c.consensus.brier.toFixed(3) : "—", delta: "lower is better · 0.25 = coin flip", ico: "target", color: "var(--success)" })}
    ${kpi({ label: "Base-rate Brier", value: c.base_rate.n ? c.base_rate.brier.toFixed(3) : "—", delta: `panel ${c.panel.n ? c.panel.brier.toFixed(3) : "—"}`, ico: "sigma", color: "#0ea5e9" })}
    ${kpi({ label: "Base-rate weight", value: c.base_weight.toFixed(2), delta: "learned from accuracy (0.5 until 5 resolved)", ico: "layers", color: "#8b5cf6" })}
  </div>`;
}

function list(fcs, cv) {
  return html`
  <div class="card anim" style="padding:14px 18px"><div class="small text-2">
    ${icon("info", 'style="width:14px;height:14px;vertical-align:-2px"')} <b>How the forecast panel works.</b> Every research analyst independently forecasts the probability that each trade hits its target before its stop, starting from the math desk's statistical base rate (they never see each other's forecasts, so there is no anchoring). The Forecast Aggregator pools them in log-odds space weighted by each forecaster's measured accuracy, blends the result with the base rate, and the Confirmation Engine scores ten independent confirmations. Every forecast is later resolved against what the price actually did, and the weights learn who is accurate.</div></div>
  <div class="mt">${calibrationCard(cv)}</div>
  <div class="grid g-2-1 mt anim">
    ${card("Forecasts", fcs.length ? html`<div class="table-wrap"><table class="t">
      <thead><tr><th>Coin</th><th>When</th><th class="num">Base</th><th class="num">Panel</th><th class="num">Consensus</th><th class="num">EV</th><th class="num">Confirm</th><th>Call</th><th>Outcome</th></tr></thead>
      <tbody>${fcs.map((f) => html`<tr class="clickable" data-href="#/panel/${f.id}"><td><b>${f.coin}</b>${f.selected ? html` <span class="badge sm primary">idea</span>` : ""}</td><td class="nowrap small">${dateTime(f.created_at)}</td>
        <td class="num">${pp(f.base.p_target)}</td><td class="num">${f.panel?.length ? pp(f.panel_p_target) : "—"}</td><td class="num"><b>${pp(f.consensus.p_target)}</b></td>
        <td class="num ${f.consensus.ev_pct > 0 ? "up" : "down"}">${pct(f.consensus.ev_pct)}</td><td class="num">${f.confirm_passed}/${f.confirm_total}</td>
        <td>${statusBadge(REC[f.recommendation] || "", titleCase(f.recommendation))}</td>
        <td>${f.resolved ? statusBadge(f.outcome === "target" ? "approve" : f.outcome === "stop" ? "reject" : "hold", `${titleCase(f.outcome)} ${pct(f.outcome_return_pct)}`) : html`<span class="muted small">resolves ${ago(new Date(new Date(f.created_at).getTime() + f.horizon_hours * 3600e3))}</span>`}</td></tr>`)}</tbody></table></div>`
      : empty("No forecasts yet", "The panel forecasts every candidate each cycle.", "target"), { flush: true })}
    ${card("Forecaster leaderboard", (cv.forecasters || []).length ? html`<table class="t"><thead><tr><th>Forecaster</th><th class="num">Resolved</th><th class="num">Brier</th><th class="num">Weight</th></tr></thead>
      <tbody>${(cv.forecasters || []).map((r) => html`<tr><td>${agentLink(r.agent)}</td><td class="num">${r.n}</td><td class="num">${r.brier.toFixed(3)}</td><td class="num">${r.weight.toFixed(2)}</td></tr>`)}</tbody></table>`
      : empty("No track record yet", "Weights stay equal until forecasts resolve.", "users"), { flush: true })}
  </div>`;
}

function detail(d) {
  const f = d.forecast;
  return html`
  <div class="card anim" style="padding:18px 20px">
    <div class="row wrap"><h2 style="margin:0;font-size:19px">${f.coin}</h2>${statusBadge(REC[f.recommendation] || "", titleCase(f.recommendation))}${f.selected ? html`<span class="badge primary">selected as idea</span>` : ""}
      <span class="spacer"></span><a class="badge outline" href="#/cycles/${f.cycle_id}">Cycle #${f.cycle_id}</a><span class="small muted">${dateTime(f.created_at)}</span></div>
    <div class="row wrap mt-s small text-2" style="gap:18px"><span>Entry <b class="num">${price(f.entry_usdt)}</b></span><span>Stop <b class="num">${price(f.stop_usdt)}</b> (−${f.loss_pct}%)</span>
      <span>Target <b class="num">${price(f.target_usdt)}</b> (+${f.gain_pct}%)</span><span>Time stop <b>${f.horizon_hours}h</b></span></div>
    <div class="small mt-s">${f.summary}</div>
  </div>
  <div class="grid g2 mt anim">
    ${card("Probabilities: target · time exit · stop", html`
      ${outcomeBar(f.base, "Base rate")}${f.panel?.length ? outcomeBar({ p_target: f.panel_p_target, p_stop: (1 - f.panel_p_target) * (f.base.p_stop / Math.max(1e-9, f.base.p_stop + f.base.p_timeout)), p_timeout: (1 - f.panel_p_target) * (f.base.p_timeout / Math.max(1e-9, f.base.p_stop + f.base.p_timeout)), timeout_return_pct: f.base.timeout_return_pct }, "Panel (pooled)") : ""}
      ${outcomeBar(f.consensus, "Consensus")}
      <dl class="kv small mt">
        <dt>Consensus EV after fees</dt><dd class="num ${f.consensus.ev_pct > 0 ? "up" : "down"}"><b>${pct(f.consensus.ev_pct)}</b> = ${pp(f.consensus.p_target)}×${f.gain_pct}% − ${pp(f.consensus.p_stop)}×${f.loss_pct}% + ${pp(f.consensus.p_timeout)}×${pct(f.consensus.timeout_return_pct)} − fees</dd>
        ${f.panel?.length ? html`<dt>Panel's own EV</dt><dd class="num ${f.panel_ev_pct > 0 ? "up" : "down"}">${pct(f.panel_ev_pct)} <span class="muted small">a new long needs this above zero too; a majority-bearish panel halves the size</span></dd>` : ""}
        <dt>Base-rate weight</dt><dd class="num">${f.base_weight.toFixed(2)} (panel ${(1 - f.base_weight).toFixed(2)})</dd>
        <dt>Panel dispersion</dt><dd class="num">${f.dispersion.toFixed(3)}</dd>
        <dt>Size multiple</dt><dd class="num">${f.size_multiple || "—"}</dd>
        ${f.resolved ? html`<dt>What happened</dt><dd>${statusBadge(f.outcome === "target" ? "approve" : f.outcome === "stop" ? "reject" : "hold", titleCase(f.outcome))} ${pct(f.outcome_return_pct)} · resolved ${dateTime(f.resolved_at)}</dd>` : html`<dt>Resolves</dt><dd>${dateTime(new Date(new Date(f.created_at).getTime() + f.horizon_hours * 3600e3))}</dd>`}
      </dl>`)}
    ${card(`Confirmation checklist · ${f.confirm_passed}/${f.confirm_total}`, checksList(f.checks))}
  </div>
  <div class="mt anim">${card("Independent forecasts", f.panel?.length ? html`<div class="table-wrap"><table class="t">
    <thead><tr><th>Forecaster</th><th class="num">p(target first)</th><th class="num">vs base</th><th class="num">Time-exit return</th><th>Stance</th><th class="num">Weight</th><th>What moved them</th></tr></thead>
    <tbody>${f.panel.map((e) => html`<tr><td>${agentLink(e.agent_id)}</td><td class="num"><b>${pp(e.p_target)}</b></td>
      <td class="num ${e.p_target >= f.base.p_target ? "up" : "down"}">${e.p_target >= f.base.p_target ? "+" : ""}${Math.round((e.p_target - f.base.p_target) * 100)} pts</td>
      <td class="num">${pct(e.timeout_return_pct)}</td><td>${statusBadge(e.stance === "bullish" ? "approve" : e.stance === "bearish" ? "reject" : "hold", e.stance)}</td>
      <td class="num">${e.weight.toFixed(2)}</td><td class="small text-2">${e.reason}</td></tr>`)}</tbody></table></div>` : empty("No panel forecasts", "Only the base rate was available.", "users"), { flush: true })}</div>
  ${d.proposals?.length ? html`<div class="mt anim">${card("What happened next", html`<div class="stack" style="gap:8px">${d.proposals.map((p) => html`<div class="card" data-proposal="${p.id}" style="padding:10px 12px;cursor:pointer">
    <div class="row">${sideBadge(p.action)}<b>#${p.id}</b>${p.origin === "systematic" ? html`<span class="badge sm info">systematic</span>` : ""}${statusBadge(p.status)}</div><div class="mt-s">${chainView(p.approvals)}</div></div>`)}</div>`)}</div>` : ""}`;
}

export async function render(ctx) {
  const id = ctx.params[0];
  let d, cv;
  const fcs = pager((before) => pageQuery("/forecasts", before));
  const show = (animate) => {
    ctx.set(html`${list(fcs.items, cv)}${moreButton(fcs)}`, { animate });
    ctx.el.querySelectorAll("[data-href]").forEach((r) => (r.onclick = () => (location.hash = r.dataset.href)));
    bindMore(ctx.el, fcs, () => show(false));
  };
  const load = async (animate) => {
    if (!id) {
      [, cv] = await Promise.all([fcs.items.length ? fcs.refresh() : fcs.first(), api("/calibration")]);
      show(animate);
      return;
    }
    d = await api(`/forecasts/${id}`);
    ctx.setTitle(`Forecast #${id} · ${d.forecast.coin}`, html`<a href="#/panel">Forecast panel</a>`);
    ctx.set(detail(d), { animate });
    ctx.el.querySelectorAll("[data-proposal]").forEach((r) => (r.onclick = () => openProposal(d.proposals.find((p) => p.id == r.dataset.proposal))));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1200);
  ctx.on((m) => { if (m.type === "forecast" || (id && m.type === "proposal")) refresh(); });
}
