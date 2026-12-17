# AGENTS.md — Contributor & AI Agent Guide for `gobag`

`gobag` is a single-binary, zero-CGO Go tool and runnable OCI image providing a portable offline dependency registry, project hydrator, interactive TUI, and artefact bag packer for air-gapped environments.

---

## Non-Negotiable Engineering Rules

1. **Zero CGO (`CGO_ENABLED=0`)**:
   - All dependencies MUST be pure Go (`modernc.org/sqlite`, `github.com/klauspost/compress/zstd`, `github.com/google/go-containerregistry`, Charm Bubble Tea/Lip Gloss).
   - Never introduce C bindings or CGO-dependent drivers; cross-compilation across `linux`, `darwin`, and `windows` (`amd64` + `arm64`) must always succeed from any host.

2. **Toolchain & Task Parity via `mise`**:
   - Use `mise` (`mise.toml`) for all tools (`go`, `golangci-lint`, `goreleaser`, `hugo`), environment variables, and tasks.
   - CI runs the exact same `mise run ...` commands as local development:
     - `mise run fmt` / `mise run fmt-check`
     - `mise run lint`
     - `mise run test`
     - `mise run coverage`
     - `mise run build` / `mise run build-all`
     - `mise run docs:build` / `mise run docs:serve`
     - `mise run ci`

3. **Test Coverage Gate (`>= 85%`)**:
   - Total statement coverage across `./internal/...` MUST remain **over 85%**, enforced by `mise run coverage` and CI.
   - Prefer fast, deterministic unit and `httptest.Server` integration tests that require zero external internet access.

4. **Beautiful, Intentional CLI UX**:
   - Use the shared UI toolkit in `internal/ui` (Lip Gloss + Bubbles) for styled headers, progress bars, spinners, tables, summary panels, and semantic badges (`✓`, `!`, `✗`).
   - Always honour `--no-color`, `NO_COLOR`, non-TTY pipes, and machine-readable `--format json|yaml` output.

5. **Zero Client-Traffic Interception**:
   - `gobag` is a native multi-protocol registry—never introduce unscoped MITM interception that could capture or inspect client internal network traffic.
   - Never persist pull-time secrets (`GITHUB_TOKEN`, `Authorization`, `Cookie`) inside the bag database or blobs.

6. **Documentation Standards**:
   - **British English (Oxford spelling)** is required across all user documentation (`docs/`), skill files, and prose (e.g., *initialize*, *synchronize*, *customize*, *optimize*, *colour*, *behaviour*, *centre*, *catalogue*, *artefact*).
   - Keep **OpenWiki** up to date after every meaningful architectural or feature change using the `openwiki` MCP workflow. Never hand-edit OpenWiki metadata/control files.
   - Keep the embedded AI Agent Skill (`internal/skills/assets/gobag/SKILL.md`) synchronized with new CLI commands and flags.

7. **Conventional Commits (Automated SemVer)**:
   - Releases are automated via Release Please + GoReleaser. Use Conventional Commits:
     - `feat: ...` (minor bump)
     - `fix: ...` (patch bump)
     - `feat!: ...` or `BREAKING CHANGE:` footer (major bump)
     - `docs:`, `chore:`, `ci:`, `refactor:`, `test:`

---

## Architecture Overview

- `cmd/gobag/` — Minimal CLI entry point delegating to `internal/cli`.
- `internal/version/` — Build metadata (`Version`, `Commit`, `Date`) injected via `-ldflags`.
- `internal/ui/` — Lip Gloss palette, styled tables, panels, progress bars, and spinners.
- `internal/store/` — Pure-Go SQLite (`gobag.db`) + SHA-256 content-addressed blob store (`blobs/sha256/...`), CRUD, GC, verify, diff, merge, and miss tracking.
- `internal/archive/` — Tarball (`.tar.zst`, `.tar.gz`) & OCI tarball transparent extraction (`OpenBag`) with automatic temp-dir cleanup.
- `internal/manifest/` — `gobag.yaml` declarative schema, platform matching, env expansion, and project lockfile discovery.
- `internal/server/` — HTTP server router, adapter registration, miss logging, and `/_gobag/` health/status API.
- `internal/adapters/` — Ecosystem adapters: `releases`, `raw`, `pypi`, `npm`, `terraform`, `git`, `helm`, `oci`.
- `internal/helper/` — `setup`, `env`, `run` (command & interactive subshell), `hydrate`, and `doctor`.
- `internal/skills/` — Embedded Agent Skill (`//go:embed`) + `install`/`remove`/`list`/`update` manager.
- `internal/pack/` — Tarball (`.tar.zst`/`.tar.gz`) and pure-Go runnable OCI image builder (`go-containerregistry`).
- `internal/tui/` — Interactive Bubble Tea explorer and bag manager.
- `docs/` — Hugo (Extended) + Lotus Docs GitHub Pages documentation.

<!-- OPENWIKI:START -->

## OpenWiki

This repository has a generated `openwiki/` evidence index. It is optional just-in-time context, not required startup reading.

- Do not enumerate, preload, or search wikis at task start. Use retrieval when the user asks for it, when unfamiliar architecture or dependency behavior materially affects the task, or when source inspection leaves an important uncertainty. Stop once the question is grounded.
- When those conditions apply and OpenWiki retrieval tools are available, use `openwiki_search` for just-in-time context and `openwiki_read` for the relevant complete sections. If search returns `workspace_required`, ask which listed workspace to use and retry with its ID.
- Use `openwiki_list_workspaces` or `openwiki_list_wikis` when workspace membership itself needs to be discovered.
- If the retrieval tools are unavailable, read `openwiki/quickstart.md` and follow its links to the relevant pages.
- Treat source code and tests as authoritative. A brief's unknowns and review items are verification gaps, not automatic requirements.
- Prefer the narrowest quiet validation that proves the changed behavior. Preserve complete failure output.

Use the repository's documented maintenance process to refresh generated pages after source changes. Check its configuration and completed runs before relying on automatic updates. Do not hand-edit generated OpenWiki pages unless explicitly asked; prefer updating source code/docs and letting OpenWiki regenerate.

<!-- OPENWIKI:END -->
