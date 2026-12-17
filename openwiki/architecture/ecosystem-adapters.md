---
type: architecture
title: Ecosystem Registry Adapters and Hydration
description: Details how gobag implements native offline mirroring, multi-architecture pulling, and zero-edit project hydration for PyPI/uv, npm, Terraform, Git, Helm, and OCI.
tags: [architecture, adapters, pypi, npm, terraform, git, helm, oci, hydrate]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T20:24:27.007Z
sources:
  - id: openwiki-source-ae9a189e275cf6503f668b10
    resource: repo://internal/adapters/git/git.go
  - id: openwiki-source-fe3cab382a2b9cce4f808605
    resource: repo://internal/adapters/helm/helm.go
  - id: openwiki-source-104f8ff8e9b652e2de1d5bb5
    resource: repo://internal/adapters/npm/npm.go
  - id: openwiki-source-f904dd46c60bdc7b0ebcd80d
    resource: repo://internal/adapters/oci/oci.go
  - id: openwiki-source-5b6a78e6befe8d64df6150c6
    resource: repo://internal/adapters/pypi/pypi.go
  - id: openwiki-source-9d62a5c9537004320fd603a1
    resource: repo://internal/adapters/terraform/terraform.go
generated: { by: "antigravity", at: "2026-12-17T20:24:27.007Z" }
---

# Ecosystem Registry Adapters and Hydration

Each developer ecosystem plugs into `internal/server` via a path-scoped `Adapter` backed by the shared CAS bag store (`internal/store`). Every adapter supports multi-architecture pulls (`--platform`) and serves offline without modifying client manifests or intercepting client internal traffic.

## Python / `uv` (`internal/adapters/pypi`)

- **Simple API Serving**: Serves PEP 503 HTML and PEP 691 JSON (`application/vnd.pypi.simple.v1+json`) at `/pypi/simple/` and `/pypi/simple/<pkg>/`, plus wheel/sdist blobs at `/pypi/files/<pkg>/<filename>` using `server.ServeArtifactBlob` so `uv`'s HTTP `Range` metadata reads work natively.
- **Online Pull-Through & Multi-Arch Pull**: Supports pull-through caching on miss when `online=true`, declarative `PullPackage` via PEP 691 JSON, and `PullUVLock` for cross-platform `uv.lock` files—filtering binary wheels against requested platforms whilst always retaining universal `-none-any.whl` wheels and verifying SHA-256 digests.

## JavaScript / `npm` (`internal/adapters/npm`)

- **Packument Rewriting & Scoped Packages**: Serves `/npm/<pkg>` (decoding scoped `@scope%2fpkg` via `r.URL.RawPath`) and dynamically rewrites `dist.tarball` URLs to the active `gobag` host whilst keeping original `dist.integrity` (`sha512-...`) and `dist.shasum` intact.
- **Multi-Arch Native Packages**: `PullPackage` pulls platform-matching `optionalDependencies`, and `PullPackageLock` parses `package-lock.json` (v2/v3) filtering `os` (`linux`/`darwin`/`win32`) and `cpu` (`x64`/`arm64`) constraints against requested platforms.

## Terraform Providers & Modules (`internal/adapters/terraform`)

- **Provider Mirror & Local Filesystem Mirror**: Serves the Terraform Provider Network Mirror Protocol under `/terraform/<host>/<ns>/<type>/` (`index.json`, `<version>.json`, `.zip`) and exports zero-TLS local `filesystem_mirror` directories via `ExportFilesystemMirror`. `PullProvider` honours `GOBAG_TERRAFORM_REGISTRY` and parses `.terraform.lock.hcl` via `ParseLockfile`.
- **Registry Module Hydration**: `PullModule` resolves `X-Terraform-Get` archive URLs into ecosystem `terraform_module`, and `HydrateModules` unpacks modules into `<project>/.terraform/modules/` with a generated `modules.json` (guarded against zip-slip) so `terraform init -get=false` runs offline without editing `.tf` files.

## Read-Only Git Mirror (`internal/adapters/git`)

- **Zero-Git Container Serving**: `PullRepo` clones a bare mirror via `git clone --bare`, runs `git update-server-info`, and archives the bare repository into CAS under `/git/<host>/<owner>/<repo>.git`. At runtime, `Adapter` lazily extracts the bare repo and serves Git Dumb HTTP (`info/refs`, `HEAD`, `objects/...`) in pure Go—requiring no `git` binary inside minimal OCI containers.

## Helm & OCI (`internal/adapters/helm`, `internal/adapters/oci`)

- **Helm**: Serves synthesized `index.yaml` and `.tgz` blobs under `/helm/`, parses `Chart.lock`/`Chart.yaml` via `ParseChartLock`, verifies SHA-256 digests during `PullChart`, and materializes `<chartDir>/charts/<name>-<version>.tgz` via `HydrateCharts` with zero `Chart.yaml` edits.
- **OCI Distribution (`/v2/`)**: Serves read-only OCI manifests (by tag and `sha256:` digest) and blobs with `Docker-Distribution-Api-Version: registry/2.0` and `Docker-Content-Digest`. `PullImage` uses `go-containerregistry` to pull both single-arch images and multi-arch image indexes (filtering platform descriptors via `platformAllowed`).
