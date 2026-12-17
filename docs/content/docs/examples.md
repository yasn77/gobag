---
title: "Mixed-Package Playbooks & Examples"
description: "Complete real-world consultancy playbooks combining Terraform, Helm, OCI, Python (uv), npm, Git, and CLI binaries in a single portable bag."
weight: 35
icon: "menu_book"
---

Real client engagements rarely use just one package manager. Because every `gobag` artefact shares one content-addressed store (`blobs/sha256/...`) and SQLite catalogue (`gobag.db`), you can pack **Terraform providers, Terraform modules, Helm charts, OCI images, Git repositories, Python wheels, npm packages, and CLI binaries into a single bag**—with automatic SHA-256 deduplication across all of them.

For per-ecosystem command details, see [Supported Ecosystems](../ecosystems/).

---

## Playbook 1: Kubernetes & Cloud Infrastructure (Terraform + Helm + OCI + CLI Tools in One Bag)

**Scenario**: You are deploying a client's cloud VPC and Kubernetes cluster using Terraform (with both Terraform Registry modules and a Git module repository), installing platform services with Helm (classic + OCI charts), pushing core container images, and needing `kubectl`, `k9s`, and `yq` on an air-gapped jump host.

### Step 1 — Create and Verify the Bag (Online)

Create `gobag.yaml` at the root of your engagement repo:

```yaml
version: 1

platforms:
  - linux/amd64
  - darwin/arm64

# Auto-discovers ./infra/.terraform.lock.hcl and ./k8s/Chart.lock
projects:
  - path: ./infra
  - path: ./k8s

terraform:
  providers:
    - source: hashicorp/aws
      version: 5.75.0
    - source: hashicorp/helm
      version: 2.16.1
  modules:
    - source: terraform-aws-modules/vpc/aws
      version: 5.15.0
    - source: terraform-aws-modules/eks/aws
      version: 20.29.0

git:
  repos:
    - url: https://github.com/org/internal-tf-blueprints.git
      refs: [v2.3.0]

helm:
  charts:
    - repo: https://charts.bitnami.com/bitnami
      name: postgresql
      version: 15.5.0
    - repo: https://prometheus-community.github.io/helm-charts
      name: kube-prometheus-stack
      version: 65.1.1
    - ref: oci://registry-1.docker.io/bitnamicharts/redis
      version: 19.0.0

oci:
  images:
    - nginx:1.27-alpine
    - ghcr.io/external-secrets/external-secrets:v0.10.5

github_releases:
  - url: https://github.com/derailed/k9s/releases
  - url: https://github.com/mikefarah/yq/releases/tag/v4.44.3
    match: ["yq_*"]

urls:
  - url: https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl
    as: tools/kubectl-linux-amd64
```

Synchronize, verify integrity, inspect deduplicated storage, and pack into a single file:

```bash
gobag sync -f gobag.yaml --bag ./client-infra
gobag verify --bag ./client-infra
gobag size --bag ./client-infra
gobag doctor --bag ./client-infra
gobag pack --bag ./client-infra -o client-infra.gobag.tar.zst
```

### Step 2 — Deliver at the Client Site (Completely Offline)

Transfer `client-infra.gobag.tar.zst` and the `gobag` binary onto the client jump host or consultant laptop:

```bash
# 1. Export CLI binaries (kubectl, k9s, yq) onto disk
gobag export --bag ./client-infra.gobag.tar.zst --type url -o ./onsite-bin
gobag export --bag ./client-infra.gobag.tar.zst --type github_release -o ./onsite-bin

# 2. Materialize Terraform Registry modules (.terraform/modules/) and Helm subcharts (charts/*.tgz)
gobag hydrate ./infra --bag ./client-infra.gobag.tar.zst
gobag hydrate ./k8s   --bag ./client-infra.gobag.tar.zst

# 3. Drop into a pre-wired [gobag] subshell directly against the archive (--offline is the default)
gobag run --bag ./client-infra.gobag.tar.zst

# Inside the [gobag] subshell — everything works offline whilst client AWS/Kubernetes APIs remain untouched:
terraform -chdir=./infra init -get=false
terraform -chdir=./infra apply

helm repo update
helm upgrade --install platform-db gobag/postgresql --version 15.5.0 -n data --create-namespace
helm upgrade --install app-stack ./k8s -n apps --create-namespace
helm pull "oci://${GOBAG_ADDR#http://}/bitnamicharts/redis" --version 19.0.0 --plain-http

# Mirror baked OCI images into the client's private registry (no internet needed)
skopeo copy --src-tls-verify=false \
  "docker://${GOBAG_ADDR#http://}/library/nginx:1.27-alpine" \
  "docker://registry.client.internal/base/nginx:1.27-alpine"
```

When you type `exit`, `gobag` shuts down the ephemeral registry and removes its temporary extraction directory automatically.

---

## Playbook 2: Full-Stack Application Delivery (Python `uv` + Node.js `npm` + CLI Tools)

**Scenario**: You are handing over a repository containing a Python FastAPI backend (`./api` using `uv.lock`) and a React/Vite frontend (`./web` using `package-lock.json` with native `@esbuild/*` and `@rollup/*` binaries), built on macOS laptops and deployed onto Linux CI runners.

### Step 1 — Create and Verify the Bag (Online)

```yaml
# gobag.yaml
version: 1

platforms:
  - linux/amd64
  - darwin/arm64

projects:
  - path: ./api    # auto-discovers ./api/uv.lock
  - path: ./web    # auto-discovers ./web/package-lock.json

pypi:
  packages:
    - ruff==0.8.4
    - pytest==8.3.4

npm:
  packages:
    - typescript@5.7.2

github_releases:
  - url: https://github.com/astral-sh/uv/releases/tag/0.5.11
```

```bash
gobag sync -f gobag.yaml --bag ./client-app
gobag verify --bag ./client-app
gobag pack --bag ./client-app -o client-app.gobag.tar.zst
```

### Step 2 — Build & Test at the Client Site (Offline)

```bash
# Run backend and frontend installs directly against the compressed archive
gobag run --bag ./client-app.gobag.tar.zst -- sh -c 'cd api && uv sync && uv run pytest'
gobag run --bag ./client-app.gobag.tar.zst -- sh -c 'cd web && npm ci && npm run build'
```

Because `gobag run` automatically sets `UV_DEFAULT_INDEX`, `NPM_CONFIG_REGISTRY`, and `NPM_CONFIG_REPLACE_REGISTRY_HOST=always`, neither `pyproject.toml`, `uv.lock`, nor `package-lock.json` requires any edits.

---

## Playbook 3: Hybrid Workflow — Live Pull-Through Capture (`--no-offline`) + Declarative Extras

**Scenario**: You are actively developing a prototype before going onsite and do not want to list every Python wheel or npm package by hand, but you also want to include multi-architecture Terraform providers and a Helm chart in the exact same bag.

### Step 1 — Capture Live, Then Layer Declarative Artefacts (Online)

```bash
# 1. Start from a live pull-through capture session (--no-offline populates ./eng-bag automatically)
gobag run --no-offline --bag ./eng-bag -- sh -c 'cd api && uv sync --no-cache'
gobag run --no-offline --bag ./eng-bag -- sh -c 'cd web && npm ci --cache "$(mktemp -d)"'

# 2. Layer multi-arch Terraform providers, Helm charts, and CLI tools into the SAME bag
cat <<'EOF' > infra-extras.yaml
version: 1
platforms: [linux/amd64, darwin/arm64]
terraform:
  lockfiles: [./infra/.terraform.lock.hcl]
  modules:
    - source: terraform-aws-modules/vpc/aws
      version: 5.15.0
helm:
  charts:
    - repo: https://charts.bitnami.com/bitnami
      name: postgresql
      version: 15.5.0
github_releases:
  - url: https://github.com/derailed/k9s/releases
EOF
gobag sync -f infra-extras.yaml --bag ./eng-bag

# 3. Inspect everything captured in the interactive TUI, verify, and pack
gobag tui --bag ./eng-bag
gobag verify --bag ./eng-bag
gobag pack --bag ./eng-bag -o eng-bag.gobag.tar.zst
```

### Step 2 — Replay Strictly Offline Onsite

```bash
# Onsite (--offline is the default — zero upstream network calls)
gobag hydrate ./infra --bag ./eng-bag.gobag.tar.zst
gobag run --bag ./eng-bag.gobag.tar.zst -- sh -c 'cd api && uv sync'
gobag run --bag ./eng-bag.gobag.tar.zst -- sh -c 'cd web && npm ci'
gobag run --bag ./eng-bag.gobag.tar.zst -- terraform -chdir=./infra init -get=false
```

---

## Playbook 4: Shared Onsite Team Registry (Runnable OCI Container Bag for Linux, macOS & Windows)

**Scenario**: Four consultants (mixing macOS arm64, Windows amd64, and Linux amd64 jump hosts) are working onsite simultaneously and need one shared, immutable offline registry hosting Python, npm, Helm, OCI, and CLI tools—without copying multi-gigabyte bags onto every laptop.

### Step 1 — Build One Multi-Arch Runnable OCI Image (Online, No Docker Daemon Required)

```bash
# Synchronize for all three operating systems
gobag sync -f gobag.yaml --platform linux/amd64,darwin/arm64,windows/amd64 --bag ./team-bag
gobag verify --bag ./team-bag

# Pack into a self-contained runnable OCI image tarball (pure Go — no local Docker needed)
gobag pack --bag ./team-bag \
  --pack-format oci \
  --base ghcr.io/yasn77/gobag:latest \
  --tag client-team-bag:v1 \
  -o client-team-bag.oci.tar
```

### Step 2 — Run Once on an Onsite Host & Connect Every Engineer

On the shared onsite jump host or utility VM (`10.20.30.40`):

```bash
docker load -i client-team-bag.oci.tar
docker run -d --name gobag-registry -p 8080:8080 client-team-bag:v1
```

On each consultant's laptop (zero bag files needed locally):

```bash
# macOS / Linux (bash or zsh)
eval "$(gobag env --addr http://10.20.30.40:8080)"
uv sync
npm ci

# Windows (PowerShell)
gobag env --addr http://10.20.30.40:8080 --shell powershell | Invoke-Expression
uv sync
npm ci
```

Verify connectivity and check for conflicting local proxies from any laptop:

```bash
gobag doctor --check-bag=false --addr http://10.20.30.40:8080
```

---

## Playbook 5: Day-2 Onsite Remediation (Miss Log → Delta Bag → Merge)

**Scenario**: Mid-week onsite, a client asks to add `httpx==0.28.1` and `hashicorp/random` (`3.6.3`) that were not in the original bag.

### Step 1 — Capture the Exact Misses Onsite

When a tool requests an uncached dependency in offline mode, `gobag` returns `404` and records the exact request in the bag's `misses` log:

```bash
gobag misses --bag ./client-a
```

### Step 2 — Build a Small Delta Bag Online

From an internet-connected machine, pull only the missing items into a tiny delta bag:

```bash
gobag add pypi "httpx==0.28.1" --platform linux/amd64,darwin/arm64 --bag ./delta-day2
cat <<'EOF' > delta.yaml
version: 1
platforms: [linux/amd64, darwin/arm64]
terraform:
  providers:
    - source: hashicorp/random
      version: 3.6.3
EOF
gobag sync -f delta.yaml --bag ./delta-day2
gobag pack --bag ./delta-day2 -o delta-day2.gobag.tar.zst
```

### Step 3 — Audit, Merge & Resume Onsite

Back onsite, unpack your main bag if it was archived, review the exact delta with `gobag diff`, merge cleanly with deduplication, and clear the old misses:

```bash
gobag unpack client-a.gobag.tar.zst -o ./client-a
gobag diff ./client-a ./delta-day2.gobag.tar.zst
gobag merge ./client-a ./delta-day2.gobag.tar.zst -o ./client-a-v2
gobag verify --bag ./client-a-v2
gobag misses --clear --bag ./client-a-v2
gobag pack --bag ./client-a-v2 -o client-a-v2.gobag.tar.zst
```
