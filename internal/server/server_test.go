package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yasn77/gobag/internal/store"
)

type stubAdapter struct{}

func (stubAdapter) Ecosystem() string { return "stub" }
func (stubAdapter) Prefix() string    { return "/stub/" }
func (stubAdapter) Handler(st *store.Store, _ bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, err := st.FindByServePath(r.URL.Path)
		if err != nil {
			WriteMiss(w, "stub", r.URL.Path)
			return
		}
		ServeArtifactBlob(w, r, st, a)
	})
}

func TestServerEndpointsRangeAndMisses(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	payload := "0123456789abcdef"
	digest, sz, err := st.PutBlob(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if err := st.UpsertArtifact(&store.Artifact{
		Ecosystem:   "stub",
		Name:        "demo",
		Version:     "1.0",
		Filename:    "demo.bin",
		BlobSHA256:  digest,
		SizeBytes:   sz,
		ContentType: "text/plain",
		ServePath:   "/stub/demo.bin",
	}); err != nil {
		t.Fatalf("UpsertArtifact: %v", err)
	}

	var observed int
	srv := New(st, Options{
		ListenAddr: "127.0.0.1:0",
		OnRequest: func(status int, eco, method, reqPath string, dur time.Duration, hit, cached bool) {
			observed++
		},
	}, stubAdapter{})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Root & health & stats
	for _, p := range []string{"/", "/_gobag/health", "/_gobag/stats", "/_gobag/misses"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: resp=%v err=%v", p, resp, err)
		}
		_ = resp.Body.Close()
	}

	// Range request on cached blob
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/stub/demo.bin", nil)
	req.Header.Set("Range", "bytes=4-7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("range request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != "4567" {
		t.Fatalf("range got status=%d body=%q, want 206 '4567'", resp.StatusCode, string(body))
	}

	// Miss recording
	missResp, err := http.Get(ts.URL + "/stub/missing.bin")
	if err != nil || missResp.StatusCode != http.StatusNotFound || missResp.Header.Get("X-Gobag-Miss") != "true" {
		t.Fatalf("expected miss 404, got %+v err=%v", missResp, err)
	}
	_ = missResp.Body.Close()

	// Unknown top-level route also records miss
	unkResp, err := http.Get(ts.URL + "/nope")
	if err != nil || unkResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for /nope, got %v %v", unkResp, err)
	}
	_ = unkResp.Body.Close()

	// Verify /_gobag/misses returns recorded misses
	mResp, err := http.Get(ts.URL + "/_gobag/misses")
	if err != nil {
		t.Fatal(err)
	}
	var misses []store.Miss
	_ = json.NewDecoder(mResp.Body).Decode(&misses)
	_ = mResp.Body.Close()
	if len(misses) < 2 || observed < 2 {
		t.Fatalf("expected >=2 misses and callbacks, got misses=%d observed=%d", len(misses), observed)
	}

	// Start & Shutdown lifecycle
	addr, err := srv.Start()
	if err != nil || addr == "" {
		t.Fatalf("Start failed: %s %v", addr, err)
	}
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if CleanJoinPrefix("/stub/", "a/b") != "/stub/a/b" {
		t.Fatal("unexpected CleanJoinPrefix result")
	}
}
