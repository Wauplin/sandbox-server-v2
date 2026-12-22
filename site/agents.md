<!-- docs/AGENT_BRIEF.md -->
# Brief for agents

Read this first. The rest of this file set is the evidence.

**Goal.** Replace `huggingface/sandbox-server` (v1) with sandboxes on HF Jobs that do not break Harbor and terminal-bench: root, `apt-get`, users, `chown`, `sshd`, while the code still cannot reach the server, the network policy or other sandboxes. Same features alone on a Job (dedicated) and shared (pooled).

**Why v1 could not.** It confined programs on the Job's kernel with uids, Landlock and seccomp. Root there can kill or read the server, so v1 removed root, and that broke images. No setting fixes this: the kernel is shared.

**Answer.** A userspace kernel per sandbox: gVisor (`runsc`, systrap platform), patched to start in an unprivileged Job without namespaces or mounts (`runsc --nested`). Around it: a Go server (`sbxd`), one userspace network gateway per sandbox, a registry client that builds root file systems, a small helper inside each sandbox.

## Facts to rely on
- A Job: uid 0 with Docker's default capabilities, inside a user namespace with uids 0-65535. Refused: unshare, mount, setns, bpf, io_uring, userfaultfd, KVM, FUSE, tun, writable cgroups. Allowed: chroot, ptrace, seccomp and its notifications, Landlock ABI 6, memfd, pidfd. Same on CPU and T4 flavors.
- `runsc exec` processes die at restore; only children of the first process live on. So `services` exist.
- `huggingface.co` resolves to private addresses in a Job. It is the only private destination allowed by name.
- `OMP_NUM_THREADS` is set by Jobs and changes `nproc`.
- Docker Hub allows 100 pulls per hour per IP, and Jobs share IPs. We fall back to mirror.gcr.io.
- The Jobs proxy refuses OAuth tokens (401). With one, use `public=True`: the random sandbox token then protects the server alone.
- Buckets mounted in a Job: fast for large files, about 63 ms per small file. Copy, do not execute from them.

## Decisions
| Decision | Because | Rejected |
|---|---|---|
| gVisor | real root, own network stack, 30 ms start, 1.0× CPU | UML (4-9× slower), QEMU TCG (17×, hangs), proot (fake root), syd (does not start), root + Landlock (no network policy, not a tenant boundary) |
| systrap | gVisor's ptrace platform doubles pip time and is 179× on trivial calls | ptrace, KVM (absent) |
| One code path; dedicated = a host with one sandbox | two paths had two feature sets in v1 | a separate dedicated server |
| Server outside of the sandbox | it survives root and can say why a sandbox died | server inside the image |
| Policy in a userspace gateway | root cannot touch it, it can change live | iptables inside, proxies by environment variable |
| Pinned address **and** announced name | CDNs share addresses; clients choose names | either alone |
| Root file system from hard links to unpacked layers | no mounts in a Job; 0.1 s for a cached image | lazy files from a bucket, squashfs (no FUSE) |
| Output kept in a log with byte offsets | the proxy cuts long connections; resume loses and repeats nothing | replay by line or by time |
| Creation can be polled | a large image takes longer than a request may last | one long request |
| Writable layer on disk (`root:dir=`) | in memory it counts against the Job and can kill it; same speed | `root:memory` |
| Limits inside the sentry | a Job has no writable cgroup | rlimits, cgroups |

## Traps for the next agent
- `--allow-suid` must be on, or `sudo` fails inside.
- `/etc/hosts`, `hostname` and `resolv.conf` are platform mounts, hidden from the sandbox: the server binds its own.
- `--nested-hide` paths must exist at start and must not be replaced later.
- Never replace files under a `SBX_DIST` prefix in use: new hosts of a running pool would mix builds.
- The first process of a sandbox must reap children, or zombies fill its process limit.
- Results in `bench/tasks`: use the `pass` field. `reward` is a string, and `"0"` is true in Python.
- `schemelike-metacircular-eval` prints a mismatch when it in fact timed out.
- Job start time changes by a factor of 3 within an evening. Compare in the same minute, or do not compare.

## If you continue
1. Security review by specialists, above all patches 0002 and 0003 and the gofer.
2. Propose the patches to gVisor. Until then, follow its releases: update `COMMIT` and `RELEASE` in `gvisor/build.sh`, rebuild, run `tests/run.sh` and `experiments/hardening/`.
3. Private registries in the API (`images.Options.Credentials` exists), arm64, bandwidth limits, fair CPU sharing.
4. Snapshots that outlive the Job: save them to a bucket. Not tried.
5. A native-speed mode for trusted code: root + Landlock + a small seccomp filter (`experiments/alternatives/landroot.c`).

---

<!-- README.md -->
# sandbox-server-v2

Sandboxes on Hugging Face Jobs where code is **really root**: `apt-get`, `su`, `chown`, `sudo` and `sshd` work, and none of it reaches the Job, the network rules or the other sandboxes. Each sandbox runs on its own userspace kernel (a patched [gVisor](https://gvisor.dev)) inside an ordinary Job.

A proof of concept, self-contained: a server in Go, a Python client and a command line without dependencies, and a [Harbor](https://github.com/laude-institute/harbor) environment.

## Quick start
You need a Hugging Face login that may run Jobs (`HF_TOKEN`, or the one saved by `hf auth login`).

```bash
pip install ./client                              # Python 3.10+, no dependency
export SBX_DIST=Wauplin/sbx2-dev/v0.1             # bucket holding the server's build; must be readable by you

sbx create ubuntu:24.04 --flavor cpu-basic        # a dedicated Job; prints <job>/<sandbox>
sbx exec <job>/<sandbox> 'apt-get update -q && apt-get install -yq sudo && id'
sbx create debian:12-slim --on <job>              # a second sandbox on the same Job, another image
sbx network <job>/<sandbox> pypi.org,*.pythonhosted.org   # or: all, none
sbx cp ./data <job>/<sandbox>:/data
sbx fork <job>/<sandbox> -n 3
sbx kill <job>                                    # ends the Job
```

```python
from sbx import Pool, Sandbox

# Dedicated: one Job, one sandbox, any flavor.
with Sandbox.create("python:3.12", flavor="t4-small") as box:
    print(box.run("nvidia-smi -L").stdout)

# Pooled: many sandboxes on a few Jobs, each with its own image, limits and network.
with Pool(per_host=8, max_hosts=4, flavor="cpu-upgrade") as pool:
    box = pool.create("ubuntu:24.04", memory_mb=2048, cpus=1, network={"mode": "allow", "allow": ["pypi.org"]})
    box.run("useradd -m alice && chown -R alice /srv")
    result = box.run("whoami", user="alice", timeout=10, check=False)
    print(result.stdout, result.exit_code, result.reason)   # reason: exited, timeout, killed, out_of_memory, sandbox_died

    server = box.start("python3 -u train.py", tag="train")  # background: server.wait(), .kill(), .write_stdin()
    box.files.upload("./data", "/data")
    box.set_network({"mode": "none"})                       # while it runs

    box.service("nginx -g 'daemon off;'")                   # a service survives in snapshots
    copies = box.fork(4)
```

### Harbor
```bash
PYTHONPATH=client:integrations/harbor harbor run -d terminal-bench@2.0 -a oracle -n 32 \
    --env sbx_harbor:SbxEnvironment --ek per_host=4 --ek max_hosts=8 --ek flavor=cpu-upgrade
```

## HTTP API
One port, behind the Jobs proxy. `X-Sandbox-Token` holds the host token, or a sandbox's own token, which only opens that sandbox.

| Call | |
|---|---|
| `GET /health` | version and uptime, no token needed |
| `POST /v2/sandboxes` | `{image, env, workdir, user, network, snapshot, name, memory_mb, cpus, disk_mb, max_pids, gpu}`, all optional. Without `image`: the Job's own. A long image download answers 202 `{creation}` |
| `GET /v2/creations/{cid}` | waits for that creation; 202 again while it goes on |
| `GET /v2/sandboxes`, `GET` or `DELETE /v2/sandboxes/{id}` | |
| `POST …/exec` | `{cmd, env, cwd, user, timeout, stdin, open_stdin, tty, background, tag}`. `cmd`: a string for `sh -c`, or a list. The answer is a stream of frames |
| `GET …/processes`, `GET …/processes/{pid}` | |
| `GET …/processes/{pid}/output?offset=` | the same stream from a byte offset, to go on after a lost connection |
| `POST …/processes/{pid}/stdin?close=`, `POST …/processes/{pid}/kill?signal=` | |
| `POST …/services` | starts a program that stays alive in snapshots |
| `POST …/snapshot` | returns `{id}`, for `snapshot` in a new sandbox on the same host |
| `PUT …/network` | `{"mode": "all" \| "none" \| "allow", "allow": ["host", "*.host", "10.0.0.0/8", "host:port"]}`. Host token only |
| `…/files/{read,list,stat,tar}` (GET), `…/files/{write,untar}` (PUT), `…/files/{mkdir,delete}` (POST) | `?path=`; `read` and `write` take `offset` |
| `/v2/sandboxes/{id}/ports/{port}/{path}` | an HTTP server inside the sandbox |

A frame is `[type u8][length u32, big endian][payload]`. Types: 0 ping (not counted in the offset), 1 stdout, 2 stderr, 3 exit as JSON `{code, reason, detail}`.

## Build and publish
Needs Go 1.27, git, curl, bzip2 and the `hf` command for the upload. About a minute.

```bash
gvisor/build.sh /tmp/gv                                    # pinned gVisor + gvisor/patches, helpers from the official release
SBX_BUCKET=<user>/<bucket> scripts/dist.sh v0.1 /tmp/gv    # builds sbxd, uploads all to <bucket>/v0.1
export SBX_DIST=<user>/<bucket>/v0.1
```
Jobs mount that folder read-only. Use a new version for each build: running clients start Jobs from it.

## Tests
```bash
go test ./...            # gateway, images, process log
tests/run.sh             # end to end, one real Job per file, all at once; or name files
```

## Where things are
| | |
|---|---|
| `cmd/sbxd`, `internal/server` | the server |
| `cmd/guest`, `internal/guest` | the helper inside each sandbox |
| `internal/gateway`, `internal/images` | network rules; registry client and image cache |
| `gvisor/` | pinned commit and patches |
| `client/`, `integrations/harbor/` | Python client, `sbx` command, Harbor environment |
| `bench/`, `experiments/` | benchmarks with results; one-off trials, kept as evidence |
| `docs/` | [brief for agents](docs/AGENT_BRIEF.md), [architecture](docs/ARCHITECTURE.md), [security](docs/SECURITY.md), [compatibility](docs/COMPAT.md), [journal](docs/JOURNAL.md), [ledger](docs/LEDGER.md) |
| `site/` | the static Space, built by `uv run --with markdown site/build.py` |

---

<!-- docs/ARCHITECTURE.md -->
# Architecture

A Job gives us an ordinary container: root with Docker's default capabilities, no namespaces, no mounts, no KVM. v1 confined processes **on the Job's kernel**, so a sandboxed process could never be root. v2 gives each sandbox **its own kernel in userspace** (gVisor). Root, users, mounts, `/proc` and the network stack inside belong to that kernel and grant nothing outside.

```
HF Job container
├─ sbxd (Go, root)     HTTP API on one port, behind the Jobs proxy
│   ├─ gateway         one per sandbox: userspace TCP/IP, policy, DNS, port access
│   ├─ images          pulls any registry image into a root file system
│   └─ process logs    output of every command, resumable by offset
└─ per sandbox
    ├─ gofer           serves the root file system, read-only
    └─ sentry          the userspace kernel
         ├─ guest init     first process: reaps, starts services
         └─ user processes real root inside, no direct system calls to the host
```

- **Dedicated**: the root file system is the Job's own `/` (the user's image), below a private writable layer. Capacity 8, so that forks have room.
- **Pooled**: the root file system is an image pulled once per host and shared read-only. The Job's own image only needs `/bin/sh`.

## Life of a sandbox
1. The client starts a Job with the server's build mounted from a bucket. The command copies it (83 MB, 1 s) and runs `sbxd`. The client polls `/health`.
2. `POST /v2/sandboxes`: pull the image if needed, hard-link its files, write the OCI bundle, start the gateway, `runsc run`. The first process is `guest init`.
3. `POST …/exec`: the server runs `runsc exec … guest exec`, which sets the user, folder and environment, then starts the command in its own session. Output goes to a log on the host, then to the client.
4. Timeout and kill stop the process and what descends from it, found by parent, process group and session. A program that detaches completely (new session, and its parent gone) escapes this and lives until the sandbox ends.
5. When a sandbox ends, the server learns it from `runsc wait` and from the sentry's out-of-memory log, and gives the reason in every open answer.
6. No connection, no running command and no change for `SBX_IDLE_TIMEOUT` seconds: `sbxd` exits, and the Job ends. Services do not count as activity.

## Packages
- `internal/server`: HTTP, life cycle, processes, limits. `limits.go` reads the Job's cgroup, gives each sandbox a memory limit below it, and ends the largest sandbox if all together come near the Job's.
- `internal/gateway`: `New(Policy, socket)`, `SetPolicy(Policy)` (live), `Dial(ctx, port)` (server → sandbox), `Close()`. Loopback inside a sandbox always works.
- `internal/images`: `Store.Pull(ctx, ref)`. Layers are downloaded and unpacked in parallel, merged in memory, then hard-linked. No path from an archive reaches the host's file system.
- `internal/guest`: init, exec as a user, kill tree, file operations, terminals, connect to a loopback port.

## Settings of `sbxd`
| Variable | Default | |
|---|---|---|
| `SBX_TOKEN` | required | host token |
| `SBX_PORT` | 49983 | |
| `SBX_CAPACITY` | 64 | sandboxes at once. 8 or fewer: a larger file cache per sandbox |
| `SBX_IDLE_TIMEOUT` | 0 (never) | seconds |
| `SBX_IMAGE`, `SBX_VOLUMES` | | name of the Job's image; its mounts to show in sandboxes |
| `SBX_STATE`, `SBX_GVISOR`, `SBX_GUEST` | `/.sbx`, `/.sbx/bin/gvisor`, `/.sbx-guest/guest` | paths |
| `SBX_RUNSC_FLAGS` | `--ignore-cgroups --net-raw --tx-checksum-offload` | |

## Speed choices
- systrap platform, writable layer on disk, `--dcache=50000` on hosts with few sandboxes: walking 27,000 files goes from 1.9 to 0.4 s.
- An image tag is checked against the registry every 5 minutes at most.
- What it costs against native: `docs/JOURNAL.md`, "What gVisor costs".

---

<!-- docs/SECURITY.md -->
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

**For both:** a writable volume and an allowed host are ways to move data out.

---

<!-- docs/COMPAT.md -->
# Compatibility (being written)

---

<!-- docs/JOURNAL.md -->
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

---

<!-- docs/LEDGER.md -->
# Ledger: agents, tokens, cost

| # | Agent | Model | Task | Tokens | Tool calls | Duration |
|---|---|---|---|---|---|---|
| 0 | lead | Opus 5.6 | direction, spike, daemon, client | (session) | | |
| 1 | images | Opus 5.6 medium | registry → rootfs, cache, benchmarks | 213,958 | 35 | 28m56s |
| 2 | network gateway | Opus 5.6 medium | userspace gateway, policy, link patch | 290,213 | 46 | 35m59s |
| 3 | hardening, limits, GPU | Opus 5.6 medium | patches 0003 and 0004, SECURITY.md, nvproxy | 186,466 | 74 | 44m20s |
| 4 | alternatives and benchmarks | Opus 5.6 medium | QEMU, UML, proot, root + Landlock, gVisor tuning | 231,295 | 66 | 59m05s |
