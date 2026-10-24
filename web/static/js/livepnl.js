// Live P&L: the book marked to market on every monitor pass (15 s), streamed
// from Neon Realtime (the "ticks" live query) with /api/ticks as the first
// paint and the fallback. Each new tick floats its change from the end of the
// line, up for a gain and down for a loss; each position chip flashes and
// floats its own change.
import { html, raw, esc, api, inr, sinr, pct, cls, price, time } from "./ui.js";
import { liveRows, onLiveStatus } from "./live.js";

const WINDOWS = [["15m", 15], ["30m", 30], ["1h", 60]];
const W = 1000, H = 230, PL = 6, PR = 78, PT = 20, PB = 26; // chart box (the SVG stretches to the card)
const KEEP_MS = 2 * 60 * 60 * 1000;

// Rows arrive from Realtime (ts as an int8 string, marks parsed) or from the
// API (ts as an ISO time).
function norm(r) {
  const t = typeof r.ts === "number" ? r.ts : /^\d+$/.test(r.ts) ? Number(r.ts) : Date.parse(r.ts);
  return { t, equity: +r.equity, pnl: +r.pnl, day: +r.day_pnl, realized: +r.realized, unrealized: +r.unrealized, marks: r.marks || [] };
}

const markKey = (m) => `${m.book}:${m.coin}`;

export function livePnL() {
  const node = document.createElement("section");
  node.className = "card live-pnl";
  node.innerHTML = String(html`
    <div class="card-h">
      <h3>Live P&amp;L</h3><span class="sub hide-sm">Book marked to market every 15 s</span>
      <div class="actions">
        <div class="tabs">${WINDOWS.map(([label, m]) => html`<button class="tab ${m === 30 ? "active" : ""}" data-win="${m}">${label}</button>`)}</div>
        <span class="lp-status small text-2" data-status><span class="dot off"></span><span>Connecting</span></span>
      </div>
    </div>
    <div class="card-b">
      <div class="lp-top">
        <div class="lp-main"><div class="lp-label">Total P&amp;L</div><div class="lp-big num" data-big>—</div><div class="small num" data-ret></div></div>
        <div class="lp-stat"><div class="lp-label">Today</div><b class="num" data-day>—</b></div>
        <div class="lp-stat"><div class="lp-label">This window</div><b class="num" data-win-chg>—</b></div>
        <div class="lp-stat"><div class="lp-label">Unrealised</div><b class="num" data-unr>—</b></div>
        <div class="lp-stat"><div class="lp-label">Realised</div><b class="num" data-real>—</b></div>
        <div class="lp-stat"><div class="lp-label">Equity</div><b class="num" data-eq>—</b></div>
      </div>
      <div class="lp-chart" data-chart>
        <svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" aria-hidden="true">
          <defs><linearGradient id="lp-grad" x1="0" x2="0" y1="0" y2="1"><stop offset="0" stop-color="currentColor" stop-opacity=".22"/><stop offset="1" stop-color="currentColor" stop-opacity="0"/></linearGradient></defs>
          <g data-grid></g>
          <line data-zero x1="${PL}" x2="${W - PR}" stroke="var(--muted)" stroke-dasharray="4 4" stroke-width="1" vector-effect="non-scaling-stroke" opacity="0"/>
          <path data-area fill="url(#lp-grad)"/>
          <path data-line fill="none" stroke="currentColor" stroke-width="2.2" stroke-linejoin="round" vector-effect="non-scaling-stroke"/>
        </svg>
        <div class="lp-overlay" data-overlay>
          <div class="lp-axis-labels" data-axis></div>
          <div class="lp-hover-x" data-hx></div>
          <span class="lp-dot" data-dot></span>
          <div class="lp-tip" data-tip></div>
          <div class="lp-empty small muted" data-empty>Collecting ticks: one arrives every 15 s.</div>
        </div>
      </div>
      <div class="lp-chips" data-chips></div>
    </div>`);

  const $ = (sel) => node.querySelector(sel);
  const ticks = new Map(); // t → tick
  let windowMin = 30, status = "connecting", lastT = 0, points = [];

  node.querySelectorAll("[data-win]").forEach((b) => (b.onclick = () => {
    windowMin = Number(b.dataset.win);
    node.querySelectorAll("[data-win]").forEach((x) => x.classList.toggle("active", x === b));
    draw();
  }));

  // merge adds rows; when a tick newer than the last one arrives (after the
  // first paint), its change floats from the line and the chips.
  function merge(list) {
    const fresh = lastT > 0;
    for (const r of list) {
      const k = norm(r);
      if (Number.isFinite(k.t)) ticks.set(k.t, k);
    }
    const ts = [...ticks.keys()].sort((a, b) => a - b);
    const newest = ts[ts.length - 1];
    for (const t of ts) if (t < newest - KEEP_MS) ticks.delete(t);
    if (newest === undefined || newest === lastT) return;
    const prevT = lastT;
    lastT = newest;
    draw();
    if (fresh && prevT) {
      const prev = ticks.get(prevT) ?? ticks.get(ts[ts.length - 2]);
      if (prev) celebrate(ticks.get(newest), prev);
    } else {
      renderChips(ticks.get(newest), null);
    }
  }

  function draw() {
    const all = [...ticks.values()].sort((a, b) => a.t - b.t);
    const last = all[all.length - 1];
    if (!last) return;
    points = all.filter((p) => p.t >= last.t - windowMin * 60_000);
    const start = last.equity - last.pnl;
    const big = $("[data-big]");
    big.textContent = sinr(last.pnl);
    big.className = `lp-big num ${cls(last.pnl)}`;
    $("[data-ret]").innerHTML = String(html`<span class="${cls(last.pnl)}">${pct(start ? (last.pnl / start) * 100 : 0)}</span> <span class="muted">on ${inr(start)}</span>`);
    setNum("[data-day]", last.day);
    setNum("[data-unr]", last.unrealized);
    setNum("[data-real]", last.realized);
    $("[data-eq]").textContent = inr(last.equity);
    setNum("[data-win-chg]", points.length > 1 ? last.pnl - points[0].pnl : 0);

    const chart = $("[data-chart]");
    chart.classList.toggle("up", last.pnl >= 0);
    chart.classList.toggle("down", last.pnl < 0);
    $("[data-empty]").style.display = points.length < 2 ? "" : "none";
    if (points.length < 2) {
      for (const sel of ["[data-line]", "[data-area]"]) $(sel).setAttribute("d", "");
      $("[data-dot]").style.display = "none";
      return;
    }
    const vs = points.map((p) => p.pnl);
    let min = Math.min(...vs), max = Math.max(...vs);
    if (max - min < 1) { const mid = (max + min) / 2; min = mid - 0.5; max = mid + 0.5; }
    const pad = (max - min) * 0.18;
    min -= pad; max += pad;
    const x0 = points[0].t, x1 = last.t;
    const X = (t) => PL + ((t - x0) / (x1 - x0 || 1)) * (W - PL - PR);
    const Y = (v) => PT + (1 - (v - min) / (max - min)) * (H - PT - PB);
    const d = points.map((p, i) => `${i ? "L" : "M"}${X(p.t).toFixed(1)},${Y(p.pnl).toFixed(1)}`).join("");
    $("[data-line]").setAttribute("d", d);
    $("[data-area]").setAttribute("d", `${d}L${X(x1).toFixed(1)},${H - PB}L${X(x0).toFixed(1)},${H - PB}Z`);
    const zero = $("[data-zero]");
    zero.setAttribute("opacity", min < 0 && max > 0 ? "0.7" : "0");
    zero.setAttribute("y1", Y(0));
    zero.setAttribute("y2", Y(0));
    $("[data-grid]").innerHTML = [0.25, 0.5, 0.75].map((f) => `<line x1="${PL}" x2="${W - PR}" y1="${PT + f * (H - PT - PB)}" y2="${PT + f * (H - PT - PB)}" stroke="var(--border)" vector-effect="non-scaling-stroke"/>`).join("");
    // Labels are HTML over the SVG, so they keep their shape when it stretches.
    const yLabels = [0, 0.25, 0.5, 0.75, 1].map((f) => {
      const v = max - f * (max - min), y = PT + f * (H - PT - PB);
      return `<span class="lp-y" style="top:${(y / H) * 100}%">${esc(sinr(v))}</span>`;
    });
    const xLabels = [[x0, "start"], [x0 + (x1 - x0) / 2, "mid"], [x1, "end"]].map(([t, a]) => `<span class="lp-x ${a}" style="left:${(X(t) / W) * 100}%">${esc(time(t))}</span>`);
    $("[data-axis]").innerHTML = yLabels.join("") + xLabels.join("");
    const dot = $("[data-dot]");
    dot.style.display = "";
    dot.style.left = `${(X(x1) / W) * 100}%`;
    dot.style.top = `${(Y(last.pnl) / H) * 100}%`;
    draw.X = X;
    draw.Y = Y;
  }

  function setNum(sel, v) {
    const el = $(sel);
    el.textContent = sinr(v);
    el.className = `num ${cls(v)}`;
  }

  // celebrate floats the tick's change from the end of the line and flashes
  // the total and the chips whose P&L moved.
  function celebrate(now, prev) {
    const delta = now.pnl - prev.pnl;
    if (Math.abs(delta) >= 0.01) {
      const dot = $("[data-dot]");
      floatAt($("[data-overlay]"), delta, dot.style.left, dot.style.top);
      flash($("[data-big]"), delta);
    }
    renderChips(now, prev);
  }

  function renderChips(now, prev) {
    const marks = now?.marks || [];
    const before = new Map((prev?.marks || []).map((m) => [markKey(m), m]));
    if (!prev) before.clear();
    $("[data-chips]").innerHTML = marks.length
      ? marks.map((m) => String(html`<div class="lp-chip" data-key="${markKey(m)}" title="${m.book === "desk" ? "Trend Desk" : "Committee"} ${m.side}">
          <b>${m.coin}</b><span class="lp-side ${m.side === "short" ? "down" : "up"}">${m.side === "short" ? "S" : "L"}</span>
          <span class="num text-2">${price(m.price)}</span>
          <span class="num ${cls(m.pnl)}">${sinr(m.pnl)}</span><span class="tiny num ${cls(m.pnl_pct)}">${pct(m.pnl_pct)}</span></div>`)).join("")
      : String(html`<span class="small muted">No open positions.</span>`);
    if (!prev) return;
    for (const m of marks) {
      const b = before.get(markKey(m));
      if (!b) continue;
      const d = m.pnl - b.pnl;
      if (Math.abs(d) < 0.01) continue;
      const chip = node.querySelector(`[data-key="${CSS.escape(markKey(m))}"]`);
      if (!chip) continue;
      flash(chip, d);
      floatAt(chip, d, "50%", "0%", "sm");
    }
  }

  function floatAt(parent, delta, left, top, size = "") {
    const f = document.createElement("span");
    f.className = `lp-float ${delta > 0 ? "up" : "down"} ${size}`;
    f.textContent = sinr(delta);
    f.style.left = left;
    f.style.top = top;
    f.addEventListener("animationend", () => f.remove());
    parent.appendChild(f);
  }

  function flash(el, delta) {
    el.classList.remove("flash-up", "flash-down");
    void el.offsetWidth; // restart the animation
    el.classList.add(delta > 0 ? "flash-up" : "flash-down");
  }

  // Hover: the tick nearest the pointer.
  const overlay = $("[data-overlay]"), hx = $("[data-hx]"), tip = $("[data-tip]");
  overlay.addEventListener("mousemove", (e) => {
    if (points.length < 2 || !draw.X) return;
    const r = overlay.getBoundingClientRect();
    const x = ((e.clientX - r.left) / r.width) * W;
    let best = points[0];
    for (const p of points) if (Math.abs(draw.X(p.t) - x) < Math.abs(draw.X(best.t) - x)) best = p;
    const i = points.indexOf(best);
    const left = `${(draw.X(best.t) / W) * 100}%`;
    hx.style.left = left;
    hx.style.opacity = 1;
    tip.style.left = left;
    tip.style.top = `${(draw.Y(best.pnl) / H) * 100}%`;
    tip.style.opacity = 1;
    const ch = i > 0 ? best.pnl - points[i - 1].pnl : 0;
    tip.innerHTML = String(html`<b>${sinr(best.pnl)}</b> <span class="lp-tip-ch">${i > 0 ? `(${sinr(ch)})` : ""}</span><div>${time(best.t)} · equity ${inr(best.equity)}</div>`);
  });
  overlay.addEventListener("mouseleave", () => { hx.style.opacity = 0; tip.style.opacity = 0; });

  // Status: Neon Realtime, or polling the API when it is off.
  function renderStatus() {
    const age = lastT ? Math.max(0, Math.round((Date.now() - lastT) / 1000)) : null;
    const live = status === "live";
    const label = live ? "Neon live" : status === "connecting" ? "Connecting" : "Polling";
    const stale = age != null && age > 60;
    $("[data-status]").innerHTML = String(html`<span class="dot ${live && !stale ? "live" : "off"}"></span><span>${label}${age != null ? raw(` · ${stale ? "last tick " : ""}${age}s ago`) : ""}</span>`);
  }

  const stops = [];
  api("/ticks?minutes=60").then(merge).catch(() => {});
  stops.push(liveRows("ticks", merge));
  stops.push(onLiveStatus((s) => { status = s; renderStatus(); }));
  const clock = setInterval(renderStatus, 1000);
  const poll = setInterval(() => { if (status !== "live") api("/ticks?minutes=5").then(merge).catch(() => {}); }, 15_000);

  return {
    node,
    destroy() {
      clearInterval(clock);
      clearInterval(poll);
      stops.forEach((s) => s());
    },
  };
}
