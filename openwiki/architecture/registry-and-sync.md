---
type: architecture
title: Registry Server, Manifest Sync, and Core Adapters
description: Explains how gobag's HTTP registry server, offline miss tracking, declarative gobag.yaml manifest loader, and GitHub Releases and direct URL adapters work together.
tags: [architecture, server, manifest, adapters, releases, urls]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T20:24:27.007Z
sources:
  - id: openwiki-source-339c26a22a09733d347e1f17
    resource: repo://internal/adapters/raw/raw.go
  - id: openwiki-source-f6ee72ebfc95a820a6bd9704
    resource: repo://internal/adapters/releases/releases.go
  - id: openwiki-source-b96ad6fe0749693252e053e2
    resource: repo://internal/manifest/manifest.go
  - id: openwiki-source-7d4ac4eaf17b216fdc5fd692
    resource: repo://internal/server/server.go
generated: { by: "antigravity", at: "2026-12-17T20:24:27.007Z" }
---

# Registry Server, Manifest Sync, and Core Adapters

<!-- openwiki: broken internal link [/openwiki/architecture/ecosystem-adapters.md] link "/openwiki/architecture/ecosystem-adapters.md" is root-absolute, which no real consumer resolves against the repository root (not a coding agent reading the page, not GitHub's Markdown renderer, not a local viewer); use a path relative to this file instead. Fix the href or restore the target, then delete this comment. -->
`gobag` avoids unscoped MITM interception by serving native, path-scoped registry endpoints backed by a shared content-addressed bag store. Online synchronization populates the bag declaratively from `gobag.yaml` or ad-hoc commands, whilst offline serving answers requests directly from disk and logs misses for later remediation. For the package and infrastructure ecosystem adapters (`pypi`, `npm`, `terraform`, `git`, `helm`, `oci`), see [Ecosystem Registry Adapters and Hydration](/openwiki/architecture/ecosystem-adapters.md).

## HTTP Registry Server (`internal/server`)

`server.New` builds an `http.ServeMux` registering diagnostic endpoints (`/_gobag/health`, `/_gobag/stats`, `/_gobag/misses`) alongside each mounted `Adapter` (identified by `Ecosystem()` and URL `Prefix()`).

- **Request Wrapping & Miss Recording**: Every adapter handler is wrapped in `wrapHandler`, which captures the response status code. Any `404 Not Found` or `503 Service Unavailable` response is persisted to the bag's `misses` table via `Store.RecordMiss`, and unknown top-level paths are likewise recorded.
- **Range & Caching Semantics**: `ServeArtifactBlob` opens the CAS blob file as an `io.ReadSeeker` and delegates to `http.ServeContent`, providing full HTTP `Range` (`206 Partial Content`), `ETag` (set to the blob's SHA-256), and diagnostic `X-Gobag-Hit` / `X-Gobag-SHA256` headers without buffering payloads in memory.
- **Graceful Lifecycle**: `Start` binds TCP (with optional TLS via `TLSCert`/`TLSKey`) and returns the bound address (supporting ephemeral `:0` ports), whilst `Shutdown` drains active connections cleanly.

## Declarative Manifest & Platform Normalization (`internal/manifest`)

`manifest.Load` and `manifest.Parse` load `gobag.yaml` (version `1`), applying defaults for `platforms` (host `os/arch`), `pypi.upstream`, and `npm.upstream`, resolving relative lockfile paths against the manifest directory, and auto-discovering `uv.lock`, `package-lock.json`, `.terraform.lock.hcl`, and `Chart.lock` inside declared `projects`.

- **Platform Normalization**: `NormalizePlatform` canonicalizes aliases (`macos`/`osx` -> `darwin`, `win64`/`win32` -> `windows`, `x86_64`/`x64` -> `amd64`, `aarch64` -> `arm64`) whilst splitting on `/` before `_` so `linux/x86_64` resolves accurately to `linux/amd64`.
- **Asset Matching**: `MatchPlatformFilename` matches release filenames against normalized `os/arch` targets (including macOS `universal` binaries) whilst excluding checksum, signature, and SBOM files.
- **Pull-Time Secret Expansion**: `ExpandEnvHeaders` resolves `${VAR}` placeholders from the host environment only during upstream HTTP requests; secrets are never persisted into bag metadata.

## GitHub Releases Adapter (`internal/adapters/releases`)

- **Pulling**: `ParseSpec` accepts full GitHub releases URLs (latest or `/releases/tag/<tag>`) and `owner/repo[@tag]` shorthand. `Pull` queries the GitHub Releases API (defaulting to `https://api.github.com` or `GOBAG_GITHUB_API_URL`, and honouring optional `GITHUB_TOKEN`), fetches any accompanying checksum files (`checksums*`, `sha256sum*`), filters assets by target platforms and optional globs, streams blobs into CAS, and verifies SHA-256 digests when checksums are published.
- **Serving**: Mounted at `/releases/`, serving pinned tag downloads at `/releases/<owner>/<repo>/releases/download/<tag>/<asset>`, resolving `/releases/<owner>/<repo>/releases/latest/download/<asset>` to the most recently updated stored asset for that repository, and exposing JSON listings at `/releases/` and `/releases/<owner>/<repo>/releases/latest`.

## Direct URL Adapter (`internal/adapters/raw`)

- **Pulling**: `raw.Pull` downloads arbitrary `http(s)://` URLs with optional pull-time header expansion and optional `sha256` integrity checks. Existing entries are skipped idempotently unless `Refresh` is enabled.
- **Serving**: Mounted at both `/raw/` (`<host>/<path>`) and `/files/` (friendly `--as` aliases). Lookups check primary `ServePath` first and fall back to alternate `raw_path`/`alias_path` recorded in `MetadataJSON`.
