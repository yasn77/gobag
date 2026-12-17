---
title: "Declarative Manifest (gobag.yaml)"
description: "Synchronize lockfiles, multi-architecture packages, GitHub Releases, and direct URLs idempotently with gobag.yaml."
weight: 20
icon: "description"
---

Commit a `gobag.yaml` manifest alongside each client engagement (or maintain a reusable consultant base kit) and synchronize it idempotently with:

```bash
gobag sync -f gobag.yaml --bag ./client-a
```

Re-running `gobag sync` skips artefacts already stored in the bag unless `--refresh` is supplied. You can override target architectures at any time with `--platform linux/amd64,windows/amd64,darwin/arm64`.

## Complete `gobag.yaml` Reference

```yaml
version: 1

# Global target platforms (normalized automatically, e.g. x86_64 -> amd64, macos -> darwin)
platforms:
  - linux/amd64
  - darwin/arm64
  - windows/amd64

# Auto-discover uv.lock, package-lock.json, .terraform.lock.hcl, and Chart.lock
projects:
  - path: ./infra
  - path: ./app

pypi:
  upstream: https://pypi.org/simple
  lockfiles:
    - ./app/uv.lock
  packages:
    - uv==0.5.11
    - ansible==11.1.0

npm:
  upstream: https://registry.npmjs.org
  lockfiles:
    - ./web/package-lock.json
  packages:
    - typescript@5.7.2
    - "@biomejs/biome@1.9.4"

terraform:
  lockfiles:
    - ./infra/.terraform.lock.hcl
  providers:
    - source: hashicorp/aws
      version: 5.75.0
      platforms: [linux/amd64, windows/amd64]   # optional per-provider override
  modules:
    - source: terraform-aws-modules/vpc/aws
      version: 5.15.0

helm:
  lockfiles:
    - ./deploy/Chart.lock
  charts:
    - repo: https://charts.bitnami.com/bitnami
      name: postgresql
      version: 15.5.0
    - ref: oci://registry-1.docker.io/bitnamicharts/redis
      version: 19.0.0

oci:
  images:
    - nginx:1.27-alpine
    - ghcr.io/external-secrets/external-secrets:v0.10.5

git:
  repos:
    - url: https://github.com/org/shared-tf-modules.git
      refs: [v1.2.0, main]

github_releases:
  - url: https://github.com/derailed/k9s/releases             # latest release, platform-matched
  - url: https://github.com/mikefarah/yq/releases/tag/v4.44.3 # pinned tag
    match: ["yq_*"]                                           # optional glob filter
  - repo: cli/cli                                             # owner/repo shorthand
    tag: latest
    platforms: [linux/amd64, windows/amd64]

urls:
  - url: https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl
    as: tools/kubectl-linux-amd64
    sha256: ""                                                # optional SHA-256 verification
    headers:
      Authorization: "Bearer ${VENDOR_TOKEN}"                 # expanded at pull time only; never stored
```

## Security & Pull-Time Secrets

- Environment variable placeholders (`${VAR}`) inside `urls[].headers` and `GITHUB_TOKEN` (for GitHub Releases rate limits or private repositories) are expanded strictly at pull time and **never persisted** into `gobag.db` or `manifest.json`.
- Relative lockfile and `projects[].path` entries are resolved relative to the directory containing `gobag.yaml`.
