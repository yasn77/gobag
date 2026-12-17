package terraform

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func makeSampleTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))})
		_, _ = tw.Write([]byte(content))
	}
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}

func TestTerraformProviderModuleMirrorAndHydrate(t *testing.T) {
	linuxZip := "fake-linux-provider-zip"
	winZip := "fake-win-provider-zip"
	sumHex := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	modTar := makeSampleTarGz(t, map[string]string{"main.tf": "resource \"null_resource\" \"x\" {}\n"})

	var reg *httptest.Server
	reg = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/providers/hashicorp/null/3.2.2/download/linux/amd64":
			_ = json.NewEncoder(w).Encode(tfProviderDownloadResp{
				Filename:    "terraform-provider-null_3.2.2_linux_amd64.zip",
				DownloadURL: reg.URL + "/dl/linux.zip",
				Shasum:      sumHex(linuxZip),
			})
		case "/v1/providers/hashicorp/null/3.2.2/download/windows/amd64":
			_ = json.NewEncoder(w).Encode(tfProviderDownloadResp{
				Filename:    "terraform-provider-null_3.2.2_windows_amd64.zip",
				DownloadURL: reg.URL + "/dl/win.zip",
				Shasum:      sumHex(winZip),
			})
		case "/dl/linux.zip":
			_, _ = io.WriteString(w, linuxZip)
		case "/dl/win.zip":
			_, _ = io.WriteString(w, winZip)
		case "/v1/modules/terraform-aws-modules/vpc/aws/5.15.0/download":
			w.Header().Set("X-Terraform-Get", reg.URL+"/dl/vpc.tar.gz")
			w.WriteHeader(http.StatusNoContent)
		case "/dl/vpc.tar.gz":
			_, _ = w.Write(modTar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer reg.Close()

	// Lockfile parsing
	lockPath := filepath.Join(t.TempDir(), ".terraform.lock.hcl")
	_ = os.WriteFile(lockPath, []byte(`
provider "registry.terraform.io/hashicorp/null" {
  version     = "3.2.2"
  constraints = "~> 3.2"
}
`), 0o644)
	specs, err := ParseLockfile(lockPath)
	if err != nil || len(specs) != 1 || specs[0].Version != "3.2.2" {
		t.Fatalf("ParseLockfile failed: %+v %v", specs, err)
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	// Multi-arch provider pull
	arts, err := PullProvider(context.Background(), st, PullProviderOptions{
		Client:      reg.Client(),
		RegistryURL: reg.URL,
		Source:      "hashicorp/null",
		Version:     "3.2.2",
		Platforms:   []string{"linux/amd64", "windows/amd64"},
	})
	if err != nil || len(arts) != 2 {
		t.Fatalf("PullProvider multi-arch failed: len=%d err=%v", len(arts), err)
	}

	// Serve via Network Mirror HTTP adapter
	srv := server.New(st, server.Options{}, NewAdapter())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, p := range []string{
		"/terraform/registry.terraform.io/hashicorp/null/index.json",
		"/terraform/registry.terraform.io/hashicorp/null/3.2.2.json",
		"/terraform/registry.terraform.io/hashicorp/null/terraform-provider-null_3.2.2_linux_amd64.zip",
	} {
		resp, err := http.Get(ts.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", p, resp, err)
		}
		_ = resp.Body.Close()
	}

	// Export local filesystem_mirror
	mirrorDir := t.TempDir()
	nExp, err := ExportFilesystemMirror(st, mirrorDir)
	if err != nil || nExp != 2 {
		t.Fatalf("ExportFilesystemMirror = (%d, %v)", nExp, err)
	}
	if _, err := os.Stat(filepath.Join(mirrorDir, "registry.terraform.io", "hashicorp", "null", "terraform-provider-null_3.2.2_linux_amd64.zip")); err != nil {
		t.Fatalf("expected exported provider zip: %v", err)
	}

	// Module pull + HydrateModules
	modArt, err := PullModule(context.Background(), st, PullModuleOptions{
		Client:      reg.Client(),
		RegistryURL: reg.URL,
		Source:      "terraform-aws-modules/vpc/aws",
		Version:     "5.15.0",
	})
	if err != nil || modArt.Ecosystem != EcosystemModule {
		t.Fatalf("PullModule failed: %+v %v", modArt, err)
	}
	projDir := t.TempDir()
	hydN, err := HydrateModules(st, projDir)
	if err != nil || hydN != 1 {
		t.Fatalf("HydrateModules = (%d, %v)", hydN, err)
	}
	if _, err := os.Stat(filepath.Join(projDir, ".terraform", "modules", "modules.json")); err != nil {
		t.Fatalf("expected modules.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projDir, ".terraform", "modules", "terraform-aws-modules_vpc_aws", "main.tf")); err != nil {
		t.Fatalf("expected unpacked module main.tf: %v", err)
	}

	// Idempotent re-pulls, custom 3-part source, 405/404 handlers, and validation errors
	if h, n, p, err := NormalizeProviderSource("custom.reg/org/foo"); err != nil || h != "custom.reg" || n != "org" || p != "foo" {
		t.Fatalf("NormalizeProviderSource(3-part) = (%q,%q,%q,%v)", h, n, p, err)
	}
	if _, _, _, err := NormalizeProviderSource("bad"); err == nil {
		t.Fatal("expected error for bad provider source")
	}
	if _, err := PullProvider(context.Background(), st, PullProviderOptions{Source: "hashicorp/null"}); err == nil {
		t.Fatal("expected error for missing version")
	}
	// Cached hit on PullProvider & PullModule & ExportFilesystemMirror
	if _, err := PullProvider(context.Background(), st, PullProviderOptions{Client: reg.Client(), RegistryURL: reg.URL, Source: "hashicorp/null", Version: "3.2.2", Platforms: []string{"linux/amd64"}}); err != nil {
		t.Fatalf("cached PullProvider failed: %v", err)
	}
	if _, err := PullModule(context.Background(), st, PullModuleOptions{Client: reg.Client(), RegistryURL: reg.URL, Source: "terraform-aws-modules/vpc/aws", Version: "5.15.0"}); err != nil {
		t.Fatalf("cached PullModule failed: %v", err)
	}
	if n2, err := ExportFilesystemMirror(st, mirrorDir); err != nil || n2 != 2 {
		t.Fatalf("idempotent ExportFilesystemMirror = (%d, %v)", n2, err)
	}
	for _, missPath := range []string{
		"/terraform/bad",
		"/terraform/registry.terraform.io/hashicorp/missing/index.json",
		"/terraform/registry.terraform.io/hashicorp/null/9.9.9.json",
		"/terraform/registry.terraform.io/hashicorp/null/missing.zip",
	} {
		r, _ := http.Get(ts.URL + missPath)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", missPath, r.StatusCode)
		}
		_ = r.Body.Close()
	}
	postR, _ := http.Post(ts.URL+"/terraform/", "text/plain", nil)
	if postR.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", postR.StatusCode)
	}
	_ = postR.Body.Close()

	// Module validation error & empty bag HydrateModules & zip-slip untarGz guard
	if _, err := PullModule(context.Background(), st, PullModuleOptions{Source: "bad"}); err == nil {
		t.Fatal("expected error for invalid module source")
	}
	emptySt, _ := store.Open(t.TempDir())
	defer func() { _ = emptySt.Close() }()
	if n, err := HydrateModules(emptySt, t.TempDir()); err != nil || n != 0 {
		t.Fatalf("empty HydrateModules = (%d, %v)", n, err)
	}
	evilTar := makeSampleTarGz(t, map[string]string{"../../evil.tf": "x"})
	if err := untarGz(bytes.NewReader(evilTar), t.TempDir()); err == nil {
		t.Fatal("expected zip-slip error in untarGz")
	}
	// Missing lockfile + HTTP 404 provider + WrapRead refresh
	if _, err := ParseLockfile("/no/such/.terraform.lock.hcl"); err == nil {
		t.Fatal("expected error for missing lockfile")
	}
	if _, err := PullProvider(context.Background(), st, PullProviderOptions{Client: reg.Client(), RegistryURL: reg.URL, Source: "hashicorp/nope", Version: "1.0.0", Platforms: []string{"linux/amd64"}}); err == nil {
		t.Fatal("expected 404 error for missing provider")
	}
	wrapped := 0
	if _, err := PullProvider(context.Background(), st, PullProviderOptions{
		Client:      reg.Client(),
		RegistryURL: reg.URL,
		Source:      "hashicorp/null",
		Version:     "3.2.2",
		Platforms:   []string{"linux/amd64"},
		Refresh:     true,
		WrapRead: func(r io.Reader, total int64, label string) io.Reader {
			wrapped++
			return r
		},
	}); err != nil || wrapped != 1 {
		t.Fatalf("PullProvider wrap failed: wrapped=%d err=%v", wrapped, err)
	}
}

func TestTerraformLivePullThroughAndOfflineReplay(t *testing.T) {
	linuxZip := "tf-pull-through-linux-zip"
	h := sha256.Sum256([]byte(linuxZip))
	linuxSHA := hex.EncodeToString(h[:])

	var dlCount int
	var reg *httptest.Server
	reg = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/providers/hashicorp/null/versions":
			_, _ = io.WriteString(w, `{"versions":[{"version":"3.2.2","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
		case "/v1/providers/hashicorp/null/3.2.2/download/linux/amd64":
			_ = json.NewEncoder(w).Encode(tfProviderDownloadResp{
				Filename:    "terraform-provider-null_3.2.2_linux_amd64.zip",
				DownloadURL: reg.URL + "/dl/null.zip",
				Shasum:      linuxSHA,
			})
		case "/dl/null.zip":
			dlCount++
			_, _ = io.WriteString(w, linuxZip)
		default:
			http.NotFound(w, r)
		}
	}))
	defer reg.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	ad := NewAdapter()
	ad.Client = reg.Client()
	ad.RegistryURL = reg.URL
	tsOn := httptest.NewServer(server.New(st, server.Options{Online: true}, ad).Handler())
	defer tsOn.Close()

	// 1. index.json & 3.2.2.json served dynamically from upstream with 0 zip downloads yet
	for _, p := range []string{
		"/terraform/registry.terraform.io/hashicorp/null/index.json",
		"/terraform/registry.terraform.io/hashicorp/null/3.2.2.json",
	} {
		resp, err := http.Get(tsOn.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: %v %v", p, resp, err)
		}
		_ = resp.Body.Close()
	}
	if dlCount != 0 {
		t.Fatalf("expected 0 downloads before zip fetch, got %d", dlCount)
	}

	// 2. First zip download pulls & caches in bag
	zipPath := "/terraform/registry.terraform.io/hashicorp/null/terraform-provider-null_3.2.2_linux_amd64.zip"
	r1, err := http.Get(tsOn.URL + zipPath)
	if err != nil || r1.StatusCode != http.StatusOK || r1.Header.Get("X-Gobag-Cached") != "true" || dlCount != 1 {
		t.Fatalf("first terraform zip pull-through failed: resp=%v err=%v dlCount=%d", r1, err, dlCount)
	}
	_ = r1.Body.Close()

	// 3. Second request hits local cache
	r2, err := http.Get(tsOn.URL + zipPath)
	if err != nil || r2.StatusCode != http.StatusOK || r2.Header.Get("X-Gobag-Hit") != "true" || dlCount != 1 {
		t.Fatalf("second terraform zip should hit cache: resp=%v err=%v dlCount=%d", r2, err, dlCount)
	}
	_ = r2.Body.Close()

	// 4. Close upstream and replay strictly offline
	reg.Close()
	tsOff := httptest.NewServer(server.New(st, server.Options{Online: false}, NewAdapter()).Handler())
	defer tsOff.Close()
	for _, p := range []string{
		"/terraform/registry.terraform.io/hashicorp/null/index.json",
		"/terraform/registry.terraform.io/hashicorp/null/3.2.2.json",
		zipPath,
	} {
		resp, err := http.Get(tsOff.URL + p)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("offline GET %s failed: %v %v", p, resp, err)
		}
		_ = resp.Body.Close()
	}

	// Edge cases: bad zip filenames, online fallback to cache when upstream closed, failed upstream pull (502), resolveRegistryURL
	for _, bad := range []string{"not-a-zip.txt", "other-provider_1.0_linux_amd64.zip", "terraform-provider-null_bad.zip"} {
		if _, _, ok := parseProviderZipFilename(bad, "null"); ok {
			t.Fatalf("expected parseProviderZipFilename(%q) to fail", bad)
		}
	}
	if got := (&Adapter{}).resolveRegistryURL("registry.opentofu.org"); got != "https://registry.opentofu.org" {
		t.Fatalf("resolveRegistryURL(custom) = %q", got)
	}
	if got := (&Adapter{}).resolveRegistryURL(""); got != DefaultRegistry {
		t.Fatalf("resolveRegistryURL(default) = %q", got)
	}
	// Online adapter with closed upstream: invalid zip name -> 404, missing provider zip -> 502
	badZip, _ := http.Get(tsOn.URL + "/terraform/registry.terraform.io/hashicorp/null/invalid.txt")
	if badZip.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid zip name, got %d", badZip.StatusCode)
	}
	_ = badZip.Body.Close()
	failZip, _ := http.Get(tsOn.URL + "/terraform/registry.terraform.io/hashicorp/null/terraform-provider-null_9.9.9_linux_amd64.zip")
	if failZip.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for failed upstream pull, got %d", failZip.StatusCode)
	}
	_ = failZip.Body.Close()
}
