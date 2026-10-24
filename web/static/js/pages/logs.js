import { html, api, icon, card, agentLink, statusBadge, dateTime, empty, org, openDrawer, json, debounce, PAGE } from "../ui.js";
import { openCall, evidenceLink } from "./common.js";

const LEVELS = ["debug", "info", "success", "warn", "error"];
let levels = new Set(["info", "success", "warn", "error"]);
let dept = "", agent = "", q = "", live = true;

function row(e, isNew = false) {
  return html`<tr class="${e.data ? "clickable" : ""} ${isNew ? "flash" : ""}" data-ev="${e.id}">
    <td class="nowrap small muted">${dateTime(e.ts)}</td><td>${statusBadge(e.level === "info" ? "" : e.level === "debug" ? "" : e.level, e.level)}</td>
    <td><span class="badge sm outline">${e.kind}</span></td><td class="nowrap">${e.agent_id ? agentLink(e.agent_id) : html`<span class="muted">—</span>`}</td>
    <td class="small">${e.message}${e.cycle_id ? html` <span class="muted">· cycle ${e.cycle_id}</span>` : ""}</td></tr>`;
}

export async function render(ctx) {
  let events = [];
  const qs = (extra = {}) => {
    const p = new URLSearchParams({ limit: String(PAGE), level: [...levels].join(","), ...extra });
    if (dept) p.set("dept", dept);
    if (agent) p.set("agent", agent);
    if (q) p.set("q", q);
    return p.toString();
  };
  const load = async (animate) => {
    events = await api(`/events?${qs()}`);
    ctx.set(html`
      <div class="card anim" style="padding:12px 16px"><div class="row wrap">
        <div class="tabs">${LEVELS.map((l) => html`<button class="tab ${levels.has(l) ? "active" : ""}" data-level="${l}">${l}</button>`)}</div>
        <select class="input" id="dept"><option value="">All departments</option>${org.deptList.map((d) => html`<option value="${d.id}" ${dept === d.id ? "selected" : ""}>${d.name}</option>`)}</select>
        <select class="input" id="agent"><option value="">All agents</option>${org.list.map((a) => html`<option value="${a.id}" ${agent === a.id ? "selected" : ""}>${a.name}</option>`)}</select>
        <div class="search">${icon("search")}<input class="input" id="q" placeholder="Search messages…" value="${q}"></div>
        <span class="spacer"></span>
        <button class="btn sm ${live ? "primary" : ""}" id="live">${live ? html`<span class="dot live" style="background:#fff"></span> Live tail` : "Paused"}</button>
      </div></div>
      <div class="mt anim">${card(null, events.length ? html`<div class="table-wrap"><table class="t"><thead><tr><th>Time</th><th>Level</th><th>Kind</th><th>Agent</th><th>Message</th></tr></thead>
        <tbody id="rows">${events.map((e) => row(e))}</tbody></table></div>
        ${events.length >= PAGE ? html`<div class="center" style="padding:12px"><button class="btn sm" id="more">Load ${PAGE} older</button></div>` : ""}` : empty("No log entries match", "", "terminal"), { flush: true })}</div>`, { animate });
    bind();
  };
  const bind = () => {
    const el = ctx.el;
    el.querySelectorAll("[data-level]").forEach((b) => (b.onclick = () => { levels.has(b.dataset.level) ? levels.delete(b.dataset.level) : levels.add(b.dataset.level); if (!levels.size) levels.add("info"); load(false); }));
    el.querySelector("#dept").onchange = (e) => { dept = e.target.value; load(false); };
    el.querySelector("#agent").onchange = (e) => { agent = e.target.value; load(false); };
    const qi = el.querySelector("#q");
    qi.oninput = debounce(() => { q = qi.value; load(false).then(() => { const n = ctx.el.querySelector("#q"); n.focus(); n.setSelectionRange(q.length, q.length); }); }, 350);
    el.querySelector("#live").onclick = () => { live = !live; load(false); };
    el.querySelector("#more")?.addEventListener("click", async () => {
      const older = await api(`/events?${qs({ before: String(events[events.length - 1].id) })}`);
      events.push(...older);
      if (older.length < PAGE) el.querySelector("#more")?.remove();
      el.querySelector("#rows").insertAdjacentHTML("beforeend", older.map((e) => String(row(e))).join(""));
      bindRows();
    });
    bindRows();
  };
  const bindRows = () => ctx.el.querySelectorAll("[data-ev]").forEach((r) => (r.onclick = () => {
    const e = events.find((x) => x.id == r.dataset.ev);
    if (!e?.data) return;
    const d = e.data;
    openDrawer({ title: `Log entry #${e.id}`, body: html`<p>${e.message}</p>
      <div class="row wrap">${d.llm_call_id ? html`<button class="btn sm" id="oc">${icon("brain")} Open AI call</button>` : ""}${d.evidence ? evidenceLink(d.evidence) : ""}${d.dossier ? evidenceLink(d.dossier, "Cycle dossier") : ""}
        ${d.proposal_id ? html`<a class="btn sm" href="#/approvals">Proposal #${d.proposal_id}</a>` : ""}</div>
      <div class="section-title">Data</div>${json(d)}` }).el.querySelector("#oc")?.addEventListener("click", () => openCall(d.llm_call_id));
  }));
  await load(true);
  ctx.on((m) => {
    if (!live || m.type !== "event") return;
    const e = m.data;
    if (!levels.has(e.level) || (dept && e.dept !== dept) || (agent && e.agent_id !== agent) || (q && !e.message.toLowerCase().includes(q.toLowerCase()))) return;
    events.unshift(e);
    const rows = ctx.el.querySelector("#rows");
    if (rows) { rows.insertAdjacentHTML("afterbegin", String(row(e, true))); bindRows(); }
  });
}
