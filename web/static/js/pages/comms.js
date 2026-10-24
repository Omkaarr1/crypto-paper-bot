import { html, api, icon, card, avatar, agentLink, statusBadge, dateTime, ago, empty, org, titleCase, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { evidenceLink } from "./common.js";

let kind = "";
let agent = "";

const KINDS = [["", "All"], ["memo", "Upward memos"], ["bulletin", "Bulletins"], ["directive", "Directives"], ["alert", "Alerts"], ["task", "Tasks"], ["task_result", "Task results"], ["lesson", "Lessons"]];
const KIND_STYLE = { memo: "info", bulletin: "", directive: "primary", alert: "warn", task: "info", task_result: "success", lesson: "success" };

function memoRow(m, isNew = false) {
  return html`<div class="memo ${isNew ? "flash" : ""}">${avatar(m.from, "sm")}<div style="min-width:0">
    <div class="m-head">${agentLink(m.from)}<span class="muted">→</span>${m.to === "all" ? html`<span class="badge sm">Everyone</span>` : agentLink(m.to)}
      <span class="badge sm ${KIND_STYLE[m.kind] ?? ""}">${titleCase(m.kind)}</span>${m.coin ? html`<span class="badge sm outline">${m.coin}</span>` : ""}
      <span class="muted small">${dateTime(m.ts)}${m.cycle_id ? ` · cycle ${m.cycle_id}` : ""}</span></div>
    <div class="m-subj">${m.subject}</div><div class="m-body">${m.body}</div>
    ${m.ref && !m.ref.includes(":") ? html`<div class="mt-s">${evidenceLink(m.ref, "Evidence")}</div>` : ""}</div></div>`;
}

export async function render(ctx) {
  const pages = () => {
    const qs = new URLSearchParams();
    if (kind) qs.set("kind", kind);
    if (agent) qs.set("agent", agent);
    const q = qs.toString();
    return pager((before) => pageQuery(`/memos${q ? `?${q}` : ""}`, before));
  };
  let p = pages();
  const load = async (animate) => {
    await p.first();
    show(animate);
  };
  const show = (animate) => {
    const memos = p.items;
    ctx.set(html`
      <div class="card anim" style="padding:14px 18px"><div class="row wrap">
        <div class="small text-2" style="max-width:640px">Memos travel only along the reporting line (to your manager or someone below you); anything else is blocked. Bulletins, CEO directives, alerts and lessons go to everyone so the whole firm knows what is happening.</div>
        <span class="spacer"></span>
        <select class="input" id="agent"><option value="">All agents</option>${org.deptList.map((d) => html`<optgroup label="${d.name}">${org.list.filter((a) => a.dept === d.id).map((a) => html`<option value="${a.id}" ${agent === a.id ? "selected" : ""}>${a.name}</option>`)}</optgroup>`)}</select>
      </div><div class="tabs mt">${KINDS.map(([k, l]) => html`<button class="tab ${kind === k ? "active" : ""}" data-kind="${k}">${l}</button>`)}</div></div>
      <div class="mt anim">${card(null, memos.length ? html`<div id="memos">${memos.map((m) => memoRow(m))}</div>${moreButton(p)}` : empty("No messages", "", "mail"), { flush: true })}</div>`, { animate });
    ctx.el.querySelectorAll("[data-kind]").forEach((b) => (b.onclick = () => { kind = b.dataset.kind; p = pages(); load(false); }));
    ctx.el.querySelector("#agent").onchange = (e) => { agent = e.target.value; p = pages(); load(false); };
    bindMore(ctx.el, p, () => show(false));
  };
  await load(true);
  ctx.on((m) => {
    if (m.type !== "memo") return;
    const d = m.data;
    if ((kind && d.kind !== kind) || (agent && d.from !== agent && d.to !== agent)) return;
    const list = ctx.el.querySelector("#memos");
    if (list) list.insertAdjacentHTML("afterbegin", String(memoRow(d, true)));
  });
}
