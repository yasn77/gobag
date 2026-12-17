---
title: "CLI, TUI & Diagnostics"
description: "Explore CRUD commands, size analysis, interactive Bubble Tea TUI, tool setup helpers, and gobag doctor."
weight: 50
icon: "terminal"
---

Every `gobag` command provides rich visual feedback (styled panels, rounded tables, storage bar charts, and gradient progress bars) whilst degrading cleanly when piped or when `--no-color`, `NO_COLOR`, or `--format json|yaml` is used.

## Serving & Live Pull-Through Caching (`--offline` vs `--no-offline`)

Both `gobag serve` and `gobag run` default to **`--offline`** (strict air-gap mode): every request is answered exclusively from the local bag, no upstream network calls are ever made, and any missing artefact is logged to `gobag misses`.

Pass **`--no-offline`** whilst online to enable **live pull-through caching**. On each request, `gobag` checks the local bag first—serving cached artefacts immediately (`HIT`)—and on a cache miss fetches the requested package from its upstream registry, verifies integrity, stores it in the bag (`CACHED`), and streams it back to your tool:

```bash
# Persistent pull-through server (populates ./client-a as tools run)
gobag serve --no-offline --bag ./client-a --listen 127.0.0.1:8080

# Wire your current shell to the running server and run regular tools
eval "$(gobag env --bag ./client-a --addr http://127.0.0.1:8080)"
uv sync --no-cache
npm ci --cache "$(mktemp -d)"

# Or capture in a single self-contained command or interactive subshell
gobag run --no-offline --bag ./client-a -- uv sync --no-cache
gobag run --no-offline --bag ./client-a

# Onsite: strictly offline (--offline is the default)
gobag serve --bag ./client-a.gobag.tar.zst
gobag serve --offline --bag ./client-a.gobag.tar.zst
```

You can also customize upstream registries during `--no-offline` pull-through with environment variables: `GOBAG_PYPI_UPSTREAM`, `GOBAG_NPM_UPSTREAM`, `GOBAG_TERRAFORM_REGISTRY`, and `GOBAG_OCI_UPSTREAM`.

## CRUD & Storage Commands

| Command | Purpose |
| :--- | :--- |
| `gobag serve [--offline\|--no-offline]` | Run the portable registry HTTP server (`--offline` by default; `--no-offline` enables live pull-through caching) |
| `gobag run [--offline\|--no-offline] [-- <cmd>]` | Run a command or interactive subshell against a directory or packed archive (`--offline` by default) |
| `gobag sync -f gobag.yaml` | Declaratively synchronize a manifest into `--bag` |
| `gobag add <pypi\|npm\|release\|url> <spec>` | Add a single package, release, or file |
| `gobag ls [--type ...] [--search ...] [--platform ...]` | List stored artefacts |
| `gobag inspect <id-or-name>` | Inspect SHA-256, serve path, source URL, and metadata |
| `gobag size` / `gobag stats` | View logical vs. deduplicated size, ecosystem bar chart, and largest items |
| `gobag rm <id-or-pattern> [--type ...] [--all]` | Delete artefacts and reclaim unreferenced CAS blobs |
| `gobag gc` | Garbage-collect orphaned blobs and compact SQLite |
| `gobag verify` | Recompute and verify SHA-256 integrity across every blob |
| `gobag diff <bag-a> <bag-b>` | Compare two bags (directories or packed archives) |
| `gobag merge <src>... -o <dest>` | Combine multiple bags with automatic deduplication |
| `gobag export -o <dir>` | Export stored binaries/files onto disk |
| `gobag misses [--clear]` | Inspect or clear recorded offline cache misses |

## Tool Helpers & Interactive Subshell

```bash
# Generate config files (terraform.tfrc, Helm repositories.yaml) and view setup snippets
gobag setup all --bag ./client-a

# Print ready-to-eval exports (bash, zsh, fish, powershell)
eval "$(gobag env --bag ./client-a)"

# Run a single command against a directory or packed archive
gobag run --bag ./client-a.gobag.tar.zst -- npm ci

# Open an interactive [gobag] subshell with every tool pre-configured
gobag run --bag ./client-a.gobag.tar.zst

# Hydrate Helm charts/ and Terraform .terraform/modules/ in place
gobag hydrate ./my-project --bag ./client-a.gobag.tar.zst
```

## Interactive TUI (`gobag tui`)

Launch the full-screen terminal explorer on any bag directory or packed archive (displays an animated fade-in/fade-out Go Gopher splash screen at launch; pass `--no-splash` or press any key to skip straight to the explorer):

```bash
gobag tui --bag ./client-a
gobag tui --bag ./client-a --no-splash
```

- **Tabs (`Tab` / `1`–`3`)**: Switch between **Packages**, **Storage**, and **Misses**.
- **Explore**: Move with `j`/`k`, open full metadata with `Enter`, live-search with `/`, and cycle ecosystem filters with `f`.
- **Manage**: Delete selected artefacts (`d` + `y` confirmation), verify integrity (`v`), run garbage collection (`g`), or clear misses (`c`).

## Environment Diagnostics (`gobag doctor`)

Before travelling onsite—or whenever a tool behaves unexpectedly—run:

```bash
gobag doctor --bag ./client-a --addr http://127.0.0.1:8080
```

`gobag doctor` checks installed CLIs (`uv`, `pip`, `npm`, `pnpm`, `terraform`, `helm`, `git`, `docker`), flags corporate `HTTP_PROXY` settings missing `NO_PROXY=127.0.0.1,localhost`, warns on conflicting `.npmrc` or `~/.terraformrc` files, verifies bag integrity, and probes a running server's `/_gobag/health` endpoint.
