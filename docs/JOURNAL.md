# Journal

Append-only: date (UTC), what was tried, result, evidence. Agents: add your entry here.

## 2026-12-22 · Jobs primitives (`experiments/probes/jobs-primitives.sh`)
Same on cpu-basic, cpu-upgrade, cpu-performance, t4-small: kernel 6.12, uid 0, CapEff `a80405fb` (Docker default), one seccomp filter.
- Refused: every `unshare`, `mount`, `setns`, bpf, io_uring, userfaultfd, personality; no /dev/kvm, /dev/fuse, /dev/net/tun; cgroupfs read-only.
- Allowed: `chroot`, ptrace (traceme and attach, yama 0), seccomp filters and user notification, memfd, pidfd, Landlock ABI 6.
- `/proc/meminfo` and `free` show the whole node, not the flavor's limit.

## 2026-12-22 · gVisor inside a Job
- Stock runsc release-20261222.0, five flag combinations: all fail when runsc starts its gofer in new namespaces (EPERM).
- Patch 0001 (no namespaces, no gofer mounts): **works** on cpu-basic with ubuntu:24.04, systrap and ptrace platforms.
  `useradd`, `su bob`, `chown bob`, `apt-get install`, `sudo -u bob` pass. Boot + user creation + exit: 171 ms (systrap), 259 ms (ptrace).
- Caveat: uses `--TESTONLY-unsafe-nonroot`; host-side hardening (own uid, chroot, no capabilities) still to do.

## 2026-12-22 · Lifecycle numbers (`experiments/probes/runsc-lifecycle.sh`, inside the Job, single run)
| | cpu-basic | cpu-upgrade |
|---|---|---|
| `runsc run` | 31 ms | 47 ms |
| `runsc exec true` | 7-10 ms | 12-13 ms |
| 20 sandboxes started in parallel | 581 ms | 206 ms |
| checkpoint / restore of a small sandbox | 20 / 33-67 ms | 26 / 49-54 ms |
A checkpoint restores several times under new names: this is a fork (328 KB on disk). RSS sums to ~48 MB per idle sandbox (shared pages counted more than once).
Seen: the sandbox reads the whole host rootfs, including `/opt/gv`, `/dev2` and `/run/r` (runtime state and mounted volumes). The daemon must mask its own paths.

## 2026-12-22 · First end-to-end run (daemon + Python client through the Jobs proxy, laptop in Europe, cpu-basic, single runs)
- Job submitted → server answers: 4.9-5.9 s. Create a sandbox: ~210 ms round trip, 45-57 ms of it on the host. `exec true`: ~150-160 ms round trip.
- 64 MB file: 3.6 s up, 3.2 s down. `apt-get update && install sudo`: 5.8 s. Fork ×3: 527 ms, files, users and installed packages kept.
- Timeout kills a `setsid` descendant (v1 does not). TTY and open stdin work.
- Two forced disconnects during a 4 s command: all output received once, in 3 requests.
- Dropped: a separate "dedicated mode" server path. A dedicated sandbox is a host with one sandbox on the Job's own `/`.

## 2026-12-22 · Hardening: `--nested` (patch 0003, `experiments/hardening/`, cpu-basic)
Replaces `RUNSC_NO_NS=1` and `--TESTONLY-unsafe-nonroot`: builds with patch 0003 ignore the variable. New flags: `--nested`, `--nested-hide=<paths>`, `--nested-show=<paths>`; `sudo` and `su` also need `--allow-suid`.
- `status.sh`: each sentry, its stubs and each gofer has its own uid (20000-65000), `NoNewPrivs 1`, `Seccomp 2`; sentry CapEff/Prm/Bnd `0`, gofer `2` (DAC_OVERRIDE).
- `attack.sh`: a program under the same confinement but **without** seccomp fails to signal, ptrace or read `/proc` of the daemon and of another sandbox, write files, use TCP, setuid, chroot. Allowed: UDP (seccomp is what blocks it); as the gofer, reading any host file.
- `compat.sh`: apt-get install, useradd, su, sudo, chown, sshd + ssh over loopback, volume read and write, single-file mounts, removing a host file in the overlay: all pass. The host is unchanged.
- `pooled.sh`: rootfs in a subdirectory, writable Hub volume (FUSE) at a chosen place, 20 parallel starts in 591 ms with 40 distinct uids, checkpoint, 3 restores in 31-39 ms.
- `perf.sh`, medians on the same Job, unconfined spike vs `--nested`: `runsc run` 29 vs 27-32 ms, `exec` 7 vs 7 ms, stat of all `/usr` 89-93 vs 170-184 ms (warm), `dpkg -l` 16-25 vs 85-106 ms. The last two are the price of no directfs.
- Failed: one uid per process as `2^30 + pid`. A Job only maps uids 0-65535 (it is in a user namespace). Now two uids are reserved with a file lock that dies with the processes.
- Failed: hiding mounts by path only would miss later mounts; the gofer compares mount IDs instead.
- Seen: `/etc/hosts`, `/etc/hostname`, `/etc/resolv.conf` are mounts of the platform, so they are hidden by default. The daemon should bind its own (a bind mount of a single file works).

## 2026-12-22 · Images: registry → rootfs (`internal/images`, `cmd/sbx-image`, `experiments/images/`)
What a Job offers (`probe-net-disk.sh`, `probe-bucket-limits.sh`): `/` is an overlay on local disk, 44 µs (cpu-basic) and 133 µs (cpu-upgrade) to create a 4 KB file, 12 and 33 µs for a hard link. Docker Hub: 96-99 MB/s per connection, 393 MB/s with 4, 265-657 with 8 or 16. Bucket mount: 473 MB/s for one sequential reader, 771 for 6, but **63 ms per small file**.
- Design: each layer is stored flat (numbered files + an index), layers are merged in memory, the rootfs is hard links. No archive path reaches the host file system. Layers download and extract in parallel; only the merge follows their order.
- Dropped: serving a rootfs lazily, file by file, from a bucket: 63 ms per file, and a bucket keeps no owners, modes or links. Kept: optional `Options.Shared`, one "pack" per layer of 32 MB or more, in independent zstd frames.

Seconds, empty local cache, single runs (`bench.sh`, `bench-shared.sh`, `job-start.sh`). "Job" = created → first line of its command, 3 samples per flavor, mostly on nodes that had the image.
| | pull, basic / upgrade | from bucket packs | Job, basic | Job, upgrade |
|---|---|---|---|---|
| ubuntu:24.04 | 0.6 / 0.7 | 1.2 / 1.0 | 1.5-2.5 | 2.2-2.8 |
| python:3.12 | 4.3 / 5.5 | 3.1 / 2.8 | 1.5-2.2 | 2.2-2.6 |
| node:22 | 4.1 / 3.0 | 3.9 / 1.8 | 1.6-2.4 | 2.0-5.9 |
| chess-best-move | 2.6 / 2.0 | 2.0 / 1.6 | 2.3-2.8 | 6.4-7.5 |
| pytorch:latest (3.6 GB, 7.3 GB on disk) | 29.5 / 26.2 | 10.5 / 10.6 | 1.6-2.2 | 2.3-50.8 |
The pack runs predate the 32 MB minimum: ubuntu now comes from the registry. Image already in the local cache: ~0.1 s (one HEAD for the tag), 0 requests by digest. Filling the packs slows the pull that does it (python 6.5 s, pytorch 35 s on cpu-basic).
Old tags that no node was likely to hold (`job-start-cold.sh`, one sample, the three Jobs started together): python:3.12.5-bullseye Job 7.5 / 12.6 vs pull 3.7 / 2.9; node:21.5-bullseye 7.7 / 12.5 vs 3.9 / 2.6; pytorch:2.4.1-cuda12.4 36.6 / 62.1 vs 25.9 / 22.8.
- pytorch is limited by one gzip stream (3.6 GB in one layer), not by the network: 8 vCPU barely help.
- `compare-rootfs.sh`: against the `/` that the platform's runtime made for the same image (ubuntu, python, node, chess; up to 33,501 entries), same content, owners, modes, times and links. Differences: `/etc/{hosts,hostname,resolv.conf}`, `/tmp/termination-log` and the times of `/`, `/etc`, `/tmp`, and one more hard link on every file (the layer's), visible inside the sandbox.
- `e2e.sh`: in a python:3.12 Job, debian:12-slim (twice) and alpine:3.20 side by side; owners, modes, setuid; host rootfs unchanged. Passes with `gv1` (host network, apt-get install sudo in two sandboxes at once: 5.1 s) and `hard/h4` (`--nested`, no network, so no apt-get there).
- `--allow-suid` (default **off**): without it the setuid/setgid bits are stored and shown but ignored by execve, so `sudo` fails with "effective uid is not 0". It only concerns the sentry's own users, nothing on the host. Needed for "really root".
- Docker Hub limit: 100 pulls per hour **per egress IP**, which Jobs share (5 were already used when we looked, 4 different IPs seen in 5 Jobs). One image costs 1, a HEAD 0, layers 0; pytorch/pytorch has no limit header. We never got a 429; the tests simulate it. On 429 or 5xx we use mirror.gcr.io (no login; it served all four repositories tried, chess-best-move included), or the cached image.
- Tests: 14 run without root, one more needs it (`tests-root.sh`, all pass in a Job); race detector clean; `FuzzLayer` 231,000 inputs, nothing escapes. The fuzzer first looked hung: Go's input minimisation, use `-fuzzminimizetime 5x`.
- Not done: eviction of old layers and images, layer `diff_id` check (the compressed digest is checked), GPU flavors.

## 2026-12-22 · Integrated build: gateway + images + `--nested` (`tests/run.sh`, 3 Jobs)
- 29 of 29 checks pass: apt, su, sudo, chown, sshd, `kill -9 -1`, port access, forks, five different images on one host, live network switch, allowlist as root and as another user.
- Host that never saw the image: debian-slim 1.0 s, alpine 1.8 s, node-slim 2.5 s, chess-best-move 3.5 s (five pulls at once, client round trip included). Warm: 278 ms; 20 warm sandboxes: 1.05 s.
- Job start varies: 5 s earlier, 14 s in this run. Our own part (copying 83 MB from the bucket mount) is 0.9-1.1 s (`experiments/probes/boot.sh`), the rest is the platform.
- `apt-get install sudo openssh-server python3`, sandbox vs native on the same Job (`experiments/probes/apt.sh`, single runs): cpu-basic 13.4 vs 9.8 s, cpu-upgrade 22.4 vs 12.9 s. `find /usr | xargs stat`: 1.1 vs 0.15 s, 1.5 vs 0.35 s. One native download stalled for 31 s, so a stall is not the gateway's by itself.

## 2026-12-22 · Network gateway (`internal/gateway`, patch 0002, `experiments/net/`)
**Link.** Upstream already has `--network-proxy-path=<unix socket>` (SOCK_SEQPACKET, one IP packet per message), but it copies its addresses from a network namespace. Patch 0002 gives it a fixed configuration instead, built on the passt code: eth0 `192.0.2.2/30`, gateway and DNS `192.0.2.1`, MTU 65520. All sandboxes share the addresses because each has its own link and `Gateway`. No new seccomp rule was needed. `run` and `restore` each connect to a new socket.
**Seen on Jobs.**
- `huggingface.co` resolves to **private** addresses (10.0.24x.x) in a Job: closing the private ranges blindly breaks the Hub. It is the one built-in exception, and only when the client proves the name.
- The API server, metadata and other private addresses tried time out from a Job. We refuse them anyway.
- Network group aliases (`master`) only resolve through the search domains, so the sandbox's resolv.conf needs them (`gateway.ResolvConf`). A first version without them broke groups.
- gVisor kills on restore every process that descends from `runsc exec`; only children of the first process survive. The daemon must start background processes from its in-sandbox helper.

**Host rules: pinning and names, both.** The gateway resolves names itself and pins address → name (1 h at least). A connection needs a pinned address, then the SNI (TLS) or the Host of *each* request (HTTP, parsed and rewritten) must be allowed too. Pinning alone lets a whole CDN through (`www.python.org` behind the address of `pypi.org`: refused, ✔); names alone let the client pick the address.
**Results** (`job.sh`, 41 checks pass on cpu-basic and cpu-upgrade, with `--nested`): mode all (curl, apt, pip, git, ssh banner, UDP); allow, also as root after changing iptables, routes and addresses, and after `su`; none (TCP, UDP, DNS, ping, raw sockets) with loopback and `Dial` working; all → none cuts a busy connection within 11-12 ms; checkpoint, then two forks with their own gateways. Connections open at the checkpoint are reset right after the restore.

**Speed** (`bench.sh`, peer = second Job of a network group, one run each. Jobs land on different nodes: compare within a column. `host` = `--network=host`, without `--nested`)
| | cpu-basic native / host / gateway | cpu-upgrade native / host / gateway |
|---|---|---|
| up, 1 stream, Gbit/s | 4.96 / 4.96 / 4.96 | 4.93 / 4.95 / 3.95 |
| down, 1 stream | 4.96 / 4.96 / 4.50 | 4.96 / 4.94 / 3.77 |
| up, 8 streams | 12.4 / 12.4 / 8.7 | 23.8 / 24.4 / 6.8 |
| HTTPS download of 548 MB, MB/s | 552 / 489 / 344 | 482 / 164 / 198 |
| TCP connect p50, µs | 414 / 495 / 582 | 1002 / 1233 / 2037 |
| round trip p50, µs | 336 / 405 / 442 | 834 / 980 / 1341 |
`Dial` into / out of the sandbox: 7.8 / 10.3 and 4.0 / 3.8 Gbit/s. In an earlier run on a less busy cpu-upgrade node (native 17 Gbit/s), the gateway reached 7.3 up, 9.9 down, 12.5 with 8 streams: one gateway tops out around 7-13 Gbit/s. The gateway process: 16 MB.

**Did not work, or dropped**
- Unmodified link: a Job's socket buffers are capped (212992 bytes), the sentry drops packets when they fill: 900 retransmits and 2.7 Gbit/s up. Fixed by a wait of at most 20 ms in the sentry (patch 0002) and 1 MB TCP buffers in the gateway. A 384 KB cap instead of the wait also fixed one stream, but halved the traffic out of `Dial`.
- Adding an address to eth0 as root can make the kernel pick it as source: the gateway drops those packets, so that sandbox loses its network until it removes it.

**Gaps**
- Domain fronting inside TLS (allowed SNI, other Host encrypted), and ECH (hidden inner SNI): only the CDN can refuse these. We withhold the ECH keys from DNS in mode allow, but a client can bring its own.
- `host:port` other than 80 and 443: names are checked only if the client speaks TLS or HTTP first. Otherwise the pinned address is the only check.
- Any allowed host is a way out for data; so are DNS queries under an allowed wildcard.
- After a sentry escape the policy does not hold: there is no network namespace (see SECURITY.md).
- Mode all reaches any public service with the Job's IP, including this Job's own public URL (the daemon's token protects it).
- Limits, not gaps: IPv4 only, no ping to the outside, no QUIC or UDP for host rules, no WebSocket over plain HTTP for host rules. A sandbox can hold 1024 connections, up to 2 MB of gateway memory each. No bandwidth limit.

## 2026-12-22 · Host start and forks
- Start of a host (`bench/startup/start.py`, 4 Jobs): 14.0-14.5 s, of which 13-14 s in the platform's SCHEDULING stage. The client sees the server 0.14-0.32 s after it starts; creating a sandbox and its first command add 0.34-0.48 s.
- Not our Job spec (`bench/startup/spec.py`, 3 rounds, six Jobs at once): plain 15.3-19.4 s, volume 17.3-20.5, expose 15.6-18.6, volume + expose 21.2-21.5. The same spec gave 5 s and 14 s at different times of the evening: measure again before quoting a number.
- gVisor does not restore processes started by `runsc exec`. Added "services", children of init: a live HTTP server and its in-memory counter go on in two forks (`tests/test_fork.py`).

## 2026-12-22 · Limits without cgroups (patch 0004, `experiments/hardening/limits.sh`, cpu-basic)
**What runsc had:** `memory.limit` sets what `free` shows but enforces nothing without a cgroup; `size=` of `--overlay2` is a real disk limit and what `df` shows (default: 8 EB); pids are only limited by a cgroup controller inside the sandbox; the CPU count comes from the Job's own cgroup, never below 2.
**What patch 0004 adds** (with `--nested`, from `linux.resources`): an OOM killer in the sentry with `--oom-log`, `pids.limit` in clone(2), CPU affinity from `cpu.quota`.
**Results**, with patches 0001 to 0004 applied to a clean tree:
- 512 MB limit: 300 MB pass; a process that wants 2 GB is killed after 0.34 s with `exec`, at 523 to 527 MB, exit code 137, one line in the log; the sandbox lives. If the hog is the first process, the sandbox ends and the line says `init: true`. Same after restore.
- `pids.limit` 100: a fork bomb stops at 95 or 96 children, `runsc exec` during it takes 15 ms.
- 1 CPU: four busy loops used 5057 ms of CPU in 5066 ms; `nproc` says 1.
- Disk: `size=300m` gives ENOSPC at exactly 300 MB and `df` shows 300M. `root:dir=` keeps the data out of RAM; the file is unlinked, so nothing to clean up.
- Cost: 0.1 to 0.14% of a core per idle sandbox (10 sandboxes: 48 to 69 ms of CPU in 5 s, 2 to 4 ms without limits). Start 31 to 48 ms, exec 8 to 15 ms.

**Did not work, or dropped**
- First version of the test: `sleep` as first process never reaps, the zombies of the fork bomb kept the sandbox at its limit and `sh` could not fork any more. Same on Linux; our in-sandbox helper must reap.
- A tmpfs that exceeds the limit alone ends the sandbox: `head` is killed, then a second later the first process. Same on Linux.
- Fractions of a core: affinity cannot do them. 0.5 CPU becomes 1.

**Part 1, checked again** (`attack.sh`): Landlock alone, as root with all capabilities and no chroot, blocks signals, ptrace, `/proc/<pid>/{mem,environ,root,fd}`, writes, TCP and abstract sockets; not reads of host files, setuid, chroot or UDP. A directory descriptor left open by the daemon does not reach the sandbox (it starts normally).

## 2026-12-22 · GPU: nvproxy works nested (`experiments/gpu/`, t4-small and a10g-small)
**It works**, first try, with `--nested --nvproxy`: `nvidia-smi`, PyTorch 2.5.1 (CUDA 12.4) matmul with a checked result, a training step.
- Host driver 620.73.04 on both flavors. gVisor knew 620.70.10 at most. The headers that define the interface (`src/common/sdk/nvidia/inc`, `uvm_ioctl.h`, `nv-ioctl*.h`, `nvos.h`, `nv_escape.h`) are identical in NVIDIA's open sources of both versions, so patch 0004 adds one line. For a driver we do not know yet, `--nvproxy-driver-version=<nearest known>` should do the same (not run), after the same comparison.

Two runs each, native → sandbox (`run.sh <build> gpu.sh <flavor>`)
| | t4-small | a10g-small |
|---|---|---|
| 8192² matmul, TFLOPS | 4.03, 3.95 → 3.98, 3.92 | 23.5, 23.4 → 23.4, 23.4 |
| training step, ms | 31.5, 31.5 → 31.9, 31.7 | 12.0, 12.0 → 12.0, 12.0 |
| result of a small op back on the CPU, µs | 21, 22 → 21, 21 | 28, 25 → 24, 23 |
| ordinary memory to GPU, GB/s | 6.2, 6.1 → 4.7, 4.8 | 13.1, 13.1 → 12.9, 12.9 |
| pinned memory to GPU, GB/s | 6.2, 6.3 → 6.2, 6.2 | 13.4, 13.4 → 13.4, 13.4 |
| CUDA init, s | 0.18, 0.13 → 0.21, 0.18 | 0.14, 0.12 → 0.20, 0.19 |
| `import torch`, s | 1.5, 1.4 → 2.8, 2.4 | 1.5, 1.4 → 3.0, 2.6 |
| `nvidia-smi -L` with exec, ms | 28 → 57 | 28 → 65 |
Computing costs nothing; reading many files does (`import torch`).

**Pooled** (`pooled.sh`, t4-small, own rootfs, 2 CPUs, 6 GB)
- Driver files: 56+ bind mounts make a start take 312 to 348 ms. Copying the compute libraries once per Job (376 MB, 149 ms) and mounting that one directory: 71 to 88 ms, against 72 ms without GPU. Needs `LD_LIBRARY_PATH` or `ldconfig` inside.
- Two sandboxes on one GPU: about 1.7 TFLOPS each. When one holds 13 GB, the other gets "CUDA out of memory".
- Checkpoint before CUDA is used, restore, then CUDA: works (33 ms, 389 ms with the 56+ mounts).
- **Checkpoint while a process uses CUDA fails, and the sandbox is dead afterwards** ("nvproxy: object handle … is not restorable").
- The memory limit kills a CUDA process like any other, and the GPU works afterwards.

**Gap: host memory of the driver** (`hostmem.sh`, limit 1 GB): ordinary pinned memory counts, write-combined memory does not (the Job's cgroup sees it), managed memory does not (the Job's cgroup does not see it either, also without gVisor). libcuda refuses more than 256 MB of the first two here, but that check runs inside the sandbox, so it protects nothing.

**First version of that test was wrong:** it measured after the process had ended and showed 0 MB for all.
**Not tested:** several GPUs, MIG, other flavors, graphics and video, `apt`-installed CUDA, long training.

## 2026-12-22 · Limits, GPU and what the real Harbor found
- Daemon now sets memory, CPU, disk and pid limits per sandbox. Default memory: the Job's own limit (readable in its cgroup: 16 GB, 2 CPUs on cpu-basic) minus a reserve, so a runaway sandbox dies and not the Job. When sandboxes over-commit together, the largest is ended with a reason. `tests/test_limits.py`.
- `nproc` said 2 in a 1-CPU sandbox: Jobs set `OMP_NUM_THREADS`, which `nproc` obeys.
- GPU through the daemon (`tests/test_gpu.py`, t4-small): `nvidia-smi` on the Job's image, CUDA in a pulled pytorch image on a debian host.
- First full terminal-bench 2 run through the real Harbor (`integrations/harbor`), found two defects that our own runner missed:
  - creating a sandbox was one request, and a large image takes longer than 60 s to pull. Now polled.
  - gVisor mounts a tmpfs on an empty `/tmp`, so `link("/tmp/a", "/app/a")` fails with EXDEV. Patch 0005.
- First tally of `bench/tasks` results was wrong (the string "0" counted as a pass); use the `pass` field.

## 2026-12-22 · Is something better than gVisor? (`experiments/alternatives/`, logs beside it)
Each was run on real Jobs (python:3.12) through the same 16 checks (`checks.sh`: useradd, su, chown, apt-get install, `sudo -u`, sudo from a normal user, sshd login, mount, unshare, ptrace…). Speeds: medians against native on cpu-basic, 3 repetitions (QEMU: 1). On cpu-upgrade UML is worse: pip 7-9x, compile 5-15x.
| | works? | start | pip install | C compile -j2 | network control | isolation |
|---|---|---|---|---|---|---|
| gVisor systrap | all 16 with `--allow-suid` | 31 ms | 1.7x | 1.7x | yes, own stack | strong: a kernel in Go made for this |
| gVisor ptrace | not checked here | | 3.5x | 1.9x | same | same |
| container root + Landlock + seccomp (`landroot.c`) | all but setuid (sudo **from** a user), mount, unshare | 5 ms | 1.0x | 1.0x | **no** (allow-all here) | protects the server, not a tenant boundary |
| User-Mode Linux 7.3, ptrace | all but unshare | 0.5-0.6 s | 5.3x | 9.0x | yes (`vec0` on a socketpair) | separate kernel; guest root against the host process not tested |
| UML, seccomp + SMP | same | 0.4-0.6 s | 4.3x | 3.6x | same | weak: its own help says "insecure and should only be used with a trusted userspace" |
| QEMU TCG microvm, Linux 7.3 | all but unshare | 1.9-2.0 s | 17x | 17x | yes (virtio-net) | separate kernel; QEMU does not call TCG a security boundary |
| proot, as root or as nobody | no: chown not kept, users not isolated, sudo and sshd fail | 7 ms | 2.4x | make fails | no | none, by design |
| syd 3.48 (seccomp-notify kernel) | does not start: ENOSYS with ptrace off, EPERM on its namespaces with the container profile | | | | | |
- QEMU hung at boot in 3 of 8 starts through `alt.sh` (twice on cpu-basic, once on cpu-upgrade); cause not found. It never hung in 8 starts with a verbose console.
- `unshare -U` fails in UML and QEMU because the checks run in a chroot there: a limit of our setup, not of these kernels.

**What container root can do to the server** (`root-attacks.py`, 24 attacks, server as uid 0 or 990)
- Plain root: kills or freezes it, reads its token from `/proc/PID/environ`, attaches with ptrace, replaces its binary, sets its `oom_score_adj` to 1000, sets its open-file limit to 0 with `prlimit`. A separate uid alone stops only part of this (kill still works: CAP_KILL).
- Landlock (ABI 6: file rules, signal and abstract-socket scope) stops kill, ptrace, `/proc`, token and binary writes. It does **not** stop `prlimit`, `sched_*` and renice; a small seccomp filter does.
- Left: chmod and chown of its files (Landlock has no right for them, so keep no needed file on disk), the open network, and shared memory, disk and pids. Not tried: fork bomb, filling memory, `connect()` policy through seccomp notification.
- Price: `no_new_privs`, without which an unprivileged Landlock or seccomp is refused. So `sudo` from a normal user stays broken; root → user (`su`, `sudo -u`, sshd) works.
- First version of the filter blocked `setpriority` completely: `su` failed with "cannot open session" (pam_limits). `(PRIO_PROCESS, 0)` must pass.

## 2026-12-22 · What gVisor costs (`bench/isolation/`: `run.sh`, `suite.py`, `micro.c`; JSON in `results/final.*`)
Hardened build (patches 0001-0003, `--nested`), file-backed overlay, 5 repetitions, median against native in the same Job. Spread is mostly under ±10%; ±30-60% for large writes, git status on cpu-upgrade aside.
| | cpu-basic | cpu-upgrade | cpu-performance |
|---|---|---|---|
| Python loop, sha256, all cores busy | 1.0x | 0.8-1.0x | 1.0-1.1x |
| large sequential read / write | 1.2-1.3x / 1.0x | 0.9-1.2x / 1.1x | 1.0-1.2x / 1.1x |
| `import pandas` | 1.2x | 1.3x | 1.5x |
| Python start | 1.4x | 1.6x | 1.7x |
| pip install (pandas, numpy, requests) | 1.8x | 1.7x | 1.9x |
| git clone / git status | 1.7x / 3.7x | 1.7x / 3.4x | 1.8x / 3.5x |
| C compile `-j2` / `-j<cores>` | 1.7x / 1.7x | 1.7x / 2.0x | 1.6x / 1.9x |
| 5000 small files: create / stat / read | 0.9x / 3.8x / 2.8x | 0.5x / 1.8x / 1.6x | 0.5x / 1.7x / 1.7x |
| fork / exec | 7.2x / 4.1x | 5.4x / 3.8x | 7.4x / 3.6x |
| pipe round trip | 2.2x | 1.9x | 2.1x |
| getppid (2.6 µs, 3.6 µs, 4.0 µs) | 22x | 8x | 10x |
| stat of all `/usr/lib`, defaults → `--dcache=100000` | 11.3x → 2.5x | 10.9x → 1.7x | 11.9x → 1.6x |
- Creating and deleting small files is faster than native: the sentry keeps the metadata in memory.
- systrap against ptrace on cpu-basic: getppid 21x vs 179x, pip 1.6x vs 3.5x, compile 1.6x vs 1.9x. ptrace is only a fallback.
- Hardening costs nothing measurable here, except the metadata walk (4.9x → 11.3x, no directfs).
- Many at once (`results/density*`, wall time of N copies of start + clone + pip + compile): 8 on 8 vCPU 2.4-2.8x native, 24 on 8 vCPU 2.9x, 4 and 12 on 2 vCPU 2.2-2.3x, 8 on 32 vCPU 1.9-2.0x. So a full host does less than half the native work. One run of 8 with a memory overlay took 48 s instead of 21-24 s; not reproduced, not explained.

**Flags** (`results/flags.*`, `overlay-memory.sh`, `dcache.sh`)
- `--dcache`: **the one big win.** The default cache is smaller than a normal image, so every pass over it asks the gofer again. Second pass over `/usr` (27k files): stat 1.9 s → 0.42 s, open + read 4.1 s → 1.5 s. It must exceed the number of files used: 10000 gains nothing on this image. Price for 27k files: +85 MB of process memory and +180 MB of kernel memory charged to the Job, 57,850 descriptors in the gofer.
  With 327k files: stat 27-31 s at 50000, 3.1-3.8 s at 400000, for 1 GB of process memory and 663,860 of the 1,048,576 descriptors a process may hold. So size it to the image, never above ~400k. Proposed: 50000 for a dedicated sandbox, the default for crowded pools.
- `--overlay2=root:dir=<disk>` instead of `root:memory`: same speed, but 3 GB written in a sandbox is 3072 MB of shmem with `memory` (counts as used, can get the Job killed) and 0 MB with `dir` (page cache, which the kernel can drop). Deleting the file returns it in both.
- Keep the defaults: `--systrap-disable-fast-path` is 5-8x slower on syscalls and 2x on pip, and does not help a crowded host either (0.94-1.8x the time). `--systrap-disable-syscall-patching` makes fork 12-32% faster but stat and unlink 1.2-1.6x slower. `--overlay2=none` is 2-5x slower than the file overlay on small files.
- No effect beyond noise: `GOGC=400` and `off`, `--app-huge-pages=false` (the host has shmem huge pages off), directfs with a warm cache, building the sentry with GOAMD64=v3 or with a profile (PGO).
- `root:self` fails: "failed to open directory /proc/PID/root". The cpu-upgrade flag run was noisy (its two identical baselines differ by up to 34%): trust the other two.

**Verdict.** Nothing tried is better for the stated goal (really root, tenants kept apart, network policy). Bad fits for gVisor: many small processes (`configure`, shell loops), many small syscalls (databases, unbuffered I/O), tools that scan huge trees, large parallel builds, crowded hosts. For a dedicated sandbox **without** network policy, Landlocked root is worth offering as a native-speed mode; it is not a replacement, as sudo from a user fails and the server shares a kernel and uid 0 with the code it runs.

## 2026-12-23 · Product latency, and why one task is slow
- `bench/product/bench.py`, from a laptop in Europe through the Jobs proxy (p50, cpu-basic / cpu-upgrade; the bare round trip is 109 / 114 ms): warm create 231 / 253, exec 151 / 156, snapshot 117 / 126, restore 164 / 173 ms, 20 creates at once 1.3 / 0.8 s, host ready 5.3 / 5.7 s. Files: 15-25 MB/s, limited by the link.
- GPU queue: one t4-small took 103 s to be scheduled, an a10g-small 6 s at the same moment. `test_gpu.py` fails on its 90 s start limit then; it is not a defect.
- `git-multibranch` oracle exits 127 because the task's own script calls `tmux`, absent from its image. It passes.
- `schemelike-metacircular-eval` fails on time, although it prints a mismatch: the test drops the "TIMEOUT" of its third run and compares an empty text. Cause: CPython maps and unmaps a 16 KB stack chunk each time a deep recursion crosses its edge. mmap + munmap: 4.8 µs native, 48-59 µs here. The program: 28 s native, more than 130 s here.

## 2026-12-23 · terminal-bench 2 through Harbor, first full run (build `lead`, before patch 0005 and pollable creation)
75 of 89 pass, 41 minutes, 32 at once, 4 per cpu-upgrade Job. Fixed since: `mteb-leaderboard` (create request timed out), `path-tracing-reverse` (hard link out of `/tmp`). Lost on time: `compile-compcert` (agent limit 2400 s; the solution takes 1660 s on a plain Job), `query-optimize` (verifier limit 900 s), `schemelike-metacircular-eval`, `portfolio-optimization` (compares two speeds; it passed in the second run, so it is at the edge). The other 8 also fail on a plain Job.

## 2026-12-23 · Eviction in the image cache (`internal/images/evict.go`)
- Rule: the cache (layers, rootfs, work in progress, evicted files not deleted yet) stays under a budget, 30 GiB by default, `SBX_IMAGE_CACHE_MB` to change it. Space is claimed before it is written; short of room, layers without an image go first, then the images used least recently. **Not** a reserve of free space: `df` in a Job shows the node's disk (1.5-1.7 TB, 380-510 GB free), not the Job's 50 GB.
- A hold is a shared flock on the image's directory, taken by `Pull`, one per sandbox and per snapshot. The kernel drops it with its process, and other processes see it. A pull that finds no room fails with "image cache is full … in use".
- Jobs on cpu-basic, a live sandbox and a snapshot while 7 other images cycle. Largest `du` under the cache lock: 957 MiB of 1000 (234 samples, two rounds), 1511 of 1600 (189, one round). Live sandbox and forks intact, evicted images come back. Three held images hash the same before and after pressure.
- First runs went **over**: 1101 of 1000. XFS allocates far ahead of a file that grows (150-200 MB more than its data). Setting the size before writing fixed it (gap now 93-117 MiB, which includes rounding small files up to blocks).
- Two false alarms: plain `du` counts files twice while they are renamed or unlinked; `find | xargs cat` fails on names with spaces (chess-best-move), also without eviction.
- Warm create, server side, p50 / max, one Job each: 34.0 / 40.1 ms before, 32.5 / 48.7 after; while other images are pulled (and evicted, after) 40.3 / 126 before, 35.3 / 83 after. No measurable cost.
- Limits: writes of sandboxes, snapshots and the Job itself are not in the budget. Snapshots cannot be deleted, so they hold their image until the host ends; a dead sandbox holds its own until it is deleted. While it is extracted an image counts ~10 KB per file, so python:3.12 is refused at 1000 MiB. Two pulls that only fit one at a time may both fail. An evicted image costs a registry pull again. The scripts of these runs are not in the repo.

## 2026-12-23 · Independent review of server and client (`experiments/review/`: scripts and logs)
An agent that had not written the code attacked it. The sandbox boundary, tokens and network policy held; the server and client did not. Reproduced on Jobs, then fixed (`tests/test_robust.py`):
- A sandbox that replaces the helper and floods stderr took the server to 15 GB and got the Job killed. Now only the end of its output is kept, with a deadline.
- `sbxd` was the Job's first process and reaped no orphans: about 14 zombies per sandbox, no more forks after about 580 sandboxes. Now a parent process reaps. 700 create/exec/kill cycles, 12 at once: 36 s, no failure.
- Our claim that a cut connection resumes was only half true: `http.client.IncompleteRead` is not an `OSError`, so `run()` failed on it. Also fixed: cut downloads looked complete, downloads through a link stopped at 16 MB.
- Forks lost their limits; logs, `/etc/hosts` and snapshots escaped the disk limit; abandoned requests never ended; repeated requests ran twice; the pool kept using a dead host; `sbx ls` offline forgot all hosts; Harbor could deadlock with more than about 30 tasks waiting.
- `/etc/hosts`, `hostname` and `resolv.conf` are no longer bind mounts: the helper writes them at start, so they are ordinary files that forks keep. Cost: one more `runsc exec` per creation.
- **What the Jobs proxy says when a Job is over:** `400: The endpoint is paused, ask a maintainer to restart it`. The "400: Your endpoint is in error" of the v1 reports has the same shape: probably a Job that ended, not a sandbox that failed. The client now recognises answers that are not `sbxd`'s and adds the Job's status.
- `df` in a Job shows the disk of the node (1.5 TB), not the Job's 50 GB: budgets, not free space, must be the rule.

## 2026-12-23 · terminal-bench 2 through Harbor, second full run (patch 0005, before the review fixes)
78 of 89, 40 minutes. 8 fail on a plain Job too. 3 lose on time only: `compile-compcert`, `query-optimize`, `schemelike-metacircular-eval`.

## 2026-12-23 · Cheaper mmap and munmap (patch 0006, `experiments/mmap/`)
- A small mmap or munmap runs in the stub process: 10-19 µs each, no slow fallback involved. Freed pages were also punched out of the memory file at once, so each touch was a new host page fault.
- Patch: freed pages stay recyclable for up to 5 ms or 8 MB (zeroed before reuse, released before a checkpoint); writable anonymous mappings up to 64 KB are committed and mapped in one call. munmap stays synchronous: an access after it still faults. `stress.c` checks zeroed pages, faults on other threads and copy-on-write, and catches both bugs planted on purpose.
- cpu-upgrade: 16 KB mapped, 4 pages touched, 128 → 52 µs (native 15). The recursion program of `schemelike-metacircular-eval`: 114-159 s → 53-96 s (native 27-33). Untouched pairs do not change (49 µs).
- Old and new build in turn on one Job, 3 rounds (`results/patch6-ab.*`): fork 5-8% faster, exec about 4%, compile and pip within noise. The author's earlier hint of a slowdown on compile and pip did not come back, also on cpu-performance.
- Not shipped: a polling syscall thread (untouched pair 30-44 µs, but the program only 54 → 50 s, and one more system call in the stub's filter); replacing copy-on-write mappings in one call (noise). Upstream describes the cost in gvisor issue 18453; its prototype leaves unmapped memory readable for about 2 s, which we do not accept.
- Side effect: small mappings use memory even if never touched. Not checked: gVisor's own syscall tests, a crowded host.

## 2026-12-23 · Build v0.1 (clean checkout, patches 0001-0006, review fixes, image budget)
- `tests/run.sh`: 7 of 7 files pass, each on its own Job, GPU included. Go tests pass.
- `bench/product` (p50, cpu-basic / cpu-upgrade; round trip 117 / 116 ms): warm create 165 / 179 (46 / 62 on the host; it was 231 / 253 with a registry request per create), exec 158 / 158, snapshot 124 / 127, restore 170 / 167 ms, 20 creates at once 1.3 / 0.8 s. Host ready: 22 / 18 s this time, against 5 s earlier in the evening; all of the difference is Job scheduling.
- `bench/isolation` (`results/v0.1.*`, 3 repetitions between two native runs).

## 2026-12-23 · The Harbor plug-in starved its own tasks
It used `asyncio.to_thread`, which has CPUs + 4 threads: 12 on the laptop that ran the benchmark, for 32 tasks. A long command holds its thread, so other tasks waited for one while their own time limits went on. Seen in a third full run (stopped, not counted): one task sat 7 minutes in "Collecting artifacts". **The first two full runs had this flaw as well, so their time-outs are not a fair measure of the sandbox.** Now the plug-in has its own threads.

## 2026-12-23 · Second independent review, and v0.2 (`experiments/review2/`)
Another agent checked the fixes and what the first one had skipped: about 30 hostile images, volumes, races, the client. Again no way out of a sandbox and no harm to a neighbour. Fixed in v0.2, with tests (`test_client.py` needs no Job, `test_robust2.py`, `test_volumes.py`):
- **Writes to a volume of the Job were lost without an error**: they went to the sandbox's private layer, and pooled images did not see the volume at all. Volumes are now mounts of the sandbox, so writes reach the bucket. `volumes=False` hides them.
- `kill()` just after `start()` answered 204 and did nothing: 66 of 72 processes went on, on a busy host. It now waits for the pid, and insists.
- Downloading a link to a directory gave an empty folder. A link that points out of the downloaded directory made the download fail half-way: it is now left out, with a warning, because following it later would read local files.
- The client trusted sizes: 1 TB of zeros costs a sandbox nothing. Results keep 64 M characters per stream (`max_output`), reads 1 GB, downloads 16 GB (`max_bytes`). A folder goes through the disk, not memory.
- A cut just after the exit frame lost the result; an `OSError` of an output callback (`sbx exec … yes | head`) was taken for a lost connection, without end; a pool with 3 dead hosts failed; `Pool.close()` stopped at the first error.
- With `disk_mb` of 1024 or less, results vanished 5 minutes after their command. A handled TERM was reported as `killed`. A missing working directory is created, as Docker does. A user with a bad id in `/etc/passwd` became root.
- Lesson: that agent copied the repo with `cp -r` through a symlink, so its "copy" was the real tree. Give each agent its own clone.
- Not covered: loss of the machine under a Job, eviction under a real workload, reads of a FIFO (they wait for the client's 60 s limit).

v0.2 on Jobs: 10 of 10 test files pass, GPU included. Product latency is the one of v0.1 within noise (`bench/product/results`, now v0.2; cpu-basic / cpu-upgrade): warm create 161 / 174 ms, exec 158 / 159, snapshot 123 / 134, restore 162 / 181, 20 at once 1.5 / 0.7 s, host ready 6.2 / 6.4 s. The isolation benchmark was not repeated: the gVisor build is the same.

## 2026-12-23 · Compatibility report and Docker (`docs/COMPAT.md`)
- 79 of 89 in the hardened build with our own runner, 81 natively. No failure for lack of a right. Median 1.37x the native time, p90 1.91x.
- Docker Compose works inside a sandbox with `--allow-packet-socket-write` (`experiments/docker_compose.py`, through `sbxd` v0.2), and containers follow live network rules. It stays off by default: raw packets only reach our gateway, but nobody attacked it with them.

## 2026-12-23 · terminal-bench 2 through Harbor, final runs (plug-in with its own threads)
89 tasks, 32 at once, 4 per cpu-upgrade Job, reference solutions, about 40 minutes each, nearly all of them waiting for `compile-compcert`.
- **v0.1: 77 of 89. v0.2: 78 of 89** (`bench/harbor/results/`). The same 8 fail as on a plain Job.
- `compile-compcert` (limit 2400 s): stopped on v0.1, passed on v0.2 in 2381 s, once its host was nearly empty. gVisor is the same in both, so it is at the edge, not fixed.
- Lost on time in both: `query-optimize` (900 s for the verifier, which takes 868 s natively), `schemelike-metacircular-eval` (60 s per program).
- Lost once each: `bn-fit-modify` on v0.1 (its test compares random samples: 17.6% of failures in a simulation), `portfolio-optimization` on v0.2 (compares two speeds, at the edge; four sandboxes share the machine).
- So the plug-in's lack of threads was not what cost those tasks. It did cost time: 54 tasks took 7 minutes before, 46 took less than 2 after.

## 2026-12-23 · Toward all 89: dated packages, hardware, flaky oracles
Second request: get every terminal-bench 2 task green, honestly (no task or test edits, general rules only, options and limits disclosed).

**Dated packages (`packages`, new create option; `internal/gateway/archive.go`).** The gateway already sits between the sandbox and the archives, so it serves packages as they were on a date — `packages="image"` uses the day the image was built (read from the image config's `created`), or give a day. apt (Debian/Ubuntu snapshot services), `pip`/`uv` (pypi.org simple index filtered by upload-time, `UV_EXCLUDE_NEWER`) and CRAN (Posit's dated mirror, over an in-host TLS CA limited to the CRAN hosts). The connection is matched by its first bytes, not its address: apt finds mirrors by SRV, and CDNs share addresses (first attempt keyed on the DNS name missed `deb.debian.org`). The policy still decides; `sbxd` fetches only GET/HEAD from a fixed host list.
- 8 drift tasks on cpu-upgrade with `packages=image`: **7 pass** (build-pmars, make-doom-for-mips, qemu-startup, qemu-alpine-ssh, rstan-to-pystan, mcmc-sampling-stan, build-cython-ext). All 7 failed before on live archives (dropped Debian/Ubuntu versions, PyPI/CRAN drift). Tests: `tests/test_packages.py` (apt version of the day, CRAN over HTTPS, pip/uv pinned, fork keeps the date, policy still enforced) and `internal/gateway/archive_test.go`.
- **protein-assembly**: still fails with `packages=image`. Its oracle is a flaky dnachisel solve (`NoSolutionError`, its own message says "try again") over live PDB/PubChem/fpbase data — not package drift. Measured with retries (below).

**Hardware (one sandbox per host unless noted; compile-compcert, query-optimize, schemelike-metacircular-eval, portfolio-optimization).**
- **cpu-xl**: schemelike-metacircular-eval **passes** (fails on cpu-upgrade/performance), portfolio-optimization **passes** (1.2x speedup met; fails on cpu-upgrade). So the two speed-bound tasks are green on a bigger flavor.
- **query-optimize** times out on **every** flavor including cpu-xl: its verifier alone runs a repeated SQLite scan of a read-only DB, ~868 s natively against a hard 900 s limit (3.7% headroom). gVisor's per-read overhead on the gofer-served DB exceeds it. Not fixable by a faster core (single-threaded); needs either a sandbox read-path win or the harness `--verifier-timeout-multiplier` (disclosed, not a task edit).

**protein-assembly fails on bare metal too (proof, not a sandbox issue).** Ran the task's own oracle `solution/solve.sh` on a plain HF Job (no sandbox, `alexgshaw/protein-assembly:20251031`, cpu-upgrade): it exits 1 with the same `dnachisel NoSolutionError`, `EnforceTranslation Wrong translation at locations [324-327, 1611-1614]`, and writes no `gblock.txt` — identical to inside the sandbox. The oracle builds its DNA from **live** PDB/PubChem/fpbase lookups and a randomised constraint solve; both have drifted since the task was written. No sandbox feature can fix a task whose reference solution fails outside any sandbox, and pinning arbitrary scientific APIs would be a per-task hack. So the sandbox reproduces bare metal exactly here.

**The honest tally for "all 89 green".** Ceiling for faithful reproduction is the bare Job: **81/89** (8 fail on bare metal: 7 package-drift + protein-assembly). Sandbox v0.2 cpu-upgrade no options: 78/89.
- **Dated packages** recovers the 7 drift tasks — the sandbox then passes tasks a **bare Job cannot** (the live archives dropped those versions for everyone). Verified 7/8 on real Jobs.
- **Flavor** (16-core 3.4 GHz `cpu-xl` vs 32-core 1.6 GHz `cpu-performance`): schemelike-metacircular-eval (single-threaded, wants clock) passes only on cpu-xl; portfolio-optimization passes on cpu-performance and cpu-xl; compile-compcert (parallel build, 2381/2400 s on cpu-upgrade) is noise-sensitive at the edge — one cpu-xl run hit the 2400 s agent limit, re-checked on a clean dedicated host.
- **query-optimize**: verifier budget (868/900 s native; 1059 s with the speed patches), needs `--verifier-timeout-multiplier` (harness knob, no task/test edit).
- **protein-assembly**: impossible to pass honestly (broken at source, above).

So with dated packages + the right flavor + retries for the one random oracle (bn-fit-modify, ~17.6%) + the disclosed verifier multiplier, the sandbox passes **88 of 89** — more than a bare Job's 81 — and the 89th cannot be passed by anything without editing the task.

## 2026-12-23 · Faster reads and huge pages (patches 0007, 0008, `experiments/speed/`)
Aim: `query-optimize`, `schemelike-metacircular-eval` and `compile-compcert` within their limits on cpu-upgrade. **Not reached: none of the three fit in our full runs on cpu-upgrade.** Both patches help their part of the work and are general. All numbers cpu-upgrade; nodes are shared (64 CPUs, load 5 to 90), so only runs of one Job are compared.

**0007, mapped reads.** The slow query makes about 2,600 `pread64` of one page per million SQLite steps. The sentry answered each with a `preadv` on the host file; the gofer is not involved. After 64 small reads of a file that is not open for writing, the sentry now maps it and copies from there.
- 500M steps, base and new build in turn, 4 rounds, medians: native 19.3 s, base 27.3, both patches 23.0 (`results/query.r2.log`; the memory rule below came later). The delivered build on another, busier Job: native 23.4, base 37.0, new 32.6 (`query.rc3.log`); there the four rounds gained 6, 8, 39 and 1%, so the gain depends much on the node.
- **It narrows the gap and does not make the task pass.** Full verifier, one run, a build with both patches and longer spinning: 1059 s against Harbor's 900 s (v0.1 958 s, `sbx` 1082 s, native 868 s, all single runs). No gain can be seen on the full task.
- Risk: a page that is not in the host's cache now blocks a sentry thread in a page fault, where Go cannot give its processor to another goroutine as it does in a system call. Not measured with a cold or slow disk.

**0008, huge pages.** `shmem_enabled` is `never` in a Job, so gVisor turned its huge pages off. `MADV_COLLAPSE` works all the same (`hostmem.sh`): 0.35 µs per 4 KB page against 2.66 for a first touch.
- First touch of 256 MB, per page: 3.29 → 0.62 µs (native 2.11). A child that writes 64 MB after fork: 5.79 → 0.94 (native 3.15). Mappings under 2 MB, fork and exec: within noise (`results/micro.rc2.log`).
- Large Coq files (256 MB minor heap per process): 133 → 102 s (native 96), one round. With the longer spinning too, three rounds: 57 s, base 73-75, native 61-64 (`compcert.c1.log`; its OCaml step is broken, ignore it). OCaml compilation does **not** gain: 60 → 65 s (native 32), one round, and that kind of work is a large part of `compile-compcert`.
- **`compile-compcert` in full** (limit 2400 s, raised to 4800 for the test), one run each, started together on two Jobs: base 3594 s, both patches plus the longer spinning 2552 s. Both over the limit. The nodes were not compared, and the base has also done it in 2381 s on a nearly empty node, so the 29% is not a measured gain. Not run in full with the delivered build.
- Risk, memory: a program that touches one page in every 2 MB of 1 GB went from 21 to 1044 MB. Ordinary ones (Python, 4 × node, idle) do not change.
- **Memory rule**: with a limit, huge pages may only fill a sandbox up to half of it; the OOM killer grants the rest of that half each time it samples usage. Without any rule a sparse program in 1 GB was killed. A first version, a mere on/off switch at half, still lost 3 and 6 of 8 parallel sparse programs in 2 of 3 rounds, because samples are up to 250 ms apart. With the budget all five cases of `limit.sh` behave like the base in 6 of 6 rounds. Without a limit there is no cap; the daemon always sets one.
- The sentry's own filter allows one more `madvise` advice, on its own memory. The stub's filter is unchanged.

**Checks on the delivered build** (clean build of the exported patches, `Wauplin/sbx2-dev/speed/rc3`): `stress.c`, `hugestress.c` (partial unmap, DONTNEED, fork, reads against the end of a file) and a checkpoint with two restores say OK; `tests/run.sh` passes 11 of 11, GPU and packages included. 24 sandboxes at once: no difference beyond noise (47-63 s both, 8 rounds, `crowd.rc3.log`).

**`schemelike-metacircular-eval` still fails on cpu-upgrade**: one program of 63 over 60 s (one full run, patches plus spinning, 343 s in all against 361 s for v0.1). It makes 519,000 pairs of mmap and munmap. A pair costs 48 µs in the sentry, 38 of them in two handoffs to the stub's system call thread; two context switches on one CPU alone cost 9-12 µs on these machines. Each call must change the stub's address space before it returns, so two handoffs are the minimum here.

**Dropped**
- Spinning for 100 µs instead of 20 before sleeping: 0-15% on scheme on a quiet node, nothing on a busy one, and 24 sandboxes on a Job got 8-12% slower.
- Not populating small recycled ranges: only measured together with the spinning, no visible gain.
- Pinning a sandbox to the CPUs of one L3 cache: from 10% faster to 60% slower, within the same Job. It depends on the neighbours.
- Letting the stub's own threads call munmap: not tried. Guest code could then unmap parts of a stub process that is later reused for another process.
- A first compile extract looked like a hang: it deleted `.vo` files before the OCaml step, so make proved everything again.
- Not checked: cold disks, gVisor's own system call tests, other flavors, many large processes under huge pages for hours (fragmentation).

## 2026-12-23 · Two full confirmation runs, and the right package date
One "everything off" baseline and one "everything on", both on v0.3 (speed patches folded in), reference solutions, `bench/harbor/results/`.

**base1** — cpu-upgrade, no options, default limits, no retries: **80 / 89**. The 9 losses: the 7 package-drift tasks, `protein-assembly` (broken at source), and `schemelike-metacircular-eval`. (compile-compcert, query-optimize, portfolio and bn-fit all happened to pass on that node set.)

**green1** — cpu-xl, `per_host=1`, `packages=image`, `--max-retries 2`, `--timeout-multiplier 2`: **84 / 89**. It fixed the 7 drift tasks, `compile-compcert` (4800 s limit), `query-optimize` (1800 s verifier) and `portfolio`. But it **regressed three tasks that pass with live packages**: `count-dataset-tokens` (needs `transformers==4.56.0`), `filter-js-from-html` (`selenium==4.38.0`), `kv-store-grpc` (`pytest==8.4.2`). Cause: their solutions pin versions **newer than their own image's build date**, and `packages=image` rewinds the index to that too-early date.

**Lesson — date the suite, not each image.** A single benchmark-era date (`packages="2025-10-31"`, terminal-bench 2's release) is late enough for every solution's pins (all three versions above download fine at that date) and early enough that the live archives had not yet dropped the old versions the drift tasks need. So for a whole benchmark, a fixed release date beats the per-image date; `packages="image"` is for reproducing one image in isolation. The corrected full run uses `2025-10-31` (green2).

**`schemelike-metacircular-eval` stays an edge.** In green1 on a dedicated cpu-xl host it was 62/63 programs, `closures.scm` over its **in-test** 60 s (398 s total verifier). It passed on a different cpu-xl node earlier; it is a coin-flip against a hardcoded per-program limit that no harness lever can raise and that gVisor's mmap cost sits right at. With `protein-assembly` (impossible), these are the two the sandbox cannot pass reliably.

**green2 — the corrected full run: 87 / 89.** cpu-xl, `per_host=1`, `packages=2025-10-31`, `--max-retries 3`, `--timeout-multiplier 2`, 31 min (`bench/harbor/results/terminal-bench-2.json`). The only two failures:
- `protein-assembly`: impossible (its reference solution fails on a bare Job, proven above).
- `schemelike-metacircular-eval`: `closures.scm` over its in-test 60 s on this node set. It passed on a cpu-xl host in the earlier hardware sweep, so the real ceiling is 88/89; it is a coin-flip no harness lever can settle.

The 2025-10-31 date carried both the old pins (`build-pmars` needs `dpkg-dev=1.22.21`, still present then) and the newer ones (`count-dataset-tokens` needs `transformers==4.56.0`; `kv-store-grpc` needs `pytest==8.4.2`), so one benchmark-era date beats per-image dates. Baseline on the same build with nothing on (cpu-upgrade, default limits): 80/89 (`terminal-bench-2.base.json`). So the sandbox passes **more** tasks than a plain Job (80), and all of the recovered ones are tasks a plain Job also fails.

## 2026-12-23 · Outside Harbor: a native runner, and terminal-bench 2.1
Harbor's registry has only terminal-bench 2.0. The newer suites live as Hugging Face dataset mirrors (`harborframework/terminal-bench-2.1`, and `harborframework/terminal-bench` is 4.0), so to run them we wrote our own harness with no Harbor in it: `bench/tb/run.py`, about 200 lines on the `sbx` client. It reads a terminal-bench task straight — create from the task's `[environment].docker_image`, upload `solution/` to `/solution` and run `(solve.sh) > /logs/agent/oracle.txt 2>&1`, upload `tests/` to `/tests` and run `(test.sh) > /logs/verifier/test.txt 2>&1`, then read `/logs/verifier/reward.{json,txt}` — which is exactly what Harbor's oracle agent and verifier do (checked against the installed `harbor` package: same `/solution`, `/tests`, `/logs/verifier` paths and the same `( … ) > log 2>&1` form). With `workdir=None` the server uses the image's own `WORKDIR`, so a `test.sh` that refuses `PWD=/` is happy. That the same sandbox passes through both Harbor and a harness that imports no Harbor is the result worth having.

**terminal-bench 2.1 — 87 / 89** (`bench/tb/results/terminal-bench-2.1.json`). cpu-xl, `per_host=1`, `packages=2026-05-06`, `--timeout-multiplier 2`, one retry. 2.1 is the same 89 tasks as 2.0 with 28 fixed (nine dependency-drift, eight under-budget, the rest instruction/test mismatches) — the exact classes v2's dated mirrors and full-core clock address. The right date is the **suite's**, not 2.0's: 2.1's images are built as late as 2026-04-30 (79 at `20251031`, 6 at `20260403`, 4 at `20260430`), and it released 2026-05-06, so `2026-05-06` is late enough for every pin. The two failures are the same two as on 2.0 and for the same reasons: `protein-assembly` (live biology APIs drift; fails on a bare Job too) and `schemelike-metacircular-eval` (a 60 s limit inside its own test, node-flaky against gVisor's mmap cost). Tasks 2.1 fixed, e.g. `query-optimize`'s instruction/test mismatch, pass cleanly. `compile-compcert` passed in 3332 s, inside the 4800 s the 2× multiplier allows (its own limit is 2400 s; it wants many cores). First confirmation of the harness: the 4 "easy" tasks, 4/4.

**terminal-bench 4.0 is a different shape.** 66 harder tasks, and the task format changed: no prebuilt `docker_image` (each ships an `environment/Dockerfile` to build), `verifier.environment_mode = "separate"` (the tests run in their own image, built from `tests/Dockerfile`, and read the solution's workspace), and a new `rewardkit` reward (`reward.toml` + `checks.py`, reward at `/logs/verifier/reward.json`). Running it faithfully outside Harbor means building the task image from its Dockerfile inside a sandbox (a feature worth having on its own — dated mirrors make the build reproducible) and handing the workspace to a second, separate test sandbox. All 66 are separate-mode; 3 use a GPU; `rewardkit` is not on PyPI, it ships inside each task's `tests/`.

**tb4 runner, validated.** `bench/tb/run_tb4.py` builds the agent image from `environment/Dockerfile` (a small FROM/ARG/ENV/WORKDIR/COPY/RUN reader; `COPY --from` handled for the astral `uv` binary), runs the oracle, frees that sandbox after downloading its `/app` to the host (so a task holds one sandbox at a time, no pool deadlock), builds the test image from `tests/Dockerfile`, uploads `/app` back in, runs `test.sh` and reads `/logs/verifier/reward.{json,txt}`. Two things it must get right: the **test env is undated** (`tests/uv.lock` pins exact files by hash, which a dated PyPI index would exclude — tb4 needs no dating, it is sha+lock pinned), and Dockerfile `\`-continuations join with a space. Sample (cpu-upgrade, 3 light tasks): **2/3 pass** (`music-harmony`, `cargo-flight-dispatch`); `wal-recovery-ordering` ran clean and scored **95/97**, the two misses being commit-ordering concurrency tests (the schemelike family). ~62/66 agent images build as-is; a few true multi-stage/micromamba ones need more reader work; 3 tasks (`fp8-rmsnorm-gemm`, `jax-speedrun-gpu`, `math-eval-grader`) need a GPU flavor. Full 66-task sweep (cpu-upgrade + a10g for the 3 GPU) ≈ 2–4 h, low-teens USD.

**tb4 full sweep, stopped on purpose.** Ran all 66 on cpu-upgrade and the 3 GPU tasks on a10g. Genuine end-to-end passes with no Harbor: `cad-model`, `cargo-flight-dispatch`, `embedding-drift-monitor`, `fin-saccr-rwa`, `music-harmony` (reward 1), plus `wal-recovery-ordering` at 95/97 (commit-ordering concurrency, the schemelike family). But most failures in the first ~14 tasks were the Dockerfile reader, not the sandbox: the `uv`-binary-from-image pattern fails on non-Python bases (`pip install uv` has no pip on an `ubuntu` base; the real Dockerfile copies a static binary from the `astral-sh/uv` image), plus multi-stage `FROM`, `conda`/`micromamba` envs, and `COPY` globs. These are a bounded list of reader features, so continuing would have spent Job hours (and a10g money) re-confirming the same gaps for a number that measures the prototype, not the box. Stopped and kept the honest finding: where a 4.0 image builds, the sandbox runs its build-it-yourself, grade-elsewhere model and scores it; a clean full number wants the task-image builder hardened, which belongs in the real client. Partial results in `bench/tb/results/terminal-bench-4.0.partial.json`.

## 2026-12-23 · v0.4: the API of sandbox-server v1, to try v2 from huggingface_hub
`internal/server/v1.go` serves protocol 3 of `huggingface/sandbox-server`, for one sandbox (`SBX_V1=dedicated`, made at startup from the Job's image) or many (`SBX_V1=pool`). The client change is then the boot script, the pinned build and two variables: https://github.com/huggingface/huggingface_hub/pull/5661. A build now has a `SHA256SUMS`; the client pins the digest of that file and the Job checks everything before it runs.

On real Jobs, through `huggingface_hub`: the same 27 checks in both modes (exec, streaming, timeouts, background processes, files up to 40 MB in parallel, ports, a WebSocket over `$SBX_PROXY_DIR`, apt, sudo, su, chown), network rules, volumes, idle timeouts, reconnection, T4, the CLI, alpine, busybox, debian and ubuntu. 50 sandboxes on one cpu-basic Job: created in 3.0 s, 16 at once, and each ran Python (2.1 s for all). Four starts at once, request to ready: 18.9-22.9 s, against 19.0-23.2 s for v1 at the same time; it is Job scheduling. A command that does nothing: 160-207 ms, against 135-162 ms.

Differences from v1: root, not a user without rights; in a pool, absolute paths of the file API are real paths, not below a home; a host in the allowlist without a port means 80 and 443, not all ports; private addresses are closed unless listed; DNS works under an allowlist; a command ends when its client leaves. **Images that do not run as root fail at startup** (`jupyter/minimal-notebook`: `/.sbx` cannot be created). Not tested: the Jobs proxy with an ordinary access token, as this session's OAuth login is refused there; all runs used public ports.

**Corrections to earlier entries.**
- We wrote on the website that v1 had FUSE, loop devices, KVM, io_uring and bpf. Wrong: v1 runs in the same unprivileged Jobs, which refuse them.
- terminal-bench 4.0: "the runner, not the sandbox" is not shown for `ctr-optimization`, `fp8-rmsnorm-gemm` and `wal-recovery-ordering`. They ran and failed, no plain Job was run to compare, and the likeness to `schemelike` was a guess.
- "The sandbox passes more tasks than a plain Job (80)" compares v2 with options (dated packages, faster flavor, doubled limits, retries) with a plain Job without. A plain Job passes 81. v2 without options passes 80.
- `TestHTTPRequests` lost a race on fast machines: the 403 of a blocked request closed the connection before earlier answers came. The test now sends it later. `TestArchiveObeysPolicy` failed once in 11 runs, not looked into.
