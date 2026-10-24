import { html, api, card, avatar, agentLink, statusBadge, dateTime, empty, debounce, titleCase, pager, pageQuery, moreButton, bindMore } from "../ui.js";

let status = "";

export async function render(ctx) {
  const pages = () => pager((before) => pageQuery(`/tasks${status ? `?status=${status}` : ""}`, before));
  let p = pages();
  const load = async (animate) => {
    await (p.items.length ? p.refresh() : p.first());
    show(animate);
  };
  const show = (animate) => {
    const tasks = p.items;
    const tabs = [["", "All"], ["queued", "Queued"], ["running", "Running"], ["done", "Done"], ["failed", "Failed"], ["denied", "Denied"]];
    ctx.set(html`
      <div class="card anim" style="padding:14px 18px"><div class="row wrap">
        <div class="small text-2" style="max-width:700px">A superior can assign work to anyone <b>below them</b> in the reporting line, never sideways or upward; those attempts are denied and logged. Managers can also task their reports during their own work; those run in the cycle's follow-up stage and answers go to the manager's inbox.</div>
        <span class="spacer"></span><div class="tabs">${tabs.map(([k, l]) => html`<button class="tab ${status === k ? "active" : ""}" data-s="${k}">${l}</button>`)}</div></div></div>
      <div class="mt anim">${card(null, tasks.length ? html`${tasks.map((t) => html`<div class="memo">${avatar(t.from, "sm")}<div style="min-width:0">
        <div class="m-head">${agentLink(t.from)}<span class="muted">assigned to</span>${agentLink(t.to)}${statusBadge(t.status)}<span class="badge sm">${titleCase(t.origin)}</span>${t.coin ? html`<span class="badge sm outline">${t.coin}</span>` : ""}
          <span class="muted small">${dateTime(t.created_at)}${t.cycle_id ? ` · cycle ${t.cycle_id}` : ""}</span></div>
        <div class="m-subj">${t.instruction}</div>
        ${t.context ? html`<div class="tiny muted">${t.context}</div>` : ""}
        ${t.answer ? html`<div class="m-body mt-s"><b>Answer</b> (confidence ${t.confidence}): ${t.answer}</div>` : ""}
        ${t.evidence?.length ? html`<ul class="list-plain small text-2">${t.evidence.map((e) => html`<li>${e}</li>`)}</ul>` : ""}
        ${t.error ? html`<div class="small down mt-s">${t.error}</div>` : ""}</div></div>`)}${moreButton(p)}` : empty("No tasks", "", "task"), { flush: true })}</div>`, { animate });
    ctx.el.querySelectorAll("[data-s]").forEach((b) => (b.onclick = () => { status = b.dataset.s; p = pages(); load(false); }));
    bindMore(ctx.el, p, () => show(false));
  };
  await load(true);
  const refresh = debounce(() => load(false), 1000);
  ctx.on((m) => { if (m.type === "task") refresh(); });
}
