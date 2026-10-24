import { html, api, icon, card, statusBadge, sideBadge, chainView, inr, pct, price, dateTime, empty, debounce, pager, pageQuery, moreButton, bindMore } from "../ui.js";
import { openProposal } from "./common.js";

let filter = "";

// view shows a page of proposals (already of the chosen status) with the
// counts per status, which the database keeps.
function view(shown, counts) {
  const total = Object.values(counts).reduce((a, b) => a + b, 0);
  const tabs = [["", "All", total], ["proposed", "In review", counts.proposed || 0], ["approved", "Approved", counts.approved || 0], ["executed", "Executed", counts.executed || 0], ["rejected", "Rejected", counts.rejected || 0], ["expired", "Expired", counts.expired || 0], ["failed", "Failed", counts.failed || 0]];
  return html`
  <div class="card anim" style="padding:14px 18px">
    <div class="row wrap"><div class="small text-2" style="max-width:720px">Every money decision passes seven gates: two deterministic engines (hard risk limits incl. portfolio VaR, stress and latency bandwidth; policy rules), three independent approvers ruling in parallel (Desk Head, CRO, CCO), <b>the CIO's final decision</b>, and a freshness gate that re-prices the order live and refuses any trade already played out. Approvers may cut size but never increase it; any rejection stops the trade.</div>
      <span class="spacer"></span><div class="tabs">${tabs.map(([k, l, n]) => html`<button class="tab ${filter === k ? "active" : ""}" data-f="${k}">${l} <span class="muted">${n}</span></button>`)}</div></div>
  </div>
  <div class="stack mt anim">
    ${shown.length ? shown.map((p) => html`<div class="card" data-proposal="${p.id}" style="padding:14px 18px;cursor:pointer">
      <div class="row wrap">${sideBadge(p.action)}<b style="font-size:15px">${p.coin}</b><span class="muted small">Proposal #${p.id} · cycle ${p.cycle_id} · ${dateTime(p.created_at)}</span>${p.origin === "systematic" ? html`<span class="badge sm info">systematic</span>` : ""}${statusBadge(p.status)}
        <span class="spacer"></span>
        ${p.action === "BUY" ? html`<span class="small text-2">requested <span class="num">${inr(p.size_inr)}</span></span>${icon("arrowRight", 'style="width:14px;height:14px;color:var(--muted)"')}<b class="num">${p.status === "rejected" ? "—" : inr(p.final_size_inr || p.current_size_inr)}</b>`
          : html`<span class="small">Sell ${(p.sell_fraction * 100).toFixed(0)}%</span>`}</div>
      <div class="mt-s">${chainView(p.approvals, { showPending: p.status === "proposed" })}</div>
      ${p.action === "BUY" ? html`<div class="row wrap mt-s small text-2" style="gap:16px">
        <span>Entry <b class="num">${price(p.entry_usdt)}</b></span><span>Stop <b class="num">${price(p.stop_usdt)}</b></span><span>Target <b class="num">${price(p.target_usdt)}</b></span>
        <span>R:R <b class="num">${p.reward_risk}</b></span><span>EV <b class="num">${pct(p.consensus ? p.consensus.ev_pct : p.ev_pct)}</b></span><span>Target-first <b>${Math.round((p.consensus ? p.consensus.p_target : p.win_probability) * 100)}%</b></span>
        ${p.math ? html`<span>Mechanical ${statusBadge(p.math.mechanical_signal)} MC ${Math.round(p.math.mc_prob_target_first * 100)}% · hist ${Math.round(p.math.hist_prob_target_first * 100)}%</span>` : ""}</div>` : ""}
      ${p.status_reason ? html`<div class="small mt-s ${p.status === "rejected" || p.status === "failed" ? "down" : "text-2"}">${p.status_reason}</div>` : ""}
    </div>`) : card(null, empty("Nothing here yet", "Proposals appear when the PM or the systematic sleeve acts on the forecast consensus.", "checkCircle"))}
  </div>`;
}

export async function render(ctx) {
  const pages = () => pager((before) => pageQuery(`/proposals${filter ? `?status=${filter}` : ""}`, before));
  let props = pages(), counts = {};
  const show = (animate) => {
    ctx.set(html`${view(props.items, counts)}${moreButton(props)}`, { animate });
    ctx.el.querySelectorAll("[data-f]").forEach((b) => (b.onclick = () => { filter = b.dataset.f; props = pages(); load(false); }));
    ctx.el.querySelectorAll("[data-proposal]").forEach((r) => (r.onclick = () => openProposal(props.items.find((p) => p.id == r.dataset.proposal))));
    bindMore(ctx.el, props, () => show(false));
  };
  const load = async (animate) => {
    [counts] = await Promise.all([api("/proposals/counts"), props.items.length ? props.refresh() : props.first()]);
    show(animate);
  };
  await load(true);
  const refresh = debounce(() => load(false), 1000);
  ctx.on((m) => { if (m.type === "proposal") refresh(); });
}
