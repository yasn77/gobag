package npm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestParseSpecAndPlatformMatching(t *testing.T) {
	n, v := ParseSpec("@biomejs/biome@1.9.4")
	if n != "@biomejs/biome" || v != "1.9.4" {
		t.Fatalf("ParseSpec(scoped) = (%q, %q)", n, v)
	}
	n2, v2 := ParseSpec("lodash@4.17.21")
	if n2 != "lodash" || v2 != "4.17.21" {
		t.Fatalf("ParseSpec(plain) = (%q, %q)", n2, v2)
	}
	if !matchesOSCPU([]string{"linux"}, []string{"x64"}, []string{"linux/amd64"}) {
		t.Fatal("expected linux/x64 to match linux/amd64")
	}
	if matchesOSCPU([]string{"darwin"}, []string{"arm64"}, []string{"linux/amd64"}) {
		t.Fatal("did not expect darwin/arm64 to match linux/amd64")
	}
	if !matchesOSCPU([]string{"!win32"}, nil, []string{"linux/amd64"}) {
		t.Fatal("expected !win32 to match linux/amd64")
	}
}

func TestPullServeAndPackageLock(t *testing.T) {
	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawPath := r.URL.RawPath
		if rawPath == "" {
			rawPath = r.URL.Path
		}
		switch rawPath {
		case "/esbuild":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      "esbuild",
				"dist-tags": map[string]string{"latest": "0.24.0"},
				"versions": map[string]any{
					"0.24.0": map[string]any{
						"name":    "esbuild",
						"version": "0.24.0",
						"optionalDependencies": map[string]string{
							"@esbuild/linux-x64": "0.24.0",
							"@esbuild/win32-x64": "0.24.0",
						},
						"dist": map[string]string{
							"tarball":   up.URL + "/esbuild/-/esbuild-0.24.0.tgz",
							"integrity": "sha512-main",
							"shasum":    "abc123",
						},
					},
				},
			})
		case "/@esbuild%2Flinux-x64", "/@esbuild%2flinux-x64", "/@esbuild/linux-x64":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      "@esbuild/linux-x64",
				"dist-tags": map[string]string{"latest": "0.24.0"},
				"versions": map[string]any{
					"0.24.0": map[string]any{
						"name":    "@esbuild/linux-x64",
						"version": "0.24.0",
						"os":      []string{"linux"},
						"cpu":     []string{"x64"},
						"dist": map[string]string{
							"tarball":   up.URL + "/@esbuild/linux-x64/-/linux-x64-0.24.0.tgz",
							"integrity": "sha512-linux",
						},
					},
				},
			})
		case "/esbuild/-/esbuild-0.24.0.tgz":
			_, _ = io.WriteString(w, "esbuild-main-tgz")
		case "/@esbuild/linux-x64/-/linux-x64-0.24.0.tgz":
			_, _ = io.WriteString(w, "esbuild-linux-tgz")
		case "/lodash/-/lodash-4.17.21.tgz":
			_, _ = io.WriteString(w, "lodash-tgz")
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	// Pull esbuild for linux/amd64 -> also pulls @esbuild/linux-x64 optionalDep, skips win32!
	arts, err := PullPackage(context.Background(), st, PullOptions{
		Client:    up.Client(),
		Upstream:  up.URL,
		Spec:      "esbuild@0.24.0",
		Platforms: []string{"linux/amd64"},
	})
	if err != nil || len(arts) != 2 {
		t.Fatalf("PullPackage with optionalDeps failed: len=%d err=%v", len(arts), err)
	}

	// PullPackageLock
	lockJSON := `{
		"lockfileVersion": 3,
		"packages": {
			"": {"name": "app"},
			"node_modules/lodash": {
				"version": "4.17.21",
				"resolved": "` + up.URL + `/lodash/-/lodash-4.17.21.tgz",
				"integrity": "sha512-lodash"
			},
			"node_modules/@esbuild/darwin-arm64": {
				"version": "0.24.0",
				"os": ["darwin"],
				"cpu": ["arm64"],
				"resolved": "` + up.URL + `/missing.tgz"
			}
		}
	}`
	lockPath := filepath.Join(t.TempDir(), "package-lock.json")
	if err := os.WriteFile(lockPath, []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	lockArts, err := PullPackageLock(context.Background(), st, lockPath, PullOptions{
		Client:    up.Client(),
		Platforms: []string{"linux/amd64"},
	})
	if err != nil || len(lockArts) != 1 || lockArts[0].Name != "lodash" {
		t.Fatalf("PullPackageLock failed: arts=%+v err=%v", lockArts, err)
	}

	// Serve via HTTP adapter (plain, scoped %2f, tarball, and rewritten tarball URL)
	ad := NewAdapter(up.URL)
	ad.Client = up.Client()
	srv := server.New(st, server.Options{Online: false}, ad)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Scoped packument via %2f
	resp, err := http.Get(ts.URL + "/npm/@esbuild%2flinux-x64")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET scoped packument failed: %v %v", resp, err)
	}
	var pack map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&pack)
	_ = resp.Body.Close()
	if pack["name"] != "@esbuild/linux-x64" {
		t.Fatalf("unexpected scoped packument: %+v", pack)
	}
	// Verify tarball URL was rewritten to local server host
	versions := pack["versions"].(map[string]any)
	v024 := versions["0.24.0"].(map[string]any)
	dist := v024["dist"].(map[string]any)
	tbURL := dist["tarball"].(string)
	if !strings.HasPrefix(tbURL, ts.URL+"/npm/@esbuild/linux-x64/-/") {
		t.Fatalf("expected rewritten tarball URL, got %q", tbURL)
	}

	// Fetch the rewritten tarball URL directly!
	tbResp, err := http.Get(tbURL)
	if err != nil || tbResp.StatusCode != http.StatusOK {
		t.Fatalf("GET rewritten tarball failed: %v %v", tbResp, err)
	}
	gotBody, _ := io.ReadAll(tbResp.Body)
	_ = tbResp.Body.Close()
	if string(gotBody) != "esbuild-linux-tgz" {
		t.Fatalf("tarball body = %q", string(gotBody))
	}

	// Root index & miss
	idxResp, _ := http.Get(ts.URL + "/npm/")
	_ = idxResp.Body.Close()
	missResp, _ := http.Get(ts.URL + "/npm/nonexistent-pkg")
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 miss, got %d", missResp.StatusCode)
	}
	_ = missResp.Body.Close()

	// Online pull-through
	stOnline, _ := store.Open(t.TempDir())
	defer func() { _ = stOnline.Close() }()
	srvOn := server.New(stOnline, server.Options{Online: true}, ad)
	tsOn := httptest.NewServer(srvOn.Handler())
	defer tsOn.Close()
	onResp, err := http.Get(tsOn.URL + "/npm/@esbuild%2flinux-x64")
	if err != nil || onResp.StatusCode != http.StatusOK {
		t.Fatalf("npm online pull-through failed: %v %v", onResp, err)
	}
	_ = onResp.Body.Close()

	// Default upstream, POST 405, invalid specs, and tarball miss
	if NewAdapter("").Upstream != DefaultUpstream {
		t.Fatal("expected default npm upstream")
	}
	postR, _ := http.Post(ts.URL+"/npm/esbuild", "application/json", nil)
	if postR.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", postR.StatusCode)
	}
	_ = postR.Body.Close()
	tbMiss, _ := http.Get(ts.URL + "/npm/esbuild/-/missing.tgz")
	if tbMiss.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 tarball miss, got %d", tbMiss.StatusCode)
	}
	_ = tbMiss.Body.Close()
	if _, err := PullPackage(context.Background(), st, PullOptions{}); err == nil {
		t.Fatal("expected error for empty npm spec")
	}
	if n, v := ParseSpec("@scope/pkg"); n != "@scope/pkg" || v != "" {
		t.Fatalf("ParseSpec(@scope/pkg) = (%q, %q)", n, v)
	}
	if n, v := ParseSpec("plain"); n != "plain" || v != "" {
		t.Fatalf("ParseSpec(plain) = (%q, %q)", n, v)
	}
	if _, err := PullPackageLock(context.Background(), st, "/no/such/package-lock.json", PullOptions{}); err == nil {
		t.Fatal("expected error for missing package-lock.json")
	}
	if _, err := PullPackage(context.Background(), st, PullOptions{Client: up.Client(), Upstream: up.URL, Spec: "does-not-exist"}); err == nil {
		t.Fatal("expected 404 for nonexistent npm pkg")
	}
	wrapped := 0
	if _, err := PullPackage(context.Background(), st, PullOptions{
		Client:   up.Client(),
		Upstream: up.URL,
		Spec:     "esbuild@0.24.0",
		Refresh:  true,
		WrapRead: func(r io.Reader, total int64, label string) io.Reader {
			wrapped++
			return r
		},
	}); err != nil || wrapped == 0 {
		t.Fatalf("PullPackage refresh+wrap failed: wrapped=%d err=%v", wrapped, err)
	}
}
