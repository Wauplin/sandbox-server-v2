# Security

What stands between code in a sandbox and the rest of the world. Every claim marked ✔ was checked on a Job by a script in `experiments/hardening/`.

## Threat model
- **Attacker:** any code in a sandbox, running as root there, with every kernel feature gVisor offers.
- **To protect:** the daemon (tokens, API), other sandboxes of the same Job, the Job's files and volumes, the network policy, the Job itself (memory, CPU).
- **Trusted:** the daemon, `runsc`, the Job's image and the platform. Whoever holds the daemon's token owns all its sandboxes.
- **Outside the scope:** covert channels and CPU side channels between sandboxes of one Job. Use one Job per sandbox for tenants that must not share a CPU.

## The layers
A Job is a container on a VM, and we can create neither namespaces nor mounts in it. Its "root" is already an unprivileged uid for the node (user namespace, ✔).

**1. The sandbox's own kernel (gVisor).** Programs never call the Job's kernel: the *sentry*, a userspace kernel written in Go, answers their system calls. Root, users, mounts, `/proc`, signals and sockets are the sentry's objects. A kernel exploit against Linux has no Linux to talk to. Everything below limits what an attacker gets **after** breaking the sentry.

**2. What the sentry process may do on the Job** (`runsc --nested`, patch 0003)

| Layer | What it stops |
|---|---|
| Own host uid and gid per process, no groups (✔) | signals, ptrace, `/proc/<pid>` of the daemon and of other sandboxes |
| No capability, in any set (✔) | everything that root may do in the Job |
| `no_new_privs` (✔) | getting privileges back through a setuid program |
| chroot into a directory that is empty and already deleted (✔) | host files. Nothing can be created in it either. gVisor checks at startup that no directory descriptor is open; one leaked by the daemon does not reach the sandbox (✔) |
| Landlock domain (✔) | writes to any host file, TCP, signals, ptrace, `/proc/<pid>` and abstract sockets outside of the sandbox. Checked on its own too, as root with all capabilities (✔) |
| gVisor's seccomp filter (on, ✔) | all but a short list of host system calls: no `execve`, no `open`, no new sockets |

**3. The gofer** is a second process per sandbox, that serves host files to the sentry. It is the only one that can reach them.
- Own uid, `no_new_privs`, Landlock, its own seccomp filter, chroot into the rootfs (✔).
- One capability, `CAP_DAC_OVERRIDE`: it must read files of any owner, and the narrower `CAP_DAC_READ_SEARCH` is not available in a Job. Landlock takes the write half back (✔). With a writable volume it also gets `CHOWN`, `FOWNER`, `FSETID`, and Landlock allows writes to that volume only.
- It starts with an empty environment: the daemon's variables are not copied to it.
- The rootfs is never written: changes go to an overlay in the sentry.

**4. Hidden host paths.** When the rootfs is the Job's own `/`, the gofer answers "no such file" for:
- **every mount of the Job** (volumes, `/proc`, `/sys`, `/dev`, secrets), unless requested. It compares the mount ID of each file it opens, so a mount that appears later is hidden too;
- **the paths of `--nested-hide`** (daemon files, runtime state), by inode and by name, in lookups and listings.

This is enforced outside of the sandbox. Root inside with all capabilities, after unmounting its own `/proc` and `/sys`, still sees nothing (✔). Files the sandbox creates at a hidden path are its own.

## Resource limits
There are no cgroups to use (the Job's are read-only), so the limits are `runsc`'s own (patch 0004, `limits.sh`), read from `linux.resources` of the spec. They survive checkpoint and restore (memory and CPU ✔).

| Limit | Set with | At the limit | Seen inside |
|---|---|---|---|
| Memory | `memory.limit` | the sentry kills the largest process, like Linux in a memory cgroup (✔). Counts processes, tmpfs, an in-memory overlay and the sentry itself | `free` (✔) |
| CPU | `cpu.quota` / `period`, or `cpu.cpus` | the sandbox's host processes are pinned to that many cores (✔) | `nproc` (✔) |
| Processes and threads | `pids.limit` | `fork` fails with EAGAIN. `runsc exec` still gets in (✔) | |
| Disk | `--overlay2=root:dir=<dir>,size=<n>` (or `root:memory,size=<n>`) | ENOSPC (✔) | `df` (✔) |

**Why did it die?** `--oom-log=<dir>/%ID%.json` gets one JSON line per kill: `time, pid, process, rss, init, usage, sentry, limit`. `"init":true` means that the sandbox itself ended (exit code 137).

What they do not do:
- Memory is measured every 5 to 250 ms, not at each allocation: a process went 14 to 18 MB over a 512 MB limit before it died. Keep a reserve in the Job when adding up limits.
- CPU limits are whole cores, chosen at random. Two sandboxes can get the same core while another is idle, and there is no fair share between them.
- Files in a tmpfs belong to no process: if they alone exceed the limit, kills go on until the first process dies and the sandbox ends (✔).
- Zombies count as processes: the sandbox's first process must reap them.
- No limit on disk or network bandwidth, nor on the memory of the gofer (a separate process).

## GPU
`--nvproxy` works with `--nested` (`experiments/gpu/`): the same uids, capabilities, chroot and seccomp as without GPU (✔). The gofer serves only the listed GPU devices from `/dev`.

It is a weaker boundary, by nature:
- **The host's NVIDIA driver is reachable.** nvproxy checks which ioctls pass, then forwards them to a large kernel driver. A bug there is a way out that gVisor does not close.
- **GPU memory is shared, without a limit:** one sandbox can take it all (✔).
- **The memory limit misses what the driver allocates:** `cuMemHostAlloc` with write-combining, managed memory (✔). 3 GB of managed memory passed under a 1 GB limit.

So: **one GPU sandbox per GPU Job** for users who do not trust each other. Several per GPU only for one owner.

## Rules for the daemon
- `--nested-hide` must list the runsc directory, `--root`, the bundles, and any file with a secret. The paths must exist when the sandbox starts (startup fails otherwise), and must not be replaced by a new directory afterwards.
- Use one `--root` for all sandboxes: the host uids are reserved in it.
- Never pass a directory descriptor, `--host-uds`, `--host-fifo` or `--network=host` (`--nested` refuses the last three).
- Secrets do not belong on the daemon's command line or in world-readable files of the image.

## Gaps
**Compared to standard gVisor**
- No namespaces. A broken sentry sees that other processes exist only if it also leaves its chroot, but the network namespace is the Job's: seccomp and Landlock are what keep it from opening a socket. Landlock covers TCP only, so UDP rests on seccomp alone.
- The gofer can *read* everything in the Job's `/` if it is itself taken over (bug in the gofer, reached through the sentry): hidden paths are checked by its code, not by the kernel. In pooled mode its chroot is the image's rootfs, which has no secrets.
- `CAP_DAC_OVERRIDE` instead of `CAP_DAC_READ_SEARCH` for the gofer.
- No directfs: file metadata goes through the gofer, about twice as slow for `find` and `stat`.
- Without Landlock (kernels older than 6.12 miss parts of it), startup continues with a `SECURITY` warning in the debug log. All Jobs flavors tested have it.

**Compared to v1** (`huggingface/sandbox-server`)
- v1's sandboxes ran on the Job's kernel: one Linux bug was enough to leave a pooled sandbox. Here it takes a sentry bug, then a Linux bug reachable through the seccomp filter.
- v1 left visible to a pooled sandbox: the process list, UDP, loopback to the daemon, kernel IPC. All closed here.
- v1 could not run as root (no `apt-get`, `sudo`, `sshd`). Here root is real inside and means nothing outside.
- What v1 had and we do not need: per-sandbox Landlock and rlimits on user code, the connect supervisor.
- What we lose: the simplicity. gVisor is a large program that we patch; security releases must be followed.

**Network policy** (tests: `experiments/net/job.sh`, 41 checks; `tests/test_network.py`)
- Domain fronting (an allowed SNI with another Host encrypted inside) and ECH: only the CDN can refuse these. ECH keys are withheld from DNS in mode allow, but a client can bring its own.
- `host:port` other than 80 and 443: the name is checked only if the client speaks TLS or HTTP first. Otherwise the pinned address is the only check.
- DNS queries under an allowed wildcard carry data out, like any allowed host.
- Mode all reaches every public service with the Job's IP, this Job's own public URL included (its token protects it). Private and link-local addresses are refused, but for the Hub's.
- IPv4 only; no QUIC or UDP to allowed hosts; at most 1024 connections, up to 2 MB of the gateway's memory each; no bandwidth limit.

**Dated packages** (`packages`, off by default; `internal/gateway/archive.go`)
- `sbxd` itself then fetches for the sandbox, only GET and HEAD, only from fixed hosts (Debian's and Ubuntu's snapshot services, Posit's CRAN mirror, `pypi.org`, and the live archive for a missing file). The sandbox chooses the path, never the host. The policy must allow the original host first.
- CRAN is HTTPS, so the sandbox gets a certificate authority made by the host at start. Its key never enters a sandbox, and its certificate is limited by name to three CRAN hosts: it is worth nothing for another site.
- `pip` is told to use `http://pypi.org`. That HTTP ends in `sbxd`, on the same machine, which goes on over HTTPS. Files keep their SHA-256 in the list. The files `/etc/pip.conf` and `/etc/uv/uv.toml` stay in a fork or a snapshot, as does the date.
- apt still checks signatures. It no longer checks that an index is recent: that is the point. **Old packages have old holes**: use it to reproduce, not to serve.

**Load on the server** (independent review, `experiments/review/`; regression tests in `tests/test_robust.py`)
- Bounded: kept output (2 GB per sandbox, or its disk limit if smaller), what the helper prints, snapshots (10 GB per host), images (30 GB per host), gateway buffers (small ones from the 65th connection on).
- Not bounded: the sum of the disk limits of all sandboxes. A Job has 50 GB on a small flavor, so set `disk_mb` in crowded pools. The guard against memory exhaustion looks at sandboxes, and can end one while the memory is held by the gateway for another.
- An out-of-memory kill is reported on every command of that sandbox that fails around that time.
- The client bounds what it accepts from a sandbox: output kept in memory, sizes of reads and downloads. Links that point out of a downloaded folder are left out.
- The helper is a file of the sandbox. A sandbox that replaces it only hurts its own file calls: timeouts and kills are finished from outside.

**Volumes:** every sandbox of a Job gets the Job's volumes, with write access unless the volume is read-only, and as root. In a pool of strangers, mount none or create sandboxes with `volumes: false`.

**For both:** a writable volume and an allowed host are ways to move data out.
