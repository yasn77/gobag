package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndProjectDiscovery(t *testing.T) {
	dir := t.TempDir()
	projDir := filepath.Join(dir, "app")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, lf := range []string{"uv.lock", "package-lock.json", ".terraform.lock.hcl", "Chart.lock"} {
		if err := os.WriteFile(filepath.Join(projDir, lf), []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	yml := `
version: 1
platforms:
  - linux/x86_64
  - macos/aarch64
  - win64/x64
projects:
  - path: ./app
github_releases:
  - url: https://github.com/derailed/k9s/releases
urls:
  - url: https://example.com/tool
    as: tools/tool
    headers:
      Authorization: "Bearer ${TEST_GOBAG_TOK}"
`
	mPath := filepath.Join(dir, "gobag.yaml")
	if err := os.WriteFile(mPath, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := Load(mPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	wantPlats := []string{"linux/amd64", "darwin/arm64", "windows/amd64"}
	for i, want := range wantPlats {
		if m.Platforms[i] != want {
			t.Fatalf("platform[%d] = %q, want %q", i, m.Platforms[i], want)
		}
	}
	if len(m.PyPI.Lockfiles) != 1 || len(m.NPM.Lockfiles) != 1 || len(m.Terraform.Lockfiles) != 1 || len(m.Helm.Lockfiles) != 1 {
		t.Fatalf("expected all 4 lockfiles discovered: pypi=%v npm=%v tf=%v helm=%v",
			m.PyPI.Lockfiles, m.NPM.Lockfiles, m.Terraform.Lockfiles, m.Helm.Lockfiles)
	}
	if m.PyPI.Upstream == "" || m.NPM.Upstream == "" {
		t.Fatal("expected default upstream URLs")
	}

	t.Setenv("TEST_GOBAG_TOK", "secret-123")
	hdrs := ExpandEnvHeaders(m.URLs[0].Headers)
	if hdrs["Authorization"] != "Bearer secret-123" {
		t.Fatalf("unexpected expanded header: %+v", hdrs)
	}
	if ExpandEnvHeaders(nil) != nil {
		t.Fatal("expected nil for empty headers")
	}
}

func TestParseErrorsAndDefaults(t *testing.T) {
	if _, err := Parse([]byte("version: 99\n"), ""); err == nil {
		t.Fatal("expected error for unsupported version")
	}
	if _, err := Parse([]byte(":::bad yaml"), ""); err == nil {
		t.Fatal("expected error for invalid yaml")
	}
	m, err := Parse([]byte("{}\n"), "")
	if err != nil {
		t.Fatalf("unexpected error for empty manifest: %v", err)
	}
	if m.Version != 1 || len(m.Platforms) != 1 || m.Platforms[0] != DefaultPlatform() {
		t.Fatalf("unexpected defaults: %+v", m)
	}
}

func TestMatchPlatformFilename(t *testing.T) {
	cases := []struct {
		file string
		plat string
		want bool
	}{
		{"k9s_Linux_amd64.tar.gz", "linux/amd64", true},
		{"k9s_Linux_x86_64.tar.gz", "linux/amd64", true},
		{"k9s_Linux_arm64.tar.gz", "linux/amd64", false},
		{"k9s_Darwin_arm64.tar.gz", "darwin/arm64", true},
		{"tool_macos_universal.tar.gz", "darwin/amd64", true},
		{"tool_Windows_x86_64.zip", "windows/amd64", true},
		{"tool_Linux_x86_64.tar.gz", "linux/386", false},
		{"tool_Linux_i386.tar.gz", "linux/386", true},
		{"checksums.txt", "linux/amd64", false},
		{"k9s_Linux_amd64.tar.gz.sha256", "linux/amd64", false},
		{"k9s_Linux_amd64.tar.gz", "invalid", false},
	}
	for _, tc := range cases {
		if got := MatchPlatformFilename(tc.file, tc.plat); got != tc.want {
			t.Errorf("MatchPlatformFilename(%q, %q) = %v, want %v", tc.file, tc.plat, got, tc.want)
		}
	}
}
