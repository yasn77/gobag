---
title: "CLI, TUI & Diagnostics"
description: "Explore CRUD commands, size analysis, interactive Bubble Tea TUI, tool setup helpers, and gobag doctor."
weight: 50
icon: "terminal"
---

Every `gobag` command provides rich visual feedback (styled panels, rounded tables, storage bar charts, and gradient progress bars) whilst degrading cleanly when piped or when `--no-color`, `NO_COLOR`, or `--format json|yaml` is used.

## CRUD & Storage Commands

| Command | Purpose |
| :--- | :--- |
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
