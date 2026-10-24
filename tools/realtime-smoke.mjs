// Smoke test for Neon Realtime: fetch the firm's sealed live queries, connect
// with the dashboard's bundled client and print the initial rows and every
// change as it streams in, with its delay after the row's own timestamp.
//
//   node tools/realtime-smoke.mjs http://127.0.0.1:8080 [seconds]
import { createRealtimeClient } from "../web/static/js/vendor/neon-realtime.js";

const base = process.argv[2] || "http://127.0.0.1:8080";
const seconds = Number(process.argv[3] || 45);
const live = await (await fetch(`${base}/api/live`)).json();
if (!live.enabled) {
  console.log("Realtime is off on this firm (no Postgres, or no NEON_REALTIME_URL / NEON_REALTIME_SECRET).");
  process.exit(1);
}
let lost = 0;
const client = createRealtimeClient({ url: live.url, logger: (e) => {
  if (e.level !== "warn" && e.level !== "error") return;
  if (e.event === "connection_lost") lost++;
  console.log(`${new Date().toISOString().slice(11, 23)} ${e.event}${e.error?.code ? ` (${e.error.code})` : ""}`);
} });
const counts = {}, subs = {};
let changes = 0;
// Renew the sealed queries before they expire (they last 60 s), with the
// same session bounds so each query stays the same.
setInterval(async () => {
  const next = await (await fetch(`${base}/api/live?since=${live.since}&ticks_since=${live.ticks_since}`)).json();
  for (const [name, q] of Object.entries(next.queries)) subs[name]?.renew(q).catch((err) => console.log(`${name}: renew failed: ${err.message}`));
}, 45_000);
for (const [name, sealed] of Object.entries(live.queries)) {
  const sub = client.subscribe(sealed, { materialize: false });
  subs[name] = sub;
  sub.onStateChange((s) => { if (s.status === "error") console.log(`${name}: ERROR ${s.error?.code} ${s.error?.message}`); });
  sub.onUpdate((u) => {
    if (u.type === "rows") {
      if (name in counts) { // a whole new result after the first: an update
        changes++;
        console.log(`${new Date().toISOString().slice(11, 23)} ${name.padEnd(10)} result ${u.rows.length} rows`);
      } else console.log(`${name.padEnd(10)} live, initial rows: ${u.rows.length}`);
      counts[name] = u.rows.length;
      return;
    }
    for (const c of u.changes) {
      changes++;
      const r = c.row || {};
      const ts = Number(r.ts || r.updated_at || 0);
      const lag = ts ? `${Date.now() - ts} ms after the write` : "";
      const what = name === "ticks" ? `P&L ${r.pnl} equity ${r.equity} (${(r.marks || []).length} positions)` : JSON.stringify(r).slice(0, 110);
      console.log(`${new Date().toISOString().slice(11, 23)} ${name.padEnd(10)} ${c.type.padEnd(6)} ${what} ${lag}`);
    }
  });
}
setTimeout(() => {
  console.log(`\n${Object.keys(counts).length}/${Object.keys(live.queries).length} queries live, ${changes} changes, ${lost} lost sessions in ${seconds}s`);
  client.close();
  process.exit(Object.keys(counts).length === Object.keys(live.queries).length && changes > 0 ? 0 : 1);
}, seconds * 1000);
