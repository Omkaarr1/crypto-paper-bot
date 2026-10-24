import { html, api, kpi, card, agentLink, statusBadge, dateTime, dur, usd, empty, debounce, modelLabel, num, org, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { openCall } from "./common.js";

let agent = "";

export async function render(ctx) {
  const pages = () => pager((before) => pageQuery(`/llm-calls${agent ? `?agent=${agent}` : ""}`, before));
  let p = pages(), ov;
  const load = async (animate) => {
    [, ov] = await Promise.all([p.items.length ? p.refresh() : p.first(), api("/overview")]);
    show(animate);
  };
  const show = (animate) => {
    const calls = p.items, t = ov.usage_today, all = ov.usage_all;
    ctx.set(html`
      <div class="kpis anim" style="grid-template-columns:repeat(5,minmax(0,1fr))">
        ${kpi({ label: "Calls today", value: t.calls, delta: `${all.calls} all time`, ico: "brain" })}
        ${kpi({ label: "Spend today", value: usd(t.cost_usd, 3), delta: ov.budget_usd > 0 ? `budget ${usd(ov.budget_usd, 2)}/day` : "no daily limit", ico: "wallet", color: "#f59e0b" })}
        ${kpi({ label: "Spend all time", value: usd(all.cost_usd, 3), delta: Object.entries(all.by_model || {}).map(([m, n]) => `${modelLabel(m)} ×${n}`).join(" · ") || "—", ico: "chart", color: "#8b5cf6" })}
        ${kpi({ label: "Avg latency", value: dur(t.avg_ms || all.avg_ms), delta: `effort ${ov.effort}`, ico: "clock", color: "#0ea5e9" })}
        ${kpi({ label: "Errors today", value: t.errors, delta: `${all.errors} all time`, ico: "alert", color: "var(--danger)" })}
      </div>
      <div class="mt anim">${card("Every Claude Code call", calls.length ? html`<div class="table-wrap"><table class="t">
        <thead><tr><th>#</th><th>When</th><th>Agent</th><th>Task</th><th>Stage</th><th>Model</th><th class="num">Duration</th><th class="num">In</th><th class="num">Out</th><th class="num">Thinking</th><th class="num">Cost</th><th>Status</th></tr></thead>
        <tbody>${calls.map((c) => html`<tr class="clickable" data-call="${c.id}"><td class="muted">${c.id}</td><td class="nowrap">${dateTime(c.ts)}</td><td>${agentLink(c.agent_id)}</td><td class="small">${c.task}</td>
          <td><span class="badge sm">${c.stage}</span></td><td>${modelLabel(c.model)}</td><td class="num">${dur(c.duration_ms)}</td>
          <td class="num">${num(c.input_tokens + c.cache_read_tokens + c.cache_write_tokens, 0)}</td><td class="num">${num(c.output_tokens, 0)}</td><td class="num">${num(c.thinking_tokens, 0)}</td>
          <td class="num">${usd(c.cost_usd, 4)}</td><td>${statusBadge(c.status)}</td></tr>`)}</tbody></table></div>` : empty("No AI calls yet", "", "brain"),
        { flush: true, sub: "click a row to see the exact gated prompt, system prompt and output",
          actions: html`<select class="input" id="agent"><option value="">All agents</option>${org.list.filter((a) => a.kind === "llm").map((a) => html`<option value="${a.id}" ${agent === a.id ? "selected" : ""}>${a.name}</option>`)}</select>` })}${moreButton(p)}</div>`, { animate });
    ctx.el.querySelectorAll("[data-call]").forEach((r) => (r.onclick = () => openCall(r.dataset.call)));
    ctx.el.querySelector("#agent").onchange = (e) => { agent = e.target.value; p = pages(); load(false); };
    bindMore(ctx.el, p, () => show(false));
  };
  await load(true);
  const refresh = debounce(() => load(false), 2500);
  ctx.on((m) => { if (m.type === "llm") refresh(); });
}
