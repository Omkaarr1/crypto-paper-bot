import { html, api, card, inr, pct, cls, price, ago, empty, debounce, num, titleCase, statusBadge } from "../ui.js";
import { sparkline, gauge } from "../charts.js";

function view(m) {
  if (!m.ready) return card(null, empty("Waiting for market data", "The Market Data Engineer fetches the universe at the start of every cycle.", "chart"));
  const coins = m.coins.map((c) => c.data);
  const up = coins.filter((c) => c.change_24h > 0).length;
  return html`
  <div class="grid g4 anim">
    <div class="card kpi"><div class="label">USDT / INR</div><div class="value">₹${num(m.usdt_inr, 2)}</div><div class="delta muted">CoinGecko · converts every mark</div></div>
    <div class="card kpi" style="display:flex;align-items:center;gap:14px"><div>${gauge(m.fear_greed.value, m.fear_greed.classification)}</div><div><div class="label">Fear & Greed</div><div class="small text-2">Crowd sentiment (alternative.me)</div></div></div>
    <div class="card kpi"><div class="label">BTC dominance</div><div class="value">${num(m.global.btc_dominance, 1)}%</div><div class="delta muted">ETH ${num(m.global.eth_dominance, 1)}%</div></div>
    <div class="card kpi"><div class="label">Market breadth (24h)</div><div class="value">${up}/${coins.length}</div><div class="delta ${cls(m.global.market_cap_change_24h)}">total cap ${pct(m.global.market_cap_change_24h)}</div></div>
  </div>
  <div class="mt anim">${card("Universe", html`<div class="table-wrap"><table class="t">
    <thead><tr><th>#</th><th>Coin</th><th class="num">Price (USDT)</th><th class="num">Price (INR)</th><th class="num">1h</th><th class="num">24h</th><th class="num">7d</th><th>48h</th><th class="num">RSI 1h / 4h</th><th>Trend 4h</th><th class="num">ATR</th><th class="num">Spread</th><th class="num">Vol 24h</th><th>Screen</th></tr></thead>
    <tbody>${m.coins.map(({ rank, data: c }) => html`<tr>
      <td class="muted">${rank}</td><td><b>${c.coin}</b>${c.data_issues?.length ? html` <span class="badge sm warn" title="${c.data_issues.join("; ")}">data</span>` : ""}</td>
      <td class="num">${price(c.price_usdt)}</td><td class="num">${inr(c.price_inr)}</td>
      <td class="num ${cls(c.change_1h)}">${pct(c.change_1h)}</td><td class="num ${cls(c.change_24h)}">${pct(c.change_24h)}</td><td class="num ${cls(c.change_7d)}">${pct(c.change_7d)}</td>
      <td>${sparkline(c.spark, { w: 110, h: 28 })}</td>
      <td class="num">${num(c.rsi14_1h, 1)} / ${num(c.rsi14_4h, 1)}</td><td>${statusBadge(c.trend_4h === "up" ? "approve" : c.trend_4h === "down" ? "reject" : "hold", titleCase(c.trend_4h))}</td>
      <td class="num">${num(c.atr14_pct_1h, 2)}%</td><td class="num">${num(c.spread_bps, 2)} bps</td><td class="num">$${num(c.quote_volume_24h / 1e6, 0)}M</td>
      <td style="min-width:150px" title="${(c.reasons || []).join("\n")}"><div class="row small"><b class="num">${Math.round(c.score)}</b><span class="badge sm ${c.signal.includes("long") ? "success" : c.signal === "avoid" ? "danger" : ""}">${titleCase(c.signal)}</span></div>
        <div class="progress mt-s ${c.score >= 58 ? "success" : c.score <= 35 ? "danger" : "warn"}" style="height:5px"><span style="width:${c.score}%"></span></div></td></tr>`)}</tbody></table></div>`,
    { flush: true, sub: `snapshot ${ago(m.at)} · Binance spot · hover a score for the screener's reasons` })}</div>
  ${m.issues?.length ? html`<div class="mt">${card("Data issues", html`<ul class="list-plain small">${m.issues.map((i) => html`<li>${i}</li>`)}</ul>`)}</div>` : ""}`;
}

export async function render(ctx) {
  const load = async (animate) => ctx.set(view(await api("/market")), { animate });
  await load(true);
  const refresh = debounce(() => load(false), 800);
  ctx.on((m) => { if (m.type === "market") refresh(); });
}
