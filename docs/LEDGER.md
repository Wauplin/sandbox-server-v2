# Ledger: agents, tokens, cost

| # | Agent | Model | Task | Tokens | Tool calls | Duration |
|---|---|---|---|---|---|---|
| 0 | lead | Opus 5.6 | direction, spike, daemon, client | (session) | | |
| 1 | images | Opus 5.6 medium | registry → rootfs, cache, benchmarks | 213,958 | 35 | 28m56s |
| 2 | network gateway | Opus 5.6 medium | userspace gateway, policy, link patch | 290,213 | 46 | 35m59s |
| 3 | hardening, limits, GPU | Opus 5.6 medium | patches 0003 and 0004, SECURITY.md, nvproxy | 186,466 | 74 | 44m20s |
| 4 | alternatives and benchmarks | Opus 5.6 medium | QEMU, UML, proot, root + Landlock, gVisor tuning | 231,295 | 66 | 59m05s |
| 5 | terminal-bench compatibility | Opus 5.6 medium | every task, plain Job against sandbox | TBD | | |
| 6 | independent review | Opus 5.6 medium | attack server, client, pool | 204,201 | 31 | 16m10s |
| 7 | image cache eviction | Opus 5.6 medium | disk budget, holds | 177,092 | 31 | 26m32s |
| 8 | memory mapping cost | Opus 5.6 medium | profile, patch 0006, stress test | 314,786 | 67 | 38m53s |
