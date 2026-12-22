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
