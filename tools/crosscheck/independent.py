"""Independent implementation of the quant desk's measures, written from the
formulas' definitions, for comparison with the Go engine on the same candles.

  python3 independent.py fetch fixture.json ENA,ADA,BTC     # real candles from Binance
  QUANT_FIXTURE=fixture.json QUANT_OUT=go.json go test -run TestQuantCrossCheck ./internal/firm/
  python3 independent.py compute fixture.json py.json        # then compare go.json with py.json"""
import json, math, sys, urllib.request

def fetch(sym, limit=1000):
    u = f"https://api.binance.com/api/v3/klines?symbol={sym}USDT&interval=1h&limit={limit}"
    rows = json.load(urllib.request.urlopen(urllib.request.Request(u, headers={"User-Agent": "xcheck"}), timeout=20))
    return [[float(r[0]), float(r[1]), float(r[2]), float(r[3]), float(r[4]), float(r[7])] for r in rows]

def mean(x): return sum(x) / len(x)
def sd(x):
    m = mean(x); return math.sqrt(sum((v - m) ** 2 for v in x) / (len(x) - 1))

def rogers_satchell(c):  # per bar u(u-c)+d(d-c) with u=ln H/O, d=ln L/O, c=ln C/O
    s = [math.log(h / o) * (math.log(h / o) - math.log(cl / o)) + math.log(l / o) * (math.log(l / o) - math.log(cl / o)) for _, o, h, l, cl, _ in c]
    return math.sqrt(max(0.0, mean(s)))

def ewma(r, lam):
    v = mean([x * x for x in r[:24]])
    for x in r[24:]: v = lam * v + (1 - lam) * x * x
    return math.sqrt(v)

def variance_ratio(r, q):  # Lo & MacKinlay (1988), heteroskedasticity-robust z
    n, mu = len(r), mean(r)
    dev2 = [(x - mu) ** 2 for x in r]
    s2a = sum(dev2) / (n - 1)
    m = q * (n - q + 1) * (1 - q / n)
    s2c = sum((sum(r[t - q + 1:t + 1]) - q * mu) ** 2 for t in range(q - 1, n)) / m
    vr = s2c / s2a
    den = sum(dev2) ** 2
    theta = sum((2 * (q - j) / q) ** 2 * n * sum(dev2[t] * dev2[t - j] for t in range(j, n)) / den for j in range(1, q))
    return vr, (vr - 1) * math.sqrt(n) / math.sqrt(theta)

def beta(x, y):
    mx, my = mean(x), mean(y)
    cov = sum((a - mx) * (b - my) for a, b in zip(x, y)); var = sum((b - my) ** 2 for b in y)
    return cov / var

def corr(x, y):
    mx, my = mean(x), mean(y)
    num = sum((a - mx) * (b - my) for a, b in zip(x, y))
    return num / math.sqrt(sum((a - mx) ** 2 for a in x) * sum((b - my) ** 2 for b in y))

def metrics(c, btc, qv24):
    c = c[-720:]
    closes = [r[4] for r in c]
    lr = [math.log(closes[i] / closes[i - 1]) for i in range(1, len(closes))]
    h = rogers_satchell(c)
    out = {"hours_used": len(c), "rs_vol_hourly_pct": h * 100, "rs_vol_daily_pct": h * math.sqrt(24) * 100}
    e = ewma(lr, 0.9715)
    out["ewma_vol_daily_pct"], out["vol_regime"] = e * math.sqrt(24) * 100, e / h
    out["variance_ratio_6h"], out["variance_ratio_6h_z"] = variance_ratio(lr, 6)
    out["variance_ratio_24h"], out["variance_ratio_24h_z"] = variance_ratio(lr, 24)
    mom = {}
    for key, hrs in (("1d", 24), ("3d", 72), ("7d", 168), ("14d", 336)):
        mom[key] = math.log(closes[-1] / closes[-1 - hrs]) / (h * math.sqrt(hrs))
        out[f"momentum_{key}_z"] = mom[key]
    clip = lambda v: max(-1.0, min(1.0, v / 2))
    out["momentum_score"] = sum(clip(v) for v in (round(mom["1d"], 2), round(mom["3d"], 2), round(mom["7d"], 2), round(mom["14d"], 2))) / 4
    week = c[-168:]
    am = [abs(cl / o - 1) * 100 / (q / 1e6) for _, o, _, _, cl, q in week if q > 0 and o > 0]
    out["amihud_pct_per_musd"] = mean(am)
    out["liquidity_tier"] = "deep" if qv24 >= 300e6 else "normal" if qv24 >= 30e6 else "thin"
    mx = 0.0
    for i in range(30):
        a, b = len(closes) - 1 - 24 * (i + 1), len(closes) - 1 - 24 * i
        if a >= 0: mx = max(mx, (closes[b] / closes[a] - 1) * 100)
    out["max_daily_return_30d_pct"] = mx
    wr = [math.log(week[i][4] / week[i - 1][4]) for i in range(1, len(week))]
    m, s = mean(wr), sd(wr)
    out["skew_7d"] = mean([((x - m) / s) ** 3 for x in wr])
    out["excess_kurtosis_7d"] = mean([((x - m) / s) ** 4 for x in wr]) - 3
    bt = {int(btc[i][0]): btc[i][4] / btc[i - 1][4] - 1 for i in range(1, len(btc))}
    pairs = [(week[i][4] / week[i - 1][4] - 1, bt[int(week[i][0])]) for i in range(1, len(week)) if int(week[i][0]) in bt]
    x, y = [p[0] for p in pairs], [p[1] for p in pairs]
    out["beta_btc_7d"], out["corr_btc_7d"] = beta(x, y), corr(x, y)
    dn = [(a, b) for a, b in pairs if b < 0]
    out["downside_beta_btc_7d"] = beta([a for a, _ in dn], [b for _, b in dn])
    return out

if __name__ == "__main__":
    mode, path = sys.argv[1], sys.argv[2]
    if mode == "fetch":
        coins = sys.argv[3].split(",")
        fx = {"candles": {c: fetch(c) for c in coins}, "quote_vol_24h": {}}
        for c in coins:
            t = json.load(urllib.request.urlopen(f"https://api.binance.com/api/v3/ticker/24hr?symbol={c}USDT", timeout=20))
            fx["quote_vol_24h"][c] = float(t["quoteVolume"])
        json.dump(fx, open(path, "w"))
        print("fixture:", {c: len(v) for c, v in fx["candles"].items()})
    else:
        fx = json.load(open(path))
        res = {c: metrics(v, fx["candles"]["BTC"], fx["quote_vol_24h"][c]) for c, v in fx["candles"].items()}
        json.dump(res, open(sys.argv[3], "w"), indent=1)
