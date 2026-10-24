import { html, raw, api, icon, org, setOrg, avatar, modelBadge, stateDot, agentLink, statusBadge, card, usd, dur, deptColor, titleCase } from "../ui.js";
import { openAgent } from "./common.js";

const NODE_W = 228, NODE_H = 62, GAP_X = 74, GAP_Y = 14;
let tab = "tree";
let zoom = 0.85;
let scrollPos = null;
let collapsed = new Set();
let deptFilter = "";
let search = "";

// The decision flow mirrors the backend pipeline stage by stage.
const FLOW = [
  ["Market Data", "Ingest prices, candles, order books, FX and sentiment; validate data quality.", ["market_data_engineer", "data_quality"]],
  ["Rules Book & Event Check", "One council: the Trend Rules decide the rules book's trades (alt trend longs in risk-on, perpetual shorts in risk-off; BTC long/short/cash by the daily regime). Before acting, the Event Risk Officer checks every rules trade and open rules position for hard news and may block only for a cited delisting, hack, regulatory action, trading halt or token unlock; every block is followed with the rules and scored.", ["trend_trader", "event_risk_officer"]],
  ["Opportunity Scan", "Optimise realistic stop/target levels for every coin and rank them by expected value; held coins are always reviewed.", ["signal_engine", "math_engine"]],
  ["Research & Forecast Panel", "Every analyst assesses every candidate and independently forecasts the probability that its trade hits the target before the stop, starting from the statistical base rate. All in parallel; nobody sees anyone else's forecast.", ["technical_analyst", "market_structure_analyst", "macro_analyst", "sentiment_analyst", "quant_researcher"]],
  ["Consensus & Confirmation", "Forecasts are pooled in log-odds space weighted by each forecaster's accuracy and blended with the base rate into one three-outcome expected value; a ten-point checklist confirms the setup and sets the size multiple. Instant and deterministic.", ["forecast_aggregator", "confirmation_engine"]],
  ["Research Notes ∥ Math Desk ∥ Portfolio analysis", "Run together: the Head of Research writes the notes (thesis, target, evidence), math analysts give the mechanical view, the portfolio analyst checks concentration.", ["head_research", "math_engine", "math_analyst", "portfolio_analyst"]],
  ["Portfolio Decision", "The PM decides and sizes (calculator × confirmation multiple); the systematic sleeve adds probe positions in consensus BUYs the PM left out.", ["pm", "systematic_trader"]],
  ["Risk & Compliance", "Hard limits incl. portfolio VaR, stress and latency bandwidth, plus policy rules; then market and liquidity risk analysts in parallel.", ["risk_engine", "compliance_monitor", "market_risk", "liquidity_risk"]],
  ["Approval Chain", "Desk Head ∥ CRO ∥ CCO rule independently in parallel, then the CIO makes the final money decision.", ["desk_head", "cro", "cco", "cio"]],
  ["Execution", "Freshness gate re-prices live and refuses stale trades; the trader plans; the engine walks the live order book; TCA measures implementation shortfall.", ["execution_trader", "execution_engine", "tca_analyst"]],
  ["Settlement & P&L", "Confirm each trade's arithmetic, settle, reconcile; resolve matured forecasts and update calibration; mark to market and verify the P&L identity.", ["trade_capture", "settlement", "reconciliation", "calibration_analyst", "pnl_controller", "treasury", "sre", "cto", "coo", "cfo"]],
  ["Follow-up Tasks", "Tasks that superiors assigned to their reports during the cycle are executed; answers go to the superior's inbox.", []],
  ["Reporting & Governance", "Performance and audit reports, investor update, CEO letter with firm-wide directives, Board review.", ["performance_analyst", "internal_auditor", "ir_head", "ceo", "board", "head_people"]],
  ["Continuous", "Between cycles: stop-loss/take-profit enforcement and a post-trade review (lesson) for every closed trade.", ["position_monitor", "post_trade_reviewer"]],
];

function children(id) {
  const order = Object.fromEntries(org.deptList.map((d, i) => [d.id, i]));
  return org.list.filter((a) => a.reports_to === id).sort((a, b) => (order[a.dept] - order[b.dept]) || a.name.localeCompare(b.name));
}

function layout() {
  const root = org.list.find((a) => !a.reports_to);
  const nodes = [];
  const links = [];
  let row = 0;
  let maxDepth = 0;
  const place = (a, depth) => {
    maxDepth = Math.max(maxDepth, depth);
    const kids = collapsed.has(a.id) ? [] : children(a.id);
    let y;
    if (!kids.length) {
      y = row * (NODE_H + GAP_Y);
      row++;
    } else {
      const ys = kids.map((k) => place(k, depth + 1));
      y = (ys[0] + ys[ys.length - 1]) / 2;
      kids.forEach((k, i) => links.push({ from: a.id, to: k.id, y1: y, y2: ys[i], depth }));
    }
    nodes.push({ a, x: depth * (NODE_W + GAP_X), y, depth, kids: children(a.id).length });
    return y;
  };
  place(root, 0);
  return { nodes, links, width: (maxDepth + 1) * (NODE_W + GAP_X), height: row * (NODE_H + GAP_Y) };
}

function subtreeIds(id) {
  return [id, ...children(id).flatMap((c) => subtreeIds(c.id))];
}

function treeView() {
  const { nodes, links, width, height } = layout();
  const pos = Object.fromEntries(nodes.map((n) => [n.a.id, n]));
  const q = search.trim().toLowerCase();
  const match = (a) => q && (a.name.toLowerCase().includes(q) || a.title.toLowerCase().includes(q) || a.id.includes(q));
  const dim = (a) => deptFilter && a.dept !== deptFilter;
  const paths = links.map((l) => {
    const x1 = pos[l.from].x + NODE_W, x2 = pos[l.to].x, y1 = l.y1 + NODE_H / 2, y2 = l.y2 + NODE_H / 2;
    const mx = (x1 + x2) / 2;
    const dimmed = deptFilter && org.agents[l.to].dept !== deptFilter;
    return `<path data-link="${l.from}>${l.to}" class="${dimmed ? "dim" : ""}" d="M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}" style="animation-delay:${l.depth * 90}ms"/>`;
  }).join("");
  return html`
    <div class="tree-canvas" id="canvas" style="width:${width + 40}px;height:${height + 40}px;transform:scale(${zoom})">
      <svg class="tree-links" width="${width + 40}" height="${height + 40}" style="left:20px;top:20px">${raw(paths)}</svg>
      ${nodes.map((n) => {
        const a = n.a;
        const st = a.state?.state || "idle";
        return html`<div class="node ${st === "working" ? "working" : ""} ${dim(a) ? "dim" : ""} ${match(a) ? "match" : ""}" data-node="${a.id}"
            style="left:${n.x + 20}px;top:${n.y + 20}px;--c:${deptColor(a.dept)};--d:${n.depth}">
          ${avatar(a.id, "sm")}
          <div class="n-body"><div class="n-name">${a.specialty ? a.title : a.name}</div><div class="n-title">${a.specialty || a.title}</div>
            <div class="n-tags">${modelBadge(a)}${a.approver ? html`<span class="badge sm warn">Approver</span>` : ""}${a.final_decision ? html`<span class="badge sm danger">Final</span>` : ""}</div></div>
          <span class="n-state" data-state="${a.id}">${stateDot(st)}</span>
          ${n.kids ? html`<span class="toggle" data-toggle="${a.id}" title="${collapsed.has(a.id) ? "Expand" : "Collapse"} ${n.kids} report(s)">${collapsed.has(a.id) ? "+" + n.kids : "−"}</span>` : ""}
        </div>`;
      })}
    </div>`;
}

function flowView() {
  return html`<div class="flow">${FLOW.map(([name, desc, roles], i) => {
    const agents = org.list.filter((a) => roles.includes(a.role));
    const lead = agents[0];
    const color = lead ? deptColor(lead.dept) : "#64748b";
    return html`<div class="flow-step" style="--i:${i}">
      <div class="flow-num" style="background:linear-gradient(135deg, ${color}, ${color}bb)">${i < FLOW.length - 1 ? i + 1 : "∞"}</div>
      <div class="card flow-card"><div class="f-title">${name}<span class="badge sm">${agents.length} agent${agents.length === 1 ? "" : "s"}</span></div>
        <div class="f-desc">${desc}</div>
        <div class="row wrap" style="gap:6px">${agents.length ? agents.map((a) => html`<span class="chip" data-node="${a.id}" style="cursor:pointer">${stateDot(a.state?.state)} ${a.name}</span>`) : html`<span class="small muted">Any superior → anyone below them</span>`}</div>
      </div></div>`;
  })}</div>`;
}

function directoryView() {
  return html`${org.deptList.map((d) => {
    const members = org.list.filter((a) => a.dept === d.id);
    return card(html`<span class="row"><span class="dot" style="background:${d.color}"></span>${d.name}</span>`, html`<div class="table-wrap"><table class="t">
      <thead><tr><th>Agent</th><th>Role</th><th>Reports to</th><th>Engine</th><th class="num">Clearance</th><th class="num">AI calls</th><th class="num">Cost</th><th>Status</th></tr></thead>
      <tbody>${members.map((a) => html`<tr class="clickable" data-node="${a.id}"><td>${agentLink(a.id)}</td><td class="text-2">${a.specialty || a.title}</td>
        <td>${a.reports_to ? agentLink(a.reports_to) : html`<span class="muted">—</span>`}</td><td>${modelBadge(a)}</td>
        <td class="num">${a.scopes.length}</td><td class="num">${a.stats?.calls || 0}</td><td class="num">${usd(a.stats?.cost_usd || 0, 4)}</td><td>${statusBadge(a.state?.state || "idle")}</td></tr>`)}</tbody></table></div>`,
      { flush: true, sub: `${members.length} agents · head: ${org.agents[d.head]?.name || "—"}`, cls: "mt" });
  })}`;
}

function view() {
  const llm = org.list.filter((a) => a.kind === "llm").length;
  return html`
  <div class="card">
    <div class="tree-toolbar">
      <div class="tabs">${[["tree", "Org chart"], ["flow", "Decision flow"], ["directory", "Directory"]].map(([k, l]) => html`<button class="tab ${tab === k ? "active" : ""}" data-tab="${k}">${l}</button>`)}</div>
      <span class="small text-2">${org.list.length} agents · ${llm} AI (Claude Code) · ${org.list.length - llm} deterministic systems · ${org.deptList.length} departments</span>
      <span class="spacer"></span>
      ${tab === "tree" ? html`
        <div class="search">${icon("search")}<input class="input" id="tree-search" placeholder="Find an agent…" value="${search}"></div>
        <select class="input" id="tree-dept"><option value="">All departments</option>${org.deptList.map((d) => html`<option value="${d.id}" ${deptFilter === d.id ? "selected" : ""}>${d.name}</option>`)}</select>
        <button class="btn sm" data-zoom="-">${icon("minus")}</button><span class="small num" style="width:38px;text-align:center">${Math.round(zoom * 100)}%</span><button class="btn sm" data-zoom="+">${icon("plus")}</button>
        <button class="btn sm" id="fit">${icon("expand")} Fit</button><button class="btn sm" id="expand-all">Expand all</button><button class="btn sm" id="collapse-all">Collapse teams</button>` : ""}
    </div>
    ${tab === "tree" ? html`<div class="tree-viewport" id="viewport">${treeView()}</div>
      <div class="row wrap" style="padding:10px 16px;border-top:1px solid var(--border)"><div class="legend">${org.deptList.map((d) => html`<span><i style="background:${d.color}"></i>${d.short}</span>`)}</div>
        <span class="spacer"></span><span class="small muted">Lines show who reports to whom · drag to pan · click a node for details · ± collapses a team</span></div>` : ""}
  </div>
  ${tab === "flow" ? html`<div class="mt">${flowView()}</div>` : ""}
  ${tab === "directory" ? directoryView() : ""}`;
}

export async function render(ctx) {
  scrollPos = null;
  setOrg(await api("/org"));
  const draw = (animate) => {
    const vp0 = ctx.el.querySelector("#viewport");
    if (vp0) scrollPos = { left: vp0.scrollLeft, top: vp0.scrollTop };
    ctx.set(view(), { animate });
    bind();
    const vp = ctx.el.querySelector("#viewport");
    if (!vp) return;
    if (scrollPos) {
      vp.scrollLeft = scrollPos.left;
      vp.scrollTop = scrollPos.top;
    } else {
      // Open on the top of the firm: the Board sits at the vertical middle of the tree.
      const root = vp.querySelector('.node[data-node="board"]');
      if (root) vp.scrollTop = Math.max(0, root.offsetTop * zoom - vp.clientHeight / 2 + NODE_H);
    }
  };
  const bind = () => {
    const el = ctx.el;
    el.querySelectorAll("[data-tab]").forEach((b) => (b.onclick = () => { tab = b.dataset.tab; scrollPos = null; draw(true); }));
    el.querySelectorAll("[data-node]").forEach((n) => n.addEventListener("click", (e) => {
      if (e.target.closest("[data-toggle]")) return;
      el.querySelectorAll(".node.sel").forEach((x) => x.classList.remove("sel"));
      n.classList.add("sel");
      highlight(n.dataset.node);
      openAgent(n.dataset.node);
    }));
    el.querySelectorAll("[data-toggle]").forEach((t) => (t.onclick = (e) => {
      e.stopPropagation();
      const id = t.dataset.toggle;
      collapsed.has(id) ? collapsed.delete(id) : collapsed.add(id);
      draw(false);
    }));
    el.querySelectorAll("[data-zoom]").forEach((b) => (b.onclick = () => {
      zoom = Math.max(0.4, Math.min(1.4, zoom + (b.dataset.zoom === "+" ? 0.1 : -0.1)));
      el.querySelector("#canvas").style.transform = `scale(${zoom})`;
      b.parentElement.querySelector(".num").textContent = Math.round(zoom * 100) + "%";
    }));
    el.querySelector("#expand-all")?.addEventListener("click", () => { collapsed.clear(); draw(false); });
    el.querySelector("#fit")?.addEventListener("click", () => {
      const vp = el.querySelector("#viewport"), cv = el.querySelector("#canvas");
      zoom = Math.max(0.3, Math.min(1, (vp.clientHeight - 20) / cv.offsetHeight, (vp.clientWidth - 20) / cv.offsetWidth));
      scrollPos = { left: 0, top: 0 };
      draw(false);
    });
    el.querySelector("#collapse-all")?.addEventListener("click", () => {
      collapsed = new Set(org.list.filter((a) => children(a.id).length && children(a.id).every((c) => !children(c.id).length) && a.reports_to).map((a) => a.id));
      draw(false);
    });
    const s = el.querySelector("#tree-search");
    if (s) s.oninput = () => { search = s.value; draw(false); const ns = ctx.el.querySelector("#tree-search"); ns.focus(); ns.setSelectionRange(search.length, search.length); };
    const dsel = el.querySelector("#tree-dept");
    if (dsel) dsel.onchange = () => { deptFilter = dsel.value; draw(false); };
    const vp = el.querySelector("#viewport");
    if (vp) pan(vp);
  };
  const highlight = (id) => {
    const chainUp = [];
    for (let cur = id; cur; cur = org.agents[cur]?.reports_to) chainUp.push(cur);
    const down = new Set(subtreeIds(id));
    ctx.el.querySelectorAll("[data-link]").forEach((p) => {
      const [from, to] = p.dataset.link.split(">");
      const onUp = chainUp.includes(to) && chainUp.includes(from);
      p.classList.toggle("hl", onUp || (down.has(from) && down.has(to)));
    });
  };
  draw(true);
  ctx.on((m) => {
    if (m.type !== "agent") return;
    const a = org.agents[m.data.id];
    if (a) a.state = m.data.state;
    const st = m.data.state.state;
    ctx.el.querySelectorAll(`[data-state="${m.data.id}"]`).forEach((s) => (s.innerHTML = `<span class="dot ${st}"></span>`));
    ctx.el.querySelectorAll(`.node[data-node="${m.data.id}"]`).forEach((n) => n.classList.toggle("working", st === "working"));
  });
}

function pan(vp) {
  let down = false, sx, sy, sl, st;
  vp.addEventListener("mousedown", (e) => {
    if (e.target.closest(".node")) return;
    down = true; vp.classList.add("dragging");
    sx = e.clientX; sy = e.clientY; sl = vp.scrollLeft; st = vp.scrollTop;
  });
  window.addEventListener("mouseup", () => { down = false; vp.classList.remove("dragging"); });
  vp.addEventListener("mousemove", (e) => {
    if (!down) return;
    vp.scrollLeft = sl - (e.clientX - sx);
    vp.scrollTop = st - (e.clientY - sy);
  });
}
