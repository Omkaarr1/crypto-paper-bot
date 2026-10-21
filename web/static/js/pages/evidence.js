import { html, api, icon, card, avatar, agentName, org, empty, md, dateTime, titleCase } from "../ui.js";

function pathBar(path, root) {
  const parts = path ? path.split("/") : [];
  const crumbs = [];
  let acc = "";
  parts.forEach((p, i) => {
    acc = acc ? acc + "/" + p : p;
    const locked = root && acc.length < root.length;
    crumbs.push(html`<span class="muted">/</span>${locked ? html`<span class="muted" title="Above this viewer's clearance">${org.agents[p]?.name || p}</span>` : html`<a href="#" data-dir="${acc}">${org.agents[p]?.name || p}</a>`}`);
  });
  return html`<div class="path-bar"><a href="#" data-dir="${root || ""}">${icon("folder", 'style="width:14px;height:14px"')} ${root ? "Clearance root" : "Evidence vault"}</a>${crumbs}</div>`;
}

function entryIcon(e) {
  if (!e.dir) return icon("file");
  if (e.agent) return avatar(e.agent, "sm");
  return icon("folder");
}

export async function render(ctx) {
  let as = ctx.query.as || "";
  let file = ctx.query.path && ctx.query.path.endsWith(".md") ? ctx.query.path : "";
  let dir = ctx.query.path ? (file ? file.split("/").slice(0, -1).join("/") : ctx.query.path) : "";

  const load = async (animate) => {
    let listing, content = null, err = null;
    try {
      listing = await api(`/evidence/list?as=${encodeURIComponent(as)}&path=${encodeURIComponent(dir)}`);
    } catch (e) {
      err = e.message;
      listing = { path: dir, root: "", entries: [] };
    }
    if (file) {
      try { content = (await api(`/evidence/file?as=${encodeURIComponent(as)}&path=${encodeURIComponent(file)}`)).content; }
      catch (e) { content = null; err = e.message; }
    }
    const viewer = org.agents[as];
    ctx.set(html`
      <div class="card anim" style="padding:14px 18px"><div class="row wrap">
        <div style="max-width:700px"><div class="bold">Every agent's work is filed as evidence, in folders that mirror the reporting line.</div>
          <div class="small text-2">A superior's folder contains everyone below them, so higher posts can review their whole chain; peers and juniors cannot see each other's or their superiors' files. Pick a role to see exactly what they can open.</div></div>
        <span class="spacer"></span>
        <div class="row"><label class="small text-2 nowrap" for="as">View as</label>
        <select class="input" id="as"><option value="">Owner (entire firm)</option>${org.deptList.map((d) => html`<optgroup label="${d.name}">${org.list.filter((a) => a.dept === d.id).map((a) => html`<option value="${a.id}" ${as === a.id ? "selected" : ""}>${a.name}</option>`)}</optgroup>`)}</select></div>
      </div>${viewer ? html`<div class="row mt-s small">${avatar(as, "sm")}<span>Viewing as <b>${viewer.name}</b> · clearance root <span class="mono">${listing.root}/</span></span></div>` : ""}</div>
      ${err ? html`<div class="card mt" style="padding:12px 16px;border-color:#f6caca;background:var(--danger-soft)"><div class="row small down">${icon("lock")} <b>Access denied.</b> ${err}</div></div>` : ""}
      <div class="ev-layout mt anim">
        <div class="card"><div class="card-h">${pathBar(listing.path, listing.root)}</div>
          ${listing.entries.length ? html`<ul class="ev-list">${listing.path && listing.path !== listing.root ? html`<li data-dir="${listing.path.split("/").slice(0, -1).join("/")}">${icon("arrowUp")}<span>Up one level</span></li>` : ""}
            ${listing.entries.map((e) => html`<li class="${e.path === file ? "sel" : ""}" ${e.dir ? html`data-dir="${e.path}"` : html`data-file="${e.path}"`}>${entryIcon(e)}
              <span style="min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${e.agent ? agentName(e.agent) : e.name.replace(/\.md$/, "")}</span>
              <span class="cnt">${e.dir ? (e.count != null ? e.count + " items" : "") : dateTime(e.modified)}</span></li>`)}</ul>` : empty("Empty folder", "Evidence appears as agents work.", "folder")}
        </div>
        <div>${file && content != null ? html`<div class="card"><div class="card-h"><span class="mono small" style="word-break:break-all">${file}</span></div><div class="card-b" style="padding:20px 24px">${md(content)}</div></div>`
          : card(null, empty("Select a file", "Each file records who did what, which data they were cleared to see, the exact prompt and their output.", "file"))}</div>
      </div>`, { animate });
    ctx.el.querySelector("#as").onchange = (e) => { as = e.target.value; dir = ""; file = ""; load(false); };
    ctx.el.querySelectorAll("[data-dir]").forEach((el) => (el.onclick = (e) => { e.preventDefault(); dir = el.dataset.dir; file = ""; load(false); }));
    ctx.el.querySelectorAll("[data-file]").forEach((el) => (el.onclick = () => { file = el.dataset.file; load(false); }));
  };
  await load(true);
}
