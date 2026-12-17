---
type: operations
title: CLI, Tool Helpers, Diagnostics, and Agent Skills
description: Describes gobag's Cobra CLI command hierarchy, --offline/--no-offline pull-through flags, tool setup/env/run subshell helpers, Lip Gloss visual toolkit, gobag doctor diagnostics, and embedded AI agent skill management.
tags: [operations, cli, doctor, skills, env, run, hydrate, ui, pull-through]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T21:16:48.079Z
sources:
  - id: openwiki-source-97c80ef008a145029e5f11d5
    resource: repo://internal/cli/helper_cmds.go
  - id: openwiki-source-9f7c6f7239ef783e62e2a78e
    resource: repo://internal/cli/ops_cmds.go
  - id: openwiki-source-d87060bdb883c1564b38939b
    resource: repo://internal/cli/root.go
  - id: openwiki-source-58c106db635939f2c77bda50
    resource: repo://internal/helper/doctor.go
  - id: openwiki-source-6e5fa642aecfca053d019c6c
    resource: repo://internal/helper/env.go
  - id: openwiki-source-bdaf5b5b6e5a91b55411444f
    resource: repo://internal/skills/skills.go
  - id: openwiki-source-639064c9e63b472d2a6286de
    resource: repo://internal/ui/ui.go
generated: { by: "antigravity", at: "2026-12-17T21:16:48.079Z" }
---

# CLI, Tool Helpers, Diagnostics, and Agent Skills

`gobag` exposes a Cobra CLI (`internal/cli`) backed by a shared visual output toolkit (`internal/ui`), developer tool wiring and diagnostics (`internal/helper`), and embedded AI agent skill management (`internal/skills`).

## CLI Surface (`internal/cli`)

`NewRootCmd(out, errOut)` wires injectable I/O streams and global persistent flags (`--bag`, defaulting to `$GOBAG_BAG` or `./gobag-data`; `--format table|json|yaml`; `--no-color`, honouring `NO_COLOR`):

- **CRUD & Storage (`bag_cmds.go`)**: `ls`, `inspect`/`get`, `size`/`stats`, `rm`, `gc`, `verify`, `diff`, `merge`, `misses`, `export`, `pack` (tarball or `--pack-format oci`), `unpack`, and `tui`. All read-only commands open bags via `App.openBag(true)`, writing archive extraction progress to `Err` (`stderr`) so `stdout` stays clean for `eval "$(gobag env)"`, `--format json`, and piped `gobag run -- <cmd>` commands.
- **Registry & Sync (`ops_cmds.go`)**: `serve` (strict `--offline` by default; `--no-offline`, `--offline=false`, or `--online` enables live pull-through caching with `HIT`/`CACHED`/`MISS` request logging; optional TLS), `sync -f gobag.yaml` (covering PyPI, npm, Terraform, Helm, OCI, Git, GitHub Releases, and direct URLs), `add release|url|pypi|npm`, `doctor`, and `skills`.
- **Offline Mode Resolution (`root.go`)**: `resolveOnlineMode` is shared by `gobag serve` and `gobag run`. Offline mode (`--offline=true`) is the default; `--no-offline`, `--offline=false`, or `--online` switches to live pull-through caching against a writable bag directory, while passing mutually exclusive `--offline` together with `--no-offline` or `--online` fails immediately with a validation error.
- **Tool Helpers (`helper_cmds.go`)**: `env`, `setup`, `run`/`shell`, and `hydrate`.

## Tool Wiring & Interactive Subshell (`internal/helper/env.go`)

- **`BuildToolEnv`**: Generates `terraform.tfrc` (preferring a local zero-TLS `filesystem_mirror`, or `network_mirror` when `--addr` uses `https://`), Helm `repositories.yaml` + cache directory, and environment variables (`UV_DEFAULT_INDEX`, `PIP_INDEX_URL`, `NPM_CONFIG_REGISTRY`, `NPM_CONFIG_REPLACE_REGISTRY_HOST=always`, `YARN_NPM_REGISTRY_SERVER`, `YARN_REGISTRY`, `TF_CLI_CONFIG_FILE`, `HELM_REPOSITORY_CONFIG`, `HELM_REPOSITORY_CACHE`, merged `NO_PROXY` including `127.0.0.1,localhost,::1`, and dynamic `GIT_CONFIG_*` `insteadOf` entries exclusively for Git hosts present in the bag).
- **`FormatExports`**: Emits ready-to-eval exports for `bash`/`zsh`, `fish`, and `powershell`.
- **`gobag run` (`RunCommandOrSubshell`)**: Defaults to strict `--offline` mode (opening either a bag directory or transparently extracted packed archive `.tar.zst`/`.tar.gz`/`.gobag`/`.oci.tar` read-only), or accepts `--no-offline` against a bag directory to capture packages live as regular tools (`uv`, `pip`, `npm`, etc.) download them. Starts an ephemeral in-process `server.Server` on `127.0.0.1:0`, exports local Terraform providers into a temporary `filesystem_mirror`, and runs either the requested command or an interactive subshell (`GOBAG_SUBSHELL=1`), cleaning up server, temporary configs, and extracted archive on exit.

## Rich Terminal UI Toolkit (`internal/ui`)

`ui.New` detects whether the output stream is a terminal (`isTerminal`) and disables ANSI styling automatically when piped or when `--no-color`/`NO_COLOR` is set. It provides Lip Gloss headers, detail cards (`PrintCard`), alternating-row rounded tables (`PrintTable`), visual storage bar charts (`PrintBarChart`), semantic badges (`PASS`/`WARN`/`FAIL`), and Bubbles gradient progress bars (`ProgressBar` + `ProgressReader`) with throughput calculation and non-TTY summary fallbacks.

## Environment Diagnostics (`internal/helper/doctor.go`)

`helper.RunDoctor` performs six diagnostic categories: installed developer CLIs (`uv`, `pip`, `npm`, `pnpm`, `terraform`, `helm`, `git`, `docker`), localhost proxy hijack detection (`HTTP_PROXY`/`HTTPS_PROXY` set without `NO_PROXY` excluding `127.0.0.1` and `localhost`), active tool env vars, conflicting local configs (`.npmrc`, `~/.terraformrc`), bag integrity (directory or archive), and optional server `/_gobag/health` probing.

## Embedded AI Agent Skills (`internal/skills`)

`internal/skills` embeds `assets/gobag/SKILL.md` via `//go:embed`, appending the binary's `version.Version` marker and computing its SHA-256 hash so `gobag skills list|install|update|remove` detects and refreshes stale installations across `agents`, `claude`, `opencode`, `codex`, or custom `--dir` targets in `user` or `project` scope.
