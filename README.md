<div align="center">

<img src="./docs/static/images/gobag-logo.png" alt="gobag Go Gopher carrying a tactical go-bag" width="210" />

# `gobag`

**Your portable offline dependency registry, project hydrator, and artefact bag for air-gapped client environments.**

*Pack once online. Walk onsite. Run `uv`, `npm`, `Terraform`, `Helm`, `OCI`, `Git`, and CLI binaries offline—with zero client-traffic interception.*

[![CI](https://github.com/yasn77/gobag/actions/workflows/ci.yml/badge.svg)](https://github.com/yasn77/gobag/actions/workflows/ci.yml)
[![Docs](https://github.com/yasn77/gobag/actions/workflows/docs.yml/badge.svg)](https://yasn77.github.io/gobag/)
[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Zero CGO](https://img.shields.io/badge/CGO-0%20(Pure%20Go)-10B981)](./mise.toml)
[![Coverage](https://img.shields.io/badge/coverage-%E2%89%A585%25-38BDF8)](./mise.toml)
[![Platforms](https://img.shields.io/badge/OS-Linux%20%7C%20macOS%20%7C%20Windows-4F5D75)](https://github.com/yasn77/gobag/releases)
[![Licence: MIT](https://img.shields.io/badge/licence-MIT-BF4520)](./LICENSE)

[Documentation](https://yasn77.github.io/gobag/) · [Quickstart](#-five-minute-quickstart) · [Supported Ecosystems](https://yasn77.github.io/gobag/docs/ecosystems/) · [Mixed-Package Playbooks](https://yasn77.github.io/gobag/docs/examples/) · [Declarative Manifest](#-declarative-manifest-gobagyaml) · [AI Agent Setup](#-ai-agent-integration)

</div>

---

## Why `gobag`?

Going onsite to a heavily firewalled client network shouldn't stall a project for weeks waiting on firewall allowlist approvals because one Python wheel, Terraform provider, or npm native binary changed.

| The Usual Pain | How `gobag` Fixes It |
| :--- | :--- |
| **MITM forward proxies** trigger corporate InfoSec/EDR alarms, demand admin rights for Root CAs, and risk intercepting client internal APIs. | **Native multi-protocol registry** on `127.0.0.1:8080` (or an onsite container). Client internal traffic (Kubernetes, vSphere, Vault, private Git, cloud control planes) **never touches `gobag`**. |
| Recording on a **macOS arm64** laptop misses `linux/amd64` and `windows/amd64` artefacts. | **First-class multi-architecture sync** (`--platform linux/amd64,darwin/arm64,windows/amd64`) straight from lockfiles and upstream registry APIs. |
| Hardcoded URLs in `Chart.yaml`, `package-lock.json`, or Terraform modules break offline installs. | **`NPM_CONFIG_REPLACE_REGISTRY_HOST=always`**, host-scoped **`GIT_CONFIG_*` `insteadOf`**, and **`gobag hydrate`** work with **zero edits** to client manifests. |
| Shipping dependencies requires unpacking giant folders or running a local Docker daemon. | **Single static binary + runnable OCI images** (`gobag pack --pack-format oci` in pure Go) and **transparent archive execution** (`gobag run --bag client.gobag.tar.zst`). |

<p align="center">
  <img src="./docs/static/images/gobag-architecture.svg" alt="gobag System Architecture" width="100%" />
</p>

---

## Five-Minute Quickstart

### 1. Prepare Online (Live Pull-Through or Declarative)

`gobag serve` and `gobag run` default to strict `--offline` mode. Pass `--no-offline` whilst online to populate a bag live using your normal tools (`uv`, `pip`, `npm`, `terraform`, `git`, `docker`), or synchronize a declarative `gobag.yaml` for multi-architecture bundles:

```bash
# Option A: Capture live with regular tools (--no-offline pulls misses from upstream into ./client-a)
gobag run --no-offline --bag ./client-a -- uv sync --no-cache
# Or run a persistent pull-through mirror:
#   gobag serve --no-offline --bag ./client-a --listen 127.0.0.1:8080
#   eval "$(gobag env --bag ./client-a --addr http://127.0.0.1:8080)" && uv sync --no-cache

# Option B: Synchronize a declarative manifest for all target platforms
gobag sync -f gobag.yaml --bag ./client-a

# Verify every SHA-256 blob and view deduplicated storage usage
gobag verify --bag ./client-a
gobag size --bag ./client-a

# Pack into a compressed tarball OR a self-contained runnable OCI container image
gobag pack --bag ./client-a -o client-a.gobag.tar.zst
gobag pack --bag ./client-a --pack-format oci --base ghcr.io/yasn77/gobag:latest --tag client-a-bag:v1 -o client-a.oci.tar
```

### 2. Replay Onsite (Completely Air-Gapped — `--offline` by Default)

```bash
# Drop into a pre-wired [gobag] subshell directly against a packed archive (auto-extracts & cleans up!)
gobag run --bag ./client-a.gobag.tar.zst

# Or run a single command with every tool env var wired automatically
gobag run --bag ./client-a.gobag.tar.zst -- uv sync
gobag run --bag ./client-a.gobag.tar.zst -- npm ci

# Materialize Helm charts/ and Terraform .terraform/modules/ without editing Chart.yaml or .tf
gobag hydrate ./my-project --bag ./client-a.gobag.tar.zst

# Or serve a whole onsite team / CI cluster from the baked OCI image
docker load -i client-a.oci.tar && docker run --rm -p 8080:8080 client-a-bag:v1
```

<p align="center">
  <img src="./docs/static/images/gobag-workflow.svg" alt="gobag End-to-End Workflow" width="100%" />
</p>

---

## Supported Ecosystems

| Ecosystem | Registry Endpoint | Multi-Arch (`--platform`) | Zero-Edit Onsite Wiring |
| :--- | :--- | :---: | :--- |
| **`uv` / `pip`** | `/pypi/simple/` (PEP 503 + PEP 691 JSON + `Range`) | Yes (`uv.lock` + PEP 691) | `UV_DEFAULT_INDEX`, `PIP_INDEX_URL` |
| **`npm` / `pnpm` / `yarn`** | `/npm/<pkg>` (scoped `@scope%2fpkg` + rewritten tarballs) | Yes (`package-lock.json` `os`/`cpu`) | `NPM_CONFIG_REGISTRY`, `NPM_CONFIG_REPLACE_REGISTRY_HOST=always` |
| **Terraform** | `/terraform/` (Provider Network Mirror + local `filesystem_mirror`) | Yes (`.terraform.lock.hcl` + Registry API) | `TF_CLI_CONFIG_FILE` + `gobag hydrate` for Registry modules |
| **Helm** | `/helm/index.yaml` + `/helm/charts/*.tgz` | Charts: arch-free · Images: Yes | `HELM_REPOSITORY_CONFIG` + `gobag hydrate` (`charts/*.tgz`) |
| **OCI Images & Charts** | `/v2/` (OCI Distribution Spec read-only) | Yes (OCI Image Index) | `helm pull oci://... --plain-http`, Docker/Podman mirror |
| **Git Mirrors** | `/git/<host>/<owner>/<repo>.git` (zero-`git` HTTP mirror) | N/A | `GIT_CONFIG_*` `insteadOf` (scoped strictly to mirrored hosts) |
| **GitHub Releases** | `/releases/<owner>/<repo>/releases/{download,latest}/...` | Yes (smart OS/arch + globs + checksums) | Direct `curl` URL + `gobag export` |
| **Direct URLs** | `/raw/<host>/<path>` & `/files/<alias>` | Manual / per-URL | Direct `curl` URL + `gobag export` |

---

## Rich Terminal UX, Interactive TUI & Diagnostics

`gobag` treats CLI ergonomics as a first-class feature—built with Charm **Lip Gloss**, **Bubbles**, and **Bubble Tea** for gradient progress bars, rounded tables, visual storage bar charts, and semantic status badges (automatically honouring `--no-color`, `NO_COLOR`, non-TTY pipes, and `--format json|yaml`).

- **`gobag tui --bag <dir|archive> [--no-splash]`** — Full-screen interactive explorer with an animated Go Gopher fade-in/fade-out splash screen, **Packages**, **Storage**, and **Misses** tabs, live search (`/`), ecosystem filtering (`f`), detail drawer (`Enter`), confirmed delete (`d`), SHA-256 verification (`v`), and GC (`g`).
- **`gobag doctor --bag <dir|archive>`** — Checks installed developer CLIs, catches `HTTP_PROXY` hijacking `127.0.0.1`, warns on conflicting `.npmrc` / `~/.terraformrc` files, verifies bag integrity, and probes `/_gobag/health`.
- **`gobag size` / `ls` / `inspect` / `rm` / `gc` / `verify` / `diff` / `merge` / `misses` / `export`** — Complete bag CRUD and deduplication analytics.

---

## Declarative Manifest (`gobag.yaml`)

<details>
<summary><strong>Click to expand a complete multi-ecosystem <code>gobag.yaml</code> example</strong></summary>

```yaml
version: 1

platforms:
  - linux/amd64
  - darwin/arm64
  - windows/amd64

# Auto-discovers uv.lock, package-lock.json, .terraform.lock.hcl, and Chart.lock
projects:
  - path: ./infra
  - path: ./app

pypi:
  packages:
    - uv==0.5.11
    - ansible==11.1.0

npm:
  packages:
    - typescript@5.7.2
    - "@biomejs/biome@1.9.4"

terraform:
  providers:
    - source: hashicorp/aws
      version: 5.75.0
  modules:
    - source: terraform-aws-modules/vpc/aws
      version: 5.15.0

helm:
  charts:
    - repo: https://charts.bitnami.com/bitnami
      name: postgresql
      version: 15.5.0
    - ref: oci://registry-1.docker.io/bitnamicharts/redis
      version: 19.0.0

oci:
  images:
    - nginx:1.27-alpine

git:
  repos:
    - url: https://github.com/org/shared-tf-modules.git
      refs: [v1.2.0]

github_releases:
  - url: https://github.com/derailed/k9s/releases             # latest release
  - url: https://github.com/mikefarah/yq/releases/tag/v4.44.3 # pinned tag
    match: ["yq_*"]

urls:
  - url: https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl
    as: tools/kubectl-linux-amd64
    headers:
      Authorization: "Bearer ${VENDOR_TOKEN}" # expanded at pull time only; never persisted
```

</details>

---

## AI Agent Integration

Teach your AI coding agent (Claude Code, Antigravity, OpenCode, Codex) how to operate `gobag` directly from the binary:

```bash
gobag skills list      # inspect detected user/project agent skill directories
gobag skills install   # install the embedded SKILL.md
gobag skills update    # synchronize installed skills after upgrading gobag
gobag skills remove    # clean uninstall
```

Looking for a copy-pasteable engagement setup prompt for your AI agent? See [AI Agent Setup & Skills](https://yasn77.github.io/gobag/docs/ai-agent-setup/) in the documentation.

---

## Installation & Development (`mise`)

### Pre-Built Binaries & OCI Image
- **Binaries**: Download static `linux`, `darwin`, or `windows` (`amd64` / `arm64`) builds from [GitHub Releases](https://github.com/yasn77/gobag/releases).
- **OCI Image**: `docker run --rm -p 8080:8080 -v "$(pwd)/bag:/bag:ro" ghcr.io/yasn77/gobag:latest`

### Local Development (CI Parity via `mise`)
Local development and Ubicloud GitHub Actions CI run the exact same [`mise.toml`](./mise.toml) tasks:

```bash
mise install         # installs pinned go, golangci-lint, goreleaser, hugo-extended
mise run ci          # fmt-check -> lint -> coverage (>=85%) -> build
mise run build-all   # cross-compile all 6 Linux/macOS/Windows targets (CGO_ENABLED=0)
mise run docs:serve  # live-preview Hugo Lotus Docs locally
mise run docs:build  # build static GitHub Pages documentation
```

---

<div align="center">
  <sub>Released under the <a href="./LICENSE">MIT Licence</a> · Automated SemVer via Conventional Commits, Release Please &amp; GoReleaser<br/>
  Mascot redesigned from <a href="https://github.com/egonelbre/gophers">egonelbre/gophers</a> (CC0-1.0); original Go Gopher by Renee French</sub>
</div>
