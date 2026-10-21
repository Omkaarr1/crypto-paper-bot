import { html, api, icon, card, kpi, empty, statusBadge, agentLink, inr, sinr, pct, ago, debounce, titleCase } from "../ui.js";

const MODE = { normal: "approve", recovering: "hold", defensive: "reject", halted: "reject" };
const r2 = (x) => (x == null ? "—" : `${x > 0 ? "+" : ""}${Number(x).toFixed(2)}R`);
const list = (xs) => (xs?.length ? html`<ul class="small" style="margin:6px 0 0 18px;padding:0">${xs.map((x) => html`<li style="margin:3px 0">${x}</li>`)}</ul>` : html`<div class="small muted">None.</div>`);

function intro() {
  return html`<div class="card anim" style="padding:14px 18px"><div class="small text-2">
    ${icon("info", 'style="width:14px;height:14px;vertical-align:-2px"')} <b>How the firm learns from losses.</b>
    Every cycle the <b>Outcome Learner</b> re-fits a Bayesian contextual bandit on every closed position (reward = realised R minus what the house model expected) and scores each new buy; the <b>Recovery Decider</b> scales every buy down smoothly in a drawdown, a losing streak or a bad day (never up because of a loss) and keeps the firm adding positive-EV trades; when losses change, the <b>Loss Auditor</b> investigates each one from the forensic record and writes checks for the approvers. The PM, the approvers and leadership get the full audit in every briefing; every other agent gets a digest and a firm-wide lesson.</div></div>`;
}

function kpis(d) {
  const p = d.recovery, l = d.learner;
  return html`<div class="kpis anim mt" style="grid-template-columns:repeat(4,minmax(0,1fr))">
    ${kpi({ label: "Recovery mode", value: titleCase(p.mode), delta: p.reasons?.[0] || "", ico: "shield", color: p.mode === "normal" ? "var(--success)" : p.mode === "recovering" ? "#f59e0b" : "var(--danger)" })}
    ${kpi({ label: "Size scale", value: `×${p.risk_scale.toFixed(2)}`, delta: `drawdown ×${p.components.drawdown} · today ×${p.components.today} · streak ×${p.components.losing_streak}`, ico: "scale", color: "#0ea5e9" })}
    ${kpi({ label: "Loss to recover", value: inr(p.loss_to_recover_inr), delta: p.trades_to_recover ? `≈${p.trades_to_recover} positive-EV trades at ${inr(p.expected_inr_per_trade * p.risk_scale)} each` : `drawdown ${pct(p.drawdown_pct)}`, ico: "target", color: "#8b5cf6" })}
    ${kpi({ label: "Positions learned", value: l.positions, delta: `effective ${l.effective_n} · noise σ ${l.noise_sd_r}R`, ico: "brain", color: "var(--primary)" })}
  </div>`;
}

function recoveryCard(p) {
  return card("Recovery Decider", html`
    <div class="row wrap">${statusBadge(MODE[p.mode], titleCase(p.mode))}<span class="small text-2">Equity ${inr(p.equity_inr)} · peak ${inr(p.peak_equity_inr)} · today ${pct(p.today_pnl_pct)} · ${p.loss_streak} losing exit(s) in a row</span></div>
    <div class="section-title mt">Why this size</div>${list(p.reasons)}
    <div class="section-title mt">Rules this cycle</div>${list(p.rules)}
    <div class="section-title mt">Losing open positions</div>
    ${p.open_losers?.length ? html`<div class="table-wrap"><table class="t"><thead><tr><th>Coin</th><th class="num">Unrealised</th><th class="num">To stop</th><th class="num">To target</th><th>Held</th><th>Verdict</th></tr></thead>
      <tbody>${p.open_losers.map((x) => html`<tr><td><b>${x.coin}</b></td><td class="num down">${sinr(x.unrealized_inr)} (${pct(x.unrealized_pct)})</td><td class="num">${pct(x.to_stop_pct)}</td><td class="num">${pct(x.to_target_pct)}</td><td class="small">${x.held_for}</td><td class="small">${x.verdict}</td></tr>`)}</tbody></table></div>`
      : html`<div class="small muted">No position is below its cost.</div>`}`);
}

function auditCard(st) {
  if (!st?.audit) return card("Loss audit", empty("No loss audit yet", "The Loss Auditor runs when a position closes at a loss or a holding starts losing.", "search"));
  const a = st.audit;
  return card(`Loss audit · cycle ${st.cycle_id}`, html`
    <div class="row wrap small text-2"><span>${ago(st.at)}</span><span>· confidence ${a.confidence}/100</span>${st.report_id ? html`<a class="badge outline" href="#/reports">Full report</a>` : ""}</div>
    <div class="small mt-s">${a.summary}</div>
    ${a.loss_drivers?.length ? html`<div class="section-title mt">What went wrong</div><div class="table-wrap"><table class="t"><thead><tr><th>Coin</th><th>Root cause</th><th>Avoidable</th><th>What went wrong · fix</th></tr></thead>
      <tbody>${a.loss_drivers.map((x) => html`<tr><td><b>${x.coin}</b><div class="tiny muted">${x.ref}</div></td><td>${statusBadge(x.severity === "high" ? "reject" : x.severity === "medium" ? "hold" : "", titleCase(x.root_cause.replaceAll("_", " ")))}</td>
        <td class="small">${x.avoidable}</td><td class="small">${x.what_went_wrong}<div class="text-2 mt-s"><b>Fix:</b> ${x.fix}</div></td></tr>`)}</tbody></table></div>` : ""}
    <div class="section-title mt">Patterns</div>${list(a.patterns)}
    <div class="section-title mt">Checks for the approvers</div>${list(a.approver_checks)}
    <div class="section-title mt">PM guidance</div>${list(a.pm_guidance)}
    ${a.open_positions?.length ? html`<div class="section-title mt">Losing open positions</div>${list(a.open_positions.map((o) => `${o.coin} — ${o.verdict.replaceAll("_", " ")}: ${o.reason}`))}` : ""}
    ${a.recovery_plan?.length ? html`<div class="section-title mt">Recovery plan</div>${list(Array.isArray(a.recovery_plan) ? a.recovery_plan : [a.recovery_plan])}` : ""}`);
}

function learnerCard(l) {
  const max = Math.max(1, ...l.weights.map((w) => Math.abs(w.z)));
  return card("What the learner has learned", html`
    <div class="small text-2">${l.headline}</div>
    <div class="table-wrap mt"><table class="t"><thead><tr><th>Feature</th><th class="num">Correction</th><th class="num">± sd</th><th style="width:34%">Evidence (z)</th></tr></thead>
    <tbody>${l.weights.map((w) => html`<tr><td>${w.feature}</td><td class="num ${w.weight_r > 0 ? "up" : w.weight_r < 0 ? "down" : ""}">${r2(w.weight_r)}</td><td class="num">${w.sd_r.toFixed(2)}</td>
      <td><div style="display:flex;align-items:center;gap:6px"><div style="flex:1;height:8px;background:var(--surface-3);border-radius:99px;position:relative;overflow:hidden">
        <div style="position:absolute;top:0;bottom:0;${w.z >= 0 ? "left:50%" : "right:50%"};width:${(Math.abs(w.z) / max) * 50}%;background:${Math.abs(w.z) >= 1 ? (w.z > 0 ? "var(--success)" : "var(--danger)") : "#cbd5e1"}"></div></div>
        <span class="num tiny" style="width:38px;text-align:right">${w.z.toFixed(2)}</span></div></td></tr>`)}</tbody></table></div>
    <div class="tiny muted mt-s">${l.method}</div>`, { flush: false });
}

function approversCard(rs) {
  return card("Approver track record", html`<div class="table-wrap"><table class="t"><thead><tr><th>Approver</th><th class="num">Approved</th><th class="num">Realised</th><th class="num">Cuts</th><th class="num">Rejected</th><th class="num">Would have made</th></tr></thead>
    <tbody>${rs.map((a) => html`<tr><td>${agentLink(a.agent)}<div class="tiny muted">${a.verdict}</div></td><td class="num">${a.approved}<div class="tiny muted">${a.approved_closed} closed · ${r2(a.approved_mean_r)}</div></td>
      <td class="num ${a.approved_realised_pnl_inr >= 0 ? "up" : "down"}">${sinr(a.approved_realised_pnl_inr)}</td><td class="num">${a.size_cuts}<div class="tiny muted">${a.cut_effect_inr >= 0 ? "saved" : "forwent"} ${inr(Math.abs(a.cut_effect_inr))}</div></td>
      <td class="num">${a.rejected}<div class="tiny muted">${a.rejected_resolved} resolved</div></td><td class="num ${a.rejected_counterfactual_inr > 0 ? "up" : a.rejected_counterfactual_inr < 0 ? "down" : ""}">${a.rejected_resolved ? sinr(a.rejected_counterfactual_inr) : "—"}</td></tr>`)}</tbody></table></div>
    <div class="tiny muted mt-s">A rejection's counterfactual is the rejected coin's forecast resolved at its own levels, less fees, at the size that was rejected.</div>`);
}

function recentCard(l) {
  const rows = l.recent_closed || [];
  return card("Closed positions the learner learned from", rows.length ? html`<div class="table-wrap"><table class="t"><thead><tr><th>Coin</th><th>Closed</th><th>Exit</th><th>Origin</th><th class="num">P&L</th><th class="num">Realised</th><th class="num">House expected</th><th class="num">Residual</th></tr></thead>
    <tbody>${rows.map((e) => html`<tr><td><b>${e.coin}</b></td><td class="small nowrap">${e.closed}</td><td class="small">${titleCase((e.exit || "").replaceAll("_", " "))}</td><td class="small">${e.origin}</td>
      <td class="num ${e.pnl_inr >= 0 ? "up" : "down"}">${sinr(e.pnl_inr)}</td><td class="num">${r2(e.realised_r)}</td><td class="num">${r2(e.house_expected_r)}</td><td class="num ${e.residual_r >= 0 ? "up" : "down"}">${r2(e.residual_r)}</td></tr>`)}</tbody></table></div>`
    : empty("Nothing to learn from yet", "Positions are learned from once they are fully closed.", "brain"), { flush: true });
}

export async function render(ctx) {
  const load = async (animate) => {
    const d = await api("/learning");
    ctx.set(html`${intro()}${kpis(d)}
      <div class="grid g2 mt anim">${recoveryCard(d.recovery)}${auditCard(d.audit)}</div>
      <div class="grid g2 mt anim">${learnerCard(d.learner)}${approversCard(d.approvers)}</div>
      <div class="mt anim">${recentCard(d.learner)}</div>`, { animate });
  };
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => { if (m.type === "trade" || m.type === "report" || (m.type === "cycle" && m.data.status !== "running")) refresh(); });
}
