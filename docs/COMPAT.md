# Compatibility: terminal-bench 2 and what Harbor needs

2026-12-23. Reference solution, then verifier, for all 89 tasks of terminal-bench 2 (commit `2fd12b8`), with the paths, environment and time limits of Harbor 0.31's oracle agent. No model involved. One cpu-upgrade Job per task and setting, one run unless stated otherwise.

| Setting | What runs | Pass |
|---|---|---|
| `native` | root of the Job | **81 / 89** |
| `sbx` | hardened gVisor (`--nested`), our gateway, the daemon's flags; build `dev/gvisor` of 22:50 UTC | **79 / 89** |
| `gvisor` | first working build (`gv1`), the Job's own network (`--network=host`) | 77 / 89 |

- **No task fails in `sbx` for lack of root, a system call or a device.** The two lost tasks, `compile-compcert` and `schemelike-metacircular-eval`, run out of time.
- 8 tasks fail in all three settings. Two of them only have a broken verifier; with it repaired they pass in `native` and `sbx`, not in `gvisor`.
- The 14 `apt` tasks of the v1 pull request: 13 pass in every setting, including the three that need several users (`configure-git-webserver`, `git-multibranch`, `mailman`). `build-pmars` fails everywhere. `crack-7z-hash`, which failed as root in that pull request, passes.
- Wall time, `sbx` against `native`, on the 79 tasks that pass in both: median 1.37x, p90 1.91x, max 3.44x (`log-summary-date-ranges`). Different Jobs, single runs.

The runner starts gVisor itself: it does not go through `sbxd`, its client or Harbor. Those are covered by the full Harbor runs in `JOURNAL.md`. v0.2 was not run here.

## Passes natively, fails in a sandbox

| Task | `gvisor` | `sbx` | Cause |
|---|---|---|---|
| `compile-compcert` | fail | fail | **Time.** Native 1654 s, limit 2400 s; both sandboxes were stopped at 2400 s while still compiling Coq files. A repeat with a tripled limit was cut after about 44 minutes, still running, so the real duration is unknown. Through Harbor it passed once, on v0.2, in 2381 s. |
| `schemelike-metacircular-eval` | fail | fail | **Time**, slow `mmap`/`munmap`, see below |
| `portfolio-optimization` | fail | pass | **Edge.** It wants C at least 1.2x faster than Python. `native` 5 of 5 runs, `sbx` 3 of 5, build v0.1 4 of 4. The misses are 1.05x to 1.16x. |
| `install-windows-3.11` | fail | pass | **`--network=host` only**, see below |

**`schemelike-metacircular-eval`.** The test gives each program 60 s. CPython gives back and asks again for a 16 KB block when recursion crosses its edge: 13,975 `mmap` and 13,952 `munmap` for a program of 0.9 s (3.7 s in gVisor). One such pair with four touched pages costs 24 µs natively and 224 µs in `gv1`. Malloc settings and other platform flags do not help. Patch 0006 (build v0.1) makes it cheaper: 62 of 63 cases pass instead of 61, the last one still over 60 s. `native` passes in 170 s, v0.1 needs 361 s.

**`install-windows-3.11`, `qemu-startup`, `qemu-alpine-ssh`.** QEMU works in gVisor, by emulation (there is no `/dev/kvm` in the Job either).
- With `--network=host`, gVisor's `recvmsg` refuses the flag `MSG_CMSG_CLOEXEC` on TCP sockets with EINVAL (`allowedRecvMsgFlags`, `hostinet/socket.go`). QEMU passes it on every read and drops the connection. Seen in a system call trace for its telnet console. For the VNC screen of the Windows task we only saw the same "connection reset", so there the cause is inferred.
- With gVisor's own network stack, which our gateway and so `sbxd` and Harbor use, the flag is accepted. That is why the task passes there, and in `sbx` (dev and v0.1). Never offer `--network=host`.
- Alpine boots to its login prompt in 72 s natively and 144 s in gVisor.
- First runs of the Windows task failed in all settings, `native` included, through our runner: its first process did not reap, and the test found a dead QEMU. Fixed, then run again. One native repeat was also cancelled by something we did not identify; the next one passed.

## Fails natively too (not a sandbox problem)

| Task | Reason |
|---|---|
| `build-pmars` | wants `dpkg-dev` 1.22.21, no longer in the archive |
| `make-doom-for-mips` | Debian packages answer 404, so `clang` is missing |
| `mcmc-sampling-stan` | R package RcppParallel now needs `cmake`, so rstan does not install |
| `rstan-to-pystan` | `pkg_resources` is gone from setuptools |
| `build-cython-ext` | one of the 18 tests of the library itself fails |
| `protein-assembly` | the solution's solver finds no valid sequence |
| `qemu-startup`, `qemu-alpine-ssh` | the verifier cannot install `curl` (404). With `repair-qemu.sh` in all settings: `native` pass, `sbx` pass, `gvisor` fail |

## Packages as of a date (v0.3) — the sandbox beats native here
Seven of the eight "fails natively too" tasks fail only because the live archives dropped the versions the task pins (Debian/Ubuntu removed old `.deb`s, PyPI and CRAN moved on). The `packages` option (`packages="image"`, `--ek packages=image`) makes the gateway serve apt, PyPI and CRAN as they were the day each task image was built, so those tasks install again **inside the sandbox when a plain Job can no longer run them**. Through Harbor on `cpu-upgrade`, `packages=image`: `build-pmars`, `make-doom-for-mips`, `qemu-startup`, `qemu-alpine-ssh`, `rstan-to-pystan`, `mcmc-sampling-stan`, `build-cython-ext` all pass (7 of 8). Details and the gateway design in `JOURNAL.md` and `SECURITY.md`.

**`protein-assembly` is the eighth, and no sandbox can pass it.** Its own reference `solution/solve.sh`, run on a plain HF Job with no sandbox at all, exits 1 with `dnachisel NoSolutionError` (`EnforceTranslation`, wrong translation at the same two locations) and writes no `gblock.txt` — identical to inside the sandbox. The oracle builds its DNA from live PDB/PubChem/fpbase lookups and a randomised solve; both have drifted since the task was written. The sandbox reproduces bare metal exactly; the task is broken at its source.

## Reading other runs
- **`query-optimize` depends on the version of the task.** Harbor's `terminal-bench@2.0` pins commit `69671fb`, with a 900 s verifier limit; the commit used here allows 1800 s. The verifier takes 868 s natively, 1082 s in `sbx`, 958 s with v0.1. So it passes here and times out in Harbor's run `full4`.
- `git-multibranch`: the solution stops at `tmux: command not found` (exit code 127) in every setting, and the verifier passes anyway.
- `hf-model-inference`: the solution waits 5 s for its server. In both sandboxes that is too short (exit code 1), and the verifier passes.

## Real limits
- **Many processes, many small mappings.** `gv1` against native on one Job: starting `/bin/true` 6.8 ms vs 1.0, starting Python 41 ms vs 14, first touch of a page 11.6 µs vs 4.3. Large builds lose the most. Tasks with a limit less than about twice their native time are at risk: give a time multiplier, or a faster flavor.
- **Memory and disk** show the node unless a limit is set (`free`: 505 GB; `df`: 8 EB). The daemon's limits fix both.
- The kernel calls itself `4.19.0-gvisor`.
- iptables: only the legacy interface, and `SNAT` with `-o` or `-s` is refused. `MASQUERADE` works, which is what Docker uses.

## What Harbor needs

| Need | State | Evidence |
|---|---|---|
| Per-command `user`, by name or uid, with its groups and `HOME` | works | `extra/users-tmux`, passes in `native` and `sbx` |
| tmux as terminus-2 drives it: `wait`, 1500 lines of scrollback, Ctrl-C, resize, asciinema | works | same |
| Processes that outlive their command (`nohup`, `setsid`) | works | same |
| Docker Compose tasks | **work inside one sandbox**, with one more flag | `extra/docker-compose` |
| Network rules per phase | gateway changes them live | `JOURNAL.md`, not tested here |
| GPU | works | `JOURNAL.md`, not tested here |

**Docker in a sandbox.** Docker 29.1 and Compose build an image (`apk`, `pip`), then run three services: Postgres with a health check, nginx, and the main one. Names between containers, a published port, HTTPS to the internet, a non-root user, `compose cp` and `compose stop` all pass (73 s, installation of Docker included). On the Job itself Docker cannot run, as mounts are refused. It needs:
- `--allow-packet-socket-write` for runsc. **The daemon does not set it**; without it the default bridge fails with "failed to advertise addresses". It lets the sandbox write raw packets, but only on its own link, which ends in our gateway. That argument was not tested as an attack.
- the daemon's full capabilities, `--net-raw`, `iptables-legacy`, a tmpfs on `/var/lib/docker`, and cgroup v1 mounts (`solution/solve.sh` does all of it). Images then live in memory.

One sandbox per service would need links between sandboxes, which the gateway does not have. Docker inside is simpler, and the network rules then cover all services together. **Also through `sbxd` v0.2** (`experiments/docker_compose.py`, flag given in `SBX_RUNSC_FLAGS`): the same 7 checks pass in 70 s, and containers follow the network rules as they change (allow pypi.org only, none, all; another name on an allowed address is refused). Not tested: a real Harbor compose task, several at once, snapshots with Docker running.

**What the API must offer**
1. Exec: argv, `cwd`, `env`, `user` (name or uid), no default time limit, separate stdout, stderr and exit code, and a clear difference between "timed out", "killed" and "sandbox died".
2. A first process that reaps, and background processes that survive their command.
3. Files and folders in both directions, as root, whatever the command user; large ones in parts.
4. The image's `WORKDIR`, `ENV` and `USER`, with an override of each; root on request for images that default to another user.
5. `PUT network` while running (all, none, allowlist with names, wildcards, addresses and ranges), which Harbor calls between phases.
6. CPU, memory and disk per sandbox, visible inside.
7. A hostname that resolves (`/etc/hosts`), a real `/dev/shm`, `/tmp` on the root file system.
8. For compose: an option for the flag above and a Docker-ready image; then Harbor's `DinDComposeOps` maps on exec and files.

The Harbor plug-in already uses 1, 3 and 5. It does not declare `docker_compose`, `gpus` or resource limits yet.

## Reproduce
```bash
git clone https://github.com/laude-institute/terminal-bench-2 tb2      # needs huggingface_hub, hf, Go
python bench/tasks/run.py --tb2 tb2 --prepare --all                    # keeps existing results; --force repeats
python bench/tasks/run.py --tb2 tb2 -s native sbx -t qemu-startup qemu-alpine-ssh \
    --before-tests bench/tasks/repair-qemu.sh --results bench/tasks/results/repaired
python bench/tasks/run.py --tb2 bench/tasks/extra --prepare -s sbx -t docker-compose \
    --add-flags=--allow-packet-socket-write --results bench/tasks/results/extra
python bench/tasks/run.py --summary
```
`results/<setting>/<task>.json` holds the tables above, with Job id, flags and build. `results/repeats` and `results/v0.1` are the repeats, `probes/` the scripts for QEMU and `mmap` (`cat lib.sh x.sh` is already done in each). `sbx` in `run.py` now points at `v0.1/gvisor`.
