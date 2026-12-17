package archive

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/yasn77/gobag/internal/store"
)

func seedBag(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	digest, sz, err := st.PutBlob(strings.NewReader("archive-test-payload"))
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if err := st.UpsertArtifact(&store.Artifact{
		Ecosystem:  "url",
		Name:       "sample",
		Version:    "1.0.0",
		Platform:   "any",
		Filename:   "sample.txt",
		BlobSHA256: digest,
		SizeBytes:  sz,
		ServePath:  "/files/sample.txt",
	}); err != nil {
		t.Fatalf("UpsertArtifact: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return dir
}

func TestPackUnpackAndOpenBagArchive(t *testing.T) {
	bagDir := seedBag(t)

	for _, ext := range []string{".gobag.tar.zst", ".tar.gz", ".tar"} {
		t.Run(ext, func(t *testing.T) {
			archPath := filepath.Join(t.TempDir(), "bundle"+ext)
			var packCallbacks int
			if err := PackTarball(bagDir, archPath, func(written, total int64) {
				packCallbacks++
			}); err != nil {
				t.Fatalf("PackTarball(%s) failed: %v", ext, err)
			}
			if packCallbacks == 0 {
				t.Fatal("expected progress callbacks during pack")
			}
			if !IsArchive(archPath) {
				t.Fatalf("expected IsArchive(%s) = true", archPath)
			}

			// Mutating open on archive must fail clearly
			if _, err := OpenBag(archPath, false, nil); err == nil {
				t.Fatal("expected error when opening archive read-write")
			}

			// Read-only OpenBag transparently extracts and cleans up temp dir
			var unpackCallbacks int
			opened, err := OpenBag(archPath, true, func(written, total int64) {
				unpackCallbacks++
			})
			if err != nil {
				t.Fatalf("OpenBag(%s) failed: %v", ext, err)
			}
			if !opened.FromArchive || opened.TempDir == "" || unpackCallbacks == 0 {
				t.Fatalf("unexpected OpenedBag state: %+v callbacks=%d", opened, unpackCallbacks)
			}
			a, err := opened.Store.FindByServePath("/files/sample.txt")
			if err != nil || a.Name != "sample" {
				t.Fatalf("artifact lookup in extracted archive failed: %+v err=%v", a, err)
			}
			tmpDir := opened.TempDir
			if err := opened.Close(); err != nil {
				t.Fatalf("OpenedBag.Close failed: %v", err)
			}
			if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
				t.Fatalf("expected temp dir %s to be cleaned up on close", tmpDir)
			}
		})
	}
}

func TestOpenBagDirectoryAndDetectFormat(t *testing.T) {
	bagDir := seedBag(t)
	if IsArchive(bagDir) {
		t.Fatal("directory should not be detected as archive")
	}
	f, err := DetectFormat(bagDir)
	if err != nil || f != FormatDir {
		t.Fatalf("DetectFormat(dir) = (%q, %v)", f, err)
	}
	opened, err := OpenBag(bagDir, false, nil)
	if err != nil {
		t.Fatalf("OpenBag(dir) failed: %v", err)
	}
	if opened.FromArchive {
		t.Fatal("expected FromArchive=false for directory")
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Non-existent archive path detection & nested root resolution
	f2, err := DetectFormat("/tmp/nonexistent-bundle.gobag")
	if err != nil || f2 != FormatTarZst {
		t.Fatalf("DetectFormat(nonexistent.gobag) = (%q, %v)", f2, err)
	}
	nested := t.TempDir()
	_ = os.MkdirAll(filepath.Join(nested, "bag"), 0o755)
	_ = os.WriteFile(filepath.Join(nested, "bag", "gobag.db"), []byte("x"), 0o644)
	if got := resolveExtractedRoot(nested); got != filepath.Join(nested, "bag") {
		t.Fatalf("resolveExtractedRoot = %q", got)
	}
	singleDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(singleDir, "custom"), 0o755)
	_ = os.WriteFile(filepath.Join(singleDir, "custom", "gobag.db"), []byte("x"), 0o644)
	if got := resolveExtractedRoot(singleDir); got != filepath.Join(singleDir, "custom") {
		t.Fatalf("resolveExtractedRoot(single) = %q", got)
	}

	// Zip-slip guard in UnpackTarball
	evilTar := filepath.Join(t.TempDir(), "evil.tar")
	ef, err := os.Create(evilTar)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(ef)
	_ = tw.WriteHeader(&tar.Header{Name: "../../etc/evil", Mode: 0o644, Size: 4})
	_, _ = tw.Write([]byte("evil"))
	_ = tw.Close()
	_ = ef.Close()
	if err := UnpackTarball(evilTar, t.TempDir(), nil); err == nil {
		t.Fatal("expected zip-slip protection error")
	}
	var nilBag *OpenedBag
	if err := nilBag.Close(); err != nil {
		t.Fatalf("nil OpenedBag.Close failed: %v", err)
	}
	if _, err := OpenBag(evilTar, true, nil); err == nil {
		t.Fatal("expected OpenBag error on evil tar")
	}
	if err := UnpackTarball("/nonexistent/file.tar.zst", t.TempDir(), nil); err == nil {
		t.Fatal("expected error unpacking missing file")
	}

	// Build a minimal OCI tarball with /bag/ layer and open it transparently via OpenBag!
	var layerBuf bytes.Buffer
	ltw := tar.NewWriter(&layerBuf)
	_ = filepath.WalkDir(bagDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == bagDir {
			return err
		}
		rel, _ := filepath.Rel(bagDir, p)
		info, _ := d.Info()
		hdr, _ := tar.FileInfoHeader(info, "")
		hdr.Name = "bag/" + filepath.ToSlash(rel)
		_ = ltw.WriteHeader(hdr)
		if !d.IsDir() {
			data, _ := os.ReadFile(p)
			_, _ = ltw.Write(data)
		}
		return nil
	})
	_ = ltw.Close()
	layerBytes := layerBuf.Bytes()
	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(layerBytes)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	img, err := mutate.AppendLayers(empty.Image, layer)
	if err != nil {
		t.Fatal(err)
	}
	ociTar := filepath.Join(t.TempDir(), "test.oci.tar")
	tagRef, _ := name.NewTag("test:v1", name.Insecure)
	if err := tarball.WriteToFile(ociTar, tagRef, img); err != nil {
		t.Fatal(err)
	}
	ociOpened, err := OpenBag(ociTar, true, nil)
	if err != nil {
		t.Fatalf("OpenBag(.oci.tar) failed: %v", err)
	}
	if _, err := ociOpened.Store.FindByServePath("/files/sample.txt"); err != nil {
		t.Fatalf("artifact lookup in .oci.tar failed: %v", err)
	}
	_ = ociOpened.Close()
}
