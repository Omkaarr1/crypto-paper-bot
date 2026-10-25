import { html, api, icon, card, statusBadge, sideBadge, chainView, agentLink, avatar, agentName, inr, pct, price, dur, ago, dateTime, usd, empty, debounce,
  titleCase, json, cls, modelLabel, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { openCall, openProposal, mathTable } from "./common.js";

function list(cycles) {
  if (!cycles.length) return card(null, empty("No cycles yet", "The first cycle starts shortly after launch, or press “Run cycle now”.", "cycle"));
  return card("All trading cycles", html`<div class="table-wrap"><table class="t">
    <thead><tr><th>#</th><th>Started</th><th>Duration</th><th>Status</th><th>Trigger</th><th>Regime</th><th>Candidates</th><th>Ideas</th><th class="num">Forecasts</th><th class="num">Proposals</th><th class="num">Approved</th><th class="num">Executed</th><th class="num">Rules trades</th><th class="num">AI calls</th><th class="num">Cost</th></tr></thead>
    <tbody>${cycles.map((c) => html`<tr class="clickable" data-href="#/cycles/${c.id}">
      <td><b>#${c.id}</b></td><td class="nowrap">${dateTime(c.started_at)}</td><td class="num">${c.ended_at ? dur(new Date(c.ended_at) - new Date(c.started_at)) : html`<span class="badge primary sm">running</span>`}</td>
      <td>${statusBadge(c.status)}</td><td class="text-2">${c.trigger}</td><td>${c.regime ? statusBadge(c.regime === "risk_on" ? "approve" : c.regime === "risk_off" ? "reject" : "hold", titleCase(c.regime)) : "—"}</td>
      <td class="small">${(c.candidates || []).join(", ")}</td><td class="small">${(c.ideas || []).join(", ") || "—"}</td>
      <td class="num">${c.stats.forecasts}</td><td class="num">${c.stats.proposals}</td><td class="num">${c.stats.approved}</td><td class="num">${c.stats.executed}</td><td class="num">${c.stats.rules_trades || 0}</td>
      <td class="num">${c.stats.llm_calls}</td><td class="num">${usd(c.stats.cost_usd, 3)}</td></tr>`)}</tbody></table></div>`, { flush: true, sub: `${cycles.length} cycles` });
}

function stageOutput(s, d) {
  const o = s.output;
  if (!o) return "";
  switch (s.key) {
    case "market_data":
      return html`<div class="table-wrap"><table class="t"><thead><tr><th>Coin</th><th class="num">Price</th><th class="num">24h</th><th class="num">RSI</th><th>Trend 4h</th><th class="num">Score</th><th>Signal</th></tr></thead>
        <tbody>${(o.coins || []).map((c) => html`<tr><td><b>${c.coin}</b></td><td class="num">${price(c.price_usdt)}</td><td class="num ${cls(c.change_24h)}">${pct(c.change_24h)}</td><td class="num">${c.rsi}</td><td>${c.trend_4h}</td><td class="num">${c.score}</td><td>${c.signal}</td></tr>`)}</tbody></table></div>`;
    case "trend_desk":
      return html`${o.btc_regime ? html`<div class="small"><b>BTC regime:</b> ${o.btc_regime.holding} · <span class="text-2">${o.btc_regime.why}</span></div>` : ""}<div class="small text-2">${o.regime_text}</div>
        ${(o.actions || []).map((a) => html`<div class="small mt-s">${a}</div>`)}
        ${(o.skipped || []).map((a) => html`<div class="tiny muted mt-s">skipped: ${a}</div>`)}
        ${o.event_check ? html`<div class="small mt-s"><b>Event check:</b> <span class="text-2">${o.event_check.summary}</span></div>
          ${(o.event_check.results || []).filter((x) => x.decision === "veto" || x.decision === "exit" || x.voided).map((x) => html`<div class="tiny mt-s">${statusBadge(x.voided ? "hold" : "reject", x.voided ? "void" : x.decision)} ${x.coin} ${x.side} · ${x.voided || `${(x.category || "").replaceAll("_", " ")}: ${(x.evidence || [])[0] || ""}`}</div>`)}` : ""}
        ${o.veto_scorecard ? html`<div class="tiny muted mt-s">Veto scorecard: ${o.veto_scorecard.verdict}</div>` : ""}
        <div class="row wrap mt-s" style="gap:5px">${(o.signals || []).filter((x) => x.side !== "none").map((x) => html`<span class="chip" title="${x.why}">${x.coin} ${statusBadge(x.side === "long" ? "approve" : "reject", x.side)}</span>`)}</div>`;
    case "screening":
      return html`<div class="row wrap">${(o.candidates || []).map((c) => html`<span class="badge primary">${c}</span>`)}</div>`;
    case "research":
      return html`<div class="stack" style="gap:10px">${Object.entries(o).map(([name, v]) => html`<div><div class="small bold">${name} <span class="badge sm">${titleCase(v.market_regime)}</span></div>
        <div class="small text-2">${v.summary}</div>
        <div class="row wrap mt-s" style="gap:5px">${(v.views || []).map((x) => html`<span class="chip" title="${(x.key_points || []).join(" · ")}">${x.coin} ${statusBadge(x.stance === "bullish" ? "approve" : x.stance === "bearish" ? "reject" : "hold", x.stance)} p=${Math.round((x.p_target_first || 0) * 100)}%</span>`)}</div></div>`)}</div>`;
    case "synthesis":
      return html`<div class="small text-2">${o.summary}</div>
        ${(o.ideas || []).map((i) => html`<div class="card mt-s" style="padding:10px 12px"><div class="row"><b>${i.coin}</b><span class="badge sm">${i.direction}</span><span class="badge sm primary">conviction ${i.conviction}</span></div><div class="small mt-s">${i.thesis}</div><div class="tiny muted mt-s">Invalidation: ${i.invalidation}</div></div>`)}
        ${(o.position_reviews || []).length ? html`<div class="section-title">Position reviews</div>${o.position_reviews.map((p) => html`<div class="small"><b>${p.coin}</b> ${statusBadge(p.assessment)} ${p.reason}</div>`)}` : ""}
        ${(o.rejected || []).length ? html`<div class="section-title">Not pursued</div>${o.rejected.map((p) => html`<div class="small"><b>${p.coin}</b> <span class="text-2">${p.reason}</span></div>`)}` : ""}`;
    case "consensus":
      return html`<div class="table-wrap"><table class="t"><thead><tr><th>Coin</th><th class="num">Base</th><th class="num">Panel</th><th class="num">Consensus</th><th class="num">EV</th><th class="num">Confirm</th><th>Call</th></tr></thead>
        <tbody>${(o.forecasts || []).map((f) => html`<tr class="clickable" onclick="location.hash='#/panel/${f.id}'"><td><b>${f.coin}</b>${f.selected ? html` <span class="badge sm primary">idea</span>` : ""}</td><td class="num">${Math.round(f.base.p_target * 100)}%</td>
          <td class="num">${f.panel?.length ? Math.round(f.panel_p_target * 100) + "%" : "—"}</td><td class="num"><b>${Math.round(f.consensus.p_target * 100)}%</b></td>
          <td class="num ${f.consensus.ev_pct > 0 ? "up" : "down"}">${pct(f.consensus.ev_pct)}</td><td class="num">${f.confirm_passed}/${f.confirm_total}</td>
          <td>${statusBadge({ buy: "approve", watch: "hold", avoid: "reject", hold: "hold", exit: "reject" }[f.recommendation] || "", f.recommendation)}</td></tr>`)}</tbody></table></div>`;
    case "math":
      return html`<div class="grid g2">${Object.entries(o.sheets || {}).map(([coin, m]) => html`<div class="card" style="padding:12px 14px"><div class="bold" style="margin-bottom:6px">${coin}</div>${mathTable(m)}
        ${(o.math_analyst_views?.[coin] || []).map((v) => html`<div class="small mt-s">${statusBadge(v.mechanical_view)} <span class="text-2">${v.notes.join(" · ")}</span></div>`)}</div>`)}</div>`;
    case "portfolio":
      return html`<div class="small text-2">${o.summary}</div>`;
    case "risk": case "approval":
      return html`<div class="stack" style="gap:8px">${(d.proposals || []).map((p) => html`<div class="card" data-proposal="${p.id}" style="padding:10px 12px;cursor:pointer">
        <div class="row">${sideBadge(p.action)}<b>${p.coin}</b> <span class="muted small">#${p.id}</span>${statusBadge(p.status)}<span class="spacer"></span><span class="num small">${p.action === "BUY" ? inr(p.final_size_inr || p.current_size_inr) : ""}</span></div>
        <div class="mt-s">${chainView(p.approvals, { showPending: p.status === "proposed" })}</div>${p.status_reason ? html`<div class="tiny muted mt-s">${p.status_reason}</div>` : ""}</div>`)}</div>`;
    case "execution":
      return html`<div class="stack" style="gap:6px">${(Array.isArray(o) ? o : []).map((x) => html`<div class="small">${sideBadge(x.side)} <b>${x.coin}</b> ${Number(x.filled_qty).toPrecision(6)} @ ${inr(x.avg_price_inr)} · fee ${inr(x.fee_inr)} · slippage ${x.slippage_bps.toFixed(2)} bps ${statusBadge(x.status)}</div>`)}</div>`;
    default:
      return json(o);
  }
}

function detail(d) {
  const c = d.cycle;
  const durMs = (c.ended_at ? new Date(c.ended_at) : new Date()) - new Date(c.started_at);
  return html`
  <div class="card anim" style="padding:18px 20px">
    <div class="row wrap"><h2 style="margin:0;font-size:19px">Cycle #${c.id}</h2>${statusBadge(c.status)}<span class="badge">${c.trigger}</span>${c.regime ? html`<span class="badge">${titleCase(c.regime)}</span>` : ""}
      <span class="spacer"></span><a class="btn sm" href="#/evidence?path=${encodeURIComponent("board/ceo/_cycle-dossiers/cycle-" + String(c.id).padStart(6, "0") + ".md")}">${icon("file")} Cycle dossier</a></div>
    <div class="text-2 mt-s">${c.summary || "In progress…"}</div>
    <div class="row wrap mt" style="gap:28px">
      <div class="stat-mini"><span class="v">${dateTime(c.started_at)}</span><span class="l">started</span></div>
      <div class="stat-mini"><span class="v">${dur(durMs)}</span><span class="l">duration</span></div>
      <div class="stat-mini"><span class="v">${c.stats.llm_calls}</span><span class="l">AI calls</span></div>
      <div class="stat-mini"><span class="v">${usd(c.stats.cost_usd, 3)}</span><span class="l">AI cost</span></div>
      <div class="stat-mini"><span class="v">${c.stats.proposals} / ${c.stats.approved} / ${c.stats.executed}</span><span class="l">committee: proposed / approved / executed</span></div>
      <div class="stat-mini"><span class="v">${c.stats.rules_trades || 0}</span><span class="l">rules-book trades</span></div>
      <div class="stat-mini"><span class="v">${d.tasks.length}</span><span class="l">tasks assigned</span></div>
    </div>
    ${c.status === "running" ? html`<div class="progress indeterminate mt"><span></span></div>` : ""}
  </div>

  <div class="grid g-2-1 mt">
    <div class="stack anim">${c.stages.map((s, i) => html`<div class="card" style="--i:${i}">
      <div class="card-h"><span class="badge sm" style="min-width:24px;justify-content:center">${i + 1}</span><h3>${s.name}</h3>${statusBadge(s.status)}
        <div class="actions">${s.started_at && s.ended_at ? html`<span class="small muted">${dur(new Date(s.ended_at) - new Date(s.started_at))}</span>` : ""}</div></div>
      ${s.status !== "pending" ? html`<div class="card-b">
        <div class="small">${s.summary}</div>
        ${s.agent_ids.length ? html`<div class="row wrap mt-s" style="gap:6px">${s.agent_ids.map((a) => html`<a href="#/agents/${a}" title="${agentName(a)}">${avatar(a, "sm")}</a>`)}</div>` : ""}
        ${s.output && s.status === "done" ? html`<div class="mt">${stageOutput(s, d)}</div>` : ""}</div>` : ""}
    </div>`)}</div>
    <div class="stack anim">
      ${card("AI calls in this cycle", d.calls.length ? html`<ul class="feed scroll-y" style="max-height:420px">${d.calls.map((x) => html`<li class="clickable" data-call="${x.id}" style="cursor:pointer">${avatar(x.agent_id, "sm")}<div style="min-width:0"><div class="msg">${x.task}</div><div class="meta">${agentName(x.agent_id)} · ${modelLabel(x.model)} · ${dur(x.duration_ms)} · ${usd(x.cost_usd, 4)} ${x.status === "error" ? "· failed" : ""}</div></div></li>`)}</ul>` : empty("No AI calls"), { flush: true, sub: `${d.calls.length}` })}
      ${card("Tasks assigned", d.tasks.length ? html`${d.tasks.map((t) => html`<div class="memo">${avatar(t.from, "sm")}<div><div class="m-head">${agentLink(t.from)} → ${agentLink(t.to)} ${statusBadge(t.status)}</div><div class="small mt-s">${t.instruction}</div>${t.answer ? html`<div class="small text-2 mt-s"><b>Answer:</b> ${t.answer}</div>` : ""}</div></div>`)}` : empty("No tasks this cycle", "", "task"), { flush: true })}
      ${card("Communications", d.memos.length ? html`<div class="scroll-y" style="max-height:520px">${d.memos.map((m) => html`<div class="memo">${avatar(m.from, "sm")}<div><div class="m-head">${agentLink(m.from)}<span class="muted">→</span>${m.to === "all" ? html`<span class="badge sm">Everyone</span>` : agentLink(m.to)}<span class="badge sm">${m.kind}</span></div><div class="m-subj">${m.subject}</div><div class="m-body">${m.body.slice(0, 260)}</div></div></div>`)}</div>` : empty("No memos"), { flush: true, sub: `${d.memos.length}` })}
    </div>
  </div>`;
}

export async function render(ctx) {
  const id = ctx.params[0];
  const cycles = pager((before) => pageQuery("/cycles", before));
  const show = (animate) => {
    ctx.set(html`${list(cycles.items)}${moreButton(cycles)}`, { animate });
    ctx.el.querySelectorAll("[data-href]").forEach((r) => (r.onclick = () => (location.hash = r.dataset.href)));
    bindMore(ctx.el, cycles, () => show(false));
  };
  const load = async (animate) => {
    if (!id) {
      await (cycles.items.length ? cycles.refresh() : cycles.first());
      show(animate);
      return;
    }
    const d = await api(`/cycles/${id}`);
    ctx.setTitle(`Cycle #${id}`, html`<a href="#/cycles">Trading cycles</a>`);
    ctx.set(detail(d), { animate });
    ctx.el.querySelectorAll("[data-call]").forEach((r) => (r.onclick = () => openCall(r.dataset.call)));
    ctx.el.querySelectorAll("[data-proposal]").forEach((r) => (r.onclick = () => openProposal(d.proposals.find((p) => p.id == r.dataset.proposal))));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => {
    if (m.type === "cycle" && (!id || m.data.id == id)) refresh();
    if (id && ["proposal", "forecast", "task"].includes(m.type) && m.data.cycle_id == id) refresh();
  });
}
