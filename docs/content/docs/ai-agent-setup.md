---
title: "AI Agent Setup & Skills"
description: "Install the embedded gobag skill for AI coding agents or paste the ready-made setup prompt to configure an engagement automatically."
weight: 60
icon: "smart_toy"
---

`gobag` ships with first-class support for AI coding agents (Claude Code, Antigravity/Gemini, OpenCode, Codex, and any Agent Skills-compatible assistant).

## 1. Install the Embedded Agent Skill

Install `gobag`'s built-in `SKILL.md` directly from the binary so your AI agent automatically understands `gobag.yaml`, `gobag sync`, `gobag run`, `gobag hydrate`, and `gobag doctor`:

```bash
# Inspect detected agent skill locations
gobag skills list

# Install for all detected user-level agents (.agents, .claude, opencode, codex)
gobag skills install

# Or install scoped to the current project repository
gobag skills install --scope project --agent agents

# Keep installed skills synchronized after upgrading gobag
gobag skills update

# Remove installed gobag skills
gobag skills remove
```

## 2. Copy-Pasteable AI Agent Setup Prompt

Paste the prompt below into your AI coding agent when starting a new client engagement to have it inspect your repository, author `gobag.yaml`, verify your bag, and prepare your air-gapped bundle:

```text
You are helping me prepare this repository for onsite delivery in an air-gapped client network using `gobag` (a portable offline dependency registry and artefact bag).

Please complete the following steps:

1. Check whether `gobag` is installed (`gobag version`) and install its agent skill (`gobag skills install --scope project --agent agents`) if not already present.
2. Scan this repository for dependency manifests and lockfiles (`uv.lock`, `pyproject.toml`, `package-lock.json`, `.terraform.lock.hcl`, `*.tf`, `Chart.lock`, `Chart.yaml`, and container image references).
3. Create or update a declarative `gobag.yaml` at the repository root covering:
   - Target platforms: `linux/amd64`, `darwin/arm64`, and `windows/amd64` (adjust if this project targets additional architectures).
   - `projects:` pointing to each discovered project directory.
   - Any extra CLI binaries we need onsite under `github_releases:` (e.g. `k9s`, `yq`, `helm`) or `urls:`.
   - Never hardcode secrets or tokens—use `${ENV_VAR}` placeholders only.
4. Populate and verify the bag whilst online (declaratively via `gobag sync`, or live via `gobag run --no-offline -- uv sync --no-cache` / `npm ci --cache "$(mktemp -d)"` when capturing directly from tool execution):
   - `gobag sync -f gobag.yaml --bag ./gobag-bundle`
   - `gobag verify --bag ./gobag-bundle`
   - `gobag size --bag ./gobag-bundle`
5. Pack the bag for transport:
   - `gobag pack --bag ./gobag-bundle -o gobag-bundle.gobag.tar.zst`
   - (If a shared onsite container is needed, also explain or run `gobag pack --bag ./gobag-bundle --pack-format oci -o gobag-bundle.oci.tar`.)
6. Run `gobag doctor --bag ./gobag-bundle.gobag.tar.zst` and report any environment issues (such as conflicting `.npmrc`, `~/.terraformrc`, or `HTTP_PROXY` missing `NO_PROXY=127.0.0.1,localhost`).
7. Summarize the exact onsite commands I will run offline (`gobag run --bag ./gobag-bundle.gobag.tar.zst` and `gobag hydrate <dir>`).
```
