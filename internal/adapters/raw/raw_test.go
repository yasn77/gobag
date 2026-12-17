package raw

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestRawPullAndServe(t *testing.T) {
	payload := "kubectl-binary-bytes"
	sum := sha256.Sum256([]byte(payload))
	wantSHA := hex.EncodeToString(sum[:])

	var seenAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, payload)
	}))
	defer upstream.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	t.Setenv("TEST_DL_TOK", "tok-abc")
	art, downloaded, err := Pull(context.Background(), st, PullOptions{
		Client: upstream.Client(),
		Entry: manifest.URLEntry{
			URL:     upstream.URL + "/release/v1.31.2/kubectl",
			As:      "tools/kubectl",
			SHA256:  wantSHA,
			Headers: map[string]string{"Authorization": "Bearer ${TEST_DL_TOK}"},
		},
	})
	if err != nil || !downloaded || art.ServePath != "/files/tools/kubectl" {
		t.Fatalf("Pull failed: art=%+v downloaded=%v err=%v", art, downloaded, err)
	}
	if seenAuth != "Bearer tok-abc" {
		t.Fatalf("expected expanded auth header, got %q", seenAuth)
	}
	// Ensure token is NOT persisted in metadata.
	if strings.Contains(art.MetadataJSON, "tok-abc") {
		t.Fatal("secret leaked into artifact metadata")
	}

	// Second pull without Refresh is idempotent cache hit.
	_, downloaded2, err := Pull(context.Background(), st, PullOptions{
		Client: upstream.Client(),
		Entry:  manifest.URLEntry{URL: upstream.URL + "/release/v1.31.2/kubectl", As: "tools/kubectl"},
	})
	if err != nil || downloaded2 {
		t.Fatalf("expected cached hit on second pull, got downloaded=%v err=%v", downloaded2, err)
	}

	// Bad checksum fails
	if _, _, err := Pull(context.Background(), st, PullOptions{
		Client:  upstream.Client(),
		Refresh: true,
		Entry:   manifest.URLEntry{URL: upstream.URL + "/release/v1.31.2/kubectl", As: "tools/kubectl", SHA256: strings.Repeat("0", 64)},
	}); err == nil {
		t.Fatal("expected checksum mismatch error")
	}

	// Serve via HTTP server (both /files/ alias, /raw/ original host path, and index)
	srv := server.New(st, server.Options{}, NewRawAdapter(), NewFilesAdapter())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/files/tools/kubectl")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /files/tools/kubectl failed: %v %v", resp, err)
	}
	gotBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(gotBody) != payload {
		t.Fatalf("got body %q, want %q", string(gotBody), payload)
	}

	// Raw index
	idxResp, err := http.Get(ts.URL + "/files/")
	if err != nil || idxResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /files/ failed: %v %v", idxResp, err)
	}
	_ = idxResp.Body.Close()

	// Miss
	missResp, err := http.Get(ts.URL + "/files/nope")
	if err != nil || missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 miss, got %v %v", missResp, err)
	}
	_ = missResp.Body.Close()

	// Serve via original /raw/<host>/<path> fallback
	rawPath := "/raw/" + strings.TrimPrefix(upstream.URL, "http://") + "/release/v1.31.2/kubectl"
	rawResp, err := http.Get(ts.URL + rawPath)
	if err != nil || rawResp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s failed: %v %v", rawPath, rawResp, err)
	}
	_ = rawResp.Body.Close()

	// POST returns 405
	postResp, err := http.Post(ts.URL+"/files/", "text/plain", nil)
	if err != nil || postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %v %v", postResp, err)
	}
	_ = postResp.Body.Close()

	// Invalid URL validation
	if _, _, err := Pull(context.Background(), st, PullOptions{}); err == nil {
		t.Fatal("expected error for empty URL")
	}
	if _, _, err := Pull(context.Background(), st, PullOptions{Entry: manifest.URLEntry{URL: "not-a-url"}}); err == nil {
		t.Fatal("expected error for invalid URL")
	}
}
