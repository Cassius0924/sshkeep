#!/usr/bin/python3
"""Render bench/results-host-*.json into docs/bench.png (pure stdlib + headless Chrome).

Usage: plot.py [--out ../docs/bench.png]
"""
import argparse
import glob
import json
import os
import subprocess
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))


def esc(s):
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def chart_total(hosts):
    W, H, PAD_L, PAD_R, PAD_T, PAD_B = 648, 430, 58, 24, 56, 74
    ymax = max(max(r["ssh"]["total_median"], r["sshkeep"]["total_median"],
                   r["oneshot"]["total_median"]) for r in hosts)
    ymax = 4 * (int(ymax) // 4 + 1)
    pw, ph = W - PAD_L - PAD_R, H - PAD_T - PAD_B

    def y(v):
        return PAD_T + ph - v / ymax * ph

    s = []
    for i in range(5):
        v = ymax * i / 4
        yy = y(v)
        s.append(f'<line x1="{PAD_L}" y1="{yy:.1f}" x2="{W-PAD_R}" y2="{yy:.1f}" stroke="#e5e7eb"/>')
        s.append(f'<text x="{PAD_L-8}" y="{yy+4:.1f}" text-anchor="end" font-size="12" fill="#6b7280">{v:.0f}s</text>')
    gw = pw / len(hosts)
    modes = [("ssh", "10 separate ssh calls", "#94a3b8"),
             ("sshkeep", "sshkeep (10 calls)", "#2563eb"),
             ("oneshot", "ssh one-shot (&& chain)", "#fbbf24")]
    bw = min(46, (gw - 40) / 3 - 8)
    for gi, r in enumerate(hosts):
        gx = PAD_L + gi * gw + gw / 2
        start = gx - (3 * bw + 2 * 8) / 2
        for mi, (k, _, col) in enumerate(modes):
            v = r[k]["total_median"]
            bx = start + mi * (bw + 8)
            by = y(v)
            s.append(f'<rect x="{bx:.1f}" y="{by:.1f}" width="{bw:.1f}" height="{PAD_T+ph-by:.1f}" rx="4" fill="{col}"/>')
            lab = f"{v:.2f}" if v < 1 else f"{v:.2f}s"
            s.append(f'<text x="{bx+bw/2:.1f}" y="{by-7:.1f}" text-anchor="middle" font-size="11" font-weight="600" fill="#111827">{lab}</text>')
        sp = r["ssh"]["total_median"] / r["sshkeep"]["total_median"]
        s.append(f'<text x="{gx:.1f}" y="{PAD_T+ph+22:.1f}" text-anchor="middle" font-size="13" font-weight="600" fill="#111827">{esc(r["host"])}</text>')
        s.append(f'<text x="{gx:.1f}" y="{PAD_T+ph+39:.1f}" text-anchor="middle" font-size="10.5" fill="#6b7280">{r["handshake_median"]:.2f}s · {sp:.1f}× faster</text>')
    # legend
    lx = PAD_L
    for k, lab, col in modes:
        s.append(f'<rect x="{lx}" y="{H-24}" width="11" height="11" rx="2" fill="{col}"/>')
        s.append(f'<text x="{lx+16}" y="{H-14}" font-size="11.5" fill="#374151">{esc(lab)}</text>')
        lx += 20 + len(lab) * 6.4
    return (f'<svg width="{W}" height="{H}" viewBox="0 0 {W} {H}" xmlns="http://www.w3.org/2000/svg">'
            + "".join(s) + "</svg>")


def chart_cumulative(hosts):
    W, H, PAD_L, PAD_R, PAD_T, PAD_B = 648, 430, 58, 96, 56, 74
    ymax = max(r["ssh"]["total_median"] for r in hosts)
    ymax = 4 * (int(ymax) // 4 + 1)
    pw, ph = W - PAD_L - PAD_R, H - PAD_T - PAD_B
    n = len(hosts[0]["steps"])

    def x(i):
        return PAD_L + pw * i / n

    def y(v):
        return PAD_T + ph - v / ymax * ph

    s = []
    for i in range(5):
        v = ymax * i / 4
        yy = y(v)
        s.append(f'<line x1="{PAD_L}" y1="{yy:.1f}" x2="{W-PAD_R}" y2="{yy:.1f}" stroke="#e5e7eb"/>')
        s.append(f'<text x="{PAD_L-8}" y="{yy+4:.1f}" text-anchor="end" font-size="12" fill="#6b7280">{v:.0f}s</text>')
    for i in range(0, n + 1, 2):
        s.append(f'<text x="{x(i):.1f}" y="{PAD_T+ph+20:.1f}" text-anchor="middle" font-size="12" fill="#6b7280">{i}</text>')
    s.append(f'<text x="{PAD_L+pw/2:.1f}" y="{H-26}" text-anchor="middle" font-size="12" fill="#6b7280">step (0 = session ready)</text>')
    host_col = {"host-a": "#2563eb", "host-b": "#f97316", "host-c": "#16a34a", "host-d": "#9333ea"}
    for r in hosts:
        col = host_col.get(r["host"], "#374151")
        for k, dash, w, lw in (("ssh", 'stroke-dasharray="2 5"', 1.8, 3.5), ("sshkeep", "", 3.2, 2.5)):
            acc, pts = 0.0, [(x(0), y(0))]
            for i, t in enumerate(r[k]["per_step"], 1):
                acc += t
                pts.append((x(i), y(acc)))
            d = " ".join(("M" if j == 0 else "L") + f"{px:.1f} {py:.1f}" for j, (px, py) in enumerate(pts))
            s.append(f'<path d="{d}" fill="none" stroke="{col}" stroke-width="{w}" stroke-linecap="round" stroke-linejoin="round" {dash}/>')
    # legend
    lx = PAD_L
    for lab, col, dash, w in (("sshkeep", "#111827", "", 3.2), ("ssh", "#111827", 'stroke-dasharray="2 5"', 1.8),
                              ("host-a", "#2563eb", "", 3.2), ("host-b", "#f97316", "", 3.2), ("host-c", "#16a34a", "", 3.2), ("host-d", "#9333ea", "", 3.2)):
        s.append(f'<line x1="{lx}" y1="{H-19}" x2="{lx+22}" y2="{H-19}" stroke="{col}" stroke-width="{w}" stroke-linecap="round" {dash}/>')
        s.append(f'<text x="{lx+28}" y="{H-15}" font-size="11.5" fill="#374151">{lab}</text>')
        lx += 28 + len(lab) * 7 + 18
    return (f'<svg width="{W}" height="{H}" viewBox="0 0 {W} {H}" xmlns="http://www.w3.org/2000/svg">'
            + "".join(s) + "</svg>")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default=os.path.join(HERE, "..", "docs", "bench.png"))
    a = ap.parse_args()
    hosts = []
    for p in sorted(glob.glob(os.path.join(HERE, "results-host-*.json"))):
        hosts.append(json.load(open(p)))
    order = {"host-a": 0, "host-b": 1, "host-c": 2, "host-d": 3}
    hosts.sort(key=lambda r: order.get(r["host"], 9))
    out = os.path.abspath(a.out)
    os.makedirs(os.path.dirname(out), exist_ok=True)
    html = f"""<!doctype html><html><head><meta charset="utf-8"><style>
*{{box-sizing:border-box;margin:0;padding:0}}
body{{width:1480px;background:#f8fafc;font-family:-apple-system,'Segoe UI','Noto Sans','Helvetica Neue',Arial,sans-serif;color:#111827;padding:36px 44px 40px}}
h1{{font-size:26px;letter-spacing:-.4px;margin-bottom:4px}}
.sub{{font-size:13.5px;color:#6b7280;margin-bottom:22px}}
.grid{{display:flex;gap:24px}}
.card{{background:#fff;border:1px solid #e5e7eb;border-radius:14px;padding:18px 18px 10px;box-shadow:0 1px 2px rgba(16,24,40,.04)}}
.card h2{{font-size:15px;margin:2px 0 2px 6px}}
.card .cap{{font-size:11.5px;color:#6b7280;margin:0 0 4px 6px}}
.foot{{font-size:12px;color:#6b7280;margin-top:16px}}
</style></head><body>
<h1>ssh vs sshkeep — 10-step remote task</h1>
<div class="sub">10 dependent steps · host-a: public internet (0.66s handshake) · host-b: VPN (1.65s) · host-c/host-d: same LAN jump (cwd + env) · median of 3 runs · setup excluded (1 call each)</div>
<div class="grid">
  <div class="card"><h2>Total wall time</h2><div class="cap">lower is better</div>{chart_total(hosts)}</div>
  <div class="card"><h2>Cumulative time by step</h2><div class="cap">each step runs after the previous one</div>{chart_cumulative(hosts)}</div>
</div>
<div class="foot">Reproduce: <code>python3 bench/bench.py --host &lt;host&gt; --runs 3 --json bench/results-&lt;host&gt;.json &amp;&amp; python3 bench/plot.py</code></div>
</body></html>"""
    with tempfile.NamedTemporaryFile("w", suffix=".html", delete=False) as f:
        f.write(html)
        hp = f.name
    subprocess.run(["google-chrome", "--headless=new", "--no-sandbox", "--disable-gpu",
                    "--hide-scrollbars", "--force-device-scale-factor=2",
                    f"--screenshot={out}", "--window-size=1480,760", "file://" + hp],
                   capture_output=True, timeout=90)
    os.unlink(hp)
    print("wrote", out)


if __name__ == "__main__":
    main()
