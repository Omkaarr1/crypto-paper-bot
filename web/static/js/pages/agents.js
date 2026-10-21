import { html, api, icon, org, setOrg, avatar, modelBadge, statusBadge, agentLink, agentName, card, usd, dur, ago, dateTime, empty, debounce, stateDot,
  modelLabel, titleCase, md } from "../ui.js";
import { openCall, evidenceLink } from "./common.js";

let filter = { dept: "", kind: "", q: "" };
let tab = "calls";

function list() {
  const q = filter.q.toLowerCase();
  const agents = org.list.filter((a) => (!filter.dept || a.dept === filter.dept) && (!filter.kind || a.kind === filter.kind) &&
    (!q || `${a.name} ${a.title} ${a.id} ${a.specialty || ""}`.toLowerCase().includes(q)));
  return html`
  <div class="row wrap" style="margin-bottom:16px">
    <div class="search">${icon("search")}<input class="input" id="q" placeholder="Search agents…" value="${filter.q}"></div>
    <select class="input" id="dept"><option value="">All departments</option>${org.deptList.map((d) => html`<option value="${d.id}" ${filter.dept === d.id ? "selected" : ""}>${d.name}</option>`)}</select>
    <div class="tabs">${[["", "All"], ["llm", "AI agents"], ["system", "Systems"]].map(([k, l]) => html`<button class="tab ${filter.kind === k ? "active" : ""}" data-kind="${k}">${l}</button>`)}</div>
    <span class="spacer"></span><span class="small muted">${agents.length} of ${org.list.length} agents</span>
  </div>
  <div class="agent-grid anim">${agents.map((a) => html`
    <a class="card agent-card" href="#/agents/${a.id}" style="text-decoration:none;color:inherit;border-top:3px solid ${org.depts[a.dept]?.color}">
      <div class="row">${avatar(a.id)}<div style="min-width:0"><div class="bold" style="white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${a.specialty ? a.title : a.name}</div>
        <div class="small muted">${a.specialty || a.title}</div></div><span class="spacer"></span><span data-state="${a.id}">${stateDot(a.state?.state)}</span></div>
      <div class="row wrap mt-s">${modelBadge(a)}<span class="badge sm">${org.depts[a.dept]?.short}</span>${a.approver ? html`<span class="badge sm warn">Approver</span>` : ""}${a.final_decision ? html`<span class="badge sm danger">Final decision</span>` : ""}</div>
      <div class="small text-2 mt-s">Reports to <b>${a.reports_to ? agentName(a.reports_to) : "—"}</b></div>
      <div class="row mt-s" style="gap:18px">
        <div class="stat-mini"><span class="v">${a.kind === "llm" ? a.stats?.calls || 0 : a.state?.runs || 0}</span><span class="l">${a.kind === "llm" ? "AI calls" : "runs"}</span></div>
        <div class="stat-mini"><span class="v">${a.scopes.length}</span><span class="l">scopes</span></div>
        <div class="stat-mini"><span class="v">${a.last_work ? ago(a.last_work.ts) : "—"}</span><span class="l">last active</span></div>
      </div>
    </a>`)}</div>`;
}

function profile(d) {
  const a = d.agent;
  const st = a.state || {};
  const mgr = a.reports_to;
  const tabs = [["calls", `AI calls (${d.calls.length})`], ["memos", `Memos (${d.memos.length})`], ["tasks", `Tasks (${d.tasks.length})`], ["activity", "Activity"], ["access", "Access log"]];
  if (d.system_prompt) tabs.push(["prompt", "System prompt"]);
  return html`
  <div class="card anim" style="padding:20px;border-top:3px solid ${org.depts[a.dept]?.color}">
    <div class="row wrap">${avatar(a.id, "lg")}
      <div><h2 style="margin:0;font-size:19px">${a.name}</h2><div class="text-2">${a.title} · ${org.depts[a.dept]?.name}</div>
        <div class="row wrap mt-s">${modelBadge(a)} ${statusBadge(st.state || "idle")}${a.effort ? html`<span class="badge sm">effort ${a.effort}</span>` : ""}${a.approver ? html`<span class="badge sm warn">Approver</span>` : ""}${a.final_decision ? html`<span class="badge sm danger">Final money decision</span>` : ""}</div></div>
      <span class="spacer"></span>
      <div class="row" style="gap:24px">
        ${a.kind === "llm" ? html`<div class="stat-mini"><span class="v">${a.stats?.calls || 0}</span><span class="l">AI calls</span></div>
        <div class="stat-mini"><span class="v">${a.stats?.errors || 0}</span><span class="l">errors</span></div>
        <div class="stat-mini"><span class="v">${a.stats?.avg_ms ? dur(a.stats.avg_ms) : "—"}</span><span class="l">avg latency</span></div>
        <div class="stat-mini"><span class="v">${usd(a.stats?.cost_usd || 0, 4)}</span><span class="l">spend</span></div>` :
        html`<div class="stat-mini"><span class="v">${st.runs || 0}</span><span class="l">runs this session</span></div>`}
      </div>
    </div>
    ${st.state === "working" ? html`<div class="mt"><div class="small text-2">Working on: <b>${st.task}</b></div><div class="progress indeterminate mt-s"><span></span></div></div>` : ""}
    ${st.last_error ? html`<div class="mt small down">Last error: ${st.last_error}</div>` : ""}
  </div>

  <div class="grid g3 mt anim">
    ${card("Role", html`<p class="text-2" style="margin-top:0">${a.description}</p>
      <div class="section-title" style="margin-top:6px">Responsibilities</div><ul class="list-plain small">${a.responsibilities.map((r) => html`<li>${r}</li>`)}</ul>
      ${a.guidance ? html`<div class="section-title">Guidance</div><div class="small text-2">${a.guidance}</div>` : ""}`)}
    ${card("Reporting line", html`
      <div class="stack" style="gap:6px">${a.chain.map((c, i) => html`<div class="row" style="padding-left:${i * 14}px">${i ? html`<span class="muted">└</span>` : ""}${c === a.id ? html`<b class="row">${avatar(c, "sm")} ${agentName(c)}</b>` : agentLink(c)}</div>`)}</div>
      <div class="section-title">Direct reports</div>
      ${a.direct_reports.length ? html`<div class="stack" style="gap:6px">${a.direct_reports.map((r) => agentLink(r))}</div>` : html`<div class="small muted">None</div>`}
      <div class="section-title">Evidence folder</div><div class="mono small text-2" style="word-break:break-all">${a.evidence_dir}/</div>
      <div class="mt-s"><a class="btn sm" href="#/evidence?as=${a.id}">${icon("folder")} Open as ${a.specialty ? a.title : a.name}</a></div>`)}
    ${card("Data clearance", html`
      <div class="small text-2" style="margin-bottom:8px">Everything this agent sees passes through the access gate. Anything outside these scopes is withheld.</div>
      <div class="row wrap" style="gap:6px">${a.scopes.map((s) => html`<span class="chip scope ${org.scopes[s]?.sensitivity || ""}" title="${org.scopes[s]?.description || ""}">${s}</span>`)}</div>
      ${a.last_work ? html`<div class="section-title">Latest work · ${ago(a.last_work.ts)}</div><div class="small"><b>${a.last_work.task}</b><div class="text-2">${a.last_work.summary}</div></div>
        ${a.last_work.evidence ? html`<div class="mt-s">${evidenceLink(a.last_work.evidence)}</div>` : ""}` : ""}`)}
  </div>

  <div class="card mt anim">
    <div class="card-h"><div class="tabs">${tabs.map(([k, l]) => html`<button class="tab ${tab === k ? "active" : ""}" data-tab="${k}">${l}</button>`)}</div></div>
    <div class="card-b flush">${tabBody(d)}</div>
  </div>`;
}

function tabBody(d) {
  switch (tab) {
    case "calls":
      return d.calls.length ? html`<div class="table-wrap"><table class="t"><thead><tr><th>When</th><th>Task</th><th>Stage</th><th>Model</th><th class="num">Duration</th><th class="num">Tokens out</th><th class="num">Cost</th><th>Status</th></tr></thead>
        <tbody>${d.calls.map((c) => html`<tr class="clickable" data-call="${c.id}"><td class="nowrap">${dateTime(c.ts)}</td><td>${c.task}</td><td><span class="badge sm">${c.stage}</span></td>
        <td>${modelLabel(c.model)}</td><td class="num">${dur(c.duration_ms)}</td><td class="num">${c.output_tokens}</td><td class="num">${usd(c.cost_usd, 4)}</td><td>${statusBadge(c.status)}</td></tr>`)}</tbody></table></div>`
        : empty(d.agent.kind === "llm" ? "No AI calls yet" : "System agents run deterministic code", "", "brain");
    case "memos":
      return d.memos.length ? html`${d.memos.map((m) => html`<div class="memo">${avatar(m.from, "sm")}<div><div class="m-head">${agentLink(m.from)}<span class="muted">→</span>${agentLink(m.to)}${statusBadge(m.kind === "memo" ? "info" : m.kind, titleCase(m.kind))}<span class="muted small">${dateTime(m.ts)}</span></div>
        <div class="m-subj">${m.subject}</div><div class="m-body">${m.body}</div>${m.ref && !m.ref.includes(":") ? html`<div class="mt-s">${evidenceLink(m.ref)}</div>` : ""}</div></div>`)}` : empty("No memos yet", "", "mail");
    case "tasks":
      return d.tasks.length ? html`${d.tasks.map((t) => html`<div class="memo">${avatar(t.from, "sm")}<div><div class="m-head">${agentLink(t.from)}<span class="muted">assigned</span>${agentLink(t.to)}${statusBadge(t.status)}<span class="badge sm">${titleCase(t.origin)}</span><span class="muted small">${dateTime(t.created_at)}</span></div>
        <div class="m-subj">${t.instruction}</div>${t.answer ? html`<div class="m-body"><b>Answer:</b> ${t.answer}</div>` : ""}${t.error ? html`<div class="m-body down">${t.error}</div>` : ""}</div></div>`)}` : empty("No tasks yet", "", "task");
    case "activity":
      return d.events.length ? html`<div class="table-wrap"><table class="t"><tbody>${d.events.map((e) => html`<tr><td class="nowrap small muted">${dateTime(e.ts)}</td><td>${statusBadge(e.level === "info" ? "" : e.level, e.level)}</td><td class="small">${e.message}</td></tr>`)}</tbody></table></div>` : empty("No activity yet");
    case "access":
      return html`<div class="card-b"><div class="grid g2">
        <div><div class="section-title" style="margin-top:0">Access counters</div>${d.access ? html`<table class="t"><thead><tr><th>Scope</th><th class="num">Granted</th><th class="num">Withheld</th></tr></thead><tbody>${Object.entries(d.access).sort().map(([s, v]) => html`<tr><td class="mono small">${s}</td><td class="num up">${v.granted}</td><td class="num ${v.denied ? "down" : ""}">${v.denied}</td></tr>`)}</tbody></table>` : html`<div class="muted small">No access attempts yet.</div>`}</div>
        <div><div class="section-title" style="margin-top:0">Recently withheld</div>${d.denials.length ? html`<ul class="list-plain small">${d.denials.map((x) => html`<li><span class="mono">${x.scope}</span> <span class="muted">· ${x.purpose} · ${ago(x.ts)}</span></li>`)}</ul>` : html`<div class="muted small">Nothing withheld.</div>`}</div>
      </div></div>`;
    case "prompt":
      return html`<div class="card-b"><pre class="code light">${d.system_prompt}</pre></div>`;
  }
  return "";
}

export async function render(ctx) {
  const id = ctx.params[0];
  if (!id) {
    setOrg(await api("/org"));
    const draw = (animate) => {
      ctx.set(list(), { animate });
      const q = ctx.el.querySelector("#q");
      q.oninput = () => { filter.q = q.value; draw(false); const n = ctx.el.querySelector("#q"); n.focus(); n.setSelectionRange(n.value.length, n.value.length); };
      ctx.el.querySelector("#dept").onchange = (e) => { filter.dept = e.target.value; draw(false); };
      ctx.el.querySelectorAll("[data-kind]").forEach((b) => (b.onclick = () => { filter.kind = b.dataset.kind; draw(false); }));
    };
    draw(true);
    ctx.on((m) => {
      if (m.type !== "agent") return;
      if (org.agents[m.data.id]) org.agents[m.data.id].state = m.data.state;
      const el = ctx.el.querySelector(`[data-state="${m.data.id}"]`);
      if (el) el.innerHTML = `<span class="dot ${m.data.state.state}"></span>`;
    });
    return;
  }
  const load = async (animate) => {
    const d = await api(`/agents/${id}`);
    ctx.setTitle(d.agent.name, html`<a href="#/agents">Agents</a> › ${org.depts[d.agent.dept]?.name}`);
    ctx.set(profile(d), { animate });
    ctx.el.querySelectorAll("[data-tab]").forEach((b) => (b.onclick = () => { tab = b.dataset.tab; load(false); }));
    ctx.el.querySelectorAll("[data-call]").forEach((r) => (r.onclick = () => openCall(r.dataset.call)));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => {
    if ((m.type === "agent" && m.data.id === id) || (m.type === "llm" && m.data.agent_id === id) || (m.type === "memo" && (m.data.from === id || m.data.to === id))) refresh();
  });
}
