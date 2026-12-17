package oci

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestOCIPullAndServeV2(t *testing.T) {
	// Spin up an in-memory upstream OCI registry via go-containerregistry!
	upReg := httptest.NewServer(registry.New())
	defer upReg.Close()
	upHost := strings.TrimPrefix(upReg.URL, "http://")

	// Push a synthetic multi-arch image index (linux/amd64 + linux/arm64) to upReg.
	idx, err := random.Index(128, 1, 2)
	if err != nil {
		t.Fatalf("random.Index: %v", err)
	}
	idxRef, err := name.ParseReference(upHost+"/demo/app:v1", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(idxRef, idx, remote.WithTransport(upReg.Client().Transport)); err != nil {
		t.Fatalf("remote.WriteIndex: %v", err)
	}

	// Also push a single-arch image
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	imgRef, err := name.ParseReference(upHost+"/demo/single:latest", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(imgRef, img, remote.WithTransport(upReg.Client().Transport)); err != nil {
		t.Fatalf("remote.Write: %v", err)
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	// Pull both the multi-arch index and single image into gobag store
	artsIdx, err := PullImage(context.Background(), st, PullOptions{
		Ref:       upHost + "/demo/app:v1",
		Transport: upReg.Client().Transport,
	})
	if err != nil || len(artsIdx) == 0 {
		t.Fatalf("PullImage(index) failed: len=%d err=%v", len(artsIdx), err)
	}
	artsImg, err := PullImage(context.Background(), st, PullOptions{
		Ref:       "oci://" + upHost + "/demo/single:latest",
		Transport: upReg.Client().Transport,
	})
	if err != nil || len(artsImg) == 0 {
		t.Fatalf("PullImage(single) failed: len=%d err=%v", len(artsImg), err)
	}

	// Serve via gobag /v2/ OCI Distribution adapter and pull back using go-containerregistry client!
	srv := server.New(st, server.Options{}, NewAdapter())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	gobagHost := strings.TrimPrefix(ts.URL, "http://")

	for _, p := range []string{"/v2/", "/v2/_catalog"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", p, resp, err)
		}
		_ = resp.Body.Close()
	}

	// Pull single image from gobag's offline /v2/ registry!
	offlineRef, err := name.ParseReference(gobagHost+"/demo/single:latest", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	pulledImg, err := remote.Image(offlineRef, remote.WithTransport(ts.Client().Transport))
	if err != nil {
		t.Fatalf("offline remote.Image from gobag failed: %v", err)
	}
	layers, err := pulledImg.Layers()
	if err != nil || len(layers) != 1 {
		t.Fatalf("expected 1 layer from offline image, got %d err=%v", len(layers), err)
	}

	// Miss & 405
	missResp, _ := http.Get(ts.URL + "/v2/demo/missing/manifests/latest")
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", missResp.StatusCode)
	}
	_ = missResp.Body.Close()
	postResp, _ := http.Post(ts.URL+"/v2/", "text/plain", nil)
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", postResp.StatusCode)
	}
	_ = postResp.Body.Close()

	// platformAllowed & empty/invalid refs
	if !platformAllowed("linux/amd64", nil) || !platformAllowed("linux/amd64", []string{"linux/x86_64"}) || platformAllowed("darwin/arm64", []string{"linux/amd64"}) {
		t.Fatal("unexpected platformAllowed result")
	}
	if _, err := PullImage(context.Background(), st, PullOptions{}); err == nil {
		t.Fatal("expected error for empty ref")
	}
	if _, err := PullImage(context.Background(), st, PullOptions{Ref: ":::bad:::"}); err == nil {
		t.Fatal("expected error for invalid ref")
	}

	// Live pull-through caching (Online: true) then strictly offline replay (Online: false)
	stPT, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stPT.Close() }()

	ptAd := NewAdapter()
	ptAd.UpstreamRegistry = upHost
	ptAd.Transport = upReg.Client().Transport
	tsPT := httptest.NewServer(server.New(stPT, server.Options{Online: true}, ptAd).Handler())
	defer tsPT.Close()
	ptHost := strings.TrimPrefix(tsPT.URL, "http://")

	ptRef, err := name.ParseReference(ptHost+"/demo/single:latest", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Image(ptRef, remote.WithTransport(tsPT.Client().Transport)); err != nil {
		t.Fatalf("OCI live pull-through failed: %v", err)
	}

	// Close upstream and replay strictly offline!
	upReg.Close()
	tsOff := httptest.NewServer(server.New(stPT, server.Options{Online: false}, NewAdapter()).Handler())
	defer tsOff.Close()
	offHost := strings.TrimPrefix(tsOff.URL, "http://")
	offRef2, _ := name.ParseReference(offHost+"/demo/single:latest", name.Insecure)
	if _, err := remote.Image(offRef2, remote.WithTransport(tsOff.Client().Transport)); err != nil {
		t.Fatalf("OCI offline replay after pull-through failed: %v", err)
	}

	// Online pull-through failure (upstream closed) returns 502
	failResp, err := http.Get(tsPT.URL + "/v2/demo/nonexistent/manifests/latest")
	if err != nil || failResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for failed OCI pull-through, got %v %v", failResp, err)
	}
	_ = failResp.Body.Close()
}
