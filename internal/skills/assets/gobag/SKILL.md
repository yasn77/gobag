---
name: gobag
description: Manage portable offline dependency bags for air-gapped environments using gobag (uv/PyPI, npm, Terraform, Helm, OCI, Git, GitHub Releases, and direct URLs). Use whenever preparing offline dependencies, synchronizing a gobag.yaml manifest, running tools against a local bag or packed archive, diagnosing local tool configuration with gobag doctor, or packing runnable OCI images.
---

# `gobag` — Portable Offline Dependency Registry

Use `gobag` to capture dependencies while online and serve them cleanly onsite in air-gapped or restricted client networks—without intercepting client internal network traffic or modifying project manifests.

## Core Workflows

### 1. Populate While Online (Live Pull-Through or Declarative)

**Option A — Live pull-through with regular tools (`--no-offline`):**
`gobag serve` and `gobag run` default to strict `--offline` mode. Pass `--no-offline` whilst online so cache hits are served locally and misses are fetched from upstream and persisted into the bag:

```bash
# One-shot capture with automatic tool wiring
gobag run --no-offline --bag ./client-bag -- uv sync --no-cache
gobag run --no-offline --bag ./client-bag -- npm ci --cache "$(mktemp -d)"

# Or run a persistent pull-through mirror
gobag serve --no-offline --bag ./client-bag --listen 127.0.0.1:8080
eval "$(gobag env --bag ./client-bag --addr http://127.0.0.1:8080)"
uv sync --no-cache
```

**Option B — Declarative manifest (`gobag.yaml`) for multi-arch bundles:**
Create or update a `gobag.yaml` manifest declaring target platforms, project directories (auto-discovering `uv.lock`, `package-lock.json`, `.terraform.lock.hcl`, `Chart.lock`), packages, GitHub Releases, and direct URLs, then synchronize:

```bash
gobag sync -f gobag.yaml --bag ./client-bag
gobag verify --bag ./client-bag
gobag size --bag ./client-bag
```

### 2. Ad-Hoc Artefact Addition & CRUD
```bash
gobag add release https://github.com/derailed/k9s/releases --platform linux/amd64,darwin/arm64 --bag ./client-bag
gobag add url https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl --as tools/kubectl --bag ./client-bag
gobag ls --bag ./client-bag
gobag inspect <id-or-name> --bag ./client-bag
gobag rm <id-or-pattern> --bag ./client-bag
gobag gc --bag ./client-bag
```

### 3. Packing for Transport (Tarball or Runnable OCI Image)
```bash
# Compressed portable tarball
gobag pack --bag ./client-bag -o client-bag.gobag.tar.zst

# Self-contained runnable OCI image (no Docker daemon required)
gobag pack --bag ./client-bag --format oci -o client-bag.oci.tar --tag client-bag:latest
```

### 4. Onsite Offline Execution (Directory or Archive Directly)
`--bag` accepts both unpacked directories and packed archives (`.tar.zst`, `.tar.gz`, `.gobag`), extracting behind the scenes into a temporary directory and cleaning up on exit:

```bash
# Run a single command with all tool env vars wired automatically
gobag run --bag ./client-bag.gobag.tar.zst -- uv sync
gobag run --bag ./client-bag.gobag.tar.zst -- npm ci

# Drop into an interactive [gobag] subshell with all tools pre-configured
gobag run --bag ./client-bag.gobag.tar.zst

# Or run as a persistent local registry
gobag serve --bag ./client-bag.gobag.tar.zst --listen 127.0.0.1:8080
eval "$(gobag env --bag ./client-bag --addr http://127.0.0.1:8080)"

# Hydrate Helm charts/ and Terraform .terraform/modules/ without editing manifests
gobag hydrate ./project-dir --bag ./client-bag.gobag.tar.zst
```

### 5. Diagnostics & Exploration
```bash
gobag doctor --bag ./client-bag
gobag misses --bag ./client-bag
gobag tui --bag ./client-bag              # or --no-splash to skip startup animation
```

## Key Safety Rules
- Never configure unscoped global MITM proxies against client networks; rely on `gobag`'s native registry endpoints (`UV_DEFAULT_INDEX`, `NPM_CONFIG_REGISTRY`, `NPM_CONFIG_REPLACE_REGISTRY_HOST=always`, `TF_CLI_CONFIG_FILE`, `HELM_REPOSITORY_CONFIG`, `GIT_CONFIG_*`).
- Never commit pull-time secrets (`GITHUB_TOKEN`, auth headers) into `gobag.yaml`; always reference environment variables (`${VAR}`).
