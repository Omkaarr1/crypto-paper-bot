import { html, api, icon, kpi, card, avatar, agentLink, org, ago, empty, debounce, titleCase } from "../ui.js";

let showGrants = false;

function view(a) {
  const byScope = Object.fromEntries(a.scopes.map((s) => [s.id, 0]));
  a.matrix.forEach((r) => r.scopes.forEach((s) => (byScope[s] = (byScope[s] || 0) + 1)));
  const log = showGrants ? a.log : a.denials;
  return html`
  <div class="kpis anim" style="grid-template-columns:repeat(4,minmax(0,1fr))">
    ${kpi({ label: "Data scopes", value: a.scopes.length, delta: "classified public / internal / restricted", ico: "layers" })}
    ${kpi({ label: "Agents under control", value: a.matrix.length, delta: "every prompt passes the gate", ico: "users", color: "#0ea5e9" })}
    ${kpi({ label: "Sections granted", value: a.granted_total.toLocaleString("en-IN"), delta: "since start", ico: "checkCircle", color: "var(--success)" })}
    ${kpi({ label: "Sections withheld", value: a.denied_total.toLocaleString("en-IN"), delta: "outside the agent's clearance", ico: "lock", color: "var(--danger)" })}
  </div>
  <div class="card mt anim" style="padding:14px 18px"><div class="small text-2">
    ${icon("shield", 'style="width:15px;height:15px;vertical-align:-3px;color:var(--primary)"')}
    <b>How the restriction works:</b> AI agents run through Claude Code with <b>every tool disabled</b> inside an empty per-agent sandbox, so they cannot read files, browse or run commands. The only information an agent receives is the prompt the access gate builds, and the gate includes a section only if the agent's role is cleared for that scope. Memos only travel along reporting lines, tasks only flow downward, and evidence folders are visible only to the owner and to higher posts.</div></div>

  <div class="grid g-1-2 mt anim">
    ${card("Scope catalogue", html`<div class="stack" style="gap:10px">${a.scopes.map((s) => html`<div>
      <div class="row"><span class="chip scope ${s.sensitivity}">${s.id}</span><span class="spacer"></span><span class="tiny muted">${byScope[s.id] || 0} agent(s)</span></div>
      <div class="small text-2" style="margin-top:3px"><b>${s.name}.</b> ${s.description}</div></div>`)}</div>`)}
    ${card("Clearance matrix", html`<div class="table-wrap" style="max-height:760px">
      <table class="matrix"><thead><tr><th style="text-align:left;padding-left:12px">Agent</th>${a.scopes.map((s) => html`<th class="rot"><div>${s.id}</div></th>`)}</tr></thead>
      <tbody>${org.deptList.map((d) => html`${a.matrix.filter((r) => r.dept === d.id).map((r) => html`<tr>
        <td class="name"><span class="row" style="gap:6px"><span class="dot" style="background:${d.color}"></span><a href="#/agents/${r.agent}">${r.name}</a></span></td>
        ${a.scopes.map((s) => html`<td><div class="cell ${r.scopes.includes(s.id) ? "yes " + s.sensitivity : ""}" title="${r.name} · ${s.id}: ${r.scopes.includes(s.id) ? "granted" : "no access"}"></div></td>`)}</tr>`)}`)}</tbody></table></div>
      <div class="legend mt"><span><i style="background:#c7f0de"></i>public</span><span><i style="background:#cfe6fb"></i>internal</span><span><i style="background:#fcd2d2"></i>restricted</span><span><i style="background:var(--surface-3)"></i>no access</span></div>`, { sub: "rows: agents · columns: data scopes" })}
  </div>

  <div class="mt anim">${card(showGrants ? "Access log" : "Withheld-data log", log.length ? html`<div class="table-wrap" style="max-height:480px"><table class="t">
    <thead><tr><th>When</th><th>Agent</th><th>Scope</th><th>Decision</th><th>While doing</th><th>Cycle</th></tr></thead>
    <tbody>${log.map((e) => html`<tr><td class="nowrap small">${ago(e.ts)}</td><td>${agentLink(e.agent)}</td><td><span class="chip scope ${org.scopes[e.scope]?.sensitivity || ""}">${e.scope}</span></td>
      <td>${e.granted ? html`<span class="badge success sm">granted</span>` : html`<span class="badge danger sm">${icon("lock", 'style="width:10px;height:10px"')} withheld</span>`}</td><td class="small text-2">${e.purpose}</td><td class="num">${e.cycle_id || "—"}</td></tr>`)}</tbody></table></div>`
    : empty("No access attempts yet", "", "lock"), { flush: true, actions: html`<div class="tabs"><button class="tab ${!showGrants ? "active" : ""}" data-g="0">Withheld</button><button class="tab ${showGrants ? "active" : ""}" data-g="1">All</button></div>` })}</div>`;
}

export async function render(ctx) {
  const load = async (animate) => {
    ctx.set(view(await api("/access")), { animate });
    ctx.el.querySelectorAll("[data-g]").forEach((b) => (b.onclick = () => { showGrants = b.dataset.g === "1"; load(false); }));
  };
  await load(true);
  const refresh = debounce(() => load(false), 4000);
  ctx.on((m) => { if (m.type === "llm") refresh(); });
}
