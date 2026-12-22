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
