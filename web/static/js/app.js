// App shell: navigation, routing, live event stream, top bar and toasts.
import { html, raw, icon, api, post, setOrg, org, toast, inr, pct, cls, dur, agentName, tween } from "./ui.js";
import { startLive } from "./live.js";
import { renderLogin } from "./login.js";

const NAV = [
  ["Firm", [
    ["overview", "Overview", "home"],
    ["company", "Company Tree", "tree"],
    ["departments", "Departments", "building"],
    ["agents", "Agents", "users"],
  ]],
  ["Trading", [
    ["cycles", "Trading Cycles", "cycle"],
    ["lifecycle", "Trade Lifecycle", "layers"],
    ["panel", "Forecast Panel", "target"],
    ["approvals", "Approvals", "checkCircle"],
    ["learning", "Learning & Recovery", "brain"],
    ["officers", "Reporting Officers", "eye"],
    ["portfolio", "Portfolio", "wallet"],
    ["transactions", "Transactions", "list"],
    ["market", "Market", "chart"],
  ]],
  ["Knowledge", [
    ["comms", "Communications", "mail"],
    ["tasks", "Tasks", "task"],
    ["reports", "Reports", "report"],
    ["evidence", "Evidence Vault", "folder"],
  ]],
  ["Control", [
    ["access", "Access Control", "lock"],
    ["ai", "AI Calls", "brain"],
    ["logs", "Logs", "terminal"],
    ["settings", "Settings", "settings"],
  ]],
];
const TITLES = Object.fromEntries(NAV.flatMap(([, items]) => items.map(([k, t]) => [k, t])));

const state = { status: null, equity: null, live: false, db: "off", listeners: [], page: null, route: null };

function shell() {
  document.body.innerHTML = String(html`
  <div class="shell">
    <aside class="sidebar" id="sidebar">
      <div class="brand">
        <div class="brand-mark">${icon("layers")}</div>
        <div><div class="brand-name" id="brand-name">Trading Firm</div><div class="brand-sub">Multi-agent paper desk</div></div>
      </div>
      <nav class="nav">
        ${NAV.map(([g, items]) => html`<div class="nav-group"><div class="nav-label">${g}</div>
          ${items.map(([k, t, ic]) => html`<a href="#/${k}" data-nav="${k}">${icon(ic)}<span>${t}</span><span class="badge-count hidden" data-count="${k}"></span></a>`)}
        </div>`)}
      </nav>
      <div class="sidebar-foot" id="foot">Connecting…</div>
    </aside>
    <div class="main">
      <header class="topbar" id="topbar">
        <button class="btn ghost sm menu-btn" id="menu">${icon("menu")}</button>
        <div><div class="crumbs" id="crumbs"></div><h1 id="title">Overview</h1></div>
        <div class="topbar-right">
          <span class="pill hide-sm" id="live-pill"><span class="dot off"></span><span>Connecting</span></span>
          <span class="pill" id="cycle-pill">…</span>
          <span class="pill hide-sm" id="equity-pill">…</span>
          <button class="btn" id="btn-pause">${icon("pause")}<span>Pause</span></button>
          <button class="btn primary" id="btn-run">${icon("play")}<span>Run cycle now</span></button>
          ${state.auth?.enabled ? html`<button class="btn ghost" id="btn-logout" title="Signed in as ${state.auth.email}">${icon("lock")}<span>Sign out</span></button>` : ""}
        </div>
      </header>
      <main class="content" id="content"></main>
    </div>
  </div>
  <div class="toasts"></div>`);
  document.getElementById("menu").onclick = () => document.getElementById("sidebar").classList.toggle("open");
  document.getElementById("btn-logout")?.addEventListener("click", async () => {
    await fetch("/api/auth/logout", { method: "POST" }).catch(() => {});
    location.reload();
  });
  document.getElementById("btn-run").onclick = async () => {
    const r = await post("/control/run");
    toast(r.queued ? "Cycle queued" : "A cycle is already running", r.queued ? "The firm will start a full trading cycle now." : "Wait for it to finish.", r.queued ? "success" : "warn", "play");
  };
  document.getElementById("btn-pause").onclick = async () => {
    const paused = state.status?.paused;
    state.status = await post(paused ? "/control/resume" : "/control/pause");
    renderTop();
  };
  window.addEventListener("scroll", () => document.getElementById("topbar").classList.toggle("scrolled", window.scrollY > 4));
}

function renderTop() {
  const s = state.status;
  if (!s) return;
  const pill = document.getElementById("cycle-pill");
  if (s.cycle_active) {
    pill.innerHTML = String(html`<span class="dot working"></span><span>Cycle #${s.cycle_id}</span><span class="sep"></span><span class="text-2">${s.stage_name || "starting"}</span>`);
  } else if (s.paused) {
    pill.innerHTML = String(html`<span class="dot off"></span><span>Schedule paused</span>`);
  } else {
    const ms = new Date(s.next_cycle_at).getTime() - Date.now();
    pill.innerHTML = String(html`<span class="dot idle"></span><span>Next cycle in <b class="num">${dur(ms)}</b></span>`);
  }
  if (s.budget_exceeded) pill.innerHTML += String(html`<span class="sep"></span><span class="badge danger sm">Budget reached</span>`);
  const pb = document.getElementById("btn-pause");
  pb.innerHTML = String(s.paused ? html`${icon("play")}<span>Resume</span>` : html`${icon("pause")}<span>Pause</span>`);
  const runBtn = document.getElementById("btn-run");
  runBtn.disabled = !!s.cycle_active;
}

function renderEquity(m) {
  if (!m) return;
  state.equity = m;
  document.getElementById("equity-pill").innerHTML = String(html`<span class="text-2">Equity</span><b class="num">${inr(m.equity)}</b><span class="num ${cls(m.total_return_pct)}">${pct(m.total_return_pct)}</span>`);
}

// The pill shows the firm's event stream and, when Neon Realtime is on, the
// database's live queries.
const DB_LABEL = { live: "Neon live", connecting: "Neon connecting", error: "Neon offline" };
function setLive(on) {
  if (on !== undefined) state.live = on;
  const db = DB_LABEL[state.db] ? html`<span class="sep"></span><span class="dot ${state.db === "live" ? "live" : "off"}"></span><span title="Neon Realtime live queries">${DB_LABEL[state.db]}</span>` : "";
  document.getElementById("live-pill").innerHTML = String(state.live ? html`<span class="dot live"></span><span>Live</span>${db}` : html`<span class="dot off"></span><span>Reconnecting</span>${db}`);
}

function setDB(status) {
  state.db = status;
  setLive();
}

// dispatch hands a message to the open page's listeners.
function dispatch(msg) {
  for (const l of state.listeners) {
    try { l(msg); } catch (err) { console.error(err); }
  }
}

// ---------- live stream ----------
function connect() {
  const es = new EventSource("/api/stream");
  es.onopen = () => setLive(true);
  es.onerror = () => setLive(false);
  es.onmessage = (e) => {
    let msg;
    try { msg = JSON.parse(e.data); } catch { return; }
    global(msg);
    dispatch(msg);
  };
}

function global(msg) {
  const d = msg.data;
  switch (msg.type) {
    case "status": state.status = d; renderTop(); break;
    case "portfolio": renderEquity(d.metrics); break;
    case "agent":
      if (org.agents[d.id]) org.agents[d.id].state = d.state;
      break;
    case "trade": {
      const o = d.order;
      if (o.status === "rejected") break;
      const pnl = d.trade ? ` · realised ${d.trade.pnl_inr >= 0 ? "+" : ""}${inr(d.trade.pnl_inr)}` : "";
      toast(`${o.side} ${o.coin} filled`, `${Number(o.filled_qty).toPrecision(5)} @ ${inr(o.avg_price_inr)} (${o.source.replace("_", " ")})${pnl}`, o.side === "BUY" ? "success" : "warn", o.side === "BUY" ? "arrowUp" : "arrowDown");
      break;
    }
    case "report": toast("New report", `${d.title} — ${agentName(d.agent_id)}`, "info", "report"); break;
    case "cycle":
      if (d.status === "completed" && d.ended_at) toast(`Cycle #${d.id} completed`, d.summary.slice(0, 140), "success", "cycle");
      if (d.status === "failed") toast(`Cycle #${d.id} failed`, d.summary.slice(0, 140), "danger", "alert");
      break;
    case "proposal":
      if (d.status === "approved") toast(`CIO approved #${d.id}`, `${d.action} ${d.coin} · ${inr(d.final_size_inr)}`, "success", "checkCircle");
      break;
  }
}

// ---------- router ----------
const pages = {};
async function load(name) {
  if (!pages[name]) pages[name] = await import(`./pages/${name}.js`);
  return pages[name];
}

async function route() {
  const hash = location.hash.replace(/^#\/?/, "") || "overview";
  const [pathPart, queryPart] = hash.split("?");
  const parts = pathPart.split("/").filter(Boolean);
  const name = parts[0] in TITLES ? parts[0] : "overview";
  const params = parts.slice(1).map(decodeURIComponent);
  const query = Object.fromEntries(new URLSearchParams(queryPart || ""));
  document.querySelectorAll("[data-nav]").forEach((a) => a.classList.toggle("active", a.dataset.nav === name));
  document.getElementById("sidebar").classList.remove("open");
  state.page?.destroy?.();
  state.listeners = [];
  const el = document.getElementById("content");
  const title = document.getElementById("title");
  const crumbs = document.getElementById("crumbs");
  title.textContent = TITLES[name];
  crumbs.innerHTML = String(html`${org.firm || ""}`);
  document.title = `${TITLES[name]} · ${org.firm || "Trading Firm"}`;
  const routeKey = location.hash;
  state.route = routeKey;
  const mod = await load(name);
  if (state.route !== routeKey) return;
  const page = document.createElement("div");
  page.className = "page";
  el.replaceChildren(page);
  window.scrollTo({ top: 0 });
  const ctx = {
    el: page, params, query, status: () => state.status,
    on: (fn) => state.listeners.push(fn),
    // pin places a node above the page content, outside what set replaces,
    // so it keeps its state across refreshes (it leaves with the page).
    pin: (node) => page.before(node),
    setTitle: (t, c) => { title.textContent = t; if (c) crumbs.innerHTML = String(c); document.title = `${t} · ${org.firm}`; },
    // set replaces page content; refreshes after the first render skip entrance animations.
    set: (content, { animate = false } = {}) => {
      if (!animate && page.dataset.rendered) page.classList.add("no-anim");
      page.innerHTML = String(content);
      page.dataset.rendered = "1";
      tween(page);
      requestAnimationFrame(() => setTimeout(() => page.classList.remove("no-anim"), 30));
    },
  };
  state.page = mod;
  try {
    await mod.render(ctx);
  } catch (err) {
    console.error(err);
    page.innerHTML = String(html`<div class="card"><div class="empty">${icon("alert")}<div class="e-title">Could not load this page</div><div class="small">${err.message}</div></div></div>`);
  }
}

async function boot() {
  // Sign-in comes first when the dashboard is behind Neon Auth.
  let auth = {};
  try { auth = await (await fetch("/api/auth/status", { cache: "no-store" })).json(); } catch {}
  if (auth.enabled && !auth.signed_in) return renderLogin(auth);
  state.auth = auth;
  shell();
  try {
    const o = await api("/org");
    setOrg(o);
    document.getElementById("brand-name").textContent = o.firm;
    const ov = await api("/overview");
    state.status = ov.status;
    renderTop();
    renderEquity(ov.portfolio.metrics);
    document.getElementById("foot").innerHTML = String(html`<div class="row"><span class="dot live"></span><b>${ov.agents} agents</b> · ${ov.departments} departments</div><div class="tiny mt-s">${ov.llm_agents} AI agents on Claude Code (${raw(ov.model.replace("claude-", ""))}, effort ${ov.effort})</div>`);
  } catch (e) {
    toast("Could not reach the firm", e.message, "danger", "alert");
  }
  connect();
  startLive(dispatch, setDB);
  window.addEventListener("hashchange", route);
  route();
  setInterval(renderTop, 1000);
  // keep agent states fresh for pages that read org.agents
  setInterval(async () => { try { setOrg(await api("/org")); } catch {} }, 30000);
}

boot();
