package releases

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestParseSpec(t *testing.T) {
	cases := []struct {
		entry manifest.GitHubReleaseEntry
		repo  string
		tag   string
	}{
		{manifest.GitHubReleaseEntry{URL: "https://github.com/derailed/k9s/releases"}, "derailed/k9s", ""},
		{manifest.GitHubReleaseEntry{URL: "https://github.com/mikefarah/yq/releases/tag/v4.44.3"}, "mikefarah/yq", "v4.44.3"},
		{manifest.GitHubReleaseEntry{Repo: "cli/cli@v2.60.0"}, "cli/cli", "v2.60.0"},
		{manifest.GitHubReleaseEntry{Repo: "helm/helm", Tag: "latest"}, "helm/helm", ""},
	}
	for _, tc := range cases {
		got, err := ParseSpec(tc.entry)
		if err != nil {
			t.Fatalf("ParseSpec(%+v) error: %v", tc.entry, err)
		}
		if got.FullRepo() != tc.repo || got.Tag != tc.tag {
			t.Fatalf("ParseSpec(%+v) = %+v, want %s@%s", tc.entry, got, tc.repo, tc.tag)
		}
	}
	if _, err := ParseSpec(manifest.GitHubReleaseEntry{}); err == nil {
		t.Fatal("expected error for empty entry")
	}
	if _, err := ParseSpec(manifest.GitHubReleaseEntry{Repo: "bad"}); err == nil {
		t.Fatal("expected error for invalid repo shorthand")
	}
}

func TestPullAndServeReleases(t *testing.T) {
	linuxBin := "linux-amd64-k9s"
	winBin := "windows-amd64-k9s"
	linSum := sha256.Sum256([]byte(linuxBin))
	winSum := sha256.Sum256([]byte(winBin))
	checksumsTxt := fmt.Sprintf("%s  k9s_Linux_amd64.tar.gz\n%s  k9s_Windows_amd64.zip\n",
		hex.EncodeToString(linSum[:]), hex.EncodeToString(winSum[:]))

	var apiSrv *httptest.Server
	apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/derailed/k9s/releases/latest", "/repos/derailed/k9s/releases/tags/v0.32.5":
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v0.32.5",
				Assets: []ghAsset{
					{Name: "k9s_Linux_amd64.tar.gz", BrowserDownloadURL: apiSrv.URL + "/dl/linux", Size: int64(len(linuxBin))},
					{Name: "k9s_Windows_amd64.zip", BrowserDownloadURL: apiSrv.URL + "/dl/win", Size: int64(len(winBin))},
					{Name: "k9s_Darwin_arm64.tar.gz", BrowserDownloadURL: apiSrv.URL + "/dl/mac", Size: 5},
					{Name: "checksums.txt", BrowserDownloadURL: apiSrv.URL + "/dl/checksums", Size: int64(len(checksumsTxt))},
				},
			})
		case "/dl/linux":
			_, _ = io.WriteString(w, linuxBin)
		case "/dl/win":
			_, _ = io.WriteString(w, winBin)
		case "/dl/checksums":
			_, _ = io.WriteString(w, checksumsTxt)
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	arts, err := Pull(context.Background(), st, PullOptions{
		Client:     apiSrv.Client(),
		APIBaseURL: apiSrv.URL,
		Entry:      manifest.GitHubReleaseEntry{URL: "https://github.com/derailed/k9s/releases"},
		Platforms:  []string{"linux/amd64", "windows/amd64"},
	})
	if err != nil || len(arts) != 2 {
		t.Fatalf("Pull failed: len=%d err=%v", len(arts), err)
	}

	// Serve via HTTP adapter (both pinned tag path, latest alias path, and latest listing)
	srv := server.New(st, server.Options{}, NewAdapter())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, p := range []string{
		"/releases/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz",
		"/releases/derailed/k9s/releases/latest/download/k9s_Linux_amd64.tar.gz",
	} {
		resp, err := http.Get(ts.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", p, resp, err)
		}
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(got) != linuxBin {
			t.Fatalf("GET %s body = %q, want %q", p, string(got), linuxBin)
		}
	}

	for _, p := range []string{"/releases/", "/releases/derailed/k9s/releases/latest"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", p, resp, err)
		}
		_ = resp.Body.Close()
	}

	missResp, err := http.Get(ts.URL + "/releases/derailed/k9s/releases/latest/download/nope.tar.gz")
	if err != nil || missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 miss, got %v %v", missResp, err)
	}
	_ = missResp.Body.Close()

	// Non-GET method returns 405
	postResp, err := http.Post(ts.URL+"/releases/", "text/plain", nil)
	if err != nil || postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %v %v", postResp, err)
	}
	_ = postResp.Body.Close()

	// Pinned tag + glob filter + WrapRead + Refresh
	wrapped := 0
	arts2, err := Pull(context.Background(), st, PullOptions{
		Client:     apiSrv.Client(),
		APIBaseURL: apiSrv.URL,
		Token:      "ghp_test",
		Entry: manifest.GitHubReleaseEntry{
			URL:   "https://github.com/derailed/k9s/releases/tag/v0.32.5",
			Match: []string{"*.zip"},
		},
		Refresh: true,
		WrapRead: func(r io.Reader, total int64, label string) io.Reader {
			wrapped++
			return r
		},
	})
	if err != nil || len(arts2) != 1 || wrapped != 1 {
		t.Fatalf("glob+pinned Pull failed: len=%d wrapped=%d err=%v", len(arts2), wrapped, err)
	}

	// No matching assets returns clear error
	if _, err := Pull(context.Background(), st, PullOptions{
		Client:     apiSrv.Client(),
		APIBaseURL: apiSrv.URL,
		Entry:      manifest.GitHubReleaseEntry{Repo: "derailed/k9s", Match: []string{"*.rpm"}},
	}); err == nil {
		t.Fatal("expected error when no assets match")
	}
}
