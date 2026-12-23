# sandbox-server-v2

Sandboxes on Hugging Face Jobs where code is **really root**: `apt-get`, `su`, `chown`, `sudo` and `sshd` work, and none of it reaches the Job, the network rules or the other sandboxes. Each sandbox runs on its own userspace kernel (a patched [gVisor](https://gvisor.dev)) inside an ordinary Job.

A proof of concept, self-contained: a server in Go, a Python client and a command line without dependencies, and a [Harbor](https://github.com/laude-institute/harbor) environment.

**Try it with the API you know**: the draft pull request https://github.com/huggingface/huggingface_hub/pull/5661 runs `Sandbox`, `SandboxPool` and `hf sandbox` of `huggingface_hub` on this server.

The website: https://huggingface.co/spaces/Wauplin/sandbox-server-v2. Its three pages are the product vision, how it works, and everything for agents. To update it: `uv run --with markdown site/build.py`, then upload `site/` without `build.py`, `text.json` and the template.

## Quick start
You need a Hugging Face login that may run Jobs (`HF_TOKEN`, or the one saved by `hf auth login`). If requests to the sandbox answer 401, add `--public` (`public=True` in Python): the Jobs proxy refuses OAuth logins. The random token of the sandbox then protects the server alone. All our tests ran that way; the default, with the proxy's login on top, was not tested with an ordinary access token.

```bash
pip install ./client                              # Python 3.10+, no dependency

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

Volumes belong to the Job: `volumes=[{"type": "bucket", "source": "me/results", "mountPath": "/out", "readOnly": False}]` in `Sandbox.create` or `Pool`. Every sandbox of the Job sees them, unless created with `volumes=False`. What is written there outlives the Job.

**Old images that no longer install their packages** (opt-in): give a date, `packages="2025-10-31"` (`--packages 2025-10-31`), and the gateway serves apt, PyPI and CRAN as they were that day. `packages="image"` uses the day the image was built. No change to the image or the commands. Covered: Debian and Ubuntu archives over HTTP, `pip` and `uv` with their default index, CRAN. Not covered: PPAs, conda, npm, git, an index named on the command line over HTTPS.

For a whole benchmark, prefer one fixed date (its release) over `"image"`: a solution may pin packages newer than its own image, which the image's date would hide.

**Docker inside a sandbox** (opt-in): start the host with `server_env={"SBX_RUNSC_FLAGS": "--ignore-cgroups --net-raw --tx-checksum-offload --allow-packet-socket-write"}`, then set Docker up as in `bench/tasks/extra/docker-compose/solution/solve.sh`. Images live in memory. The network rules cover the containers. See `docs/COMPAT.md`.

### Harbor
```bash
PYTHONPATH=client:integrations/harbor harbor run -d terminal-bench@2.0 -a oracle -n 32 \
    --env sbx_harbor:SbxEnvironment --ek per_host=4 --ek max_hosts=8 --ek flavor=cpu-upgrade \
    --ek packages=2025-10-31 # optional: packages as of the benchmark release, so old pins resolve
```

## HTTP API
One port, behind the Jobs proxy. `X-Sandbox-Token` holds the host token, or a sandbox's own token, which only opens that sandbox.

| Call | |
|---|---|
| `GET /health` | version and uptime, no token needed |
| `POST /v2/sandboxes` | `{image, env, workdir, user, network, snapshot, name, memory_mb, cpus, disk_mb, max_pids, gpu, volumes, packages, key}`, all optional. `key` (16 to 64 hex digits) names the creation, so that a repeated request is the same one. Without `image`: the Job's own. `volumes: false` hides the Job's volumes. `packages`: `"image"` or a date, see above. A long image download answers 202 `{creation}` |
| `GET /v2/creations/{cid}` | waits for that creation; 202 again while it goes on |
| `GET /v2/sandboxes`, `GET` or `DELETE /v2/sandboxes/{id}` | |
| `POST …/exec` | `{cmd, env, cwd, user, timeout, stdin, open_stdin, tty, background, tag, id}`. `id` works like `key`. `cmd`: a string for `sh -c`, or a list. The answer is a stream of frames |
| `GET …/processes`, `GET …/processes/{pid}` | |
| `GET …/processes/{pid}/output?offset=` | the same stream from a byte offset, to go on after a lost connection |
| `POST …/processes/{pid}/stdin?close=`, `POST …/processes/{pid}/kill?signal=` | |
| `POST …/services` | starts a program that stays alive in snapshots |
| `POST …/snapshot`, `DELETE /v2/snapshots/{id}` | returns `{id}`, for `snapshot` in a new sandbox on the same host. Host token only |
| `PUT …/network` | `{"mode": "all" \| "none" \| "allow", "allow": ["host", "*.host", "10.0.0.0/8", "host:port"]}`. Host token only |
| `…/files/{read,list,stat,tar}` (GET), `…/files/{write,untar}` (PUT), `…/files/{mkdir,delete}` (POST) | `?path=`; `read` and `write` take `offset` |
| `/v2/sandboxes/{id}/ports/{port}/{path}` | an HTTP server inside the sandbox |

With `SBX_V1=dedicated` or `SBX_V1=pool`, the server also answers the `/v1` API of [sandbox-server](https://github.com/huggingface/sandbox-server) (protocol 3), which `huggingface_hub` uses: see `internal/server/v1.go`.

A frame is `[type u8][length u32, big endian][payload]`. Types: 0 ping (not counted in the offset), 1 stdout, 2 stderr, 3 exit as JSON `{code, reason, detail}`.

## Build and publish
Needs Go 1.27, git, curl, bzip2 and the `hf` command for the upload. About a minute.

```bash
gvisor/build.sh /tmp/gv                                    # pinned gVisor + gvisor/patches, helpers from the official release
SBX_BUCKET=<user>/<bucket> scripts/dist.sh v0.5 /tmp/gv    # builds sbxd, uploads all to <bucket>/v0.5
export SBX_DIST=<user>/<bucket>/v0.5                       # default: our public build, Wauplin/sandbox-server-v2/v0.4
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
