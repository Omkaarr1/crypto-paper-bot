// Drawers and widgets shared across pages.
import { html, raw, api, icon, openDrawer, json, md, agentLink, agentName, modelLabel, statusBadge, sideBadge, chainView, checksList,
  inr, inr2, pct, price, dur, dateTime, usd, org, avatar, modelBadge, titleCase, num } from "../ui.js";

export function evidenceLink(path, label = "Open evidence") {
  if (!path) return "";
  return html`<a class="btn sm" href="#/evidence?path=${encodeURIComponent(path)}">${icon("folder")} ${label}</a>`;
}

export async function openCall(id) {
  const d = openDrawer({ title: `AI call #${id}`, body: html`<div class="skeleton" style="height:200px"></div>`, wide: true });
  try {
    const c = await api(`/llm-calls/${id}`);
    let out = null;
    try { out = c.output ? (typeof c.output === "string" ? JSON.parse(c.output) : c.output) : null; } catch { out = c.output; }
    d.set(html`
      <div class="row wrap" style="margin-bottom:14px">${agentLink(c.agent_id)} ${statusBadge(c.status)} <span class="badge primary">${modelLabel(c.model)}</span><span class="badge">effort ${c.effort}</span></div>
      <dl class="kv">
        <dt>Task</dt><dd>${c.task} <span class="muted">· stage ${c.stage} · cycle ${c.cycle_id || "—"}</span></dd>
        <dt>When</dt><dd>${dateTime(c.ts)}</dd>
        <dt>Duration</dt><dd>${dur(c.duration_ms)}</dd>
        <dt>Tokens</dt><dd class="num">${num(c.input_tokens + c.cache_read_tokens + c.cache_write_tokens, 0)} in · ${num(c.output_tokens, 0)} out · ${num(c.thinking_tokens, 0)} thinking</dd>
        <dt>Cost</dt><dd class="num">${usd(c.cost_usd, 5)}</dd>
      </dl>
      ${c.error ? html`<div class="section-title">Error</div><pre class="code">${c.error}</pre>` : ""}
      <div class="section-title">Output</div>${out ? json(out) : html`<div class="muted">No output</div>`}
      <div class="section-title">Prompt received (after access control)</div>
      <pre class="code light">${c.prompt}</pre>
      <div class="section-title">System prompt</div>
      <pre class="code light">${c.system_prompt}</pre>`);
  } catch (e) { d.set(html`<div class="empty">${e.message}</div>`); }
}

export function mathTable(m) {
  if (!m) return "";
  const rows = [
    ["Entry / stop / target (USDT)", `${price(m.entry_usdt)} / ${price(m.stop_usdt)} / ${price(m.target_usdt)}`],
    ["Stop / target distance", `−${m.stop_pct}% / +${m.target_pct}% (R:R ${m.reward_risk})`],
    ["ATR multiples", `stop ${m.stop_in_atr}× · target ${m.target_in_atr}× (ATR ${m.atr_pct_1h}%/h)`],
    ["Break-even win rate (stop-only, after fees)", m.break_even_stop_only ? pct(m.break_even_stop_only * 100, 1).replace("+", "") : "—"],
    [`Monte Carlo (${m.mc_paths} paths, ${m.horizon_hours}h)`, `target first ${(m.mc_prob_target_first * 100).toFixed(1)}% · stop first ${(m.mc_prob_stop_first * 100).toFixed(1)}% · neither ${(m.mc_prob_neither * 100).toFixed(1)}%`],
    ["Driftless Monte Carlo", `target first ${(m.mc_prob_target_first_driftless * 100).toFixed(1)}%`],
    [`Historical back-test (${m.hist_samples} starts)`, `target first ${(m.hist_prob_target_first * 100).toFixed(1)}% · stop first ${(m.hist_prob_stop_first * 100).toFixed(1)}%`],
    ["Expected value", `simulated ${pct(m.ev_pct_mc)} · historical ${pct(m.ev_pct_hist)}`],
    ["Kelly fraction", `${m.kelly_fraction} (half-Kelly ${m.half_kelly})`],
    ["1-day VaR95 / ES95", `${m.var95_1d_pct}% / ${m.es95_1d_pct}%`],
    ["Volatility", `${m.hourly_vol_pct}%/h · ${m.daily_vol_pct}%/day · drift ${pct(m.drift_pct_per_day)}/day`],
    ["Z-score vs EMA50 · autocorr", `${m.zscore_vs_ema50} · ${m.autocorr_lag1}`],
    [`Similar setups (${m.setup_samples})`, `target first ${((m.setup_prob_target_first || 0) * 100).toFixed(1)}% vs baseline ${((m.baseline_prob_target_first || 0) * 100).toFixed(1)}% · EV ${pct(m.setup_ev_pct)}`],
    ["Pattern", m.setup_match || "—"],
    ...(m.research_target_usdt ? [["Research target plausibility", `${price(m.research_target_usdt)} (${pct(m.target_upside_pct)}, ${m.target_in_sigmas}σ) · reach MC ${((m.mc_prob_reach_research_target || 0) * 100).toFixed(0)}% / hist ${((m.hist_prob_reach_research_target || 0) * 100).toFixed(0)}%`]] : []),
  ];
  return html`<div class="row" style="margin-bottom:8px">${statusBadge(m.mechanical_signal, "Mechanical: " + titleCase(m.mechanical_signal))}<span class="small text-2">${m.mechanical_reason}</span></div>
    <dl class="kv small">${rows.map(([k, v]) => html`<dt>${k}</dt><dd class="num">${v}</dd>`)}</dl>`;
}

export function openProposal(p) {
  const steps = p.approvals || [];
  openDrawer({
    title: `Proposal #${p.id} · ${p.action} ${p.coin}`, wide: true,
    body: html`
      <div class="row wrap">${sideBadge(p.action)} ${statusBadge(p.status)} <a class="badge outline" href="#/cycles/${p.cycle_id}">Cycle #${p.cycle_id}</a>
        ${p.forecast_id ? html`<a class="badge outline" href="#/panel/${p.forecast_id}">Forecast #${p.forecast_id}</a>` : ""}${p.origin === "systematic" ? html`<span class="badge info">Systematic sleeve</span>` : ""}</div>
      ${p.status_reason ? html`<p class="text-2 small">${p.status_reason}</p>` : ""}
      <div class="mt-s"><a class="btn sm primary" href="#/lifecycle/${p.id}">${icon("layers")} Full trade lifecycle</a></div>
      <div class="section-title">Approval chain</div>${chainView(steps, { showPending: true })}
      <div class="mt">${steps.map((a) => html`<div class="memo" style="padding:10px 0">
          ${avatar(a.agent_id, "sm")}
          <div><div class="m-head"><b>Step ${a.step} · ${a.role}</b> ${statusBadge(a.decision)} <span class="badge sm">${a.model === "deterministic" ? "Deterministic" : modelLabel(a.model)}</span>
            ${p.action === "BUY" ? html`<span class="num small">${inr(a.size_inr)}</span>` : ""}<span class="muted small">${dateTime(a.ts)}</span></div>
          <div class="m-body">${a.comment}</div></div></div>`)}</div>
      <div class="section-title">Proposal</div>
      <dl class="kv">
        ${p.action === "BUY" ? html`
          <dt>Requested → final</dt><dd class="num">${inr(p.size_inr)} → <b>${inr(p.final_size_inr || p.current_size_inr)}</b></dd>
          <dt>Entry / stop / target</dt><dd class="num">${price(p.entry_usdt)} / ${price(p.stop_usdt)} / ${price(p.target_usdt)} USDT</dd>
          <dt>Reward : risk</dt><dd class="num">${p.reward_risk}</dd>
          <dt>Target-first probability</dt><dd class="num">${(p.win_probability * 100).toFixed(0)}% · break-even ${(p.break_even_prob * 100).toFixed(0)}% with time exits, ${(p.break_even_stop_only * 100).toFixed(0)}% if every miss were a stop (both after fees)</dd>
          ${p.consensus ? html`<dt>Forecast consensus</dt><dd class="num">target ${Math.round(p.consensus.p_target * 100)}% · stop ${Math.round(p.consensus.p_stop * 100)}% · time exit ${Math.round(p.consensus.p_timeout * 100)}% at ${pct(p.consensus.timeout_return_pct)} → EV ${pct(p.consensus.ev_pct)}</dd>` : ""}
          <dt>Expected value</dt><dd class="num">${pct(p.ev_pct)} per trade</dd>
          <dt>Loss at stop</dt><dd class="num">${inr2(p.risk_inr)}</dd>` : html`<dt>Sell fraction</dt><dd>${(p.sell_fraction * 100).toFixed(0)}% (~${inr(p.current_size_inr)})</dd>`}
        <dt>Horizon</dt><dd>${p.time_horizon || "—"}</dd>
        <dt>Rationale</dt><dd>${p.rationale}</dd>
      </dl>
      ${p.research ? html`<div class="section-title">Research case</div><dl class="kv small"><dt>Target</dt><dd class="num">${price(p.research.target_usdt)} USDT (${inr(p.research.target_inr)}, ${pct(p.research.upside_pct)} in ${p.research.horizon_hours || "—"}h)</dd><dt>Evidence</dt><dd>${(p.research.evidence || []).join(" · ") || "—"}</dd></dl>` : ""}
      ${p.math ? html`<div class="section-title">Math desk (mechanical view)</div>${mathTable(p.math)}` : ""}
      ${p.sizing ? html`<div class="section-title">Position-sizing calculator</div><dl class="kv small">
        <dt>Risk budget ÷ loss per unit</dt><dd class="num">${inr(p.sizing.risk_budget_inr)} ÷ ${inr2(p.sizing.loss_per_unit_inr)} = ${Number(p.sizing.qty_by_risk).toPrecision(6)} units = ${inr(p.sizing.size_by_risk_inr)}</dd>
        <dt>Half-Kelly / vol target / cap</dt><dd class="num">${inr(p.sizing.size_half_kelly_inr)} / ${inr(p.sizing.size_vol_target_inr)} / ${inr(p.sizing.position_cap_inr)}</dd>
        <dt>Recommended</dt><dd class="num"><b>${inr(p.sizing.recommended_inr)}</b> (${p.sizing.binding_constraint}) · PM asked ${inr(p.sizing.proposed_inr)}</dd></dl>` : ""}
      ${p.risk_impact ? html`<div class="section-title">Risk impact</div><dl class="kv small">
        ${p.action === "BUY" ? html`<dt>Loss at stop / gap</dt><dd class="num">${inr2(p.risk_impact.loss_at_stop_inr)} (${p.risk_impact.loss_at_stop_pct_equity}% of equity) / ${inr2(p.risk_impact.gap_loss_inr)}</dd>` : ""}
        <dt>Book VaR95 (1 day)</dt><dd class="num">${inr(p.risk_impact.book_var95_before_inr)} → ${inr(p.risk_impact.book_var95_after_inr)} (${p.risk_impact.book_var95_after_pct_equity}%) · marginal ${inr(p.risk_impact.marginal_var_inr)}</dd>
        <dt>Correlation / beta</dt><dd class="num">${p.risk_impact.corr_with_book} / ${p.risk_impact.beta_to_btc}</dd>
        <dt>Stress BTC −10% / all −20%</dt><dd class="num">${inr(p.risk_impact.stress_btc_minus10_inr)} / ${inr(p.risk_impact.stress_all_minus20_inr)}</dd></dl>` : ""}
      <div class="section-title">Hard limits & policy checks</div>${checksList(p.checks)}
      ${p.risk_notes?.length ? html`<div class="section-title">Risk analysts</div><ul class="list-plain small">${p.risk_notes.map((n) => html`<li>${n}</li>`)}</ul>` : ""}
    `,
  });
}

export async function openAgent(id) {
  const a = org.agents[id];
  if (!a) return;
  const d = openDrawer({ title: a.name, body: html`<div class="skeleton" style="height:240px"></div>` });
  const detail = await api(`/agents/${id}`).catch(() => null);
  const v = detail?.agent || a;
  const mgr = org.agents[v.reports_to];
  d.set(html`
    <div class="row">${avatar(id, "lg")}<div><div class="bold" style="font-size:16px">${v.name}</div><div class="text-2">${v.title} · ${org.depts[v.dept]?.name}</div>
      <div class="row mt-s">${modelBadge(v)} ${statusBadge(v.state?.state || "idle")}${v.approver ? html`<span class="badge warn sm">Approver</span>` : ""}${v.final_decision ? html`<span class="badge danger sm">Final money decision</span>` : ""}</div></div></div>
    <p class="text-2">${v.description}</p>
    <dl class="kv">
      <dt>Reports to</dt><dd>${mgr ? agentLink(mgr.id) : "— (top of the firm)"}</dd>
      <dt>Direct reports</dt><dd>${(v.direct_reports || []).length ? html`<div class="row wrap">${v.direct_reports.map((r) => agentLink(r))}</div>` : "None"}</dd>
      <dt>Reporting line</dt><dd class="small">${(v.chain || []).map((c, i) => html`${i ? " › " : ""}${agentName(c)}`)}</dd>
      ${v.kind === "llm" ? html`<dt>AI calls</dt><dd class="num">${v.stats?.calls || 0} · ${usd(v.stats?.cost_usd || 0, 4)} · avg ${dur(v.stats?.avg_ms)}</dd>` : ""}
      <dt>Evidence folder</dt><dd class="mono small">${v.evidence_dir}</dd>
    </dl>
    <div class="section-title">Data clearance (${v.scopes.length} scopes)</div>
    <div class="row wrap">${v.scopes.map((s) => html`<span class="chip scope ${org.scopes[s]?.sensitivity || ""}" title="${org.scopes[s]?.description || ""}">${s}</span>`)}</div>
    ${v.last_work ? html`<div class="section-title">Latest work · ${dateTime(v.last_work.ts)}</div><div class="small"><b>${v.last_work.task}</b><div class="text-2">${v.last_work.summary}</div></div>` : ""}
    <div class="row mt"><a class="btn primary" href="#/agents/${id}">${icon("users")} Full profile</a><a class="btn" href="#/evidence?as=${id}">${icon("folder")} Evidence folder</a></div>`);
}
