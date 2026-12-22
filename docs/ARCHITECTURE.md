# Architecture

## Idea
A Job gives us an ordinary container: root with Docker's default capabilities, no namespaces, no mounts, no KVM. v1 confined processes **on the Job's kernel** (uids, Landlock, seccomp), so a sandboxed process could never be root.
v2 gives each sandbox **its own kernel in userspace** (gVisor). Root, uids, mounts, `/proc` and the network stack inside are that kernel's, and grant nothing outside it.

```
HF Job container
├─ sbxd (Go, root)  HTTP API on one port, behind the Jobs proxy
│   ├─ gateway      userspace TCP/IP: every packet of a sandbox ends here; policy, DNS, port access
│   ├─ images       pulls any registry image into a rootfs (pooled mode)
│   └─ per sandbox: gofer (serves the rootfs read-only) + sentry (the userspace kernel)
│         └─ user processes: real root inside, no direct host syscalls
```

- **Dedicated**: rootfs = the Job's own `/` (the user's image), read-only below a private writable overlay.
- **Pooled**: rootfs = an image pulled once per host and shared read-only; each sandbox has its own overlay, network and kernel. Different images can share a host.
- **sbxd stays outside** every sandbox: it cannot be killed, traced or read from inside, and it can report why a sandbox died.

## Contracts between packages
- `internal/gateway`: `New(Policy) *Gateway`, `SetPolicy(Policy)` (live), `Dial(ctx, port)` (host → sandbox port), `Close()`, plus whatever descriptor the sentry's link needs. `Policy`: `{"mode":"all"|"none"|"allow","allow":["host","*.host","cidr","host:port"]}`. Loopback inside a sandbox always works.
- `internal/images`: `Pull(ctx, ref, cacheDir) (*Image, error)`, `Image{Rootfs string; Env []string; WorkingDir, User string; Entrypoint, Cmd []string; Digest string}`.
