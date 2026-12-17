---
type: architecture
title: Ecosystem Registry Adapters and Hydration
description: Details how gobag implements native offline mirroring, live pull-through caching under --no-offline, multi-architecture pulling, and zero-edit project hydration for PyPI/uv, npm, Terraform, Git, Helm, and OCI.
tags: [architecture, adapters, pypi, npm, terraform, git, helm, oci, hydrate, pull-through]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T21:16:48.079Z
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
generated: { by: "antigravity", at: "2026-12-17T21:16:48.079Z" }
---

# Ecosystem Registry Adapters and Hydration

Each developer ecosystem plugs into `internal/server` via a path-scoped `Adapter` backed by the shared CAS bag store (`internal/store`). Every adapter serves strictly offline by default (`--offline`) without modifying client manifests or intercepting client internal traffic, and supports live pull-through caching when `--no-offline` (`online=true`) is enabled.

## Python / `uv` (`internal/adapters/pypi`)

- **Simple API Serving**: Serves PEP 503 HTML and PEP 691 JSON (`application/vnd.pypi.simple.v1+json`) at `/pypi/simple/` and `/pypi/simple/<pkg>/`, plus wheel/sdist blobs at `/pypi/files/<pkg>/<filename>` using `server.ServeArtifactBlob` so `uv`'s HTTP `Range` metadata reads work natively.
- **Live Pull-Through (`--no-offline`)**: When `online=true`, `serveProjectIndex` queries upstream PEP 691 Simple metadata (honouring `GOBAG_PYPI_UPSTREAM`), remembers upstream file URLs and hashes in memory, and rewrites file links to `/pypi/files/<pkg>/<filename>` without eagerly downloading every wheel. On a cache miss in `serveFile`, a per-path mutex deduplicates concurrent downloads, resolves the upstream URL (fetching upstream metadata on demand if cold), downloads and SHA-256-verifies the full artefact into CAS, and serves the requested response (including `206 Partial Content` Range slices) with `X-Gobag-Cached: true`.
- **Multi-Arch Declarative Pull**: `PullPackage` (via PEP 691 JSON) and `PullUVLock` (for cross-platform `uv.lock` files) filter binary wheels against requested `--platform`s whilst always retaining universal `-none-any.whl` wheels and verifying SHA-256 digests.

## JavaScript / `npm` (`internal/adapters/npm`)

- **Packument Rewriting & Scoped Packages**: Serves `/npm/<pkg>` (decoding scoped `@scope%2fpkg` via `r.URL.RawPath`) and dynamically rewrites `dist.tarball` URLs to the active `gobag` host whilst keeping original `dist.integrity` (`sha512-...`) and `dist.shasum` intact.
- **Live Pull-Through (`--no-offline`)**: Under `online=true`, `servePackument` proxies upstream packuments (honouring `GOBAG_NPM_UPSTREAM`) with all version tarball URLs rewritten to `/npm/<pkg>/-/<file>.tgz` while caching version metadata in memory; `serveTarball` downloads and stores uncached `.tgz` tarballs on demand (fetching packument metadata automatically for direct `npm ci` tarball requests) under a per-path lock and falls back to cached local packuments if upstream is unreachable.
- **Multi-Arch Native Packages**: `PullPackage` pulls platform-matching `optionalDependencies`, and `PullPackageLock` parses `package-lock.json` (v2/v3) filtering `os` (`linux`/`darwin`/`win32`) and `cpu` (`x64`/`arm64`) constraints against requested platforms.

## Terraform Providers & Modules (`internal/adapters/terraform`)

- **Provider Mirror, Pull-Through & Local Filesystem Mirror**: Serves the Terraform Provider Network Mirror Protocol under `/terraform/<host>/<ns>/<type>/` (`index.json`, `<version>.json`, `.zip`) and exports zero-TLS local `filesystem_mirror` directories via `ExportFilesystemMirror`. Under `online=true`, `Handler` queries upstream `/v1/providers/<ns>/<type>/versions` (honouring `GOBAG_TERRAFORM_REGISTRY` or `https://<hostname>`) for `index.json` and `<version>.json`, and pulls/caches missing provider `.zip` archives on demand via `PullProvider` under a per-path lock.
- **Registry Module Hydration**: `PullModule` resolves `X-Terraform-Get` archive URLs into ecosystem `terraform_module`, and `HydrateModules` unpacks modules into `<project>/.terraform/modules/` with a generated `modules.json` (guarded against zip-slip) so `terraform init -get=false` runs offline without editing `.tf` files.

## Read-Only Git Mirror (`internal/adapters/git`)

- **Zero-Git Container Serving & Pull-Through**: `PullRepo` clones a bare mirror via `git clone --bare`, runs `git update-server-info`, and archives the bare repository into CAS under `/git/<host>/<owner>/<repo>.git`. At runtime, `Adapter` lazily extracts the bare repo and serves Git Dumb HTTP (`info/refs`, `HEAD`, `objects/...`) in pure Go—requiring no `git` binary inside minimal OCI containers. When `online=true`, requesting an uncached repository clones and archives it on demand under a per-repository lock.

## Helm & OCI (`internal/adapters/helm`, `internal/adapters/oci`)

- **Helm**: Serves synthesized `index.yaml` and `.tgz` blobs under `/helm/`, parses `Chart.lock`/`Chart.yaml` via `ParseChartLock`, verifies SHA-256 digests during `PullChart`, and materializes `<chartDir>/charts/<name>-<version>.tgz` via `HydrateCharts` with zero `Chart.yaml` edits.
- **OCI Distribution (`/v2/`)**: Serves read-only OCI manifests (by tag and `sha256:` digest) and blobs with `Docker-Distribution-Api-Version: registry/2.0` and `Docker-Content-Digest`. Under `online=true`, manifest cache misses trigger per-path-locked `PullImage` fetches (honouring `GOBAG_OCI_UPSTREAM`) so manifests, configs, and layer blobs are cached into the bag on demand. `PullImage` uses `go-containerregistry` to pull both single-arch images and multi-arch image indexes (filtering platform descriptors via `platformAllowed`).
