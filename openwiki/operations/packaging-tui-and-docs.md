---
type: operations
title: Interactive TUI, Runnable OCI Packing, Releases, and Documentation
description: Covers the Bubble Tea terminal explorer with animated fade-in/fade-out Go Gopher splash screen, pure-Go runnable OCI image builder, Dockerfile, hardened automated SemVer GitHub Releases, Renovate config, and Hugo Lotus Docs site.
tags: [operations, tui, splash, oci, packaging, releases, semver, renovate, docs, hugo]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T21:16:48.079Z
sources:
  - id: openwiki-source-d558e38ccd1b08e055e4f3f5
    resource: repo://.github/workflows/docs.yml
  - id: openwiki-source-4d1d392666be6dfdd7a91a2e
    resource: repo://.github/workflows/release.yml
  - id: openwiki-source-712642f5bc1b982bbec2b6da
    resource: repo://.goreleaser.yaml
  - id: openwiki-source-bb1ebe868e35e9e500714501
    resource: repo://Dockerfile
  - id: openwiki-source-47186919a6dbac6effcc454a
    resource: repo://docs/data/landing.yaml
  - id: openwiki-source-82279eb73cc26a72b85d8a1d
    resource: repo://docs/hugo.toml
  - id: openwiki-source-a356696952258f3d455cc36d
    resource: repo://internal/pack/oci.go
  - id: openwiki-source-293d69a01faffd38fa73705a
    resource: repo://internal/tui/splash.go
  - id: openwiki-source-381d5baf73d6659ef379f5d2
    resource: repo://internal/tui/tui.go
  - id: openwiki-source-cc2828785988d51226a4241e
    resource: repo://renovate.json
generated: { by: "antigravity", at: "2026-12-17T21:16:48.079Z" }
---

# Interactive TUI, Runnable OCI Packing, Releases, and Documentation

## Interactive Bubble Tea TUI & Animated Splash (`internal/tui`)

`gobag tui --bag <dir|archive> [--no-splash]` launches a full-screen Bubble Tea (`tea.WithAltScreen`) terminal explorer backed by `tui.Model`:

- **Animated Fade-In / Fade-Out Splash (`internal/tui/splash.go`)**: Embeds the redesigned Tactical Go-Bag Gopher PNG (`assets/logo.png` via `//go:embed`), renders it in true-colour 24-bit ANSI Unicode half-blocks (`▀`/`▄`), and animates a smooth cubic ease-out fade-in → hold → cubic ease-in fade-out driven by `tea.Tick`. Any keypress skips straight into the explorer (or `q`/`ctrl+c` exits), and `--no-splash` bypasses the animation completely.
- **Three Views (`Tab` / `1`–`3`)**: **Packages** (scrollable inventory, live substring search `/`, ecosystem filter cycling `f`, detail drawer `Enter`, confirmed delete `d` + `y`, SHA-256 verification `v`), **Storage** (logical vs. deduplicated on-disk stats, per-ecosystem bar chart, garbage collection `g`), and **Misses** (recorded offline cache misses and clear `c`).
- **Read-Only Archive Safety**: When opened against a packed archive (`.tar.zst`, `.tar.gz`, `.oci.tar`), mutating actions (`d`, `g`, `c`) are cleanly blocked with an explanatory status message.

## Pure-Go Runnable OCI Image Packer (`internal/pack/oci.go`)

`pack.BuildOCI` builds a self-contained runnable OCI container image using `github.com/google/go-containerregistry` with zero Docker daemon dependency:

- **Base Selection**: Starts from a remote `--base` image, a local `--base-tar`, or `empty.Image` combined with `--binary <linux-gobag>` layered at `/gobag`.
- **Bag Layer & Entrypoint**: Appends a tar layer containing `/bag/` (excluding transient `blobs/tmp`, `-wal`, and `-shm`), configures `Entrypoint: ["/gobag"]`, `Cmd: ["serve", "--bag", "/bag", "--listen", ":8080"]`, `ExposedPorts: {"8080/tcp": {}}`, and `GOBAG_BAG=/bag`.
- **Outputs**: Writes a Docker/OCI tarball (`tarball.WriteToFile`) for `docker load && docker run -p 8080:8080 ...` and/or pushes directly to a remote registry (`remote.Write`).

## Multi-Arch `Dockerfile`, Hardened Releases & Renovate

- **`Dockerfile`**: Multi-stage build compiling a static `CGO_ENABLED=0` binary (`golang:1.27`) into `gcr.io/distroless/static-debian12:nonroot`, exposing `:8080` with `ENTRYPOINT ["/gobag"]` and `CMD ["serve", "--bag", "/bag", "--listen", ":8080"]`.
- **Hardened Automated SemVer Pipeline (`.github/workflows/release.yml`, `release-please-config.json`, `.goreleaser.yaml`)**: Top-level `permissions: {}` with per-job minimal grants, SHA-pinned GitHub Actions, explicit `timeout-minutes`, and `persist-credentials: false` on checkout. Conventional Commits pushed to `master` drive Release Please (`ubicloud-standard-2`) to auto-increment SemVer versions and maintain `CHANGELOG.md`; when a release is tagged, `publish` (`ubicloud-standard-4`) invokes `mise run release` (GoReleaser building all 6 Linux/macOS/Windows `amd64`/`arm64` archives + `checksums.txt`) and publishes multi-arch `linux/amd64,linux/arm64` OCI images to GHCR.
- **Automated Dependency Updates (`renovate.json`)**: Configures Mend Renovate with semantic commits, pinned GitHub Action digests (`helpers:pinGitHubActionDigests`), `gomodTidy`, `mise` toolchain tracking, and grouped minor/patch PRs for Go modules, GitHub Actions, `mise` tools, and Hugo modules.

## GitHub Pages User Documentation (`docs/`)

Built with **Hugo Extended** (`hugo-extended` in `mise.toml`) and the **Lotus Docs** Hugo module (`github.com/colinwilson/lotusdocs` + `hugo-mod-bootstrap-scss/v5`), written in British English (Oxford spelling). The branded landing page is driven by `docs/data/landing.yaml` (disabling the theme's `imageCompare` demo) with hero and navbar assets under `docs/assets/images/` (`gobag-logo.png`, `logos/logo.svg`, `logos/mark.svg`), custom editorial SVG diagrams (`gobag-architecture.svg`, `gobag-workflow.svg`), and the AI Agent Setup Prompt page (`docs/content/docs/ai-agent-setup.md`). Deployed via `.github/workflows/docs.yml` (SHA-pinned actions, least-privilege per-job permissions) using `mise run docs:build` on Ubicloud runners.
