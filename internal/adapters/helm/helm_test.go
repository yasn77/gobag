package helm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestHelmPullServeAndHydrate(t *testing.T) {
	chartPayload := "fake-helm-chart-tgz-bytes"
	sum := sha256.Sum256([]byte(chartPayload))
	digestHex := hex.EncodeToString(sum[:])

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			_, _ = fmt.Fprintf(w, `apiVersion: v1
entries:
  postgresql:
    - name: postgresql
      version: 15.5.0
      digest: %s
      urls:
        - charts/postgresql-15.5.0.tgz
`, digestHex)
		case "/charts/postgresql-15.5.0.tgz":
			_, _ = io.WriteString(w, chartPayload)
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

	art, err := PullChart(context.Background(), st, PullOptions{
		Client: up.Client(),
		Spec:   manifest.HelmChartSpec{Repo: up.URL, Name: "postgresql", Version: "15.5.0"},
	})
	if err != nil || art.Filename != "postgresql-15.5.0.tgz" {
		t.Fatalf("PullChart failed: %+v %v", art, err)
	}

	// Serve index.yaml and .tgz via HTTP adapter
	srv := server.New(st, server.Options{}, NewAdapter())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	idxResp, err := http.Get(ts.URL + "/helm/index.yaml")
	if err != nil || idxResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /helm/index.yaml failed: %v %v", idxResp, err)
	}
	idxBody, _ := io.ReadAll(idxResp.Body)
	_ = idxResp.Body.Close()
	if !strings.Contains(string(idxBody), "postgresql-15.5.0.tgz") {
		t.Fatalf("unexpected helm index.yaml:\n%s", string(idxBody))
	}

	tgzResp, err := http.Get(ts.URL + "/helm/charts/postgresql-15.5.0.tgz")
	if err != nil || tgzResp.StatusCode != http.StatusOK {
		t.Fatalf("GET chart tgz failed: %v %v", tgzResp, err)
	}
	gotBytes, _ := io.ReadAll(tgzResp.Body)
	_ = tgzResp.Body.Close()
	if string(gotBytes) != chartPayload {
		t.Fatalf("chart body = %q", string(gotBytes))
	}

	// HydrateCharts into a Helm chart directory with Chart.lock
	chartDir := t.TempDir()
	lockYAML := fmt.Sprintf(`dependencies:
- name: postgresql
  repository: %s
  version: 15.5.0
- name: redis
  repository: oci://registry-1.docker.io/bitnamicharts
  version: 19.0.0
`, up.URL)
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.lock"), []byte(lockYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := HydrateCharts(st, chartDir)
	if err != nil || n != 1 {
		t.Fatalf("HydrateCharts = (%d, %v)", n, err)
	}
	if _, err := os.Stat(filepath.Join(chartDir, "charts", "postgresql-15.5.0.tgz")); err != nil {
		t.Fatalf("expected hydrated chart tgz: %v", err)
	}

	// Miss & 405
	missResp, _ := http.Get(ts.URL + "/helm/charts/nope-1.0.0.tgz")
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", missResp.StatusCode)
	}
	_ = missResp.Body.Close()
	postResp, _ := http.Post(ts.URL+"/helm/", "text/plain", nil)
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", postResp.StatusCode)
	}
	_ = postResp.Body.Close()

	// Cached hit, missing chart, validation error, and Chart.yaml fallback
	if _, err := PullChart(context.Background(), st, PullOptions{Client: up.Client(), Spec: manifest.HelmChartSpec{Repo: up.URL, Name: "postgresql", Version: "15.5.0"}}); err != nil {
		t.Fatalf("cached PullChart failed: %v", err)
	}
	if _, err := PullChart(context.Background(), st, PullOptions{Client: up.Client(), Spec: manifest.HelmChartSpec{Repo: up.URL, Name: "nope"}}); err == nil {
		t.Fatal("expected error for missing chart")
	}
	if _, err := PullChart(context.Background(), st, PullOptions{}); err == nil {
		t.Fatal("expected error for empty helm spec")
	}
	chartDir2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(chartDir2, "Chart.yaml"), []byte(lockYAML), 0o644)
	if n2, err := HydrateCharts(st, chartDir2); err != nil || n2 != 1 {
		t.Fatalf("HydrateCharts(Chart.yaml) = (%d, %v)", n2, err)
	}
	if n0, err := HydrateCharts(st, t.TempDir()); err != nil || n0 != 0 {
		t.Fatalf("HydrateCharts(empty) = (%d, %v)", n0, err)
	}
	// 404 index + WrapRead + bad chart lock
	if _, err := PullChart(context.Background(), st, PullOptions{Client: up.Client(), Spec: manifest.HelmChartSpec{Repo: up.URL + "/missing", Name: "x"}}); err == nil {
		t.Fatal("expected error for 404 helm index")
	}
	if _, err := ParseChartLock("/no/such/Chart.lock"); err == nil {
		t.Fatal("expected error for missing Chart.lock")
	}
	wrapped := 0
	if _, err := PullChart(context.Background(), st, PullOptions{
		Client:  up.Client(),
		Spec:    manifest.HelmChartSpec{Repo: up.URL, Name: "postgresql", Version: "15.5.0"},
		Refresh: true,
		WrapRead: func(r io.Reader, total int64, label string) io.Reader {
			wrapped++
			return r
		},
	}); err != nil || wrapped != 1 {
		t.Fatalf("PullChart refresh+wrap failed: wrapped=%d err=%v", wrapped, err)
	}
}
