---
title: "Packing & Runnable OCI Images"
description: "Package bags into compressed tarballs or self-contained runnable OCI container images without a Docker daemon."
weight: 40
icon: "inventory_2"
---

## Compressed Portable Tarballs

Pack a bag directory into a single Zstandard (`.tar.zst` / `.gobag`) or Gzip (`.tar.gz`) archive:

```bash
gobag pack --bag ./client-a -o client-a.gobag.tar.zst
```

### Transparent Archive Execution (No Manual Unpack)
Every read-only and onsite command—`run`, `serve`, `tui`, `ls`, `inspect`, `size`, `verify`, `hydrate`, and `export`—accepts a packed `.tar.zst`, `.tar.gz`, `.gobag`, or `.oci.tar` archive directly via `--bag`:

```bash
gobag run --bag ./client-a.gobag.tar.zst -- uv sync
gobag tui --bag ./client-a.gobag.tar.zst
```

Behind the scenes, `gobag` extracts the archive into a temporary directory (displaying a progress bar on `stderr` so `stdout` pipelines stay clean) and deletes the temporary directory automatically on exit.

To modify a packed archive, unpack it first:
```bash
gobag unpack client-a.gobag.tar.zst -o ./client-a
```

## Self-Contained Runnable OCI Images

`gobag pack --pack-format oci` uses pure-Go `go-containerregistry` to construct a **runnable OCI container image** containing both the `gobag` binary and your baked `/bag` data layer—requiring **no local Docker daemon**:

```bash
# Build a runnable OCI tarball from a base gobag image
gobag pack --bag ./client-a \
  --pack-format oci \
  --base ghcr.io/yasn77/gobag:latest \
  --tag client-a-bag:v1 \
  -o client-a-bag.oci.tar

# Or embed a local static Linux gobag binary directly (fully offline build)
gobag pack --bag ./client-a \
  --pack-format oci \
  --binary ./bin/gobag-linux-amd64 \
  --arch amd64 \
  --tag client-a-bag:v1 \
  -o client-a-bag.oci.tar

# Or push straight to a container registry
gobag pack --bag ./client-a \
  --pack-format oci \
  --base ghcr.io/yasn77/gobag:latest \
  --push ghcr.io/my-org/client-a-bag:v1
```

### Running the Baked Image Onsite
```bash
docker load -i client-a-bag.oci.tar
docker run --rm -p 8080:8080 client-a-bag:v1
```

The container starts immediately with `ENTRYPOINT ["/gobag"]` and `CMD ["serve", "--bag", "/bag", "--listen", ":8080"]`, serving the entire offline team or CI cluster with zero volume mounts.
