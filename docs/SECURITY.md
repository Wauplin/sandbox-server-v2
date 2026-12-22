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
| chroot into a directory that is empty and already deleted (✔) | host files. Nothing can be created in it either. No directory descriptor is left open: startup fails if there is one |
| Landlock domain (✔) | writes to any host file, TCP, signals, ptrace and abstract sockets outside of the sandbox, even if the uid protection failed |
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

**For both:** a writable volume and an allowed host are ways to move data out.
