---
title: "Supported Ecosystems"
description: "Step-by-step online bag creation and onsite air-gapped usage instructions for PyPI/uv, npm, Terraform, Helm, OCI, Git, GitHub Releases, and direct URLs."
weight: 30
icon: "hub"
---

Every ecosystem below follows the same predictable consultancy rhythm: **create and verify the bag whilst online** (declaratively via `gobag.yaml`, live via `--no-offline` pull-through, or ad hoc via `gobag add`), **pack it for transport**, and **replay it strictly offline onsite** (`--offline` is always the default).

Need to combine several ecosystems—such as Terraform modules, Helm charts, and OCI images—inside a single bag? See [Mixed-Package Playbooks & Examples](../examples/).

---

## 1. Python (`uv` & `pip`)

- **Endpoints**: `/pypi/simple/` (PEP 503 HTML & PEP 691 JSON) and `/pypi/files/<pkg>/<filename>` with full HTTP `Range` support for `uv`'s zip-tail metadata reads.
- **Environment wiring**: `UV_DEFAULT_INDEX` and `PIP_INDEX_URL`.

### Create the Bag (Online)

Choose either **live pull-through capture** (using `uv` or `pip` directly) or **declarative multi-architecture sync**:

```bash
# Option A: Capture live with uv (--no-cache ensures uv pulls through gobag rather than ~/.cache/uv)
gobag run --no-offline --bag ./py-bag -- uv sync --no-cache

# Option B: Persistent pull-through mirror for multiple commands
gobag serve --no-offline --bag ./py-bag --listen 127.0.0.1:8080
# In another terminal:
eval "$(gobag env --bag ./py-bag --addr http://127.0.0.1:8080)"
uv sync --no-cache
pip download -r requirements.txt -d /tmp/verify-dl --no-cache-dir

# Option C: Declarative multi-arch sync from uv.lock + extra CLI packages
cat <<'EOF' > gobag.yaml
version: 1
platforms: [linux/amd64, darwin/arm64, windows/amd64]
pypi:
  lockfiles:
    - ./uv.lock
  packages:
    - ansible==11.1.0
EOF
gobag sync -f gobag.yaml --bag ./py-bag

# Option D: Add a single package ad hoc
gobag add pypi "requests==2.32.3" --platform linux/amd64,darwin/arm64 --bag ./py-bag

# Verify SHA-256 integrity and pack for travel
gobag verify --bag ./py-bag
gobag pack --bag ./py-bag -o py-bag.gobag.tar.zst
```

### Use at the Client Site (Offline)

```bash
# One-shot command directly against the packed archive (--offline is the default)
gobag run --bag ./py-bag.gobag.tar.zst -- uv sync

# Or drop into a pre-wired interactive [gobag] subshell
gobag run --bag ./py-bag.gobag.tar.zst
# Inside the subshell:
uv sync
pip install requests==2.32.3

# Or run a persistent local registry for multiple terminals/IDEs
gobag serve --bag ./py-bag.gobag.tar.zst --listen 127.0.0.1:8080
eval "$(gobag env --bag ./py-bag.gobag.tar.zst --addr http://127.0.0.1:8080)"
uv sync
```

---

## 2. JavaScript & TypeScript (`npm`, `pnpm` & `yarn`)

- **Endpoints**: `/npm/<pkg>` (supporting scoped `@scope%2fpkg` requests and dynamic `dist.tarball` rewriting whilst preserving upstream `dist.integrity` SRI hashes) and `/npm/<pkg>/-/<tarball>.tgz`.
- **Environment wiring**: `NPM_CONFIG_REGISTRY`, `NPM_CONFIG_REPLACE_REGISTRY_HOST=always` (redirects hardcoded `registry.npmjs.org` URLs inside `package-lock.json` with zero file edits), `YARN_NPM_REGISTRY_SERVER`, and `YARN_REGISTRY`.

### Create the Bag (Online)

```bash
# Option A: Capture live with npm ci (use a fresh temp cache so npm fetches through gobag)
gobag run --no-offline --bag ./web-bag -- npm ci --cache "$(mktemp -d)"

# Option B: Declarative multi-arch sync (automatically matches os/cpu native bindings such as @esbuild/*)
cat <<'EOF' > gobag.yaml
version: 1
platforms: [linux/amd64, darwin/arm64, windows/amd64]
npm:
  lockfiles:
    - ./package-lock.json
  packages:
    - typescript@5.7.2
    - "@biomejs/biome@1.9.4"
EOF
gobag sync -f gobag.yaml --bag ./web-bag

# Option C: Add a single package (including platform-matching optionalDependencies)
gobag add npm "esbuild@0.24.0" --platform linux/amd64,darwin/arm64 --bag ./web-bag

# Verify and pack
gobag verify --bag ./web-bag
gobag pack --bag ./web-bag -o web-bag.gobag.tar.zst
```

### Use at the Client Site (Offline)

```bash
# Run npm ci offline with zero edits to package-lock.json
gobag run --bag ./web-bag.gobag.tar.zst -- npm ci

# Or inspect/run multiple commands inside an interactive subshell
gobag run --bag ./web-bag.gobag.tar.zst
# Inside the subshell:
npm ci
npx tsc --version
```

> [!NOTE]
> Check for a project-level `.npmrc` that pins a different `registry=` URL by running `gobag doctor --bag ./web-bag.gobag.tar.zst` before travelling onsite.

---

## 3. Terraform (Providers & Registry/Git Modules)

- **Endpoints**: `/terraform/<host>/<namespace>/<type>/` (`index.json`, `<version>.json`, `.zip`) for the Terraform Provider Network Mirror Protocol, plus local zero-TLS `filesystem_mirror` export and `.terraform/modules/` hydration.
- **Environment wiring**: `TF_CLI_CONFIG_FILE` (and `GIT_CONFIG_*` when Git-sourced Terraform modules are mirrored).

### Create the Bag (Online)

```bash
# Declarative sync from .terraform.lock.hcl, explicit providers, Registry modules, and Git modules
cat <<'EOF' > gobag.yaml
version: 1
platforms: [linux/amd64, darwin/arm64, windows/amd64]
terraform:
  lockfiles:
    - ./infra/.terraform.lock.hcl
  providers:
    - source: hashicorp/aws
      version: 5.75.0
  modules:
    - source: terraform-aws-modules/vpc/aws
      version: 5.15.0
git:
  repos:
    - url: https://github.com/org/shared-tf-modules.git
      refs: [v1.2.0]
EOF

gobag sync -f gobag.yaml --bag ./tf-bag
gobag verify --bag ./tf-bag
gobag pack --bag ./tf-bag -o tf-bag.gobag.tar.zst
```

*(Optional: If you run a TLS-enabled server with `--tls-cert` and `--tls-key`, Terraform's HTTPS `network_mirror` also supports live `--no-offline` pull-through for provider versions and zips.)*

### Use at the Client Site (Offline)

```bash
# 1. Materialize Terraform Registry modules into ./infra/.terraform/modules/ (zero edits to .tf files)
gobag hydrate ./infra --bag ./tf-bag.gobag.tar.zst

# 2. Initialize Terraform offline (gobag run exports a local filesystem_mirror & sets TF_CLI_CONFIG_FILE)
gobag run --bag ./tf-bag.gobag.tar.zst -- terraform -chdir=./infra init -get=false

# 3. Run plan / apply normally (client cloud & vSphere APIs never touch gobag)
gobag run --bag ./tf-bag.gobag.tar.zst -- terraform -chdir=./infra plan
```

> [!TIP]
> If your `.tf` files reference **Git-sourced modules** (`source = "git::https://github.com/org/shared-tf-modules.git?ref=v1.2.0"`), omit `-get=false` (or run `terraform init` after hydrating Registry modules): `gobag run` automatically sets host-scoped `GIT_CONFIG_*` `insteadOf` rules for mirrored public hosts so Terraform clones them from `gobag` without touching private client Git servers.

---

## 4. Helm (Classic Repositories & OCI Charts)

- **Endpoints**: `/helm/index.yaml` and `/helm/charts/<name>-<version>.tgz` for classic repositories; `/v2/` for OCI-hosted charts.
- **Environment wiring**: `HELM_REPOSITORY_CONFIG` and `HELM_REPOSITORY_CACHE`.

### Create the Bag (Online)

```bash
cat <<'EOF' > gobag.yaml
version: 1
helm:
  lockfiles:
    - ./deploy/Chart.lock
  charts:
    - repo: https://charts.bitnami.com/bitnami
      name: postgresql
      version: 15.5.0
    - ref: oci://registry-1.docker.io/bitnamicharts/redis
      version: 19.0.0
EOF

gobag sync -f gobag.yaml --bag ./helm-bag
gobag verify --bag ./helm-bag
gobag pack --bag ./helm-bag -o helm-bag.gobag.tar.zst
```

### Use at the Client Site (Offline)

```bash
# Pattern 1: Zero-edit umbrella chart hydration (copies verified .tgz archives into ./deploy/charts/)
gobag hydrate ./deploy --bag ./helm-bag.gobag.tar.zst
helm template my-release ./deploy

# Pattern 2: Install a classic chart directly from gobag's pre-wired 'gobag' Helm repo
gobag run --bag ./helm-bag.gobag.tar.zst -- helm repo update
gobag run --bag ./helm-bag.gobag.tar.zst -- helm install my-pg gobag/postgresql --version 15.5.0

# Pattern 3: Pull or install an OCI chart from gobag's /v2/ endpoint
gobag run --bag ./helm-bag.gobag.tar.zst -- sh -c \
  'helm pull "oci://${GOBAG_ADDR#http://}/bitnamicharts/redis" --version 19.0.0 --plain-http'
```

---

## 5. OCI Container Images (`/v2/`)

- **Endpoints**: Read-only OCI Distribution Spec (`/v2/`, `/v2/_catalog`, `/v2/<repo>/manifests/<tag|digest>`, `/v2/<repo>/blobs/sha256:<digest>`).

### Create the Bag (Online)

```bash
# Option A: Declarative multi-arch image sync
cat <<'EOF' > gobag.yaml
version: 1
platforms: [linux/amd64, linux/arm64]
oci:
  images:
    - nginx:1.27-alpine
    - ghcr.io/external-secrets/external-secrets:v1.10.5
EOF
gobag sync -f gobag.yaml --bag ./oci-bag

# Option B: Live pull-through capture (pulls and caches manifests + layers on demand)
gobag serve --no-offline --bag ./oci-bag --listen 127.0.0.1:8080
# In another terminal (e.g. using crane, skopeo, or docker):
crane pull --insecure 127.0.0.1:8080/library/nginx:1.27-alpine /dev/null

# Verify and pack (as tarball or runnable OCI image)
gobag verify --bag ./oci-bag
gobag pack --bag ./oci-bag -o oci-bag.gobag.tar.zst
```

### Use at the Client Site (Offline)

```bash
# Start gobag in strict offline mode (or run a baked runnable OCI container bag)
gobag serve --bag ./oci-bag.gobag.tar.zst --listen 127.0.0.1:8080

# Pull images offline or mirror them into a client-internal registry
docker pull 127.0.0.1:8080/library/nginx:1.27-alpine
podman pull --tls-verify=false 127.0.0.1:8080/library/nginx:1.27-alpine
skopeo copy --src-tls-verify=false \
  docker://127.0.0.1:8080/external-secrets/external-secrets:v1.10.5 \
  docker://registry.client.internal/platform/external-secrets:v1.10.5
```

---

## 6. Git Mirrors (`/git/`)

- **Endpoints**: Pure-Go read-only Git Dumb HTTP at `/git/<host>/<owner>/<repo>.git/...` (requires **no `git` binary** at serve time, even inside minimal distroless containers).
- **Environment wiring**: Host-scoped `GIT_CONFIG_COUNT` / `GIT_CONFIG_KEY_*` / `GIT_CONFIG_VALUE_*` `insteadOf` rules emitted **only** for public hosts actually present in the bag—never touching private client Git servers.

### Create the Bag (Online)

```bash
# Option A: Declarative sync
cat <<'EOF' > gobag.yaml
version: 1
git:
  repos:
    - url: https://github.com/org/shared-tf-modules.git
      refs: [v1.2.0, main]
EOF
gobag sync -f gobag.yaml --bag ./git-bag

# Option B: Live pull-through clone under --no-offline
gobag serve --no-offline --bag ./git-bag --listen 127.0.0.1:8080
# In another terminal:
git clone http://127.0.0.1:8080/git/github.com/org/shared-tf-modules.git /tmp/check-clone

gobag verify --bag ./git-bag
gobag pack --bag ./git-bag -o git-bag.gobag.tar.zst
```

### Use at the Client Site (Offline)

```bash
# Clone using the original upstream URL — gobag rewrites github.com transparently!
gobag run --bag ./git-bag.gobag.tar.zst -- \
  git clone https://github.com/org/shared-tf-modules.git ./shared-tf-modules

# Or clone directly from a persistent gobag server
gobag serve --bag ./git-bag.gobag.tar.zst --listen 127.0.0.1:8080
git clone http://127.0.0.1:8080/git/github.com/org/shared-tf-modules.git
```

---

## 7. GitHub Releases (CLI Binaries)

- **Endpoints**: `/releases/<owner>/<repo>/releases/download/<tag>/<asset>` (pinned) and `/releases/<owner>/<repo>/releases/latest/download/<asset>` (latest), plus JSON index listings.

### Create the Bag (Online)

```bash
# Option A: Ad-hoc CLI command (set GITHUB_TOKEN if hitting GitHub API rate limits or private repos)
gobag add release https://github.com/derailed/k9s/releases \
  --platform linux/amd64,darwin/arm64,windows/amd64 \
  --bag ./tools-bag

gobag add release https://github.com/mikefarah/yq/releases/tag/v4.44.3 \
  --platform linux/amd64,darwin/arm64 \
  --bag ./tools-bag

# Option B: Declarative gobag.yaml
cat <<'EOF' > gobag.yaml
version: 1
platforms: [linux/amd64, darwin/arm64, windows/amd64]
github_releases:
  - url: https://github.com/derailed/k9s/releases
  - url: https://github.com/mikefarah/yq/releases/tag/v4.44.3
    match: ["yq_*"]
EOF
gobag sync -f gobag.yaml --bag ./tools-bag

gobag verify --bag ./tools-bag
gobag pack --bag ./tools-bag -o tools-bag.gobag.tar.zst
```

*(Whenever a release publishes `checksums.txt` or `SHA256SUMS`, `gobag` automatically verifies every downloaded asset against it.)*

### Use at the Client Site (Offline)

```bash
# Option A: Export stored release archives directly onto disk (no server needed)
gobag export --bag ./tools-bag.gobag.tar.zst --type github_release -o ./onsite-tools

# Option B: Serve over HTTP for provisioning scripts, jump hosts, or Ansible playbooks
gobag serve --bag ./tools-bag.gobag.tar.zst --listen 127.0.0.1:8080
curl -fsSLO http://127.0.0.1:8080/releases/derailed/k9s/releases/latest/download/k9s_Linux_amd64.tar.gz
```

---

## 8. Direct URLs (`/raw/` & `/files/`)

- **Endpoints**: `/raw/<host>/<path>` and friendly `/files/<alias>` paths.

### Create the Bag (Online)

```bash
# Option A: Ad-hoc URL pull with friendly alias and optional SHA-256 verification
gobag add url https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl \
  --as tools/kubectl-linux-amd64 \
  --bag ./tools-bag

# Option B: Declarative gobag.yaml (supports pull-time ${VAR} headers that are never stored in the bag)
cat <<'EOF' > gobag.yaml
version: 1
urls:
  - url: https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl
    as: tools/kubectl-linux-amd64
  - url: https://downloads.vendor.example/agent/v2.4.0/agent-linux-amd64.tar.gz
    as: vendor/agent.tar.gz
    headers:
      Authorization: "Bearer ${VENDOR_TOKEN}"
EOF
gobag sync -f gobag.yaml --bag ./tools-bag

gobag verify --bag ./tools-bag
gobag pack --bag ./tools-bag -o tools-bag.gobag.tar.zst
```

### Use at the Client Site (Offline)

```bash
# Option A: Export directly onto disk
gobag export --bag ./tools-bag.gobag.tar.zst --type url -o ./onsite-bin
chmod +x ./onsite-bin/tools/kubectl-linux-amd64

# Option B: Fetch by alias from a running gobag server
gobag serve --bag ./tools-bag.gobag.tar.zst --listen 127.0.0.1:8080
curl -fsSL http://127.0.0.1:8080/files/tools/kubectl-linux-amd64 -o ./kubectl
chmod +x ./kubectl
```
