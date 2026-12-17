---
title: "Supported Ecosystems"
description: "How gobag captures, normalizes, and serves PyPI/uv, npm, Terraform, Helm, OCI, Git, GitHub Releases, and direct URLs."
weight: 30
icon: "hub"
---

## Python (`uv` & `pip`)

- **Endpoint**: `/pypi/simple/` (PEP 503 HTML and PEP 691 JSON) and `/pypi/files/<pkg>/<filename>`.
- **Full `Range` support**: `gobag` streams wheels via `http.ServeContent`, supporting `uv`'s partial HTTP `Range` metadata reads natively.
- **Multi-architecture**: `uv.lock` and PEP 691 pulls automatically include universal (`py3-none-any`) wheels plus binary wheels matching every requested `--platform`.
- **Wiring**: `UV_DEFAULT_INDEX` and `PIP_INDEX_URL`.

## JavaScript (`npm`, `pnpm` & `yarn`)

- **Endpoint**: `/npm/<pkg>` (supporting scoped `@scope%2fpkg` requests) and `/npm/<pkg>/-/<tarball>.tgz`.
- **Tarball URL rewriting & SRI integrity**: Packument responses dynamically rewrite `dist.tarball` to your running `gobag` address whilst preserving original upstream `dist.integrity` (`sha512-...`) and `dist.shasum` values.
- **Offline `npm ci` reliability**: `gobag env` and `gobag run` automatically export `NPM_CONFIG_REPLACE_REGISTRY_HOST=always` so `npm ci` redirects hardcoded `resolved` URLs in `package-lock.json` to `gobag`.
- **Multi-architecture native bindings**: `package-lock.json` and package pulls match `os`/`cpu` metadata for optional native packages such as `@esbuild/*`, `@rollup/*`, and `@swc/*`.

## Terraform (Providers & Modules)

- **Providers**:
  - Multi-arch provider zips are pulled from `.terraform.lock.hcl` or explicit `terraform.providers` entries.
  - Locally, `gobag run` exports a zero-TLS `filesystem_mirror` and wires `TF_CLI_CONFIG_FILE`.
  - Remotely (over HTTPS), `gobag` serves the Terraform Provider Network Mirror Protocol under `/terraform/`.
- **Registry Modules**:
  - `gobag hydrate <project-dir>` unpacks stored modules into `.terraform/modules/` and generates `modules.json` so `terraform init -get=false` runs offline without editing `.tf` files.
- **Git Modules**:
  - Handled transparently by `gobag`'s Git mirror and `GIT_CONFIG_*` `insteadOf` rewriting—zero edits to `.tf` files and zero interference with private client Git servers.

## Helm & OCI

- **Classic Helm Repositories**: Served under `/helm/index.yaml` and `/helm/charts/<name>-<version>.tgz`.
- **Zero-Edit Hydration**: For charts with hardcoded `repository:` URLs in `Chart.yaml`, run `gobag hydrate <chart-dir>` to copy verified `.tgz` archives directly into `charts/`.
- **OCI Distribution (`/v2/`)**: Serves multi-arch container images and Helm OCI charts over standard `/v2/` read-only endpoints.

## Git Mirrors

- Mirrors bare repositories via `git clone --bare` + `git update-server-info` and serves them in pure Go over read-only Git HTTP at `/git/<host>/<owner>/<repo>.git`—requiring **no `git` binary inside minimal OCI containers**.
- `gobag env` / `gobag run` emits `GIT_CONFIG_COUNT` / `GIT_CONFIG_KEY_*` / `GIT_CONFIG_VALUE_*` rules exclusively for the public Git hosts present in the bag.

## GitHub Releases & Direct URLs

- **GitHub Releases**: Accepts either latest URLs (`https://github.com/derailed/k9s/releases`), pinned tag URLs (`.../releases/tag/v0.32.5`), or `owner/repo[@tag]` shorthand. Matches release assets to target `--platform`s, verifies accompanying `checksums.txt` / `SHA256SUMS` files when published, and serves both pinned (`/releases/<owner>/<repo>/releases/download/<tag>/<asset>`) and latest (`/releases/<owner>/<repo>/releases/latest/download/<asset>`) paths.
- **Direct URLs**: Pulls any `http(s)://` binary or archive with optional SHA-256 verification and serves it at both `/raw/<host>/<path>` and `/files/<alias>`.
