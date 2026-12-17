package pypi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func TestNormalizeAndParseSpec(t *testing.T) {
	if got := NormalizeName("My_Cool.Pkg"); got != "my-cool-pkg" {
		t.Fatalf("NormalizeName = %q", got)
	}
	n, v := ParseSpec("Requests==2.32.3")
	if n != "requests" || v != "2.32.3" {
		t.Fatalf("ParseSpec = (%q, %q)", n, v)
	}
	n2, v2 := ParseSpec("uvicorn>=0.30")
	if n2 != "uvicorn" || v2 != "" {
		t.Fatalf("ParseSpec(>=) = (%q, %q)", n2, v2)
	}
}

func TestPullServeAndUVLock(t *testing.T) {
	whlLinux := "linux-wheel-payload-0123456789"
	whlWin := "win-wheel-payload-abcdef"
	whlAny := "pure-python-wheel"
	sumHex := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}

	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/simple/demo-pkg/":
			w.Header().Set("Content-Type", pep691MediaType)
			_ = json.NewEncoder(w).Encode(simpleProjectResponse{
				Name: "demo-pkg",
				Files: []simpleFile{
					{Filename: "demo_pkg-1.0.0-cp312-cp312-manylinux_2_17_x86_64.whl", URL: up.URL + "/files/linux.whl", Hashes: map[string]string{"sha256": sumHex(whlLinux)}, RequiresPython: ">=3.10"},
					{Filename: "demo_pkg-1.0.0-cp312-cp312-win_amd64.whl", URL: up.URL + "/files/win.whl", Hashes: map[string]string{"sha256": sumHex(whlWin)}},
					{Filename: "demo_pkg-1.0.0-cp312-cp312-macosx_11_0_arm64.whl", URL: up.URL + "/files/mac.whl", Hashes: map[string]string{"sha256": sumHex("mac")}},
				},
			})
		case "/simple/pure-pkg/":
			w.Header().Set("Content-Type", pep691MediaType)
			_ = json.NewEncoder(w).Encode(simpleProjectResponse{
				Name: "pure-pkg",
				Files: []simpleFile{
					{Filename: "pure_pkg-2.0.0-py3-none-any.whl", URL: up.URL + "/files/pure_pkg-2.0.0-py3-none-any.whl", Hashes: map[string]string{"sha256": sumHex(whlAny)}},
				},
			})
		case "/files/linux.whl":
			_, _ = io.WriteString(w, whlLinux)
		case "/files/win.whl":
			_, _ = io.WriteString(w, whlWin)
		case "/files/pure_pkg-2.0.0-py3-none-any.whl":
			_, _ = io.WriteString(w, whlAny)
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

	// Multi-arch pull for linux/amd64 + windows/amd64
	arts, err := PullPackage(context.Background(), st, PullOptions{
		Client:    up.Client(),
		Upstream:  up.URL + "/simple",
		Spec:      "demo_pkg==1.0.0",
		Platforms: []string{"linux/amd64", "windows/amd64"},
	})
	if err != nil || len(arts) != 2 {
		t.Fatalf("PullPackage multi-arch failed: len=%d err=%v", len(arts), err)
	}

	// uv.lock parsing & multi-arch pull
	lockContent := fmt.Sprintf(`
version = 1

[[package]]
name = "pure-pkg"
version = "2.0.0"
wheels = [
    { url = "%s/files/pure_pkg-2.0.0-py3-none-any.whl", hash = "sha256:%s" },
]
`, up.URL, sumHex(whlAny))
	lockPath := filepath.Join(t.TempDir(), "uv.lock")
	if err := os.WriteFile(lockPath, []byte(lockContent), 0o644); err != nil {
		t.Fatal(err)
	}
	lockArts, err := PullUVLock(context.Background(), st, lockPath, PullOptions{
		Client:    up.Client(),
		Platforms: []string{"linux/amd64"},
	})
	if err != nil || len(lockArts) != 1 {
		t.Fatalf("PullUVLock failed: len=%d err=%v", len(lockArts), err)
	}

	// Serve via HTTP adapter (both PEP 503 HTML and PEP 691 JSON + Range request for uv!)
	ad := NewAdapter(up.URL + "/simple")
	ad.Client = up.Client()
	srv := server.New(st, server.Options{Online: false}, ad)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Root HTML & JSON
	resp, err := http.Get(ts.URL + "/pypi/simple/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("root HTML failed: %v %v", resp, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "demo-pkg") {
		t.Fatalf("expected demo-pkg in HTML index, got %s", string(body))
	}

	req691, _ := http.NewRequest(http.MethodGet, ts.URL+"/pypi/simple/", nil)
	req691.Header.Set("Accept", pep691MediaType)
	resp691, err := http.DefaultClient.Do(req691)
	if err != nil || resp691.StatusCode != http.StatusOK {
		t.Fatalf("root PEP 691 failed: %v %v", resp691, err)
	}
	_ = resp691.Body.Close()

	// Project index (HTML + PEP 691 JSON)
	reqProj, _ := http.NewRequest(http.MethodGet, ts.URL+"/pypi/simple/demo-pkg/", nil)
	reqProj.Header.Set("Accept", pep691MediaType)
	respProj, err := http.DefaultClient.Do(reqProj)
	if err != nil || respProj.StatusCode != http.StatusOK {
		t.Fatalf("project PEP 691 failed: %v %v", respProj, err)
	}
	_ = respProj.Body.Close()

	respProjHTML, err := http.Get(ts.URL + "/pypi/simple/demo-pkg/")
	if err != nil || respProjHTML.StatusCode != http.StatusOK {
		t.Fatalf("project HTML failed: %v %v", respProjHTML, err)
	}
	_ = respProjHTML.Body.Close()

	// Range request on wheel (simulating uv metadata tail read!)
	rangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/pypi/files/demo-pkg/demo_pkg-1.0.0-cp312-cp312-manylinux_2_17_x86_64.whl", nil)
	rangeReq.Header.Set("Range", "bytes=0-4")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil || rangeResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("wheel range request failed: %v %v", rangeResp, err)
	}
	gotSlice, _ := io.ReadAll(rangeResp.Body)
	_ = rangeResp.Body.Close()
	if string(gotSlice) != "linux" {
		t.Fatalf("range slice = %q, want 'linux'", string(gotSlice))
	}

	// Offline miss
	missResp, err := http.Get(ts.URL + "/pypi/simple/unknown-pkg/")
	if err != nil || missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 miss, got %v %v", missResp, err)
	}
	_ = missResp.Body.Close()

	// Online pull-through test on fresh store
	stOnline, _ := store.Open(t.TempDir())
	defer func() { _ = stOnline.Close() }()
	srvOnline := server.New(stOnline, server.Options{Online: true}, ad)
	tsOnline := httptest.NewServer(srvOnline.Handler())
	defer tsOnline.Close()
	ptResp, err := http.Get(tsOnline.URL + "/pypi/simple/pure-pkg/")
	if err != nil || ptResp.StatusCode != http.StatusOK {
		t.Fatalf("online pull-through failed: %v %v", ptResp, err)
	}
	_ = ptResp.Body.Close()

	// Exercise platform labels, sdist version extraction, 405, file miss, and invalid spec
	for _, fn := range []string{
		"pkg-1.0.0-cp312-cp312-manylinux_aarch64.whl",
		"pkg-1.0.0-cp312-cp312-macosx_11_0_arm64.whl",
		"pkg-1.0.0-cp312-cp312-macosx_10_15_x86_64.whl",
		"pkg-1.0.0-cp312-cp312-macosx_11_0_universal2.whl",
		"pkg-1.0.0-cp312-cp312-win_arm64.whl",
		"pkg-1.0.0.tar.gz",
	} {
		_ = wheelPlatformLabel(fn)
		_ = matchesWheelPlatforms(fn, []string{"darwin/arm64", "linux/arm64", "windows/arm64"})
	}
	if v := extractVersionFromFilename("my_pkg-1.2.3.tar.gz", "my-pkg"); v != "1.2.3" {
		t.Fatalf("extractVersionFromFilename(.tar.gz) = %q", v)
	}
	if v := extractVersionFromFilename("my-pkg-2.0.zip", "my-pkg"); v != "2.0" {
		t.Fatalf("extractVersionFromFilename(.zip) = %q", v)
	}
	postResp, _ := http.Post(ts.URL+"/pypi/simple/", "text/plain", nil)
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", postResp.StatusCode)
	}
	_ = postResp.Body.Close()
	fMiss, _ := http.Get(ts.URL + "/pypi/files/demo-pkg/nope.whl")
	if fMiss.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 file miss, got %d", fMiss.StatusCode)
	}
	_ = fMiss.Body.Close()
	if _, err := PullPackage(context.Background(), st, PullOptions{}); err == nil {
		t.Fatal("expected error for empty spec")
	}
	if NewAdapter("").Upstream != DefaultUpstream {
		t.Fatal("expected default upstream")
	}
	// Missing uv.lock file & HTTP 404 package & SHA-256 mismatch
	if _, err := PullUVLock(context.Background(), st, "/no/such/uv.lock", PullOptions{}); err == nil {
		t.Fatal("expected error for missing uv.lock")
	}
	if _, err := PullPackage(context.Background(), st, PullOptions{Client: up.Client(), Upstream: up.URL + "/simple", Spec: "does-not-exist"}); err == nil {
		t.Fatal("expected 404 error for nonexistent pypi package")
	}
	if _, err := downloadPyPIFile(context.Background(), st, up.Client(), "demo-pkg", "1.0.0", "bad.whl", up.URL+"/files/linux.whl", strings.Repeat("0", 64), "", true, nil); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}
	// WrapRead callback + cached downloadPyPIFile hit
	wrapped := 0
	if _, err := downloadPyPIFile(context.Background(), st, up.Client(), "demo-pkg", "1.0.0", "wrap-py3-none-any.whl", up.URL+"/files/linux.whl", "", "", true, func(r io.Reader, total int64, label string) io.Reader {
		wrapped++
		return r
	}); err != nil || wrapped != 1 {
		t.Fatalf("downloadPyPIFile wrap failed: wrapped=%d err=%v", wrapped, err)
	}
	if _, err := downloadPyPIFile(context.Background(), st, up.Client(), "demo-pkg", "1.0.0", "wrap-py3-none-any.whl", up.URL+"/files/linux.whl", "", "", false, nil); err != nil {
		t.Fatalf("cached downloadPyPIFile failed: %v", err)
	}
}

func TestPyPILivePullThroughAndOfflineReplay(t *testing.T) {
	whlV1 := "wheel-v1-pinned-payload-0123456789"
	whlV2 := "wheel-v2-latest-payload-abcdefghij"
	sumHex := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}

	var downloadsV1, downloadsV2 int
	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/simple/multi-ver/":
			w.Header().Set("Content-Type", pep691MediaType)
			_ = json.NewEncoder(w).Encode(simpleProjectResponse{
				Name: "multi-ver",
				Files: []simpleFile{
					{Filename: "multi_ver-1.0.0-py3-none-any.whl", URL: up.URL + "/dl/v1.whl", Hashes: map[string]string{"sha256": sumHex(whlV1)}, RequiresPython: ">=3.9"},
					{Filename: "multi_ver-2.0.0-py3-none-any.whl", URL: up.URL + "/dl/v2.whl", Hashes: map[string]string{"sha256": sumHex(whlV2)}, RequiresPython: ">=3.11"},
				},
			})
		case "/dl/v1.whl":
			downloadsV1++
			_, _ = io.WriteString(w, whlV1)
		case "/dl/v2.whl":
			downloadsV2++
			_, _ = io.WriteString(w, whlV2)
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

	ad := NewAdapter(up.URL + "/simple")
	ad.Client = up.Client()
	srvOn := server.New(st, server.Options{Online: true}, ad)
	tsOn := httptest.NewServer(srvOn.Handler())
	defer tsOn.Close()

	// 1. uv/pip queries PEP 691 index -> sees BOTH 1.0.0 and 2.0.0 rewritten to /pypi/files/, with 0 downloads yet
	reqIdx, _ := http.NewRequest(http.MethodGet, tsOn.URL+"/pypi/simple/multi-ver/", nil)
	reqIdx.Header.Set("Accept", pep691MediaType)
	respIdx, err := http.DefaultClient.Do(reqIdx)
	if err != nil || respIdx.StatusCode != http.StatusOK {
		t.Fatalf("online PEP 691 index failed: %v %v", respIdx, err)
	}
	var idxDoc struct {
		Files []projectIndexFile `json:"files"`
	}
	_ = json.NewDecoder(respIdx.Body).Decode(&idxDoc)
	_ = respIdx.Body.Close()
	if len(idxDoc.Files) != 2 || downloadsV1 != 0 || downloadsV2 != 0 {
		t.Fatalf("expected 2 rewritten files with 0 eager downloads, got files=%d dl1=%d dl2=%d", len(idxDoc.Files), downloadsV1, downloadsV2)
	}

	// 2. uv requests pinned older version 1.0.0 with a Range header -> pulls full wheel into bag, returns 206 + X-Gobag-Cached: true
	reqRange, _ := http.NewRequest(http.MethodGet, tsOn.URL+"/pypi/files/multi-ver/multi_ver-1.0.0-py3-none-any.whl", nil)
	reqRange.Header.Set("Range", "bytes=0-7")
	respRange, err := http.DefaultClient.Do(reqRange)
	if err != nil || respRange.StatusCode != http.StatusPartialContent {
		t.Fatalf("pull-through range request failed: %v %v", respRange, err)
	}
	part, _ := io.ReadAll(respRange.Body)
	_ = respRange.Body.Close()
	if string(part) != "wheel-v1" || respRange.Header.Get("X-Gobag-Cached") != "true" || downloadsV1 != 1 {
		t.Fatalf("unexpected first pull-through: body=%q cached=%q dl1=%d", string(part), respRange.Header.Get("X-Gobag-Cached"), downloadsV1)
	}

	// 3. Second request for the same wheel -> served purely from local cache (no second upstream download!)
	respHit, err := http.Get(tsOn.URL + "/pypi/files/multi-ver/multi_ver-1.0.0-py3-none-any.whl")
	if err != nil || respHit.StatusCode != http.StatusOK {
		t.Fatalf("cached wheel hit failed: %v %v", respHit, err)
	}
	fullBody, _ := io.ReadAll(respHit.Body)
	_ = respHit.Body.Close()
	if string(fullBody) != whlV1 || respHit.Header.Get("X-Gobag-Hit") != "true" || downloadsV1 != 1 {
		t.Fatalf("expected local cache hit, got hit=%q dl1=%d", respHit.Header.Get("X-Gobag-Hit"), downloadsV1)
	}

	// 4. Direct file request on a cold adapter (no prior index call) pulls v2 on demand!
	coldAd := NewAdapter(up.URL + "/simple")
	coldAd.Client = up.Client()
	tsCold := httptest.NewServer(server.New(st, server.Options{Online: true}, coldAd).Handler())
	defer tsCold.Close()
	respV2, err := http.Get(tsCold.URL + "/pypi/files/multi-ver/multi_ver-2.0.0-py3-none-any.whl")
	if err != nil || respV2.StatusCode != http.StatusOK || downloadsV2 != 1 {
		t.Fatalf("cold pull-through v2 failed: resp=%v err=%v dl2=%d", respV2, err, downloadsV2)
	}
	_ = respV2.Body.Close()

	// 5. Close upstream completely and serve strictly offline (default mode)!
	up.Close()
	tsOff := httptest.NewServer(server.New(st, server.Options{Online: false}, NewAdapter(up.URL+"/simple")).Handler())
	defer tsOff.Close()

	offIdx, err := http.Get(tsOff.URL + "/pypi/simple/multi-ver/")
	if err != nil || offIdx.StatusCode != http.StatusOK {
		t.Fatalf("offline index replay failed: %v %v", offIdx, err)
	}
	offHTML, _ := io.ReadAll(offIdx.Body)
	_ = offIdx.Body.Close()
	if !strings.Contains(string(offHTML), "multi_ver-1.0.0-py3-none-any.whl") || !strings.Contains(string(offHTML), "multi_ver-2.0.0-py3-none-any.whl") {
		t.Fatalf("offline HTML index missing cached wheels: %s", string(offHTML))
	}

	offWhl, err := http.Get(tsOff.URL + "/pypi/files/multi-ver/multi_ver-1.0.0-py3-none-any.whl")
	if err != nil || offWhl.StatusCode != http.StatusOK {
		t.Fatalf("offline wheel replay failed: %v %v", offWhl, err)
	}
	_ = offWhl.Body.Close()

	// Online mode with upstream closed: index falls back to cached items, unknown file returns 404!
	fbIdx, err := http.Get(tsOn.URL + "/pypi/simple/multi-ver/")
	if err != nil || fbIdx.StatusCode != http.StatusOK {
		t.Fatalf("online fallback HTML index failed: %v %v", fbIdx, err)
	}
	_ = fbIdx.Body.Close()
	missFile, err := http.Get(tsOn.URL + "/pypi/files/multi-ver/no-such.whl")
	if err != nil || missFile.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown online wheel, got %v %v", missFile, err)
	}
	_ = missFile.Body.Close()
}
