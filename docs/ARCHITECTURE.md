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
1. The client starts a Job with the server's build mounted from a bucket. The command copies it (83 MB, 1 s) and runs `sbxd`. As the Job's first process it starts itself again as a child and only reaps orphans. The client polls `/health`.
2. `POST /v2/sandboxes`: pull the image if needed, hard-link its files, write the OCI bundle, start the gateway, `runsc run`. The first process is `guest init`.
3. `POST …/exec`: the server runs `runsc exec … guest exec`, which sets the user, folder and environment, then starts the command in its own session. Output goes to a log on the host, then to the client.
4. Timeout and kill stop the process and what descends from it, found by parent, process group and session. A program that detaches completely (new session, and its parent gone) escapes this and lives until the sandbox ends.
5. When a sandbox ends, the server learns it from `runsc wait` and from the sentry's out-of-memory log, and gives the reason in every open answer.
6. No connection, no running command and no change for `SBX_IDLE_TIMEOUT` seconds: `sbxd` exits, and the Job ends. Services do not count as activity.

## Packages
- `internal/server`: HTTP, life cycle, processes, limits. `limits.go` reads the Job's cgroup, gives each sandbox a memory limit below it, and ends the largest sandbox if all together come near the Job's.
- `internal/gateway`: `New(Policy, socket)`, `SetPolicy(Policy)` (live), `Dial(ctx, port)` (server → sandbox), `Close()`. Loopback inside a sandbox always works.
- `internal/gateway/archive.go`: package archives as of a date. The first bytes of each connection to port 80 or 443 say if it is for an archive (not its address: apt finds mirrors by SRV records, and CDNs share addresses). If so `sbxd` answers from the dated copy; if not, the connection goes on untouched.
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
| `SBX_IMAGE_CACHE_MB` | 30720 | disk budget of pulled images; the least recently used ones that no sandbox or snapshot holds are deleted |
| `SBX_STATE`, `SBX_GVISOR`, `SBX_GUEST` | `/.sbx`, `/.sbx/bin/gvisor`, `/.sbx-guest/guest` | paths |
| `SBX_RUNSC_FLAGS` | `--ignore-cgroups --net-raw --tx-checksum-offload` | |

## Speed choices
- systrap platform, writable layer on disk, `--dcache=50000` on hosts with few sandboxes: walking 27,000 files goes from 1.9 to 0.4 s.
- An image tag is checked against the registry every 5 minutes at most.
- What it costs against native: `docs/JOURNAL.md`, "What gVisor costs".
