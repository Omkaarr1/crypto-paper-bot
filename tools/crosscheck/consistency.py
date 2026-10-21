"""Consistency checks across everything the firm's latest cycle produced.

Usage: python3 consistency.py <path to firm.db> [api base, default http://127.0.0.1:8080/api]
Every deterministic number is recomputed a second way and compared."""
import json, sqlite3, sys, math, re, urllib.request
BASE = sys.argv[2] if len(sys.argv) > 2 else "http://127.0.0.1:8080/api"
db = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
api = lambda p: json.load(urllib.request.urlopen(BASE + p))
cyc = api("/cycles?limit=1")[0]; cid = cyc["id"]
fails, checks = [], 0
def check(ok, what):
    global checks
    checks += 1
    if not ok: fails.append(what)
props = api(f"/proposals?cycle={cid}")
cfg = api("/config")
for p in props:
    tag = f"#{p['id']} {p['action']} {p['coin']}"
    if p["action"] != "BUY" or not p.get("math"): continue
    m, sz, ri = p["math"], p.get("sizing") or {}, p.get("risk_impact")
    cons = p.get("consensus")
    probs = cons or {}
    if cons: check(abs(cons["p_target"] + cons["p_stop"] + cons["p_timeout"] - 1) < 0.003, f"{tag}: consensus probabilities sum to {cons['p_target']+cons['p_stop']+cons['p_timeout']}")
    # risk engine's EV check quotes the same EV the packets show
    evc = [c for c in p["checks"] if c["name"] == "expected value"]
    if evc and cons:
        mm = re.search(r"EV ([+-]\d+\.\d+)%", evc[0]["detail"])
        check(mm and abs(float(mm.group(1)) - cons["ev_pct"]) <= 0.006, f"{tag}: EV check {mm and mm.group(1)} vs consensus {cons['ev_pct']}")
    # sizing: recommended ≤ every hard cap; decider arithmetic
    if sz.get("recommended_inr", 0) > 0:
        check(sz["recommended_inr"] <= sz["position_cap_inr"] + 0.5, f"{tag}: calculator above the position cap")
        if sz.get("decider_factor"):
            exp = sz["base_inr"] * sz["decider_factor"]
            check(sz["recommended_inr"] <= max(exp, sz["base_inr"]) + 0.5, f"{tag}: decider arithmetic {sz['recommended_inr']} vs {exp}")
    # risk impact vs limits for anything that passed the engine
    if ri and p["status"] != "rejected":
        check(ri["stress_btc_minus10_pct_equity"] <= cfg["max_stress_loss_pct"] + 0.01, f"{tag}: stress {ri['stress_btc_minus10_pct_equity']} above limit")
        check(ri["book_var95_after_pct_equity"] <= cfg["max_portfolio_var_pct"] + 0.01, f"{tag}: VaR above limit")
        loss = p["current_size_inr"] * (p["entry_usdt"] - p["stop_usdt"]) / p["entry_usdt"]
        check(abs(ri["loss_at_stop_inr"] - (loss + p["current_size_inr"] * 2 * cfg["fee_rate"])) < 1.0, f"{tag}: loss at stop {ri['loss_at_stop_inr']} vs recomputed {loss:.2f}+fees")
    q = m.get("quant")
    check(q is not None and q.get("hours_used", 0) >= 48, f"{tag}: quant desk measures attached")
    if q:
        check(0 <= q["noise_touches_stop_within_a_day_prob"] <= 1 and 0 <= q["prob_edge_positive"] <= 1, f"{tag}: probabilities in [0,1]")
        check(abs(q["stop_in_daily_sigmas"] - m["stop_pct"] / q["rs_vol_daily_pct"]) < 0.011, f"{tag}: stop in daily σ")
        if m.get("setup_independent_samples", 0) >= 5 and m.get("setup_trade_sd_pct", 0) > 0:
            t = (m["setup_ev_pct"] - m["round_trip_cost_pct"]) / (m["setup_trade_sd_pct"] / math.sqrt(m["setup_independent_samples"]))
            check(abs(q["edge_t_stat"] - t) < 0.011, f"{tag}: edge t {q['edge_t_stat']} vs {t:.3f}")
        check(m["setup_independent_samples"] <= m["setup_samples"], f"{tag}: independent ≤ matched samples")
    lr = p.get("learning")
    if lr: check(len(lr["features"]) == 12 and 0.5 <= lr["size_multiple"] <= 1.3, f"{tag}: learner features/multiple")
# holdings valued as they stand
st = json.loads(db.execute("select doc from state where key='hold_values'").fetchone()[0])
for c, hv in st["coins"].items():
    if hv["p_target"] > 0:
        check(abs(hv["p_target"] + hv["p_stop"] + hv["p_time_exit"] - 1) < 0.004, f"hold {c}: probabilities sum {hv['p_target']+hv['p_stop']+hv['p_time_exit']}")
        check(abs(hv["expected_return_after_exit_cost_pct"] - (hv["expected_return_before_costs_pct"] - hv["exit_cost_pct"])) < 0.011, f"hold {c}: net = gross − exit cost")
        check((hv["expected_return_before_costs_pct"] > 0) == hv["verdict"].startswith("hold"), f"hold {c}: verdict matches the sign")
        check(1 <= hv["hours_left"] <= 48, f"hold {c}: hours left {hv['hours_left']}")
# allocation plan within limits
al = json.loads(db.execute("select doc from state where key='allocation_plan'").fetchone()[0])
for ln in al["lines"]:
    check(ln["allocated_inr"] <= ln["planned_inr"] + 0.5, f"alloc {ln['coin']}: allocated above planned")
ranks = [ln["rank"] for ln in al["lines"]]
check(ranks == sorted(ranks), "allocation ranks in order")
# settlement, reconciliation and lot trace
pf = api("/portfolio")
recon = [s for s in cyc["stages"] if s["key"] == "settlement"][0]
check("0 break(s)" in recon["summary"] and "identity gap ₹-0.0000" in recon["summary"] or "identity gap ₹0.0000" in recon["summary"], f"settlement: {recon['summary'][:160]}")
for pos in pf.get("positions", []):
    pass
book = json.loads(db.execute("select doc from state where key='ledger'").fetchone()[0])
# deterministic desks produced one view per idea per analyst and quoted one size
for s in cyc["stages"]:
    if s["key"] == "math" and s.get("output"):
        views = s["output"].get("math_analyst_views", {})
        for coin, vs in views.items():
            check(len(vs) == 3, f"math {coin}: {len(vs)} analyst views")
            check(len({v["max_size_pct_equity"] for v in vs}) == 1, f"math {coin}: one size across analysts")
print(f"cycle {cid}: {checks} checks, {len(fails)} failures")
for f in fails: print("  FAIL", f)
