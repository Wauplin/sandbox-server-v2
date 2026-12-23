# Ledger: agents, tokens, cost

One lead and ten subagents, all Opus 5.6 (medium effort for the subagents), 22 and 23 December 2026. Exact counts from the session transcripts (`scripts/agentcost.py`). Rows 0–9 are the first request (the new sandbox); row 10 and the lead's later calls are the second (get every terminal-bench task to pass).

| # | Agent | Task | Model calls | Tokens written | New input | Read from cache | List price |
|---|---|---|---|---|---|---|---|
| 0 | lead | direction, server, client, tests, Harbor runs, site; then dated packages, v0.3, confirmation runs | 296 | 460,630 | 1.86 M | 71.0 M | $38.29 |
| 1 | images | registry → rootfs, cache, benchmarks | 30 | 99,114 | 0.21 M | 3.8 M | $3.76 |
| 2 | network gateway | userspace gateway, policy, link patch | 37 | 96,089 | 0.29 M | 7.0 M | $4.76 |
| 3 | hardening, limits, GPU | patches 0003 and 0004, SECURITY.md, nvproxy | 53 | 122,211 | 0.53 M | 9.5 M | $7.00 |
| 4 | alternatives and benchmarks | QEMU, UML, proot, root + Landlock, gVisor tuning | 58 | 73,070 | 0.22 M | 8.7 M | $4.32 |
| 5 | terminal-bench compatibility | every task, plain Job against sandbox; Docker | 62 | 75,457 | 3.14 M | 10.5 M | $19.32 |
| 6 | independent review | attack server, client, pool | 16 | 55,205 | 0.19 M | 2.3 M | $2.53 |
| 7 | image cache eviction | disk budget, holds | 20 | 48,779 | 0.17 M | 2.6 M | $2.34 |
| 8 | memory mapping cost | profile, patch 0006, stress test | 43 | 78,458 | 0.31 M | 9.1 M | $4.93 |
| 9 | second review | check the fixes; images, volumes, races, client | 15 | 42,586 | 0.23 M | 2.5 M | $2.50 |
| 10 | speed | profile the 3 slow tasks, patches 0007 and 0008, merge bar | 80 | 92,513 | 0.51 M | 18.5 M | $8.07 |
| | **all** | | 712 | 1,245,834 | 7.73 M | 145.4 M | **$98.25** |

- **List price** is what the API would charge. The work ran on a subscription: about 6 points of its weekly quota over the two requests (23% → 29%).
- Agent 5 cost as much as the lead because it waited for long Jobs: each wake-up after more than 5 minutes sent its whole context again. For such waits, let the lead wait and resume the agent once.
- **Jobs** (`scripts/jobcost.py`), at the prices of `hf jobs hardware`: 914 Jobs, 65 hours, **$21.76**. The second request's Harbor sweeps and the two full cpu-xl confirmation runs added the cpu-performance and cpu-xl time.

| Flavor | Jobs | Hours | Cost |
|---|---|---|---|
| cpu-upgrade | 545 | 40.1 | $1.20 |
| cpu-basic | 292 | 3.2 | $0.03 |
| cpu-performance | 12 | 2.6 | $4.96 |
| cpu-xl | 190 | 15.5 | $15.3 |
| t4-small | 22 | 0.2 | $0.07 |
| a10g-small | 2 | under 0.1 | $0.01 |
