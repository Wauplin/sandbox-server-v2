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
- `/etc/hosts`, `hostname` and `resolv.conf` are platform mounts, hidden from the sandbox: the helper writes the sandbox's own.
- `--nested-hide` paths must exist at start and must not be replaced later.
- Never replace files under a `SBX_DIST` prefix in use: new hosts of a running pool would mix builds.
- The first process of a sandbox must reap children, or zombies fill its process limit.
- Results in `bench/tasks`: use the `pass` field. `reward` is a string, and `"0"` is true in Python.
- `schemelike-metacircular-eval` prints a mismatch when it in fact timed out.
- A write to the root of a sandbox goes to its private layer: anything of the Job that it must change needs a mount in `writeBundle`, as volumes have.
- Docker inside needs `--allow-packet-socket-write` (`docs/COMPAT.md`).
- Give each helper agent its own clone. One ran `cp -r` on a symlink and edited the real tree.
- Job start time changes by a factor of 3 within an evening. Compare in the same minute, or do not compare.

## Packages and the time-limit tasks (second request: get every terminal-bench task green)
- **Dated packages** (`packages="image"` or a date; `internal/gateway/archive.go`): the gateway serves apt, PyPI and CRAN as of the image's build date, so old images install again. It recovers 7 of the 8 tasks that fail on a **plain Job too** — there the sandbox is *more* reproducible than bare metal. Off by default; forks and snapshots keep the date; the network policy still decides.
- **`protein-assembly` cannot pass anywhere.** Its own reference solution fails the same way on a bare Job (live PDB/PubChem/fpbase data + a random DNA solve). Proven, not worked around.
- **Three tasks are time-limited, with opposite needs; no single flavor wins all:**
  - `compile-compcert` wants **many cores** (32-core `cpu-performance` passes; 16-core `cpu-xl` times out) — a parallel Coq build. Its 2400 s is Harbor's `timeout_sec`, so `--timeout-multiplier` covers it.
  - `schemelike-metacircular-eval` wants a **fast clock** (`cpu-xl`, 3.4 GHz). Its 60 s is **hardcoded in the test** (`subprocess timeout=60`), so no harness multiplier helps — only real speed, and `closures.scm` sits right at the edge, so it is node-flaky even on `cpu-xl` with patches 0006–0008.
  - `query-optimize`: the verifier alone is 868 s of its own 900 s on bare metal; `--verifier-timeout-multiplier` (or `--timeout-multiplier`) is the only honest lever.
- Node time varies 2–3× within an hour, so these edge tasks pass or fail by luck; use `--max-retries` and a dedicated host (`per_host=1`) to measure them, and quote the configuration.
- Patches 0007 (mapped reads) and 0008 (huge pages) are general speed wins (`experiments/speed/`), but do not by themselves make any of the three fit its limit.

## If you continue
1. Security review by specialists, above all patches 0002 and 0003 and the gofer.
2. Propose the patches to gVisor. Until then, follow its releases: update `COMMIT` and `RELEASE` in `gvisor/build.sh`, rebuild, run `tests/run.sh` and `experiments/hardening/`.
3. Private registries in the API (`images.Options.Credentials` exists), arm64, bandwidth limits, fair CPU sharing.
4. Snapshots that outlive the Job: save them to a bucket. Not tried.
5. A native-speed mode for trusted code: root + Landlock + a small seccomp filter (`experiments/alternatives/landroot.c`).
