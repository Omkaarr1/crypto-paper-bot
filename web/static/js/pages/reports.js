import { html, api, card, avatar, agentLink, agentName, statusBadge, dateTime, empty, md, titleCase, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { openCall } from "./common.js";

let kind = "";
let selected = null;

const KINDS = [["", "All"], ["performance", "Performance"], ["audit", "Audit"], ["investor", "Investor"], ["ceo", "CEO letter"], ["board", "Board"], ["review", "Post-trade reviews"], ["loss_audit", "Loss audits"]];

function reader(r) {
  if (!r) return card(null, empty("Select a report", "Reports are written every few cycles; post-trade reviews after every closed trade.", "report"));
  return html`<div class="card" style="padding:22px 26px">
    <div class="row wrap">${avatar(r.agent_id)}<div><div class="bold">${agentName(r.agent_id)}</div><div class="small muted">${dateTime(r.ts)}${r.cycle_id ? ` · cycle ${r.cycle_id}` : ""}</div></div>
      <span class="spacer"></span><span class="badge">${titleCase(r.kind)}</span>${r.rating ? statusBadge(r.rating.length === 1 ? (r.rating <= "B" ? "approve" : r.rating === "C" ? "hold" : "reject") : r.rating, r.rating.length === 1 ? "Grade " + r.rating : titleCase(r.rating)) : ""}
      ${r.llm_call_id ? html`<button class="btn sm" data-call="${r.llm_call_id}">AI call</button>` : ""}</div>
    <h2 style="margin:18px 0 4px;font-size:21px;letter-spacing:-.015em">${r.title}</h2>
    ${r.headline ? html`<div class="text-2" style="font-size:15px">${r.headline}</div>` : ""}
    ${r.bullets?.length ? html`<div class="card mt" style="padding:12px 16px;background:var(--surface-2)"><ul class="list-plain">${r.bullets.map((b) => html`<li>${b}</li>`)}</ul></div>` : ""}
    <div class="mt">${md(r.body)}</div>
    ${r.findings?.length ? html`<div class="section-title">Audit findings</div><table class="t"><thead><tr><th>Severity</th><th>Area</th><th>Finding</th><th>Recommendation</th></tr></thead>
      <tbody>${r.findings.map((f) => html`<tr><td>${statusBadge(f.severity === "high" ? "reject" : f.severity === "medium" ? "hold" : "info", titleCase(f.severity))}</td><td>${f.area}</td><td class="small">${f.finding}</td><td class="small">${f.recommendation}</td></tr>`)}</tbody></table>` : ""}
  </div>`;
}

export async function render(ctx) {
  const pages = () => pager((before) => pageQuery(`/reports${kind ? `?kind=${kind}` : ""}`, before));
  let p = pages();
  const load = async (animate) => {
    await (p.items.length ? p.refresh() : p.first());
    show(animate);
  };
  const show = (animate) => {
    const reports = p.items;
    if (!selected || !reports.find((r) => r.id === selected)) selected = reports[0]?.id ?? null;
    const cur = reports.find((r) => r.id === selected);
    ctx.set(html`
      <div class="tabs anim" style="margin-bottom:14px">${KINDS.map(([k, l]) => html`<button class="tab ${kind === k ? "active" : ""}" data-kind="${k}">${l}</button>`)}</div>
      <div class="grid g-1-2 anim">
        ${card(null, reports.length ? html`<ul class="feed scroll-y" style="max-height:calc(100vh - 220px)">${reports.map((r) => html`<li data-id="${r.id}" style="cursor:pointer;${r.id === selected ? "background:var(--primary-soft)" : ""}">
          ${avatar(r.agent_id, "sm")}<div style="min-width:0"><div class="msg bold">${r.title}</div><div class="meta">${titleCase(r.kind)} · ${agentName(r.agent_id)} · ${dateTime(r.ts)}</div>
          ${r.headline ? html`<div class="small text-2">${r.headline.slice(0, 110)}</div>` : ""}</div></li>`)}</ul>${moreButton(p)}` : empty("No reports yet", "", "report"), { flush: true })}
        <div>${reader(cur)}</div>
      </div>`, { animate });
    ctx.el.querySelectorAll("[data-kind]").forEach((b) => (b.onclick = () => { kind = b.dataset.kind; selected = null; p = pages(); load(false); }));
    ctx.el.querySelectorAll("[data-id]").forEach((li) => (li.onclick = () => { selected = Number(li.dataset.id); show(false); }));
    bindMore(ctx.el, p, () => show(false));
    ctx.el.querySelectorAll("[data-call]").forEach((b) => (b.onclick = () => openCall(b.dataset.call)));
  };
  await load(true);
  ctx.on((m) => { if (m.type === "report") load(false); });
}
