// UI helpers: safe HTML templating, formatters, icons and shared components.

class Safe { constructor(s) { this.s = s; } toString() { return this.s; } }
export const raw = (s) => new Safe(String(s ?? ""));
export const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
function part(v) {
  if (v == null || v === false || v === true) return "";
  if (v instanceof Safe) return v.s;
  if (Array.isArray(v)) return v.map(part).join("");
  return esc(v);
}
/** Tagged template: interpolations are escaped unless wrapped in raw()/html``. */
export function html(strings, ...vals) {
  let out = "";
  strings.forEach((s, i) => { out += s; if (i < vals.length) out += part(vals[i]); });
  return new Safe(out);
}

// ---------- API ----------
// A 401 means the session ended (signed out, expired or revoked): reload to
// the sign-in page.
function signedOut(r) {
  if (r.status === 401) location.reload();
}
export async function api(path) {
  const r = await fetch("/api" + path, { headers: { Accept: "application/json" } });
  signedOut(r);
  const body = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(body.error || r.statusText);
  return body;
}
export async function post(path) {
  const r = await fetch("/api" + path, { method: "POST" });
  signedOut(r);
  return r.json();
}

// ---------- pages of long lists ----------
// The API returns long lists 50 rows at a time, newest first; a page is the
// rows with ids below the last one shown.
export const PAGE = 50;

// pager keeps a paged list for a page: url(before) is the API path of the
// page below an id (0: the newest). more() appends the next page;
// refresh() reloads the newest page after a live change and keeps the
// older pages already loaded beneath it.
export function pager(url) {
  const fetchPage = (before) => api(url(before));
  const p = {
    items: [],
    done: false,
    async first() {
      p.items = await fetchPage(0);
      p.done = p.items.length < PAGE;
      return p.items;
    },
    async more() {
      if (p.done || !p.items.length) return p.items;
      const next = await fetchPage(p.items[p.items.length - 1].id);
      p.items = p.items.concat(next);
      p.done = next.length < PAGE;
      return p.items;
    },
    async refresh() {
      const top = await fetchPage(0);
      if (top.length < PAGE || !p.items.length) {
        p.items = top;
        p.done = top.length < PAGE;
        return p.items;
      }
      const floor = top[top.length - 1].id;
      p.items = top.concat(p.items.filter((x) => x.id < floor));
      return p.items;
    },
  };
  return p;
}

// pageQuery adds limit and before to an API path's query string.
export function pageQuery(path, before) {
  return `${path}${path.includes("?") ? "&" : "?"}limit=${PAGE}${before ? `&before=${before}` : ""}`;
}

// moreButton is the "Load more" row under a paged list (nothing at its end).
export function moreButton(p) {
  return p.done ? "" : html`<div class="load-more"><button class="btn" data-more>${icon("plus")}<span>Load ${PAGE} more</span></button><span class="small muted">${p.items.length} shown</span></div>`;
}

// bindMore wires the "Load more" button: the next page, then render again.
export function bindMore(root, p, render) {
  const b = root.querySelector("[data-more]");
  if (!b) return;
  b.onclick = async () => {
    b.disabled = true;
    try { await p.more(); } finally { render(); }
  };
}

// ---------- formatters ----------
const inrFmt0 = new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 0 });
const inrFmt2 = new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", minimumFractionDigits: 2, maximumFractionDigits: 2 });
export const inr = (x) => (x == null || isNaN(x) ? "—" : inrFmt0.format(x));
export const inr2 = (x) => (x == null || isNaN(x) ? "—" : inrFmt2.format(x));
export const sinr = (x) => (x == null || isNaN(x) ? "—" : (x > 0 ? "+" : x < 0 ? "−" : "") + inrFmt2.format(Math.abs(x)));
export const pct = (x, d = 2) => (x == null || isNaN(x) ? "—" : `${x > 0 ? "+" : ""}${Number(x).toFixed(d)}%`);
export const pctPlain = (x, d = 1) => (x == null || isNaN(x) ? "—" : `${Number(x).toFixed(d)}%`);
export const num = (x, d = 2) => (x == null || isNaN(x) ? "—" : Number(x).toLocaleString("en-IN", { maximumFractionDigits: d }));
export const usd = (x, d = 4) => (x == null || isNaN(x) ? "—" : "$" + Number(x).toFixed(d));
export function price(x) {
  if (x == null || isNaN(x)) return "—";
  const a = Math.abs(x);
  const d = a >= 1000 ? 2 : a >= 1 ? 4 : 6;
  return Number(x).toLocaleString("en-US", { maximumFractionDigits: d });
}
export const qty = (x) => (x == null ? "—" : Number(x).toLocaleString("en-US", { maximumSignificantDigits: 6 }));
export const cls = (x) => (x > 0 ? "up" : x < 0 ? "down" : "");
export function ago(t) {
  if (!t) return "—";
  const s = (Date.now() - new Date(t).getTime()) / 1000;
  if (s < 0) return "in " + dur(-s * 1000);
  if (s < 5) return "just now";
  if (s < 60) return `${Math.floor(s)}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}
export function dur(ms) {
  if (ms == null) return "—";
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}
export const time = (t) => (t ? new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "—");
export const dateTime = (t) => (t ? new Date(t).toLocaleString([], { day: "2-digit", month: "short", hour: "2-digit", minute: "2-digit" }) : "—");
export const modelLabel = (m) => {
  if (!m) return "System";
  const k = m.replace(" (mock)", "");
  const map = { "claude-haiku-5-5": "Haiku 5.5", "claude-opus-5-5": "Opus 5.5", "claude-sonnet-5-5": "Sonnet 5.5", "claude-fable-5-1": "Fable 5.1" };
  return (map[k] || k) + (m.includes("mock") ? " · mock" : "");
};
export const titleCase = (s) => String(s || "").replace(/_/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());

// ---------- icons (stroke icons, 24px grid) ----------
const P = {
  home: "M3 10.5 12 3l9 7.5V21a1 1 0 0 1-1 1h-5v-7H9v7H4a1 1 0 0 1-1-1z",
  tree: "M12 3v4M12 7H6v4M12 7h6v4M6 11v3M18 11v3M4 14h4v4H4zM16 14h4v4h-4zM10 3h4v4h-4z",
  building: "M4 21V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v16M16 9h2a2 2 0 0 1 2 2v10M8 7h4M8 11h4M8 15h4M3 21h18",
  users: "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75",
  cycle: "M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5",
  debate: "M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2zM8 9h8M8 13h5",
  check: "M20 6 9 17l-5-5",
  checkCircle: "M22 11.08V12a10 10 0 1 1-5.93-9.14M22 4 12 14.01l-3-3",
  wallet: "M20 12V8H6a2 2 0 0 1 0-4h12v4M4 6v12a2 2 0 0 0 2 2h14v-4M18 12a2 2 0 0 0 0 4h4v-4z",
  list: "M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01",
  chart: "M3 3v18h18M7 15l4-4 3 3 5-6",
  mail: "M4 4h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2zM22 6l-10 7L2 6",
  file: "M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8zM14 2v6h6M8 13h8M8 17h6",
  folder: "M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z",
  lock: "M5 11h14v10H5zM8 11V7a4 4 0 0 1 8 0v4",
  cpu: "M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3M5 5h14v14H5zM9 9h6v6H9z",
  terminal: "M4 17l6-6-6-6M12 19h8",
  settings: "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z",
  play: "M6 4l14 8-14 8z",
  pause: "M6 4h4v16H6zM14 4h4v16h-4z",
  report: "M9 17v-6M13 17V7M17 17v-3M4 4h16v16H4z",
  zap: "M13 2 3 14h9l-1 8 10-12h-9z",
  shield: "M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z",
  target: "M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 18a6 6 0 1 0 0-12 6 6 0 0 0 0 12zM12 14a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
  search: "M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM21 21l-4.35-4.35",
  sigma: "M18 7V4H6l6 8-6 8h12v-3",
  layers: "M12 2 2 7l10 5 10-5zM2 17l10 5 10-5M2 12l10 5 10-5",
  scale: "M12 3v18M5 7h14M5 7l-3 7a3 3 0 0 0 6 0zM19 7l-3 7a3 3 0 0 0 6 0zM8 21h8",
  crown: "M2 18h20M3 8l4 5 5-7 5 7 4-5-2 10H5z",
  id: "M4 5h16v14H4zM9 11a2 2 0 1 0 0-4 2 2 0 0 0 0 4zM6 16a3 3 0 0 1 6 0M14 9h4M14 13h4",
  x: "M18 6 6 18M6 6l12 12",
  arrowUp: "M12 19V5M5 12l7-7 7 7",
  arrowDown: "M12 5v14M19 12l-7 7-7-7",
  arrowRight: "M5 12h14M12 5l7 7-7 7",
  alert: "M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0zM12 9v4M12 17h.01",
  info: "M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 16v-4M12 8h.01",
  clock: "M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 6v6l4 2",
  task: "M9 11l3 3L22 4M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11",
  bull: "M3 17l6-6 4 4 8-8M14 7h7v7",
  bear: "M3 7l6 6 4-4 8 8M14 17h7v-7",
  menu: "M3 6h18M3 12h18M3 18h18",
  plus: "M12 5v14M5 12h14",
  minus: "M5 12h14",
  expand: "M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7",
  download: "M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M7 10l5 5 5-5M12 15V3",
  eye: "M1 12s4-8 11-8 11 8 11 8-4 8-11 8S1 12 1 12zM12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z",
  brain: "M9.5 2A2.5 2.5 0 0 0 7 4.5v.5a3 3 0 0 0-3 3v1a3 3 0 0 0 0 6v1a3 3 0 0 0 3 3h.5A2.5 2.5 0 0 0 10 22V2zM14.5 2A2.5 2.5 0 0 1 17 4.5v.5a3 3 0 0 1 3 3v1a3 3 0 0 1 0 6v1a3 3 0 0 1-3 3h-.5A2.5 2.5 0 0 1 14 22V2z",
};
export function icon(name, extra = "") {
  return raw(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" ${extra}><path d="${P[name] || P.info}"/></svg>`);
}

// ---------- org lookup (populated by app.js) ----------
export const org = { agents: {}, depts: {}, list: [], deptList: [], scopes: {} };
export function setOrg(o) {
  org.list = o.agents;
  org.deptList = o.departments;
  org.agents = Object.fromEntries(o.agents.map((a) => [a.id, a]));
  org.depts = Object.fromEntries(o.departments.map((d) => [d.id, d]));
  org.scopes = Object.fromEntries((o.scopes || []).map((s) => [s.id, s]));
  org.firm = o.firm;
}
export const agentName = (id) => org.agents[id]?.name || (id === "all" ? "Everyone" : id || "—");
export const deptColor = (dept) => org.depts[dept]?.color || "#64748b";
export function initials(name) {
  const w = String(name || "?").replace(/[^A-Za-z0-9 &]/g, " ").split(/\s+/).filter((x) => x && x !== "&" && x !== "of");
  return ((w[0]?.[0] || "?") + (w[1]?.[0] || "")).toUpperCase();
}
export function avatar(id, size = "") {
  const a = org.agents[id];
  const c = a ? deptColor(a.dept) : "#94a3b8";
  return html`<span class="avatar ${size}" style="background:linear-gradient(135deg, ${c}, ${c}cc)">${initials(a?.name || id)}</span>`;
}
export function agentLink(id, opts = {}) {
  if (!id) return "—";
  if (id === "all") return html`<span class="badge">Everyone</span>`;
  const a = org.agents[id];
  if (!a) return html`<span class="mono">${id}</span>`;
  return html`<a class="agent-link" href="#/agents/${id}">${avatar(id, "sm")}<span>${opts.short ? a.title : a.name}</span></a>`;
}
export function modelBadge(a) {
  if (!a) return "";
  if (a.kind !== "llm") return html`<span class="badge sm">System</span>`;
  return html`<span class="badge sm primary" title="${a.model} · effort ${a.effort}">${icon("brain", 'style="width:11px;height:11px"')} ${modelLabel(a.model)}</span>`;
}
export function stateDot(state) { return html`<span class="dot ${state || "idle"}" title="${state || "idle"}"></span>`; }

// ---------- status badges ----------
const statusKind = {
  completed: "success", done: "success", executed: "success", approved: "success", filled: "success", approve: "success", pass: "success", ok: "success", satisfactory: "success", favorable: "success", bull: "success", buy: "success",
  running: "primary", working: "primary", proposed: "primary", queued: "info", partial: "warn", modify: "warn", adjusted: "warn", warn: "warn", marginal: "warn", needs_improvement: "warn", hold: "warn", draw: "warn",
  failed: "danger", rejected: "danger", expired: "danger", reject: "danger", fail: "danger", error: "danger", aborted: "danger", denied: "danger", unsatisfactory: "danger", unfavorable: "danger", bear: "danger", avoid: "danger", sell: "danger",
  skipped: "", pending: "", idle: "",
};
export function statusBadge(s, label) {
  if (!s) return "";
  return html`<span class="badge ${statusKind[s] ?? ""}">${label || titleCase(s)}</span>`;
}
export function sideBadge(side) {
  const up = side === "BUY" || side === "COVER";
  return html`<span class="badge ${up ? "success" : "danger"}">${up ? icon("arrowUp", 'style="width:11px;height:11px"') : icon("arrowDown", 'style="width:11px;height:11px"')} ${side}</span>`;
}

// ---------- components ----------
export function kpi({ label, value, delta, deltaCls = "", ico = "chart", color = "var(--primary)", tween }) {
  return html`<div class="card kpi">
    <div class="icon" style="background:${color}14;color:${color}">${icon(ico)}</div>
    <div class="label">${label}</div>
    <div class="value" ${tween != null ? raw(`data-tween="${tween}"`) : ""}>${value}</div>
    ${delta != null ? html`<div class="delta ${deltaCls}">${delta}</div>` : ""}
  </div>`;
}
export function empty(title, sub = "", ico = "info") {
  return html`<div class="empty">${icon(ico)}<div class="e-title">${title}</div>${sub ? html`<div class="small">${sub}</div>` : ""}</div>`;
}
export function skeleton(lines = 4) {
  return html`<div class="card-b">${Array.from({ length: lines }, (_, i) => html`<div class="skeleton" style="height:14px;margin:10px 0;width:${90 - i * 12}%"></div>`)}</div>`;
}
export function card(title, body, { sub = "", actions = "", flush = false, cls: c = "" } = {}) {
  return html`<div class="card ${c}">
    ${title ? html`<div class="card-h"><h3>${title}</h3>${sub ? html`<span class="sub">${sub}</span>` : ""}<div class="actions">${actions}</div></div>` : ""}
    <div class="card-b ${flush ? "flush" : ""}">${body}</div>
  </div>`;
}

export function chainView(approvals = [], { showPending = false } = {}) {
  const steps = [
    ["risk_engine", "Risk engine"], ["compliance_monitor", "Compliance"], ["desk_head", "Desk Head"],
    ["cro", "CRO"], ["cco", "CCO"], ["cio", "CIO (final)"], ["execution_engine", "Freshness"],
  ];
  const byAgent = Object.fromEntries(approvals.map((a) => [a.agent_id, a]));
  const items = [];
  let stopped = false;
  steps.forEach(([id, label], i) => {
    const a = byAgent[id];
    if (!a && (!showPending || stopped)) return;
    const d = a ? a.decision : "pending";
    if (d === "reject" || d === "fail") stopped = true;
    const mark = { approve: "✓", pass: "✓", modify: "≈", reject: "✕", fail: "✕", pending: "…" }[d] || "";
    if (items.length) items.push(html`<span class="arrow">›</span>`);
    items.push(html`<span class="link ${d}" style="--i:${i}" title="${a ? `${a.role}: ${a.decision.toUpperCase()} ${a.size_inr ? "₹" + Math.round(a.size_inr) : ""} — ${a.comment}` : label + " pending"}">${mark} ${label}</span>`);
  });
  return html`<div class="chain">${items}</div>`;
}

export function checksList(checks = []) {
  if (!checks.length) return html`<div class="muted small">No checks recorded.</div>`;
  return html`<ul class="checks">${checks.map((c) => html`<li><span class="r ${c.result}">${c.result.toUpperCase()}</span><div><b>${titleCase(c.name)}</b> <span class="muted">· ${agentName(c.agent)}</span><div class="text-2">${c.detail}</div></div></li>`)}</ul>`;
}

// ---------- markdown (escaped first, then a small safe subset) ----------
export function md(src) {
  const text = String(src || "").replace(/\r\n/g, "\n");
  const lines = text.split("\n");
  const out = [];
  let i = 0;
  const inline = (s) => esc(s)
    .replace(/`([^`]+)`/g, "<code>$1</code>")
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>")
    .replace(/(^|[^*])\*([^*\n]+)\*/g, "$1<em>$2</em>");
  while (i < lines.length) {
    const line = lines[i];
    const fence = line.match(/^(`{3,})(.*)$/);
    if (fence) {
      const close = fence[1];
      const buf = [];
      i++;
      while (i < lines.length && !lines[i].startsWith(close)) buf.push(lines[i++]);
      i++;
      out.push(`<pre class="code${fence[2].includes("markdown") ? " light" : ""}"><code>${esc(buf.join("\n"))}</code></pre>`);
      continue;
    }
    if (/^\|.*\|\s*$/.test(line) && i + 1 < lines.length && /^\|[\s:|-]+\|\s*$/.test(lines[i + 1])) {
      const cells = (l) => l.trim().replace(/^\||\|$/g, "").split("|").map((c) => c.trim());
      const head = cells(line);
      i += 2;
      const rows = [];
      while (i < lines.length && /^\|.*\|\s*$/.test(lines[i])) rows.push(cells(lines[i++]));
      out.push(`<table><thead><tr>${head.map((h) => `<th>${inline(h)}</th>`).join("")}</tr></thead><tbody>${rows.map((r) => `<tr>${r.map((c) => `<td>${inline(c)}</td>`).join("")}</tr>`).join("")}</tbody></table>`);
      continue;
    }
    const h = line.match(/^(#{1,4})\s+(.*)$/);
    if (h) { out.push(`<h${h[1].length}>${inline(h[2])}</h${h[1].length}>`); i++; continue; }
    if (/^\s*[-*]\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) items.push(lines[i++].replace(/^\s*[-*]\s+/, ""));
      out.push(`<ul>${items.map((x) => `<li>${inline(x)}</li>`).join("")}</ul>`);
      continue;
    }
    if (/^>\s?/.test(line)) {
      const buf = [];
      while (i < lines.length && /^>\s?/.test(lines[i])) buf.push(lines[i++].replace(/^>\s?/, ""));
      out.push(`<blockquote>${inline(buf.join(" "))}</blockquote>`);
      continue;
    }
    if (!line.trim()) { i++; continue; }
    const buf = [];
    while (i < lines.length && lines[i].trim() && !/^(#{1,4}\s|```|\||\s*[-*]\s|>)/.test(lines[i])) buf.push(lines[i++]);
    if (buf.length) out.push(`<p>${inline(buf.join(" "))}</p>`);
    else i++;
  }
  return raw(`<div class="md">${out.join("")}</div>`);
}

export function json(v) {
  return html`<pre class="code">${JSON.stringify(v, null, 2)}</pre>`;
}

// ---------- drawer & toast ----------
export function openDrawer({ title, body, wide = false, onClose }) {
  const ov = document.createElement("div");
  ov.className = "overlay";
  const dr = document.createElement("aside");
  dr.className = "drawer" + (wide ? " wide" : "");
  dr.innerHTML = String(html`<div class="drawer-h"><h3>${title}</h3><span class="spacer"></span><button class="btn ghost sm" data-close>${icon("x")}</button></div><div class="drawer-b"></div>`);
  const b = dr.querySelector(".drawer-b");
  b.innerHTML = String(body || "");
  const close = () => { ov.remove(); dr.remove(); document.removeEventListener("keydown", onKey); onClose?.(); };
  const onKey = (e) => e.key === "Escape" && close();
  ov.onclick = close;
  dr.querySelector("[data-close]").onclick = close;
  document.addEventListener("keydown", onKey);
  document.body.append(ov, dr);
  return { el: dr, body: b, close, set: (h) => { b.innerHTML = String(h); } };
}

export function toast(title, body = "", kind = "info", ico = "info") {
  const wrap = document.querySelector(".toasts");
  const t = document.createElement("div");
  t.className = "toast";
  const colors = { success: "var(--success)", danger: "var(--danger)", warn: "var(--warn)", info: "var(--primary)" };
  const c = colors[kind] || colors.info;
  t.innerHTML = String(html`<div class="ico" style="background:${c}18;color:${c}">${icon(ico)}</div><div><div class="t-title">${title}</div><div class="t-body">${body}</div></div>`);
  wrap.append(t);
  setTimeout(() => { t.classList.add("out"); setTimeout(() => t.remove(), 320); }, 5200);
}

// ---------- number tween ----------
export function tween(root) {
  root.querySelectorAll("[data-tween]").forEach((el) => {
    const target = parseFloat(el.dataset.tween);
    const fmt = el.dataset.fmt || "inr";
    if (isNaN(target)) return;
    const f = { inr, inr2, pct: (x) => pct(x), int: (x) => Math.round(x).toLocaleString("en-IN"), pctPlain: (x) => pctPlain(x) }[fmt] || inr;
    const start = performance.now();
    const from = target * 0.92;
    const step = (now) => {
      const p = Math.min(1, (now - start) / 700);
      const e = 1 - Math.pow(1 - p, 3);
      el.textContent = f(from + (target - from) * e);
      if (p < 1) requestAnimationFrame(step);
    };
    requestAnimationFrame(step);
  });
}

export function debounce(fn, ms) {
  let t;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}

export function download(name, text, type = "text/csv") {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([text], { type }));
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
}

export function toCSV(rows) {
  if (!rows.length) return "";
  const keys = Object.keys(rows[0]);
  const q = (v) => `"${String(v ?? "").replace(/"/g, '""')}"`;
  return [keys.join(","), ...rows.map((r) => keys.map((k) => q(r[k])).join(","))].join("\n");
}
