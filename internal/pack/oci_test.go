package pack

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/yasn77/gobag/internal/store"
)

func TestBuildOCIRunnableImageAndPush(t *testing.T) {
	bagDir := t.TempDir()
	st, err := store.Open(bagDir)
	if err != nil {
		t.Fatal(err)
	}
	d, sz, err := st.PutBlob(strings.NewReader("sample-payload"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertArtifact(&store.Artifact{
		Ecosystem:  "url",
		Name:       "hello",
		Filename:   "hello.txt",
		BlobSHA256: d,
		SizeBytes:  sz,
		ServePath:  "/files/hello.txt",
	})
	_ = st.Close()

	// Create a dummy static binary file to embed as /gobag
	fakeBin := filepath.Join(t.TempDir(), "gobag")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho gobag\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Spin up an in-memory OCI registry to test --push AND --base!
	regSrv := httptest.NewServer(registry.New())
	defer regSrv.Close()
	regHost := strings.TrimPrefix(regSrv.URL, "http://")

	outTar := filepath.Join(t.TempDir(), "client.oci.tar")
	img, err := BuildOCI(context.Background(), OCIOptions{
		BagDir:     bagDir,
		Tag:        "client-bag:v1",
		OutputPath: outTar,
		PushRef:    regHost + "/team/client-bag:v1",
		BinaryPath: fakeBin,
		Arch:       "amd64",
		Transport:  regSrv.Client().Transport,
	})
	if err != nil {
		t.Fatalf("BuildOCI failed: %v", err)
	}

	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(cf.Config.Entrypoint) != 1 || cf.Config.Entrypoint[0] != "/gobag" {
		t.Fatalf("unexpected entrypoint: %v", cf.Config.Entrypoint)
	}
	if len(cf.Config.Cmd) < 3 || cf.Config.Cmd[0] != "serve" {
		t.Fatalf("unexpected cmd: %v", cf.Config.Cmd)
	}
	layers, err := img.Layers()
	if err != nil || len(layers) != 2 {
		t.Fatalf("expected 2 layers (binary + bag), got %d err=%v", len(layers), err)
	}

	// Reload tarball to verify valid Docker/OCI tar output
	loaded, err := tarball.ImageFromPath(outTar, nil)
	if err != nil {
		t.Fatalf("reload OCI tarball failed: %v", err)
	}
	if _, err := loaded.Digest(); err != nil {
		t.Fatal(err)
	}

	// Layer onto BaseTar & BaseImage
	if _, err := BuildOCI(context.Background(), OCIOptions{
		BagDir:  bagDir,
		BaseTar: outTar,
	}); err != nil {
		t.Fatalf("BuildOCI(BaseTar) failed: %v", err)
	}
	if _, err := BuildOCI(context.Background(), OCIOptions{
		BagDir:    bagDir,
		BaseImage: regHost + "/team/client-bag:v1",
		Transport: regSrv.Client().Transport,
	}); err != nil {
		t.Fatalf("BuildOCI(BaseImage) failed: %v", err)
	}

	if _, err := BuildOCI(context.Background(), OCIOptions{}); err == nil {
		t.Fatal("expected error for empty BagDir")
	}
	if _, err := BuildOCI(context.Background(), OCIOptions{BagDir: bagDir, BinaryPath: "/no/such/binary"}); err == nil {
		t.Fatal("expected error for missing binary")
	}
	if _, err := BuildOCI(context.Background(), OCIOptions{BagDir: bagDir, BaseTar: "/no/such/base.tar"}); err == nil {
		t.Fatal("expected error for missing base tar")
	}
	if _, err := BuildOCI(context.Background(), OCIOptions{BagDir: bagDir, OutputPath: filepath.Join(t.TempDir(), "bad.tar"), Tag: "INVALID:::TAG"}); err == nil {
		t.Fatal("expected error for invalid tag")
	}
}
