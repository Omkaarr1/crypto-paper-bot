import { html, api, post, icon, card, toast, modelLabel, inr, titleCase, org } from "../ui.js";

function kv(rows) {
  return html`<dl class="kv">${rows.map(([k, v, env]) => html`<dt>${k}</dt><dd><span class="bold">${v}</span>${env ? html` <span class="mono tiny muted">${env}</span>` : ""}</dd>`)}</dl>`;
}

export async function render(ctx) {
  const load = async (animate) => {
    const [c, ov] = await Promise.all([api("/config"), api("/overview")]);
    const st = ov.status;
    const roleCounts = {};
    org.list.forEach((a) => (roleCounts[a.role] = (roleCounts[a.role] || 0) + 1));
    const teams = Object.entries(roleCounts).filter(([, n]) => n > 1);
    ctx.set(html`
      <div class="grid g3 anim">
        ${card("Controls", html`
          <div class="stack" style="gap:10px">
            <button class="btn primary" data-act="run" ${st.cycle_active ? "disabled" : ""}>${icon("play")} Run a full cycle now</button>
            <button class="btn" data-act="${st.paused ? "resume" : "pause"}">${icon(st.paused ? "play" : "pause")} ${st.paused ? "Resume the schedule" : "Pause the schedule"}</button>
            <button class="btn" data-act="reports">${icon("report")} Produce reports in the next cycle</button>
          </div>
          <p class="small text-2">Pausing stops new cycles. The position monitor keeps enforcing approved stop-losses and take-profits either way.</p>`)}
        ${card("Firm", kv([
          ["Name", c.firm_name, "FIRM_NAME"], ["Starting capital", inr(c.starting_capital_inr), "STARTING_CAPITAL_INR"],
          ["Cycle interval", c.cycle_interval, "CYCLE_INTERVAL"], ["Position monitor", c.monitor_interval, "MONITOR_INTERVAL"],
          ["Candidates / cycle", c.candidates_per_cycle, "CANDIDATES_PER_CYCLE"], ["Ideas / cycle", c.ideas_per_cycle, "IDEAS_PER_CYCLE"],
          ["Reports every", `${c.report_every_cycles} cycles`, "REPORT_EVERY_CYCLES"],
          ["Follow-up tasks / cycle", c.max_follow_up_tasks_per_cycle, "MAX_FOLLOW_UPS"], ["Data folder", c.data_dir, "DATA_DIR"]]))}
        ${card("AI engine (Claude Code)", kv([
          ["Mode", c.llm_mode === "mock" ? "Mock (offline)" : "Claude Code CLI", "LLM_MODE"], ["All agents", modelLabel(c.model_default), "MODEL_DEFAULT"],
          ["Final money decisions (CIO)", modelLabel(c.model_final_decision), "MODEL_FINAL_DECISION"], ["Thinking effort", c.effort, "AGENT_EFFORT"],
          ["Parallel calls", c.llm_concurrency, "LLM_CONCURRENCY"], ["Daily budget", c.daily_budget_usd > 0 ? "$" + c.daily_budget_usd : "No limit", "DAILY_BUDGET_USD"],
          ["Monte Carlo", `${c.monte_carlo_paths} paths × ${c.monte_carlo_horizon_hours}h`, "MC_PATHS / MC_HORIZON_HOURS"],
          ["Retries per agent", `${c.llm_retries} (last attempt: plain-text JSON)`, "LLM_RETRIES"], ["Drift kept", `${Math.round(c.drift_shrink * 100)}% of recent trend`, "DRIFT_SHRINK"],
          ["Consensus BUY bar", `EV ≥ ${c.consensus_min_ev_pct}% and ≥ ${Math.round(c.min_confirm_score * 100)}% confirmations`, "CONSENSUS_MIN_EV_PCT / MIN_CONFIRM_SCORE"],
          ["Systematic sleeve", c.systematic_sleeve ? `on · ${Math.round(c.systematic_size_fraction * 100)}% size · max ${c.systematic_max_per_cycle}/cycle` : "off", "SYSTEMATIC_SLEEVE"]]))}
      </div>
      <div class="grid g3 mt anim">
        ${card("Risk limits", kv([
          ["Max risk per trade", c.max_risk_per_trade_pct + "% of equity", "MAX_RISK_PER_TRADE_PCT"], ["Max position", c.max_position_pct + "% of equity", "MAX_POSITION_PCT"],
          ["Max gross exposure", c.max_exposure_pct + "%", "MAX_EXPOSURE_PCT"], ["Max open positions", c.max_open_positions, "MAX_OPEN_POSITIONS"],
          ["Min reward : risk", c.min_reward_risk, "MIN_REWARD_RISK"], ["Stop distance", `${c.min_stop_pct}–${c.max_stop_pct}%`, "MIN_STOP_PCT / MAX_STOP_PCT"],
          ["Drawdown kill-switch", c.max_drawdown_pct + "%", "MAX_DRAWDOWN_PCT"], ["Daily loss limit", c.daily_loss_limit_pct + "%", "DAILY_LOSS_LIMIT_PCT"],
          ["Min order", inr(c.min_order_inr), "MIN_ORDER_INR"], ["Fee", (c.fee_rate * 100).toFixed(2) + "% per side", "FEE_RATE"],
          ["Max slippage", c.max_slippage_bps + " bps", "MAX_SLIPPAGE_BPS"],
          ["Max book VaR95 (1 day)", c.max_portfolio_var_pct + "% of equity", "MAX_PORTFOLIO_VAR_PCT"], ["Max BTC −10% stress loss", c.max_stress_loss_pct + "% of equity", "MAX_STRESS_LOSS_PCT"],
          ["Order time-to-live", c.order_ttl, "ORDER_TTL"], ["Latency bandwidth", c.latency_sigmas + "σ", "LATENCY_SIGMAS"],
          ["Max drift before execution", (c.max_drift_of_stop * 100) + "% of stop distance", "MAX_DRIFT_OF_STOP"],
          ["Realistic targets", `target-first ≥ ${Math.round(c.min_target_prob * 100)}%, time exit ≤ ${Math.round(c.max_timeout_prob * 100)}%, target ≤ ${c.max_target_sigma}σ`, "MIN_TARGET_PROB / MAX_TIMEOUT_PROB / MAX_TARGET_SIGMA"],
          ["Gap-risk sizing", `1-day VaR loss ≤ ${c.var_budget_multiple}× risk budget`, "VAR_BUDGET_MULTIPLE"]]))}
        ${card("Compliance policy", kv([
          ["Restricted coins", (c.restricted_coins || []).join(", ") || "none", "RESTRICTED_COINS"], ["Stop-out cooldown", c.stop_cooldown, "STOP_COOLDOWN"],
          ["Max trades per day", c.max_trades_per_day > 0 ? c.max_trades_per_day : "No limit", "MAX_TRADES_PER_DAY"], ["Min 24h volume", "$" + (c.min_volume_usdt / 1e6).toFixed(0) + "M", "MIN_VOLUME_USDT"]]))}
        ${card("Universe & headcount", html`<div class="row wrap" style="gap:6px">${c.universe.map((u) => html`<span class="badge primary">${u}</span>`)}</div>
          <div class="tiny muted mt-s">UNIVERSE · quoted in ${c.quote_asset}, booked in INR</div>
          <div class="section-title">Multi-seat teams</div>${teams.map(([r, n]) => html`<div class="row small"><span>${titleCase(r)}</span><span class="spacer"></span><b>${n}</b></div>`)}
          <div class="tiny muted mt-s">HEADCOUNT=technical_analyst:3,math_analyst:4,…</div>`)}
      </div>
      <div class="card mt anim" style="padding:14px 18px"><div class="small text-2">${icon("info", 'style="width:14px;height:14px;vertical-align:-2px"')} Change settings in <span class="mono">firm.env</span> (or the environment) and restart the container: <span class="mono">docker compose up -d</span>. Paper trading only: no exchange keys are used and no real money moves.</div></div>`, { animate });
    ctx.el.querySelectorAll("[data-act]").forEach((b) => (b.onclick = async () => {
      const r = await post(`/control/${b.dataset.act}`);
      toast("Done", b.dataset.act === "run" ? (r.queued ? "Cycle started" : "A cycle is already running") : b.dataset.act === "reports" ? "Reports will be produced in the next cycle" : `Schedule ${b.dataset.act}d`, "success", "check");
      load(false);
    }));
  };
  await load(true);
}
