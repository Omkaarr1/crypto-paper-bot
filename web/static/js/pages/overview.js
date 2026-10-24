import { html, api, icon, kpi, card, inr, inr2, sinr, pct, cls, ago, dateTime, empty, statusBadge, sideBadge, chainView, agentLink, org, deptColor,
  stateDot, debounce, usd, price, dur, pctPlain } from "../ui.js";
import { lineChart, bindCharts } from "../charts.js";
import { openProposal } from "./common.js";
import { livePnL } from "../livepnl.js";

let live; // the pinned live P&L card

let range = "1d";

const lvlIcon = { success: "checkCircle", error: "alert", warn: "alert", info: "info", debug: "info" };
export function feedItem(e, isNew = false) {
  return html`<li class="lvl-${e.level} ${isNew ? "new" : ""}"><div class="ico">${icon(lvlIcon[e.level] || "info")}</div>
    <div style="min-width:0"><div class="msg">${e.message}</div><div class="meta">${e.agent_id ? html`${org.agents[e.agent_id]?.name || e.agent_id} · ` : ""}${e.kind} · ${ago(e.ts)}</div></div></li>`;
}

export function stepper(cycle) {
  if (!cycle) return empty("No cycle has run yet", "The first cycle starts a few seconds after launch.", "cycle");
  return html`<ul class="stepper">${cycle.stages.map((s) => html`<li class="${s.status}">
    <div class="step-ico">${s.status === "done" ? icon("check") : s.status === "failed" ? icon("x") : s.status === "skipped" ? icon("minus") : ""}</div>
    <div style="min-width:0"><div class="step-name">${s.name}</div>${s.summary && s.status !== "pending" ? html`<div class="step-sum">${s.summary.length > 140 ? s.summary.slice(0, 140) + "…" : s.summary}</div>` : ""}</div></li>`)}</ul>`;
}

function view(ov, eq, events) {
  const m = ov.portfolio.metrics;
  const st = ov.status;
  const c = ov.last_cycle;
  const u = ov.usage_today;
  const budgetPct = ov.budget_usd > 0 ? Math.min(100, (u.cost_usd / ov.budget_usd) * 100) : 0;
  const positions = ov.portfolio.positions || [];
  const working = new Set(Object.values(org.agents).filter((a) => a.state?.state === "working").map((a) => a.id));
  return html`
  <div class="kpis anim">
    ${kpi({ label: "Equity", value: inr(m.equity), tween: m.equity, delta: html`${pct(m.total_return_pct)} since inception`, deltaCls: cls(m.total_return_pct), ico: "wallet" })}
    ${kpi({ label: "Total P&L", value: sinr(m.total_pnl), delta: html`realised ${sinr(m.realized)}`, deltaCls: cls(m.total_pnl), ico: "chart", color: m.total_pnl >= 0 ? "var(--success)" : "var(--danger)" })}
    ${kpi({ label: "Cash", value: inr(m.cash), tween: m.cash, delta: html`${pctPlain(100 - m.exposure_pct)} of equity`, ico: "layers", color: "#0ea5e9" })}
    ${kpi({ label: "Invested", value: inr(m.invested), tween: m.invested, delta: html`${m.open_positions} open position${m.open_positions === 1 ? "" : "s"} · unrealised ${sinr(m.unrealized)}`, deltaCls: cls(m.unrealized), ico: "target", color: "#8b5cf6" })}
    ${kpi({ label: "Win rate", value: m.closed_trades ? pctPlain(m.win_rate_pct, 0) : "—", delta: html`${m.closed_trades} closed trade${m.closed_trades === 1 ? "" : "s"} · max DD ${pctPlain(m.max_drawdown_pct)}`, ico: "checkCircle", color: "#10b981" })}
    ${kpi({ label: "AI today", value: html`${u.calls} calls`, delta: html`${usd(u.cost_usd, 3)} · avg ${dur(u.avg_ms)}`, ico: "brain", color: "#f59e0b" })}
  </div>

  <div class="grid g-2-1 mt anim">
    ${card("Equity curve", html`${lineChart(eq.map((p) => ({ t: p.ts, v: p.equity })), { height: 260, color: "#4f46e5", fmt: (v) => inr(v), baseline: m.starting_capital })}`, {
      sub: `Starting capital ${inr(m.starting_capital)}`,
      actions: html`<div class="tabs">${["1d", "7d", "all"].map((r) => html`<button class="tab ${range === r ? "active" : ""}" data-range="${r}">${r.toUpperCase()}</button>`)}</div>`,
    })}
    ${card(c ? html`Cycle #${c.id}` : "Trading cycle", html`
      <div class="row" style="margin-bottom:12px">${statusBadge(c?.status || "pending")}
        <span class="small text-2">${st.cycle_active ? "Running now" : st.paused ? "Schedule paused" : html`Next in <b class="num" data-countdown="${st.next_cycle_at}">${dur(new Date(st.next_cycle_at) - Date.now())}</b>`}</span>
        <span class="spacer"></span>${c ? html`<a class="btn sm" href="#/cycles/${c.id}">Details</a>` : ""}</div>
      ${st.cycle_active ? html`<div class="progress indeterminate" style="margin-bottom:14px"><span></span></div>` : ""}
      <div class="scroll-y" style="max-height:330px">${stepper(c)}</div>`, { sub: c ? dateTime(c.started_at) : "" })}
  </div>

  <div class="grid g2 mt anim">
    ${card("Live activity", html`<ul class="feed scroll-y" id="feed" style="max-height:380px">${events.length ? events.map((e) => feedItem(e)) : html`<li>${empty("No activity yet")}</li>`}</ul>`, { flush: true, actions: html`<a class="btn sm ghost" href="#/logs">All logs</a>` })}
    ${card("Company pulse", html`
      <div class="grid" style="grid-template-columns:repeat(auto-fill,minmax(170px,1fr));gap:10px">
        ${org.deptList.map((d) => {
          const members = org.list.filter((a) => a.dept === d.id);
          const active = members.filter((a) => working.has(a.id)).length;
          return html`<a class="card" href="#/departments/${d.id}" style="padding:10px 12px;text-decoration:none;color:inherit;border-left:3px solid ${d.color}">
            <div class="row"><b class="small">${d.short}</b><span class="spacer"></span>${active ? html`<span class="badge success sm">${active} active</span>` : html`<span class="muted tiny">${members.length}</span>`}</div>
            <div class="row wrap" style="gap:4px;margin-top:6px">${members.map((a) => html`<span data-agent-dot="${a.id}" title="${a.name}">${stateDot(a.state?.state)}</span>`)}</div></a>`;
        })}
      </div>
      <div class="section-title">AI spend today</div>
      <div class="row small"><span class="num">${usd(u.cost_usd, 3)} ${ov.budget_usd > 0 ? "of " + usd(ov.budget_usd, 2) : "· no daily limit"}</span><span class="spacer"></span><span class="muted">${u.calls} calls · ${u.errors} errors</span></div>
      ${ov.budget_usd > 0 ? html`<div class="progress ${budgetPct > 85 ? "danger" : budgetPct > 60 ? "warn" : ""} mt-s"><span style="width:${budgetPct}%"></span></div>` : ""}
      <div class="small muted mt-s">All ${ov.llm_agents} AI agents think with Claude Code · ${ov.model} · effort ${ov.effort}. Final money decisions: ${ov.final_model}.</div>`)}
  </div>

  <div class="grid g2 mt anim">
    ${card("Latest forecasts", ov.forecasts?.length ? html`<div class="stack" style="gap:8px">${ov.forecasts.slice(0, 5).map((f) => html`
      <a class="card" href="#/panel/${f.id}" style="padding:10px 14px;text-decoration:none;color:inherit">
        <div class="row"><b>${f.coin}</b>${statusBadge({ buy: "approve", watch: "hold", avoid: "reject", hold: "hold", exit: "reject" }[f.recommendation] || "", f.recommendation)}
          <span class="spacer"></span><span class="small text-2">base ${Math.round(f.base.p_target * 100)}% → consensus <b>${Math.round(f.consensus.p_target * 100)}%</b> · EV ${pct(f.consensus.ev_pct)} · ${f.confirm_passed}/${f.confirm_total}</span></div>
        <div class="scorebar mt-s"><div class="b" style="width:${f.consensus.p_target * 100}%"></div><div style="width:${f.consensus.p_timeout * 100}%;background:#cbd5e1"></div><div class="r" style="flex:1"></div></div>
      </a>`)}</div>` : empty("No forecasts yet", "The forecast panel scores every candidate each cycle.", "target"), { actions: html`<a class="btn sm ghost" href="#/panel">Panel</a>` })}
    ${card("Recent decisions", ov.proposals?.length ? html`<div class="stack" style="gap:10px">${ov.proposals.map((p) => html`
      <div class="card" data-proposal="${p.id}" style="padding:12px 14px;cursor:pointer">
        <div class="row">${sideBadge(p.action)}<b>${p.coin}</b>${statusBadge(p.status)}<span class="spacer"></span><span class="num small">${p.action === "BUY" ? inr(p.final_size_inr || p.current_size_inr) : (p.sell_fraction * 100).toFixed(0) + "%"}</span></div>
        <div class="mt-s">${chainView(p.approvals, { showPending: p.status === "proposed" })}</div>
      </div>`)}</div>` : empty("No proposals yet", "", "checkCircle"), { actions: html`<a class="btn sm ghost" href="#/approvals">All</a>` })}
  </div>

  <div class="mt anim">
    ${card("Open positions", positions.length ? html`<div class="table-wrap"><table class="t">
      <thead><tr><th>Coin</th><th class="num">Qty</th><th class="num">Avg entry</th><th class="num">Last</th><th class="num">Value</th><th class="num">Unrealised</th><th class="num">Stop / target</th><th>Held</th></tr></thead>
      <tbody>${positions.map((p) => html`<tr><td><b>${p.coin}</b></td><td class="num">${Number(p.qty).toPrecision(6)}</td><td class="num">${price(p.avg_entry_usdt)}</td><td class="num">${price(p.last_usdt)}</td>
        <td class="num">${inr(p.value_inr)}</td><td class="num ${cls(p.unrealized_inr)}">${sinr(p.unrealized_inr)} (${pct(p.unrealized_pct)})</td>
        <td class="num">${price(p.stop_usdt)} / ${price(p.target_usdt)}</td><td>${ago(p.opened_at).replace(" ago", "")}</td></tr>`)}</tbody></table></div>` : empty("No open positions", "The firm is fully in cash.", "wallet"), { flush: true, actions: html`<a class="btn sm ghost" href="#/portfolio">Portfolio</a>` })}
  </div>`;
}

export async function render(ctx) {
  live = livePnL();
  ctx.pin(live.node);
  let ov, eq, events;
  const load = async (animate) => {
    [ov, eq, events] = await Promise.all([api("/overview"), api(`/equity?range=${range}`), api("/events?limit=30&level=info,success,warn,error")]);
    ctx.set(view(ov, eq, events), { animate });
    bind();
  };
  const bind = () => {
    bindCharts(ctx.el, (v) => inr2(v));
    ctx.el.querySelectorAll("[data-range]").forEach((b) => (b.onclick = () => { range = b.dataset.range; load(false); }));
    ctx.el.querySelectorAll("[data-proposal]").forEach((el) => (el.onclick = () => openProposal(ov.proposals.find((p) => p.id == el.dataset.proposal))));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1800);
  ctx.on((m) => {
    if (m.type === "event" && m.data.level !== "debug") {
      const feed = ctx.el.querySelector("#feed");
      if (feed) {
        feed.insertAdjacentHTML("afterbegin", String(feedItem(m.data, true)));
        while (feed.children.length > 40) feed.lastChild.remove();
      }
    } else if (m.type === "agent") {
      const el = ctx.el.querySelector(`[data-agent-dot="${m.data.id}"] .dot`);
      if (el) el.className = `dot ${m.data.state.state}`;
    } else if (["cycle", "proposal", "forecast", "trade", "status"].includes(m.type)) {
      refresh();
    }
  });
  const timer = setInterval(() => {
    ctx.el.querySelectorAll("[data-countdown]").forEach((el) => (el.textContent = dur(new Date(el.dataset.countdown) - Date.now())));
  }, 1000);
  const slow = setInterval(() => load(false), 60000);
  render.cleanup = () => { clearInterval(timer); clearInterval(slow); };
}
export function destroy() { render.cleanup?.(); live?.destroy(); }
