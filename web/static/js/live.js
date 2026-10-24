// Neon Realtime: live SQL queries over the firm's database (see
// internal/server/live.go). The change feed brings one small row per write
// to a record table since this page's session began; each becomes a message
// for the open page, which refreshes from the database the moment it
// changes. The ticks feed the live P&L chart. /api/stream still carries the
// firm's in-memory events (agent states, stage progress, toasts).
import { createRealtimeClient } from "./vendor/neon-realtime.js";

const RENEW_EARLY_MS = 10_000; // sealed queries live 60 s; renew 10 s early, as the SDK's bindings do
const RETRY_MS = 2_000;
const SESSION_MS = 60 * 60_000; // start a fresh session hourly, so results stay small

const num = (v) => (v == null ? v : Number(v)); // int8 columns arrive as strings
// How a change-feed row becomes a message the pages already handle.
const MESSAGE = {
  cycles: (c) => ({ type: "cycle", data: { id: num(c.row_id), status: c.status } }),
  proposals: (c) => ({ type: "proposal", data: { id: num(c.row_id), cycle_id: num(c.cycle_id), coin: c.coin, status: c.status } }),
  forecasts: (c) => ({ type: "forecast", data: { id: num(c.row_id), cycle_id: num(c.cycle_id), coin: c.coin } }),
  orders: (c) => ({ type: "trade", data: { order_id: num(c.row_id), cycle_id: num(c.cycle_id), coin: c.coin } }),
  trades: (c) => ({ type: "trade", data: { trade_id: num(c.row_id), coin: c.coin } }),
  tasks: (c) => ({ type: "task", data: { id: num(c.row_id), cycle_id: num(c.cycle_id), from: c.agent, to: c.to_agent, status: c.status } }),
  memos: (c) => ({ type: "memo", data: { id: num(c.row_id), cycle_id: num(c.cycle_id), from: c.agent, to: c.to_agent, kind: c.status } }),
  llm_calls: (c) => ({ type: "llm", data: { id: num(c.row_id), cycle_id: num(c.cycle_id), agent_id: c.agent, status: c.status } }),
  reports: (c) => ({ type: "report", data: { id: num(c.row_id), kind: c.status, agent_id: c.agent } }),
  state: (c) => ({ type: "portfolio", data: { key: c.status } }),
};

// Queries whose rows components read directly (liveRows), kept materialized.
const ROWS = new Set(["ticks"]);
const rows = {}, rowListeners = {}, statusListeners = new Set();
let status = "connecting";

// liveRows calls fn with the query's current rows now (if any) and after
// every change. It returns a function that stops the calls.
export function liveRows(name, fn) {
  (rowListeners[name] ||= new Set()).add(fn);
  if (rows[name]) fn(rows[name]);
  return () => rowListeners[name].delete(fn);
}

// onLiveStatus calls fn with the Realtime status now and on every change.
export function onLiveStatus(fn) {
  statusListeners.add(fn);
  fn(status);
  return () => statusListeners.delete(fn);
}

async function fetchSealed(session) {
  const q = session ? `?since=${session.since}&ticks_since=${session.ticks_since}` : "";
  const r = await fetch(`/api/live${q}`, { cache: "no-store" });
  if (!r.ok) throw new Error(`/api/live ${r.status}`);
  return r.json();
}

// startLive subscribes and calls dispatch(msg) for each change and
// onStatusChange("off" | "connecting" | "live" | "error") when the state changes.
export async function startLive(dispatch, onStatusChange) {
  const setStatus = (s) => {
    if (s === status) return;
    status = s;
    onStatusChange(s);
    for (const fn of statusListeners) fn(s);
  };
  let view;
  try {
    view = await fetchSealed();
  } catch {
    setStatus("off");
    return;
  }
  if (!view.enabled) {
    setStatus("off");
    return;
  }
  let client, subs = {}, timer, sessionStart;

  const report = () => {
    const states = Object.values(subs).map((s) => s.getState().status);
    setStatus(states.some((s) => s === "error") ? "error" : states.length && states.every((s) => s === "live") ? "live" : "connecting");
  };
  const schedule = (v) => {
    const expires = Math.min(...Object.values(v.queries).map((q) => q.expiresAt));
    clearTimeout(timer);
    timer = setTimeout(renew, Math.max(0, expires - Date.now() - RENEW_EARLY_MS));
  };

  // The change feed is append-only: each change row arrives once, as an
  // upsert, or in a whole result after a resync, where only rows not seen
  // before are news.
  const bridge = (sub) => {
    let seen = null; // change ids; null until the first result
    const emit = (c) => MESSAGE[c.tbl] && dispatch({ ...MESSAGE[c.tbl](c), source: "db" });
    sub.onUpdate((u) => {
      const list = u.type === "rows" ? u.rows.map((r) => r.row) : u.changes.filter((c) => c.type === "upsert").map((c) => c.row);
      const first = seen === null;
      seen ||= new Set();
      for (const c of list) {
        if (seen.has(c.id)) continue;
        seen.add(c.id);
        if (!first || u.type !== "rows") emit(c);
      }
    });
  };

  const open = (v) => {
    view = v;
    sessionStart = Date.now();
    client = createRealtimeClient({ url: v.url, logLevel: "warn" });
    subs = {};
    for (const [name, sealed] of Object.entries(v.queries)) {
      let sub;
      if (ROWS.has(name)) {
        sub = client.subscribe(sealed);
        sub.onChange((snap) => {
          if (!snap.data) return;
          rows[name] = snap.data;
          for (const fn of rowListeners[name] || []) {
            try { fn(snap.data); } catch (err) { console.error(err); }
          }
        });
      } else {
        sub = client.subscribe(sealed, { materialize: false });
        bridge(sub);
      }
      sub.onStateChange(report);
      subs[name] = sub;
    }
    report();
    schedule(v);
  };
  // An errored subscription cannot recover, and a long session's results
  // grow: start over with a new client and a new session.
  const restart = (v) => {
    for (const s of Object.values(subs)) s.unsubscribe();
    client.close();
    open(v);
  };
  async function renew() {
    const fresh = Date.now() - sessionStart > SESSION_MS || Object.values(subs).some((s) => s.getState().status === "error");
    let v;
    try {
      v = await fetchSealed(fresh ? null : view);
    } catch {
      timer = setTimeout(renew, RETRY_MS);
      return;
    }
    if (!v.enabled) return;
    if (fresh) return restart(v);
    await Promise.all(Object.entries(v.queries).map(([name, q]) => subs[name]?.renew(q).catch(() => {})));
    view = v;
    schedule(v);
  }

  open(view);
  window.addEventListener("beforeunload", () => {
    clearTimeout(timer);
    client?.close();
  });
}
