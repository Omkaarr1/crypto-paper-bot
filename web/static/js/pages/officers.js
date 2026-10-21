import { html, api, icon, card, kpi, empty, statusBadge, agentLink, inr, pct, ago, debounce, titleCase } from "../ui.js";

const SEV = { high: "reject", medium: "hold", low: "" };
const ACT = { avoid_new_buys: "reject", cut_size: "hold", watch: "", supportive: "approve" };
const FLAG = { "hot carry": "reject", "crowded longs": "reject", "deleveraging": "hold", "aggressive selling": "hold", "shorts paying": "approve", "aggressive buying": "approve" };
const flagName = (f) => f.split(":")[0];

function chainLine(ids) {
  return html`<div class="row wrap small text-2" style="gap:6px">${icon("arrowUp", 'style="width:13px;height:13px"')} reports to ${ids.map((id, i) => html`${i ? html`<span class="muted">→</span>` : ""}${agentLink(id)}`)}</div>`;
}

function intro(d) {
  return html`<div class="card anim" style="padding:14px 18px"><div class="small text-2">
    ${icon("info", 'style="width:14px;height:14px;vertical-align:-2px"')} <b>Reporting officers</b> work alongside the trading pipeline, so cycles are no slower, and each reports to every manager above it up to the Board.
    The <b>Positioning Officer</b> reads the futures market for every coin. The <b>News & Incident Officer</b> reads the crypto press and Binance's announcements; a Binance spot delisting blocks new buys automatically. The <b>Risk Allocator</b> hands the binding risk capacity to the best expected rupees first and finds swaps that gain.</div></div>`;
}

function kpis(d) {
  const pos = d.positioning, news = d.news?.report, al = d.allocation;
  const flagged = pos ? Object.values(pos.coins).filter((p) => p.flags?.length).length : 0;
  const hi = (news?.coin_events || []).filter((e) => e.severity === "high").length;
  return html`<div class="kpis anim mt" style="grid-template-columns:repeat(4,minmax(0,1fr))">
    ${kpi({ label: "Coins with futures data", value: pos ? Object.keys(pos.coins).length : "—", delta: pos ? `${flagged} flagged · ${ago(pos.at)}` : "not run yet", ico: "chart", color: "#0ea5e9" })}
    ${kpi({ label: "News events for our coins", value: news ? news.coin_events.length : "—", delta: news ? `${hi} high severity · ${d.news.headlines} headlines read` : "not run yet", ico: "report", color: "#8b5cf6" })}
    ${kpi({ label: "Delistings in force", value: (d.delistings || []).length, delta: "Binance spot · blocks new buys", ico: "alert", color: "var(--danger)" })}
    ${kpi({ label: "Binding risk resource", value: al ? titleCase(al.binding_resource) : "—", delta: al ? `stress ${al.stress_btc_minus10_now_pct}% of ${al.stress_limit_pct}% · exposure ${al.exposure_now_pct}%` : "runs with portfolio construction", ico: "shield", color: "#f59e0b" })}
  </div>`;
}

function positioningCard(d) {
  const pos = d.positioning;
  if (!pos) return card("Derivatives Positioning Officer", empty("No report yet", "Runs at the start of every cycle.", "chart"));
  const held = new Set(d.held || []);
  const rows = Object.values(pos.coins).sort((a, b) => (b.flags?.length || 0) - (a.flags?.length || 0) || (held.has(b.coin) - held.has(a.coin)) || b.open_interest_usdt - a.open_interest_usdt);
  return card("Derivatives Positioning Officer", html`${chainLine(d.reports_to.positioning_officer)}
    <div class="table-wrap mt"><table class="t"><thead><tr><th>Coin</th><th class="num">Funding /8h</th><th class="num">≈ a year</th><th class="num">Premium</th><th class="num">OI</th><th class="num">OI 24h</th><th class="num">Long/short</th><th class="num">Taker 24h</th><th>Flags</th></tr></thead>
    <tbody>${rows.map((p) => html`<tr><td><b>${p.coin}</b>${held.has(p.coin) ? html` <span class="badge sm">held</span>` : ""}</td>
      <td class="num ${p.funding_rate_pct_8h > 0.03 ? "down" : p.funding_rate_pct_8h < 0 ? "up" : ""}">${p.funding_rate_pct_8h.toFixed(4)}%</td><td class="num">${Math.round(p.funding_annualised_pct)}%</td>
      <td class="num">${pct(p.perp_premium_pct, 3)}</td><td class="num">$${(p.open_interest_usdt / 1e6).toFixed(1)}M</td><td class="num ${p.open_interest_change_24h_pct > 0 ? "up" : "down"}">${pct(p.open_interest_change_24h_pct, 1)}</td>
      <td class="num">${p.long_short_account_ratio.toFixed(2)}</td><td class="num">${p.taker_buy_sell_24h.toFixed(2)}</td>
      <td>${(p.flags || []).map((f) => html`<span title="${f}">${statusBadge(FLAG[flagName(f)] || "hold", flagName(f))}</span> `)}</td></tr>`)}</tbody></table></div>
    <div class="tiny muted mt-s">Binance USDⓈ-M perpetuals · ${ago(pos.at)} · ${(pos.no_perpetual || []).length} coin(s) have no perpetual${pos.errors ? ` · ${pos.errors} fetch error(s)` : ""}. 0.01% funding per 8h is neutral (≈11% a year).</div>`, { flush: false });
}

function newsCard(d) {
  const st = d.news;
  if (!st?.report) return card("News & Incident Officer", empty("No report yet", "Runs alongside research every cycle.", "report"));
  const r = st.report;
  return card("News & Incident Officer", html`${chainLine(d.reports_to.news_officer)}
    <div class="small mt">${r.summary}</div>
    <div class="section-title mt">Events for the firm's coins</div>
    ${r.coin_events?.length ? html`<div class="table-wrap"><table class="t"><thead><tr><th>Coin</th><th>Event</th><th>Severity</th><th>Action</th><th>Headline</th></tr></thead>
      <tbody>${r.coin_events.map((e) => html`<tr><td><b>${e.coin}</b></td><td class="small">${titleCase(e.event.replaceAll("_", " "))}<div class="tiny muted">${e.direction}</div></td><td>${statusBadge(SEV[e.severity], e.severity)}</td>
        <td>${statusBadge(ACT[e.action] ?? "", e.action.replaceAll("_", " "))}</td><td class="small">${e.headline}<div class="tiny muted">${e.source} · ${e.why}</div></td></tr>`)}</tbody></table></div>`
      : html`<div class="small muted">No headline is about the firm's coins.</div>`}
    ${r.market_wide?.length ? html`<div class="section-title mt">Market-wide</div><ul class="small" style="margin:6px 0 0 18px;padding:0">${r.market_wide.map((m) => html`<li style="margin:3px 0">${statusBadge(m.impact === "bullish" ? "approve" : m.impact === "bearish" ? "reject" : "", m.impact)} ${m.headline} <span class="muted tiny">${m.source} · ${m.why}</span></li>`)}</ul>` : ""}
    ${(d.delistings || []).length ? html`<div class="section-title mt">Binance spot delistings (new buys blocked)</div><ul class="small" style="margin:6px 0 0 18px;padding:0">${d.delistings.map((x) => html`<li>${x.title}</li>`)}</ul>` : ""}
    <div class="tiny muted mt-s">${st.headlines} headlines from CoinDesk, Cointelegraph, The Block and Decrypt plus Binance announcements · cycle ${st.cycle_id} · ${ago(st.at)}${st.feed_errors?.length ? ` · feed errors: ${st.feed_errors.join("; ")}` : ""}</div>`);
}

function allocationCard(d) {
  const p = d.allocation;
  if (!p) return card("Portfolio Risk Allocator", empty("No plan yet", "Runs when the PM has ideas or adds to size.", "shield"));
  return card("Portfolio Risk Allocator", html`${chainLine(d.reports_to.risk_allocator)}
    <div class="small mt">${p.summary}</div>
    ${p.lines?.length ? html`<div class="table-wrap mt"><table class="t"><thead><tr><th class="num">Rank</th><th>Coin</th><th class="num">House EV</th><th class="num">β</th><th class="num">Planned</th><th class="num">Allocated</th><th class="num">Expected</th><th>Limited by</th></tr></thead>
      <tbody>${p.lines.map((l) => html`<tr><td class="num">${l.rank}</td><td><b>${l.coin}</b> <span class="badge sm">${l.kind}</span></td><td class="num ${l.house_ev_pct > 0 ? "up" : "down"}">${pct(l.house_ev_pct)}</td><td class="num">${l.beta_to_btc.toFixed(2)}</td>
        <td class="num">${inr(l.planned_inr)}</td><td class="num"><b>${inr(l.allocated_inr)}</b></td><td class="num">${inr(l.expected_inr)}</td><td class="small">${l.binding || "—"}</td></tr>`)}</tbody></table></div>` : ""}
    ${p.swaps?.length ? html`<div class="section-title mt">Swaps that gain</div><ul class="small" style="margin:6px 0 0 18px;padding:0">${p.swaps.map((s) => html`<li>Sell ${inr(s.sell_value_inr)} of <b>${s.sell}</b> (hold ≈${inr(s.hold_expected_inr)} expected, exit ≈${inr(s.exit_cost_inr)}) to buy ${inr(s.buy_inr)} of <b>${s.buy}</b> (≈${inr(s.buy_expected_inr)}): gain ≈<b>${inr(s.gain_inr)}</b></li>`)}</ul>` : ""}
    <div class="tiny muted mt-s">Cycle ${p.cycle_id} · ${ago(p.at)} · binding resource: ${p.binding_resource}</div>`);
}

export async function render(ctx) {
  const load = async (animate) => {
    const d = await api("/officers");
    ctx.set(html`${intro(d)}${kpis(d)}
      <div class="mt anim">${positioningCard(d)}</div>
      <div class="grid g2 mt anim">${newsCard(d)}${allocationCard(d)}</div>`, { animate });
  };
  await load(true);
  const refresh = debounce(() => load(false), 1500);
  ctx.on((m) => { if (m.type === "cycle" || m.type === "memo") refresh(); });
}
