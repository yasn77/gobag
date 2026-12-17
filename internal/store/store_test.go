package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreCRUDStatsVerifyDiffMergeMisses(t *testing.T) {
	dirA := t.TempDir()
	stA, err := Open(dirA)
	if err != nil {
		t.Fatalf("Open(A) failed: %v", err)
	}
	defer func() { _ = stA.Close() }()

	if stA.Root() == "" {
		t.Fatal("expected non-empty root")
	}
	man, err := stA.Manifest()
	if err != nil {
		t.Fatalf("Manifest failed: %v", err)
	}
	if man.SchemaVersion != SchemaVersion {
		t.Fatalf("schema version = %d, want %d", man.SchemaVersion, SchemaVersion)
	}

	// PutBlob with deduplication
	digest1, sz1, err := stA.PutBlob(strings.NewReader("hello-binary-payload"))
	if err != nil {
		t.Fatalf("PutBlob failed: %v", err)
	}
	digest1Dup, sz1Dup, err := stA.PutBlob(strings.NewReader("hello-binary-payload"))
	if err != nil {
		t.Fatalf("PutBlob dup failed: %v", err)
	}
	if digest1 != digest1Dup || sz1 != sz1Dup {
		t.Fatalf("expected deduplicated digest/size, got %s/%d vs %s/%d", digest1, sz1, digest1Dup, sz1Dup)
	}

	digest2, sz2, err := stA.PutBlob(strings.NewReader("second-payload-data-larger"))
	if err != nil {
		t.Fatalf("PutBlob 2 failed: %v", err)
	}

	a1 := &Artifact{
		Ecosystem:  "github_release",
		Name:       "derailed/k9s",
		Version:    "v0.32.5",
		Platform:   "linux/amd64",
		Filename:   "k9s_Linux_amd64.tar.gz",
		BlobSHA256: digest1,
		SizeBytes:  sz1,
		SourceURL:  "https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz",
		ServePath:  "/releases/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz",
	}
	a2 := &Artifact{
		Ecosystem:  "url",
		Name:       "kubectl",
		Version:    "v1.31.2",
		Platform:   "linux/amd64",
		Filename:   "kubectl",
		BlobSHA256: digest1, // intentionally shares blob with a1 to test dedup
		SizeBytes:  sz1,
		SourceURL:  "https://dl.k8s.io/release/v1.31.2/bin/linux/amd64/kubectl",
		ServePath:  "/files/tools/kubectl",
	}
	a3 := &Artifact{
		Ecosystem:  "pypi",
		Name:       "requests",
		Version:    "2.32.3",
		Platform:   "any",
		Filename:   "requests-2.32.3-py3-none-any.whl",
		BlobSHA256: digest2,
		SizeBytes:  sz2,
		ServePath:  "/pypi/files/requests-2.32.3-py3-none-any.whl",
	}

	for _, a := range []*Artifact{a1, a2, a3} {
		if err := stA.UpsertArtifact(a); err != nil {
			t.Fatalf("UpsertArtifact(%s) failed: %v", a.Name, err)
		}
	}

	// Validation error on empty fields
	if err := stA.UpsertArtifact(&Artifact{}); err == nil {
		t.Fatal("expected error for invalid artifact")
	}

	// List filters
	all, err := stA.List(ListFilter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("List all = %d, err=%v", len(all), err)
	}
	onlyPyPI, err := stA.List(ListFilter{Ecosystem: "pypi", Platform: "any", Name: "requests", Search: "req"})
	if err != nil || len(onlyPyPI) != 1 {
		t.Fatalf("filtered list = %d, err=%v", len(onlyPyPI), err)
	}

	// Get & FindByServePath
	got, err := stA.Get(a1.ID[:6])
	if err != nil || got.ID != a1.ID {
		t.Fatalf("Get by prefix failed: got=%+v err=%v", got, err)
	}
	byPath, err := stA.FindByServePath("/files/tools/kubectl")
	if err != nil || byPath.Name != "kubectl" {
		t.Fatalf("FindByServePath failed: %+v %v", byPath, err)
	}
	if _, err := stA.Get("does-not-exist"); !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
	if _, err := stA.FindByServePath("/missing"); !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}

	// Stats & deduplication
	st, err := stA.Stats(5)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if st.ArtifactCount != 3 || st.UniqueBlobs != 2 || st.DedupSavedBytes != sz1 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// Verify OK
	progressCalls := 0
	vres, err := stA.Verify(func(checked, total int, digest string) {
		progressCalls++
	})
	if err != nil || !vres.OK() || progressCalls != 2 {
		t.Fatalf("Verify failed: res=%+v err=%v calls=%d", vres, err, progressCalls)
	}

	// Misses
	if err := stA.RecordMiss("pypi", "GET", "/pypi/simple/foo/", ""); err != nil {
		t.Fatalf("RecordMiss failed: %v", err)
	}
	if err := stA.RecordMiss("pypi", "GET", "/pypi/simple/foo/", ""); err != nil {
		t.Fatalf("RecordMiss repeat failed: %v", err)
	}
	misses, err := stA.ListMisses()
	if err != nil || len(misses) != 1 || misses[0].Count != 2 {
		t.Fatalf("unexpected misses: %+v err=%v", misses, err)
	}
	if err := stA.ClearMisses(); err != nil {
		t.Fatalf("ClearMisses failed: %v", err)
	}

	// Diff & Merge with bag B
	dirB := t.TempDir()
	stB, err := Open(dirB)
	if err != nil {
		t.Fatalf("Open(B) failed: %v", err)
	}
	defer func() { _ = stB.Close() }()

	merged, err := stB.MergeFrom(stA)
	if err != nil || merged != 3 {
		t.Fatalf("MergeFrom = %d, err=%v", merged, err)
	}
	diff, err := stA.Diff(stB)
	if err != nil || len(diff.OnlyInA) != 0 || len(diff.OnlyInB) != 0 || len(diff.Changed) != 0 {
		t.Fatalf("expected empty diff after merge, got %+v", diff)
	}

	// Delete one artifact in B & check diff + GC
	deleted, reclaimed, err := stB.Delete(DeleteFilter{IDOrPattern: "requests*"})
	if err != nil || deleted != 1 || reclaimed != sz2 {
		t.Fatalf("Delete = (%d, %d, %v), want (1, %d, nil)", deleted, reclaimed, err, sz2)
	}
	diff2, err := stA.Diff(stB)
	if err != nil || len(diff2.OnlyInA) != 1 {
		t.Fatalf("expected 1 only-in-A after delete, got %+v", diff2)
	}

	// Corrupt a blob and detect via Verify
	if err := os.WriteFile(stA.BlobPath(digest2), []byte("corrupted"), 0o644); err != nil {
		t.Fatalf("corrupt blob write failed: %v", err)
	}
	// Add orphan blob
	orphanPath := filepath.Join(dirA, "blobs", "sha256", "ff", strings.Repeat("f", 64))
	_ = os.MkdirAll(filepath.Dir(orphanPath), 0o755)
	_ = os.WriteFile(orphanPath, []byte("orphan"), 0o644)

	vres2, err := stA.Verify(nil)
	if err != nil || vres2.OK() || len(vres2.CorruptBlobs) != 1 || len(vres2.OrphanedBlobs) != 1 {
		t.Fatalf("expected 1 corrupt & 1 orphan blob, got %+v err=%v", vres2, err)
	}

	// Remove missing blob detection
	_ = os.Remove(stA.BlobPath(digest1))
	vres3, err := stA.Verify(nil)
	if err != nil || len(vres3.MissingBlobs) != 1 {
		t.Fatalf("expected 1 missing blob, got %+v err=%v", vres3, err)
	}
}

func TestOpenEmptyPathAndDeleteValidation(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("expected error for empty bag path")
	}
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = st.Close() }()
	if _, _, err := st.Delete(DeleteFilter{}); err == nil {
		t.Fatal("expected error for empty DeleteFilter")
	}
	// Delete by ecosystem and --all
	d, sz, _ := st.PutBlob(strings.NewReader("abc"))
	_ = st.UpsertArtifact(&Artifact{Ecosystem: "url", Name: "u1", Filename: "u1", BlobSHA256: d, SizeBytes: sz, ServePath: "/files/u1"})
	_ = st.UpsertArtifact(&Artifact{Ecosystem: "pypi", Name: "p1", Filename: "p1", BlobSHA256: d, SizeBytes: sz, ServePath: "/pypi/p1"})
	if n, _, err := st.Delete(DeleteFilter{Ecosystem: "url", IDOrPattern: "u*"}); err != nil || n != 1 {
		t.Fatalf("delete eco+pattern = %d %v", n, err)
	}
	if n, _, err := st.Delete(DeleteFilter{Ecosystem: "pypi", All: true}); err != nil || n != 1 {
		t.Fatalf("delete eco+all = %d %v", n, err)
	}
	if _, err := st.Stats(0); err != nil {
		t.Fatalf("Stats(0) failed: %v", err)
	}
}
