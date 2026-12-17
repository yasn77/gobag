---
type: quickstart
title: Quickstart and Repository Map
description: Entry point for contributors and AI agents working on gobag, covering mise toolchain/tasks, hardened CI parity, Renovate automation, coverage gates, and the complete task-routing map.
tags: [quickstart, mise, ci, architecture, onboarding]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T20:44:32.102Z
sources:
  - id: openwiki-source-164e2da859b5277df81c7d94
    resource: repo://.github/workflows/ci.yml
  - id: openwiki-source-c027f8a9a938c30bb3c7f901
    resource: repo://cmd/gobag/main.go
  - id: openwiki-source-72b5d686f860ea86c8592080
    resource: repo://mise.toml
generated: { by: "antigravity", at: "2026-12-17T20:44:32.102Z" }
---

# Quickstart and Repository Map

`gobag` is a single-binary, zero-CGO (`CGO_ENABLED=0`) Go CLI and runnable OCI container providing a portable offline dependency registry, project hydrator, interactive TUI, and artefact bag packer for restricted or air-gapped client environments.

## Toolchain & Development Workflow (`mise`)

All local development and hardened least-privilege GitHub Actions CI/Release/Docs workflows share one definition in `mise.toml` (kept up to date alongside Go, Hugo, and GitHub Actions dependencies by `renovate.json`):

- **Pinned tools**: `go` (`1.26`), `golangci-lint` (`2.16`), `goreleaser` (`2.9`), and `hugo-extended` (`0.147`), with `CGO_ENABLED=0` and `GOBAG_COVERAGE_MIN=85.0` exported globally.
- **Core tasks**:
  - `mise run fmt` / `mise run fmt-check` — format or check formatting with `gofmt -s`.
  - `mise run lint` — static analysis via `golangci-lint` (`.golangci.yml`).
  - `mise run coverage` — runs `./internal/...` tests and fails if total statement coverage drops below `85.0%`.
  - `mise run build` / `mise run build-all` — builds `bin/gobag` (injecting `version.Version`, `Commit`, `Date` via `-ldflags`) or cross-compiles all 6 Linux/macOS/Windows targets.
  - `mise run docs:serve` / `mise run docs:build` — previews or builds the Hugo Extended + Lotus Docs site in `docs/`.
  - `mise run ci` — runs `fmt-check`, `lint`, `coverage`, and `build` in sequence, matching `.github/workflows/ci.yml` on `ubicloud-standard-2` runners with least-privilege permissions and `persist-credentials: false`.

## Entry Point & Package Map

`cmd/gobag/main.go` delegates straight to `internal/cli.NewRootCmd`, keeping command logic testable with injected `io.Writer` streams.

## Task-Routing Map

| If you are working on... | Read |
| :--- | :--- |
<!-- openwiki: broken internal link [/openwiki/architecture/storage-and-archives.md] link "/openwiki/architecture/storage-and-archives.md" is root-absolute, which no real consumer resolves against the repository root (not a coding agent reading the page, not GitHub's Markdown renderer, not a local viewer); use a path relative to this file instead. Fix the href or restore the target, then delete this comment. -->
| SQLite bag schema, SHA-256 CAS blobs, GC, verify, diff/merge, or transparent tarball / `.oci.tar` extraction | [Storage Engine and Archive Layer](/openwiki/architecture/storage-and-archives.md) |
<!-- openwiki: broken internal link [/openwiki/architecture/registry-and-sync.md] link "/openwiki/architecture/registry-and-sync.md" is root-absolute, which no real consumer resolves against the repository root (not a coding agent reading the page, not GitHub's Markdown renderer, not a local viewer); use a path relative to this file instead. Fix the href or restore the target, then delete this comment. -->
| HTTP registry server, miss tracking, `gobag.yaml` sync, platform matching, GitHub Releases, or direct URLs | [Registry Server, Manifest Sync, and Core Adapters](/openwiki/architecture/registry-and-sync.md) |
<!-- openwiki: broken internal link [/openwiki/architecture/ecosystem-adapters.md] link "/openwiki/architecture/ecosystem-adapters.md" is root-absolute, which no real consumer resolves against the repository root (not a coding agent reading the page, not GitHub's Markdown renderer, not a local viewer); use a path relative to this file instead. Fix the href or restore the target, then delete this comment. -->
| PyPI (`uv`/`pip`), npm, Terraform providers/modules, Git Dumb HTTP, Helm charts, OCI `/v2/`, or `gobag hydrate` | [Ecosystem Registry Adapters and Hydration](/openwiki/architecture/ecosystem-adapters.md) |
<!-- openwiki: broken internal link [/openwiki/operations/cli-doctor-and-skills.md] link "/openwiki/operations/cli-doctor-and-skills.md" is root-absolute, which no real consumer resolves against the repository root (not a coding agent reading the page, not GitHub's Markdown renderer, not a local viewer); use a path relative to this file instead. Fix the href or restore the target, then delete this comment. -->
| Cobra CLI commands, `setup`/`env`/`run` subshell, Lip Gloss UI/progress bars, `gobag doctor`, or embedded AI agent skills | [CLI, Tool Helpers, Diagnostics, and Agent Skills](/openwiki/operations/cli-doctor-and-skills.md) |
<!-- openwiki: broken internal link [/openwiki/operations/packaging-tui-and-docs.md] link "/openwiki/operations/packaging-tui-and-docs.md" is root-absolute, which no real consumer resolves against the repository root (not a coding agent reading the page, not GitHub's Markdown renderer, not a local viewer); use a path relative to this file instead. Fix the href or restore the target, then delete this comment. -->
| Bubble Tea TUI & splash screen, pure-Go runnable OCI image packer, Dockerfile, automated SemVer Releases, Renovate, or Hugo Lotus Docs | [Interactive TUI, Runnable OCI Packing, Releases, and Documentation](/openwiki/operations/packaging-tui-and-docs.md) |
