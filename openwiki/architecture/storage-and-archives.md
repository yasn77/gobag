---
type: architecture
title: Storage Engine and Archive Layer
description: Documents gobag's pure-Go SQLite metadata index, SHA-256 content-addressed blob store, garbage collection, verification, and transparent tarball and OCI archive opening.
tags: [architecture, storage, sqlite, cas, archive, zstd, oci]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-17T20:24:27.007Z
sources:
  - id: openwiki-source-17506c01deef3bc65f2fb2fc
    resource: repo://internal/archive/archive.go
  - id: openwiki-source-4a81fcd95533ed8ba5a77739
    resource: repo://internal/store/store.go
generated: { by: "antigravity", at: "2026-12-17T20:24:27.007Z" }
---

# Storage Engine and Archive Layer

`gobag` stores all dependencies in a self-contained directory ("the bag") combining a pure-Go SQLite index with an immutable SHA-256 content-addressed store (CAS). Packed archives (`.tar.zst`, `.tar.gz`, `.gobag`, `.tar`, and runnable `.oci.tar` bundles) are transparently extracted behind the scenes for read-only and offline operations.

## Bag Layout and SQLite Store (`internal/store`)

Opening a bag via `store.Open` initializes `manifest.json`, `gobag.db` (using `modernc.org/sqlite` with `CGO_ENABLED=0`, WAL journal mode, `busy_timeout(5000)`, and `MaxOpenConns(1)`), and `blobs/sha256/` + `blobs/tmp/`. On `Close`, `PRAGMA wal_checkpoint(TRUNCATE)` flushes WAL pages into `gobag.db` so the directory is safe to copy or archive.

- **Atomic Deduplicated Blobs**: `PutBlob` streams input to a temporary file under `blobs/tmp/`, hashes SHA-256 concurrently, and atomically renames the file into `blobs/sha256/<first2>/<digest>` unless that digest already exists—preventing partial writes on crash and deduplicating identical payloads across ecosystems.
- **Deterministic Artefact Identity**: `ComputeID` hashes `(ecosystem, name, version, platform, filename, servePath)` into a 12-character hex ID so `UpsertArtifact` is idempotent on repeated syncs.
- **CRUD, GC, Verification, Diff, and Merge**:
  - `Delete` removes matching rows and automatically invokes `GC` to delete unreferenced CAS blobs and `VACUUM` SQLite.
  - `Verify` recomputes SHA-256 over every referenced blob and reports missing, corrupt, and orphaned blobs.
  - `Stats` calculates logical vs. deduplicated on-disk bytes, per-ecosystem totals, and largest artefacts.
  - `Diff` compares two bags by ID and blob digest; `MergeFrom` copies missing blobs and upserts all artefact records from a source bag.

## Transparent Archive Layer (`internal/archive`)

- **Auto-Extraction (`OpenBag`)**: When `--bag` points to a packed archive rather than a directory, `OpenBag(path, true, onBytes)` extracts it into a temporary directory (`gobag-bag-*`), resolves the bag root (supporting flat roots or nested `bag/gobag.db`), opens the SQLite store, and guarantees cleanup of the temporary directory when `OpenedBag.Close()` is called. Mutating opens (`readOnly=false`) against packed archives fail fast with a clear instruction to unpack first.
- **OCI Tarball Support**: When `DetectFormat` identifies `FormatOCITar` (`.oci.tar`), `extractOCITarBag` iterates uncompressed OCI layers via `go-containerregistry` and extracts all `bag/` entries (with zip-slip path validation) so commands like `gobag run --bag client.oci.tar` work directly against runnable OCI image archives.
- **Tarball Packing & Safety**: `PackTarball` supports `.tar.zst`/`.gobag` (default), `.tar.gz`/`.tgz`, and `.tar`, excluding transient `blobs/tmp` and SQLite `-wal`/`-shm` sidecars. `UnpackTarball` validates every extracted path against the destination prefix to block zip-slip traversal attacks.
