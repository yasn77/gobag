package helper

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

func TestRunDoctor(t *testing.T) {
	bagDir := t.TempDir()
	st, err := store.Open(bagDir)
	if err != nil {
		t.Fatal(err)
	}
	digest, sz, _ := st.PutBlob(strings.NewReader("ok"))
	_ = st.UpsertArtifact(&store.Artifact{
		Ecosystem:  "url",
		Name:       "x",
		Filename:   "x",
		BlobSHA256: digest,
		SizeBytes:  sz,
		ServePath:  "/files/x",
	})

	srv := server.New(st, server.Options{})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer func() { _ = st.Close() }()

	work := t.TempDir()
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(work, ".npmrc"), []byte("registry=https://registry.npmjs.org/\n"), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".terraformrc"), []byte("# cfg\n"), 0o644)

	envMap := map[string]string{
		"HTTP_PROXY":                       "http://corp-proxy:3128",
		"NO_PROXY":                         "corp.local", // intentionally missing localhost/127.0.0.1
		"UV_DEFAULT_INDEX":                 "http://127.0.0.1:8080/pypi/simple",
		"NPM_CONFIG_REGISTRY":              "http://127.0.0.1:8080/npm/",
		"NPM_CONFIG_REPLACE_REGISTRY_HOST": "always",
	}

	report := RunDoctor(context.Background(), DoctorOptions{
		BagPath:    bagDir,
		ServerAddr: ts.URL,
		HomeDir:    home,
		WorkDir:    work,
		Env:        func(k string) string { return envMap[k] },
		LookPath: func(bin string) (string, error) {
			if bin == "git" || bin == "uv" {
				return "/usr/bin/" + bin, nil
			}
			return "", errors.New("not found")
		},
		HTTPClient: ts.Client(),
	})

	if report.Passed == 0 || report.Warned == 0 || report.Failed != 1 {
		t.Fatalf("unexpected doctor counts: passed=%d warned=%d failed=%d checks=%+v",
			report.Passed, report.Warned, report.Failed, report.Checks)
	}

	// Fix NO_PROXY and re-run: should have 0 failures
	envMap["NO_PROXY"] = "localhost,127.0.0.1"
	report2 := RunDoctor(context.Background(), DoctorOptions{
		BagPath:    bagDir,
		ServerAddr: ts.URL,
		HomeDir:    home,
		WorkDir:    work,
		Env:        func(k string) string { return envMap[k] },
		LookPath:   func(bin string) (string, error) { return "/usr/bin/" + bin, nil },
		HTTPClient: ts.Client(),
	})
	if report2.Failed != 0 {
		t.Fatalf("expected 0 failures after fixing NO_PROXY, got %+v", report2)
	}

	// Unreachable server + bad bag archive
	badArch := filepath.Join(t.TempDir(), "corrupt.tar.zst")
	_ = os.WriteFile(badArch, []byte("not a valid zstd archive"), 0o644)
	report3 := RunDoctor(context.Background(), DoctorOptions{
		BagPath:    badArch,
		ServerAddr: "127.0.0.1:1",
		HomeDir:    home,
		WorkDir:    work,
		Env:        func(string) string { return "" },
		LookPath:   func(string) (string, error) { return "/usr/bin/x", nil },
	})
	if report3.Failed < 2 {
		t.Fatalf("expected >=2 failures for corrupt archive + unreachable server, got %+v", report3)
	}
}
