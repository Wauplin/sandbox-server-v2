"""Tokens and list price of a Claude Code session and its subagents.  usage: agentcost.py <projects folder of the session>
Opus 5.6, $ per million tokens: input 4, output 20, cache read 0.20, cache write 5 (5 minutes) or 8 (1 hour)."""
import glob, json, os, sys

total = [0] * 5
for path in sorted(glob.glob(sys.argv[1] + "/**/*.jsonl", recursive=True), key=os.path.getctime):
    calls = {}
    for line in open(path):
        d = json.loads(line)
        if d.get("type") == "assistant" and (d.get("message") or {}).get("usage"):
            calls[d["message"]["id"]] = d["message"]["usage"]
    n = [len(calls), 0, 0, 0, 0]
    for u in calls.values():
        w = u.get("cache_creation") or {}
        w5, w1 = w.get("ephemeral_5m_input_tokens", 0), w.get("ephemeral_1h_input_tokens", 0)
        n[1] += u["output_tokens"]; n[2] += u.get("cache_read_input_tokens", 0); n[3] += u["input_tokens"] + w5 + w1
        n[4] += (u["input_tokens"] * 4 + u["output_tokens"] * 20 + u.get("cache_read_input_tokens", 0) * .2 + w5 * 5 + w1 * 8) / 1e6
    total = [a + b for a, b in zip(total, n)]
    print(f"{os.path.basename(path)[:16]} | {n[0]} calls | {n[1]:,} out | {n[2] / 1e6:.1f}M cache read | {n[3] / 1e6:.2f}M new in | ${n[4]:.2f}")
print(f"total | {total[0]} calls | {total[1]:,} out | {total[2] / 1e6:.1f}M | {total[3] / 1e6:.2f}M | ${total[4]:.2f}")
