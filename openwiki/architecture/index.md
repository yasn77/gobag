# Files

- [Ecosystem Registry Adapters and Hydration](ecosystem-adapters.md) - Details how gobag implements native offline mirroring, live pull-through caching under --no-offline, multi-architecture pulling, and zero-edit project hydration for PyPI/uv, npm, Terraform, Git, Helm, and OCI.
- [Registry Server, Manifest Sync, and Core Adapters](registry-and-sync.md) - Explains how gobag's HTTP registry server, HIT/CACHED/MISS telemetry, --offline default vs --no-offline pull-through mode, declarative gobag.yaml manifest loader, and GitHub Releases and direct URL adapters work together.
- [Storage Engine and Archive Layer](storage-and-archives.md) - Documents gobag's pure-Go SQLite metadata index, SHA-256 content-addressed blob store, garbage collection, verification, and transparent tarball and OCI archive opening.
