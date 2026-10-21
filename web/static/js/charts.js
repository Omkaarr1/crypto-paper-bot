// Lightweight SVG charts with draw-in animation and hover tooltips.
import { raw, esc } from "./ui.js";

let uid = 0;

/** Area/line chart. points: [{t, v}] */
export function lineChart(points, { height = 240, color = "#4f46e5", fmt = (v) => v, baseline = null, label = "" } = {}) {
  if (!points || points.length < 2) {
    return raw(`<div class="empty" style="height:${height}px;display:grid;place-items:center"><div><div class="e-title">Not enough data yet</div><div class="small">The P&amp;L Controller records equity every minute.</div></div></div>`);
  }
  const W = 800, H = height, pl = 8, pr = 8, pt = 14, pb = 26;
  const xs = points.map((p) => new Date(p.t).getTime());
  let vs = points.map((p) => p.v);
  let min = Math.min(...vs, baseline ?? Infinity), max = Math.max(...vs, baseline ?? -Infinity);
  if (max - min < 1e-9) { max += 1; min -= 1; }
  const padV = (max - min) * 0.12;
  min -= padV; max += padV;
  const x0 = xs[0], x1 = xs[xs.length - 1] || x0 + 1;
  const X = (t) => pl + ((t - x0) / (x1 - x0 || 1)) * (W - pl - pr);
  const Y = (v) => pt + (1 - (v - min) / (max - min)) * (H - pt - pb);
  const d = points.map((p, i) => `${i ? "L" : "M"}${X(xs[i]).toFixed(1)},${Y(p.v).toFixed(1)}`).join("");
  const area = `${d}L${X(x1).toFixed(1)},${H - pb}L${X(x0).toFixed(1)},${H - pb}Z`;
  const id = "g" + ++uid;
  const grid = [0.25, 0.5, 0.75].map((f) => {
    const y = pt + f * (H - pt - pb);
    const v = max - f * (max - min);
    return `<line x1="${pl}" x2="${W - pr}" y1="${y}" y2="${y}" stroke="#eef0f5"/><text x="${W - pr}" y="${y - 4}" text-anchor="end" font-size="10.5" fill="#94a3b8">${esc(fmt(v))}</text>`;
  }).join("");
  const base = baseline != null ? `<line x1="${pl}" x2="${W - pr}" y1="${Y(baseline)}" y2="${Y(baseline)}" stroke="#94a3b8" stroke-dasharray="4 4" stroke-width="1"/>` : "";
  const ticks = [0, 0.5, 1].map((f) => {
    const t = x0 + f * (x1 - x0);
    const anchor = f === 0 ? "start" : f === 1 ? "end" : "middle";
    return `<text x="${X(t)}" y="${H - 8}" text-anchor="${anchor}" font-size="10.5" fill="#94a3b8">${esc(new Date(t).toLocaleString([], { day: "2-digit", month: "short", hour: "2-digit", minute: "2-digit" }))}</text>`;
  }).join("");
  const data = esc(JSON.stringify(points.map((p, i) => [X(xs[i]), Y(p.v), p.t, p.v])));
  return raw(`<div class="chart-wrap" data-chart='${data}' data-fmt="${esc(label)}">
    <svg class="chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="height:${H}px">
      <defs><linearGradient id="${id}" x1="0" x2="0" y1="0" y2="1"><stop offset="0" stop-color="${color}" stop-opacity=".22"/><stop offset="1" stop-color="${color}" stop-opacity="0"/></linearGradient></defs>
      ${grid}${base}
      <path class="area" d="${area}" fill="url(#${id})"/>
      <path class="line" d="${d}" fill="none" stroke="${color}" stroke-width="2.2" vector-effect="non-scaling-stroke" stroke-linejoin="round"/>
      <line class="hover-x" x1="0" x2="0" y1="${pt}" y2="${H - pb}" stroke="#cbd5e1" stroke-width="1" opacity="0" vector-effect="non-scaling-stroke"/>
      <circle class="hover-dot" r="4" fill="#fff" stroke="${color}" stroke-width="2" opacity="0" vector-effect="non-scaling-stroke"/>
      ${ticks}
    </svg><div class="chart-tip"></div></div>`);
}

/** Bind hover tooltips for every chart under root. fmt formats values. */
export function bindCharts(root, fmt = (v) => v) {
  root.querySelectorAll("[data-chart]").forEach((wrap) => {
    const pts = JSON.parse(wrap.dataset.chart);
    const svg = wrap.querySelector("svg");
    const tip = wrap.querySelector(".chart-tip");
    const lx = svg.querySelector(".hover-x"), dot = svg.querySelector(".hover-dot");
    svg.addEventListener("mousemove", (e) => {
      const r = svg.getBoundingClientRect();
      const vx = ((e.clientX - r.left) / r.width) * 800;
      let best = pts[0];
      for (const p of pts) if (Math.abs(p[0] - vx) < Math.abs(best[0] - vx)) best = p;
      lx.setAttribute("x1", best[0]); lx.setAttribute("x2", best[0]); lx.setAttribute("opacity", 1);
      dot.setAttribute("cx", best[0]); dot.setAttribute("cy", best[1]); dot.setAttribute("opacity", 1);
      tip.style.left = (best[0] / 800) * r.width + "px";
      tip.style.top = (best[1] / svg.viewBox.baseVal.height) * r.height + "px";
      tip.innerHTML = `<b>${esc(fmt(best[3]))}</b><br><span style="opacity:.7">${esc(new Date(best[2]).toLocaleString())}</span>`;
      tip.style.opacity = 1;
    });
    svg.addEventListener("mouseleave", () => { tip.style.opacity = 0; lx.setAttribute("opacity", 0); dot.setAttribute("opacity", 0); });
  });
}

export function sparkline(values, { w = 120, h = 32, color } = {}) {
  if (!values || values.length < 2) return raw("");
  const min = Math.min(...values), max = Math.max(...values);
  const c = color || (values[values.length - 1] >= values[0] ? "#059669" : "#dc2626");
  const X = (i) => (i / (values.length - 1)) * w;
  const Y = (v) => h - 2 - ((v - min) / (max - min || 1)) * (h - 4);
  const d = values.map((v, i) => `${i ? "L" : "M"}${X(i).toFixed(1)},${Y(v).toFixed(1)}`).join("");
  return raw(`<svg width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" class="chart"><path class="line" d="${d}" fill="none" stroke="${c}" stroke-width="1.6" stroke-linejoin="round"/></svg>`);
}

/** Donut chart. segs: [{label, value, color}] */
export function donut(segs, { size = 170, thickness = 22, center = "", sub = "" } = {}) {
  const total = segs.reduce((s, x) => s + Math.max(0, x.value), 0) || 1;
  const r = (size - thickness) / 2, C = 2 * Math.PI * r;
  let off = 0;
  const arcs = segs.map((s, i) => {
    const len = (Math.max(0, s.value) / total) * C;
    const el = `<circle cx="${size / 2}" cy="${size / 2}" r="${r}" fill="none" stroke="${s.color}" stroke-width="${thickness}"
      stroke-dasharray="${len} ${C - len}" stroke-dashoffset="${-off}" transform="rotate(-90 ${size / 2} ${size / 2})"
      style="opacity:0;animation:fade .6s ${i * 0.08}s ease forwards"><title>${esc(s.label)}</title></circle>`;
    off += len;
    return el;
  }).join("");
  return raw(`<svg width="${size}" height="${size}" viewBox="0 0 ${size} ${size}">
    <circle cx="${size / 2}" cy="${size / 2}" r="${r}" fill="none" stroke="#f1f3f8" stroke-width="${thickness}"/>${arcs}
    <text x="50%" y="48%" text-anchor="middle" font-size="16" font-weight="700" fill="#0f172a">${esc(center)}</text>
    <text x="50%" y="62%" text-anchor="middle" font-size="11" fill="#94a3b8">${esc(sub)}</text></svg>`);
}

/** Half-circle gauge for 0–100 values (Fear & Greed). */
export function gauge(value, label = "") {
  const v = Math.max(0, Math.min(100, value || 0));
  const a = Math.PI * (1 - v / 100);
  const cx = 60, cy = 60, r = 48;
  const x = cx + r * Math.cos(a), y = cy - r * Math.sin(a);
  const color = v < 25 ? "#dc2626" : v < 45 ? "#f97316" : v < 55 ? "#eab308" : v < 75 ? "#22c55e" : "#059669";
  return raw(`<svg width="120" height="72" viewBox="0 0 120 72">
    <path d="M12 60 A48 48 0 0 1 108 60" fill="none" stroke="#eef0f5" stroke-width="10" stroke-linecap="round"/>
    <path d="M12 60 A48 48 0 0 1 108 60" fill="none" stroke="${color}" stroke-width="10" stroke-linecap="round" pathLength="100" stroke-dasharray="${v} 100" style="transition:stroke-dasharray 1s"/>
    <circle cx="${x}" cy="${y}" r="5" fill="#fff" stroke="${color}" stroke-width="3"/>
    <text x="60" y="56" text-anchor="middle" font-size="18" font-weight="700" fill="#0f172a">${Math.round(v)}</text>
    <text x="60" y="70" text-anchor="middle" font-size="10" fill="#94a3b8">${esc(label)}</text></svg>`);
}
