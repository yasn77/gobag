---
title: "Getting Started"
description: "Install gobag, understand its zero-interception architecture, and run your first air-gapped dependency workflow."
weight: 10
icon: "rocket_launch"
---

<p align="center">
  <img src="../../images/gobag-logo.png" alt="gobag Go Gopher carrying a tactical go-bag" width="160" />
</p>

`gobag` is a single static Go binary (`CGO_ENABLED=0` for Linux, macOS, and Windows) and a runnable OCI container image designed for engineers working onsite in restricted or air-gapped client networks.

## Why a Portable Registry?

Unlike a forward MITM proxy, `gobag` exposes native, path-scoped registry endpoints on `127.0.0.1:8080` (or inside an onsite container). Developer tools talk to `gobag` through their built-in mirror settings—meaning **client internal APIs (Kubernetes, vSphere, Vault, private Git, and cloud control planes) are never intercepted, decrypted, or logged**.

![gobag System Architecture](../../images/gobag-architecture.svg)

## End-to-End Consultancy Workflow

1. **Online Preparation (Two Ways)**:
   - **Live Pull-Through Capture (`--no-offline`)**: Start `gobag` with `--no-offline` (`gobag serve --no-offline` or `gobag run --no-offline -- uv sync --no-cache`) and run your regular tools (`uv`, `pip`, `npm`, `terraform`, `git`, `docker`). `gobag` checks the local bag first, serves cache hits immediately, and fetches misses from upstream—storing every downloaded artefact in the bag automatically.
   - **Declarative Manifest (`gobag sync`)**: Declare project lockfiles, packages, GitHub Releases, and target platforms (`linux/amd64`, `darwin/arm64`, `windows/amd64`) in `gobag.yaml`, then run `gobag sync` and `gobag verify` for reproducible multi-architecture bundles.
2. **Portable Packing**: Package the verified bag into a single compressed `.gobag.tar.zst` archive—or directly into a self-contained runnable OCI image (`gobag pack --pack-format oci`) with no Docker daemon required.
3. **Onsite Air-Gapped Replay (`--offline` by Default)**: Both `gobag serve` and `gobag run` default to strict `--offline` mode—making zero upstream requests. Run `gobag run --bag ./client-a.gobag.tar.zst` to extract the archive transparently into a temporary directory, launch a pre-configured `[gobag]` subshell, and execute `uv`, `npm`, `terraform`, `helm`, and `git` completely offline.

![Online Sync, Packing, and Air-Gapped Replay](../../images/gobag-workflow.svg)

## Installation

### Download a Pre-Built Release Binary
Download the archive for your operating system and architecture (`linux`, `darwin`, or `windows`; `amd64` or `arm64`) from [GitHub Releases](https://github.com/yasn77/gobag/releases) and place `gobag` on your `PATH`.

### Run via OCI Container
```bash
docker run --rm -p 8080:8080 -v "$(pwd)/client-bag:/bag:ro" ghcr.io/yasn77/gobag:latest
```

### Build from Source with `mise`
```bash
git clone https://github.com/yasn77/gobag.git
cd gobag
mise install
mise run build
```

## Five-Minute Quickstart

### Option A: Populate Live with Regular Tools (`--no-offline`)

`gobag serve` and `gobag run` default to `--offline`. Pass `--no-offline` whilst online to enable pull-through caching so any package your tools request is downloaded from upstream and saved into the bag:

```bash
# Option A1: One-shot command (wires uv/pip/npm/etc. automatically and captures into ./client-a)
gobag run --no-offline --bag ./client-a -- uv sync --no-cache
gobag run --no-offline --bag ./client-a -- npm ci --cache "$(mktemp -d)"

# Option A2: Persistent local pull-through mirror
gobag serve --no-offline --bag ./client-a --listen 127.0.0.1:8080
# In another terminal:
eval "$(gobag env --bag ./client-a --addr http://127.0.0.1:8080)"
uv sync --no-cache
```

> [!TIP]
> Pass `--no-cache` to `uv` / `pip` (or a temporary `--cache` directory to `npm`) when capturing with `--no-offline` so your tool fetches through `gobag` instead of reusing its own machine-local cache.

### Option B: Populate Declaratively with `gobag.yaml`

```bash
# 1. Synchronize a declarative manifest (ideal for multi-arch bundles) whilst online
gobag sync -f gobag.yaml --bag ./client-a

# 2. Verify SHA-256 integrity and inspect storage usage
gobag verify --bag ./client-a
gobag size --bag ./client-a

# 3. Pack into a single portable archive
gobag pack --bag ./client-a -o client-a.gobag.tar.zst

# 4. Onsite (--offline is the default): drop into a pre-wired subshell directly against the archive
gobag run --bag ./client-a.gobag.tar.zst
```

## Next Steps

- **[Supported Ecosystems](../ecosystems/)**: Step-by-step online bag creation and onsite offline usage guides for `uv`/`pip`, `npm`, Terraform, Helm, OCI, Git, GitHub Releases, and direct URLs.
- **[Mixed-Package Playbooks & Examples](../examples/)**: Complete end-to-end recipes combining Terraform modules, Helm charts, OCI images, Python, npm, and CLI tools in a single bag.
- **[Declarative Manifest (`gobag.yaml`)](../manifest/)**: Full schema reference for reproducible multi-architecture bags.
