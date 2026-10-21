import { html, api, icon, org, setOrg, card, agentLink, modelBadge, statusBadge, usd, dur, ago, empty, debounce, stateDot } from "../ui.js";
import { feedItem } from "./overview.js";

function grid() {
  return html`<div class="grid g3 anim">${org.deptList.map((d) => {
    const members = org.list.filter((a) => a.dept === d.id);
    const llm = members.filter((a) => a.kind === "llm").length;
    const calls = members.reduce((s, a) => s + (a.stats?.calls || 0), 0);
    const cost = members.reduce((s, a) => s + (a.stats?.cost_usd || 0), 0);
    const active = members.filter((a) => a.state?.state === "working").length;
    return html`<a class="card dept-card" href="#/departments/${d.id}" style="text-decoration:none;color:inherit">
      <div class="stripe" style="background:${d.color}"></div>
      <div class="row"><div class="avatar" style="background:${d.color}">${icon(d.icon === "chart" ? "chart" : d.icon, 'style="width:17px;height:17px"')}</div>
        <div><div class="bold">${d.name}</div><div class="small muted">Head: ${org.agents[d.head]?.name || "—"}</div></div>
        <span class="spacer"></span>${active ? html`<span class="badge success">${active} working</span>` : ""}</div>
      <p class="small text-2" style="min-height:40px">${d.description}</p>
      <div class="row" style="gap:20px">
        <div class="stat-mini"><span class="v">${members.length}</span><span class="l">agents</span></div>
        <div class="stat-mini"><span class="v">${llm}</span><span class="l">AI agents</span></div>
        <div class="stat-mini"><span class="v">${calls}</span><span class="l">AI calls</span></div>
        <div class="stat-mini"><span class="v">${usd(cost, 3)}</span><span class="l">spend</span></div>
      </div>
      <div class="row wrap mt-s" style="gap:4px">${members.map((a) => html`<span title="${a.name}">${stateDot(a.state?.state)}</span>`)}</div>
    </a>`;
  })}</div>`;
}

function detail(d, events) {
  const members = org.list.filter((a) => a.dept === d.id);
  return html`
  <div class="card anim" style="padding:18px 20px;border-top:3px solid ${d.color}">
    <div class="row"><div class="avatar lg" style="background:${d.color}">${icon(d.icon, 'style="width:22px;height:22px"')}</div>
      <div><h2 style="margin:0;font-size:19px">${d.name}</h2><div class="text-2">${d.description}</div></div>
      <span class="spacer"></span><a class="btn" href="#/evidence?as=${d.head}">${icon("folder")} Department evidence</a></div>
  </div>
  <div class="grid g-2-1 mt anim">
    ${card("Members", html`<div class="table-wrap"><table class="t">
      <thead><tr><th>Agent</th><th>Reports to</th><th>Engine</th><th>Status</th><th class="num">Calls</th><th class="num">Avg</th><th class="num">Cost</th><th>Latest work</th></tr></thead>
      <tbody>${members.map((a) => html`<tr><td>${agentLink(a.id)}<div class="tiny muted" style="margin-left:34px">${a.specialty || a.title}</div></td>
        <td>${a.reports_to ? agentLink(a.reports_to) : "—"}</td><td>${modelBadge(a)}</td><td>${statusBadge(a.state?.state || "idle")}</td>
        <td class="num">${a.stats?.calls || 0}</td><td class="num">${a.stats?.avg_ms ? dur(a.stats.avg_ms) : "—"}</td><td class="num">${usd(a.stats?.cost_usd || 0, 4)}</td>
        <td class="small text-2" style="max-width:280px">${a.last_work ? html`<b>${a.last_work.task}</b> · ${ago(a.last_work.ts)}<br>${a.last_work.summary.slice(0, 120)}` : "—"}</td></tr>`)}</tbody></table></div>`,
      { flush: true, sub: `${members.length} agents` })}
    ${card("Department activity", events.length ? html`<ul class="feed scroll-y" id="feed" style="max-height:560px">${events.map((e) => feedItem(e))}</ul>` : empty("No activity yet"), { flush: true })}
  </div>`;
}

export async function render(ctx) {
  const id = ctx.params[0];
  const load = async (animate) => {
    setOrg(await api("/org"));
    if (!id) { ctx.set(grid(), { animate }); return; }
    const d = org.depts[id];
    if (!d) { ctx.set(empty("Unknown department")); return; }
    ctx.setTitle(d.name, html`<a href="#/departments">Departments</a>`);
    const events = await api(`/events?dept=${id}&limit=60&level=info,success,warn,error`);
    ctx.set(detail(d, events), { animate });
  };
  await load(true);
  const refresh = debounce(() => load(false), 2500);
  ctx.on((m) => {
    if (m.type === "agent") {
      if (org.agents[m.data.id]) org.agents[m.data.id].state = m.data.state;
      refresh();
    }
  });
}
