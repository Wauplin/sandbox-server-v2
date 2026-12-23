# Working in this repo

Goal: secure sandboxes on HF Jobs where code is **really root** (apt, su, chown, sshd), in two modes (dedicated: 1 job = 1 sandbox, pooled: many per job), with exec, files, background processes, ports, and network policies. Blank page: no dependency on `huggingface_hub` or `hf` at runtime. Start with `docs/ARCHITECTURE.md`, then `docs/JOURNAL.md` (what was tried).

## Rules
- Several agents share this checkout and branch. Edit only the paths you own; commit only them: `git add <paths> && git commit -m "…" -- <paths>` (retry if index.lock is busy). Never stash, reset, rebase, switch branch or push.
- Add a dated entry to `docs/JOURNAL.md` for each finding, **including failures and dropped ideas**, with numbers and the script that produced them. Never report something you did not run.
- gVisor changes are patches in `gvisor/patches/NNNN-*.patch`, applied in order on the pinned commit (`gvisor/build.sh`). Copy the source to your own folder to work on it, and export your change as its own patch file on top of the earlier ones.
- Test on real Jobs: `hf jobs run --flavor cpu-basic --timeout 5m -v hf://buckets/Wauplin/sbx2-dev:/dev2:ro <image> sh -c '…'`. Always set a short `--timeout`. The private bucket `Wauplin/sbx2-dev` holds dev binaries: upload only under your own prefix. The public bucket `Wauplin/sandbox-server-v2` holds releases: never change a version that is there, `huggingface_hub` pins its digest.
- Keep commands and scripts to about a minute; run independent ones in parallel. Commits end with `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`.
- Go: `export PATH=/tmp/tc/go/bin:$PATH GOPATH=/tmp/tc/gopath GOCACHE=/tmp/tc/cache CGO_ENABLED=0`, builds under `nice`.

## Layout
| Path | What |
|---|---|
| `gvisor/` | pinned gVisor + our patches |
| `cmd/sbxd`, `internal/server` | the daemon: HTTP API, sandbox lifecycle |
| `internal/gateway` | userspace network gateway: egress policy, DNS, ports |
| `internal/images` | registry client: image → rootfs, for pools |
| `client/` | Python client + CLI, standard library only |
| `bench/`, `experiments/` | benchmarks, spikes (kept for the record) |
| `docs/` | architecture, journal, ledger (agents, tokens, cost) |
| `site/` | the static Space |
