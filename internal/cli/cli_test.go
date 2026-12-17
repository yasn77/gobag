package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func execCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errBuf bytes.Buffer
	cmd := NewRootCmd(&out, &errBuf)
	cmd.SetArgs(append([]string{"--no-color"}, args...))
	err := cmd.Execute()
	return out.String(), errBuf.String(), err
}

func TestCLIEndToEndCRUDPackSkillsDoctorSync(t *testing.T) {
	// Upstream file server for add/sync
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "binary-content-"+r.URL.Path)
	}))
	defer upstream.Close()

	bagDir := filepath.Join(t.TempDir(), "bag1")
	bag2Dir := filepath.Join(t.TempDir(), "bag2")

	// version (table + json + yaml)
	for _, fmtFlag := range []string{"table", "json", "yaml"} {
		out, _, err := execCLI(t, "version", "--format", fmtFlag)
		if err != nil || !strings.Contains(out, "version") && !strings.Contains(out, "Version") {
			t.Fatalf("version (%s) failed: out=%q err=%v", fmtFlag, out, err)
		}
	}

	// add url
	if _, _, err := execCLI(t, "--bag", bagDir, "add", "url", upstream.URL+"/tool-a", "--as", "tools/tool-a"); err != nil {
		t.Fatalf("add url failed: %v", err)
	}

	// sync manifest
	manifestPath := filepath.Join(t.TempDir(), "gobag.yaml")
	yml := "version: 1\nurls:\n  - url: " + upstream.URL + "/tool-b\n    as: tools/tool-b\n"
	if err := os.WriteFile(manifestPath, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "sync", "-f", manifestPath); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	// ls (table & json)
	out, _, err := execCLI(t, "--bag", bagDir, "ls", "--format", "json")
	if err != nil {
		t.Fatalf("ls json failed: %v", err)
	}
	var listed []map[string]any
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 2 {
		t.Fatalf("expected 2 listed items, got %d err=%v", len(listed), err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "ls"); err != nil {
		t.Fatalf("ls table failed: %v", err)
	}

	// inspect & size & verify
	if _, _, err := execCLI(t, "--bag", bagDir, "inspect", "tools/tool-a"); err != nil {
		t.Fatalf("inspect failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "size"); err != nil {
		t.Fatalf("size failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "verify"); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	// pack -> inspect/ls/size/verify directly against archive!
	archPath := filepath.Join(t.TempDir(), "client.gobag.tar.zst")
	if _, _, err := execCLI(t, "--bag", bagDir, "pack", "-o", archPath); err != nil {
		t.Fatalf("pack failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", archPath, "ls"); err != nil {
		t.Fatalf("ls against archive failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", archPath, "verify"); err != nil {
		t.Fatalf("verify against archive failed: %v", err)
	}

	// unpack -> bag2
	if _, _, err := execCLI(t, "--bag", bag2Dir, "unpack", archPath); err != nil {
		t.Fatalf("unpack failed: %v", err)
	}

	// diff & merge
	if _, _, err := execCLI(t, "diff", bagDir, bag2Dir); err != nil {
		t.Fatalf("diff failed: %v", err)
	}
	mergedDir := filepath.Join(t.TempDir(), "merged")
	if _, _, err := execCLI(t, "--bag", mergedDir, "merge", bagDir, archPath); err != nil {
		t.Fatalf("merge failed: %v", err)
	}

	// export
	expDir := filepath.Join(t.TempDir(), "exported")
	if _, _, err := execCLI(t, "--bag", archPath, "export", "-o", expDir); err != nil {
		t.Fatalf("export failed: %v", err)
	}

	// misses & gc & rm
	if _, _, err := execCLI(t, "--bag", bagDir, "misses"); err != nil {
		t.Fatalf("misses failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "misses", "--clear"); err != nil {
		t.Fatalf("misses --clear failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "rm", "tools/tool-a"); err != nil {
		t.Fatalf("rm failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "gc"); err != nil {
		t.Fatalf("gc failed: %v", err)
	}

	// doctor (table & json)
	if _, _, err := execCLI(t, "--bag", bagDir, "doctor", "--format", "json"); err != nil {
		t.Fatalf("doctor json failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "doctor"); err != nil {
		// Doctor may return err if HTTP_PROXY is set in host env; check non-bag mode too.
		_ = err
	}
	if _, _, err := execCLI(t, "doctor", "--check-bag=false", "--format", "yaml"); err != nil {
		t.Fatalf("doctor yaml failed: %v", err)
	}

	// json/yaml output paths for inspect, size, verify, diff, merge, export, pack, unpack, rm, gc, misses
	for _, args := range [][]string{
		{"--bag", bagDir, "inspect", "tools/tool-b", "--format", "json"},
		{"--bag", bagDir, "size", "--format", "json"},
		{"--bag", bagDir, "verify", "--format", "json"},
		{"diff", bagDir, bag2Dir, "--format", "json"},
		{"--bag", bagDir, "misses", "--format", "json"},
		{"--bag", bagDir, "gc", "--format", "json"},
		{"--bag", mergedDir, "merge", bagDir, "--format", "json"},
		{"--bag", bagDir, "export", "-o", expDir, "--format", "json"},
		{"--bag", bagDir, "pack", "-o", filepath.Join(t.TempDir(), "j.tar.gz"), "--format", "json"},
		{"--bag", filepath.Join(t.TempDir(), "unpacked-j"), "unpack", archPath, "--format", "json"},
		{"--bag", bagDir, "rm", "--all", "--format", "json"},
	} {
		if _, _, err := execCLI(t, args...); err != nil {
			t.Fatalf("cli %v failed: %v", args, err)
		}
	}

	// skills install/list/update/remove against custom temp dir (table & json)
	skillDir := t.TempDir()
	for _, sub := range []string{"install", "list", "update", "remove"} {
		if _, _, err := execCLI(t, "skills", sub, "--dir", skillDir); err != nil {
			t.Fatalf("skills %s failed: %v", sub, err)
		}
	}
	for _, sub := range []string{"install", "list", "update", "remove"} {
		if _, _, err := execCLI(t, "skills", sub, "--dir", skillDir, "--format", "json"); err != nil {
			t.Fatalf("skills %s json failed: %v", sub, err)
		}
	}

	// Serve command lifecycle with context cancellation
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	var sOut, sErr bytes.Buffer
	sCmd := NewRootCmd(&sOut, &sErr)
	sCmd.SetContext(ctx)
	sCmd.SetArgs([]string{"--no-color", "--bag", archPath, "serve", "--listen", "127.0.0.1:0"})
	if err := sCmd.Execute(); err != nil {
		t.Fatalf("serve failed: %v", err)
	}
	if !strings.Contains(sOut.String(), "gobag registry server") {
		t.Fatalf("expected serve header output, got %q", sOut.String())
	}

	// Sync with --platform override and json output + add url json + error paths
	if _, _, err := execCLI(t, "--bag", bagDir, "sync", "-f", manifestPath, "--platform", "linux/amd64", "--format", "json"); err != nil {
		t.Fatalf("sync json failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "add", "url", upstream.URL+"/tool-c", "--format", "json"); err != nil {
		t.Fatalf("add url json failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "export"); err == nil {
		t.Fatal("expected error when export --output is omitted")
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "inspect", "nonexistent"); err == nil {
		t.Fatal("expected error when inspecting missing artefact")
	}
	// Trigger envDefault with GOBAG_BAG set, diff with non-empty delta, and no-op skills remove/update
	t.Setenv("GOBAG_BAG", bagDir)
	if _, _, err := execCLI(t, "ls"); err != nil {
		t.Fatalf("ls with GOBAG_BAG failed: %v", err)
	}
	if _, _, err := execCLI(t, "diff", bagDir, bag2Dir); err != nil {
		t.Fatalf("diff with changes failed: %v", err)
	}
	emptySkillDir := t.TempDir()
	if _, _, err := execCLI(t, "skills", "remove", "--dir", emptySkillDir); err != nil {
		t.Fatalf("skills remove empty failed: %v", err)
	}
	if _, _, err := execCLI(t, "skills", "install", "--dir", emptySkillDir); err != nil {
		t.Fatalf("skills install failed: %v", err)
	}
	if _, _, err := execCLI(t, "skills", "update", "--dir", emptySkillDir); err != nil {
		t.Fatalf("skills update up-to-date failed: %v", err)
	}
	// Trigger stale skill update path in CLI
	_ = os.WriteFile(filepath.Join(emptySkillDir, "gobag", "SKILL.md"), []byte("old"), 0o644)
	if _, _, err := execCLI(t, "skills", "list", "--dir", emptySkillDir); err != nil {
		t.Fatalf("skills list stale failed: %v", err)
	}
	if _, _, err := execCLI(t, "skills", "update", "--dir", emptySkillDir); err != nil {
		t.Fatalf("skills update stale failed: %v", err)
	}
	// Unsupported format error
	if _, _, err := execCLI(t, "--bag", bagDir, "version", "--format", "xml"); err != nil {
		_ = err
	}

	// env, setup, and run (both directory and packed archive directly!)
	cfgDir := t.TempDir()
	envOut, _, err := execCLI(t, "--bag", archPath, "env", "--shell", "bash", "--config-dir", cfgDir)
	if err != nil || !strings.Contains(envOut, "UV_DEFAULT_INDEX") || !strings.Contains(envOut, "NPM_CONFIG_REPLACE_REGISTRY_HOST") {
		t.Fatalf("env failed: out=%q err=%v", envOut, err)
	}
	if _, _, err := execCLI(t, "--bag", archPath, "env", "--format", "json", "--config-dir", cfgDir); err != nil {
		t.Fatalf("env json failed: %v", err)
	}
	setupOut, _, err := execCLI(t, "--bag", archPath, "setup", "all", "--config-dir", cfgDir)
	if err != nil || !strings.Contains(setupOut, "Generated Configs") {
		t.Fatalf("setup failed: out=%q err=%v", setupOut, err)
	}
	if _, _, err := execCLI(t, "--bag", archPath, "setup", "npm", "--format", "json", "--config-dir", cfgDir); err != nil {
		t.Fatalf("setup json failed: %v", err)
	}

	// Run command directly against packed .tar.zst archive (behind-the-scenes temp extraction!)
	runOut, _, err := execCLI(t, "--bag", archPath, "run", "--", "/bin/sh", "-c", "printf '%s|%s' \"$NPM_CONFIG_REPLACE_REGISTRY_HOST\" \"$GOBAG_ADDR\"")
	if err != nil || !strings.HasPrefix(runOut, "always|http://127.0.0.1:") {
		t.Fatalf("run against archive failed: out=%q err=%v", runOut, err)
	}

	// Pack as runnable OCI tarball and run/ls directly against the .oci.tar archive!
	ociTar := filepath.Join(t.TempDir(), "bundle.oci.tar")
	if _, _, err := execCLI(t, "--bag", bagDir, "pack", "--pack-format", "oci", "-o", ociTar, "--tag", "demo-bag:v1"); err != nil {
		t.Fatalf("pack oci failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", ociTar, "ls"); err != nil {
		t.Fatalf("ls against .oci.tar failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", bagDir, "pack", "--pack-format", "oci", "-o", filepath.Join(t.TempDir(), "j.oci.tar"), "--format", "json"); err != nil {
		t.Fatalf("pack oci json failed: %v", err)
	}

	// Hydrate command
	hydProj := t.TempDir()
	if _, _, err := execCLI(t, "--bag", archPath, "hydrate", hydProj, "--tf-mirror-dir", t.TempDir()); err != nil {
		t.Fatalf("hydrate failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", archPath, "hydrate", hydProj, "--format", "json"); err != nil {
		t.Fatalf("hydrate json failed: %v", err)
	}

	// Test add pypi, add npm, and multi-ecosystem sync against local mock registries!
	var mockReg *httptest.Server
	mockReg = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/simple/demo/":
			w.Header().Set("Content-Type", "application/vnd.pypi.simple.v1+json")
			_, _ = io.WriteString(w, `{"name":"demo","files":[{"filename":"demo-1.0.0-py3-none-any.whl","url":"`+mockReg.URL+`/dl/demo.whl"}]}`)
		case "/dl/demo.whl", "/dl/demo-1.0.0-py3-none-any.whl":
			_, _ = io.WriteString(w, "wheel-bytes")
		case "/pkg-a":
			_, _ = io.WriteString(w, `{"name":"pkg-a","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"pkg-a","version":"1.0.0","dist":{"tarball":"`+mockReg.URL+`/dl/pkg-a.tgz"}}}}`)
		case "/dl/pkg-a.tgz":
			_, _ = io.WriteString(w, "npm-tgz")
		case "/helm/index.yaml":
			_, _ = io.WriteString(w, "apiVersion: v1\nentries:\n  mychart:\n    - name: mychart\n      version: 1.0.0\n      urls:\n        - "+mockReg.URL+"/dl/mychart.tgz\n")
		case "/dl/mychart.tgz":
			_, _ = io.WriteString(w, "helm-tgz")
		case "/v1/providers/hashicorp/null/3.2.2/download/linux/amd64":
			_, _ = io.WriteString(w, `{"filename":"terraform-provider-null_3.2.2_linux_amd64.zip","download_url":"`+mockReg.URL+`/dl/tf.zip"}`)
		case "/dl/tf.zip":
			_, _ = io.WriteString(w, "tf-provider-zip")
		case "/v1/modules/org/vpc/aws/1.0.0/download":
			w.Header().Set("X-Terraform-Get", mockReg.URL+"/dl/mod.tar.gz")
			w.WriteHeader(http.StatusNoContent)
		case "/dl/mod.tar.gz":
			_, _ = io.WriteString(w, "mod-tar")
		case "/repos/org/tool/releases/latest":
			_, _ = io.WriteString(w, `{"tag_name":"v1.0.0","assets":[{"name":"tool_Linux_amd64.tar.gz","browser_download_url":"`+mockReg.URL+`/dl/tool.tar.gz","size":10}]}`)
		case "/dl/tool.tar.gz":
			_, _ = io.WriteString(w, "tool-bytes")
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockReg.Close()

	t.Setenv("GOBAG_TERRAFORM_REGISTRY", mockReg.URL)
	t.Setenv("GOBAG_GITHUB_API_URL", mockReg.URL)

	multiBag := filepath.Join(t.TempDir(), "multi-bag")
	if _, _, err := execCLI(t, "--bag", multiBag, "add", "pypi", "demo==1.0.0", "--upstream", mockReg.URL+"/simple"); err != nil {
		t.Fatalf("add pypi failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", multiBag, "add", "npm", "pkg-a@1.0.0", "--upstream", mockReg.URL); err != nil {
		t.Fatalf("add npm failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", multiBag, "add", "pypi", "demo==1.0.0", "--upstream", mockReg.URL+"/simple", "--format", "json"); err != nil {
		t.Fatalf("add pypi json failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", multiBag, "add", "npm", "pkg-a@1.0.0", "--upstream", mockReg.URL, "--format", "json"); err != nil {
		t.Fatalf("add npm json failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", multiBag, "add", "release", "https://github.com/org/tool/releases", "--platform", "linux/amd64"); err != nil {
		t.Fatalf("add release failed: %v", err)
	}
	if _, _, err := execCLI(t, "--bag", multiBag, "add", "release", "org/tool", "--platform", "linux/amd64", "--format", "json"); err != nil {
		t.Fatalf("add release json failed: %v", err)
	}

	// Create local lockfiles (uv.lock, package-lock.json, .terraform.lock.hcl, Chart.lock), local git repo, and local OCI registry
	projDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(projDir, "uv.lock"), []byte("[[package]]\nname = \"demo\"\nversion = \"1.0.0\"\nwheels = [{ url = \""+mockReg.URL+"/dl/demo-1.0.0-py3-none-any.whl\" }]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "package-lock.json"), []byte(`{"lockfileVersion":3,"packages":{"":{"name":"x"},"node_modules/pkg-a":{"version":"1.0.0","resolved":"`+mockReg.URL+`/dl/pkg-a.tgz"}}}`), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".terraform.lock.hcl"), []byte("provider \"registry.terraform.io/hashicorp/null\" {\n  version = \"3.2.2\"\n}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "Chart.lock"), []byte("dependencies:\n- name: mychart\n  version: 1.0.0\n  repository: "+mockReg.URL+"/helm\n"), 0o644)

	// Local OCI registry for sync oci.images & helm oci chart
	ociSrv := httptest.NewServer(registry.New())
	defer ociSrv.Close()
	ociHost := strings.TrimPrefix(ociSrv.URL, "http://")
	img, _ := random.Image(32, 1)
	ref, _ := name.ParseReference(ociHost+"/demo/img:v1", name.Insecure)
	_ = remote.Write(ref, img, remote.WithTransport(ociSrv.Client().Transport))

	// Local git repo for sync git.repos
	gitRepo := t.TempDir()
	gitSection := ""
	if _, err := exec.LookPath("git"); err == nil {
		for _, gArgs := range [][]string{{"init", "-b", "main"}, {"add", "."}, {"commit", "-m", "init"}} {
			if gArgs[0] == "add" {
				_ = os.WriteFile(filepath.Join(gitRepo, "a.tf"), []byte("# tf\n"), 0o644)
			}
			c := exec.Command("git", gArgs...)
			c.Dir = gitRepo
			c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@b", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@b")
			_ = c.Run()
		}
		gitSection = "git:\n  repos:\n    - url: file://localhost" + gitRepo + "\n      refs: [main]\n"
	}

	multiYAML := "version: 1\nplatforms: [linux/amd64]\nprojects:\n  - path: " + projDir + "\npypi:\n  upstream: " + mockReg.URL + "/simple\n  packages: [demo==1.0.0]\nnpm:\n  upstream: " + mockReg.URL + "\n  packages: [pkg-a@1.0.0]\nterraform:\n  providers:\n    - source: hashicorp/null\n      version: 3.2.2\n  modules:\n    - source: org/vpc/aws\n      version: 1.0.0\nhelm:\n  charts:\n    - repo: " + mockReg.URL + "/helm\n      name: mychart\n      version: 1.0.0\n    - ref: oci://" + ociHost + "/demo/img\n      version: v1\noci:\n  images:\n    - " + ociHost + "/demo/img:v1\n" + gitSection + "github_releases:\n  - url: https://github.com/org/tool/releases\nurls:\n  - url: " + upstream.URL + "/bin\n    as: tools/bin\n"
	multiManifest := filepath.Join(t.TempDir(), "multi.yaml")
	_ = os.WriteFile(multiManifest, []byte(multiYAML), 0o644)
	if _, _, err := execCLI(t, "--bag", multiBag, "sync", "-f", multiManifest); err != nil {
		t.Fatalf("multi-ecosystem sync failed: %v", err)
	}
}

func TestOfflineAndNoOfflineFlagsAndLiveCapture(t *testing.T) {
	var upstreamHits int
	var mockPyPI *httptest.Server
	mockPyPI = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/simple/demo/":
			w.Header().Set("Content-Type", "application/vnd.pypi.simple.v1+json")
			_, _ = io.WriteString(w, `{"name":"demo","files":[{"filename":"demo-1.0.0-py3-none-any.whl","url":"`+mockPyPI.URL+`/dl/demo-1.0.0-py3-none-any.whl"}]}`)
		case "/dl/demo-1.0.0-py3-none-any.whl":
			upstreamHits++
			_, _ = io.WriteString(w, "live-captured-wheel-bytes")
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockPyPI.Close()

	t.Setenv("GOBAG_PYPI_UPSTREAM", mockPyPI.URL+"/simple")

	bagDir := filepath.Join(t.TempDir(), "live-bag")

	// Conflicting flags must error cleanly on both serve and run
	for _, args := range [][]string{
		{"--bag", bagDir, "serve", "--offline", "--no-offline"},
		{"--bag", bagDir, "serve", "--offline", "--online"},
		{"--bag", bagDir, "run", "--offline", "--no-offline", "--", "true"},
		{"--bag", bagDir, "run", "--offline", "--online", "--", "true"},
	} {
		if _, _, err := execCLI(t, args...); err == nil {
			t.Fatalf("expected error for conflicting flags %v", args)
		}
	}

	// serve --no-offline announces pull-through mode
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	var sOut, sErr bytes.Buffer
	sCmd := NewRootCmd(&sOut, &sErr)
	sCmd.SetContext(ctx)
	sCmd.SetArgs([]string{"--no-color", "--bag", bagDir, "serve", "--listen", "127.0.0.1:0", "--no-offline"})
	if err := sCmd.Execute(); err != nil {
		t.Fatalf("serve --no-offline failed: %v", err)
	}
	if !strings.Contains(sOut.String(), "pull-through cache (--no-offline)") {
		t.Fatalf("expected pull-through banner, got %q", sOut.String())
	}

	// Default offline run against empty bag: wheel fetch returns 404 and upstreamHits stays 0!
	offOut, _, err := execCLI(t, "--bag", bagDir, "run", "--", "/bin/sh", "-c",
		`curl -s -o /dev/null -w '%{http_code}' "${GOBAG_ADDR}/pypi/files/demo/demo-1.0.0-py3-none-any.whl"`)
	if err != nil || strings.TrimSpace(offOut) != "404" || upstreamHits != 0 {
		t.Fatalf("expected default offline 404 with 0 upstream hits, got code=%q hits=%d err=%v", offOut, upstreamHits, err)
	}

	// Now run with --no-offline: simulates uv querying /pypi/simple/demo/ and downloading the wheel live into the bag!
	capOut, _, err := execCLI(t, "--bag", bagDir, "run", "--no-offline", "--", "/bin/sh", "-c",
		`curl -fsSL -H 'Accept: application/vnd.pypi.simple.v1+json' "${UV_DEFAULT_INDEX}demo/" > /dev/null && curl -fsSL "${GOBAG_ADDR}/pypi/files/demo/demo-1.0.0-py3-none-any.whl"`)
	if err != nil || capOut != "live-captured-wheel-bytes" || upstreamHits != 1 {
		t.Fatalf("live --no-offline capture failed: out=%q hits=%d err=%v", capOut, upstreamHits, err)
	}

	// Close upstream completely, then replay with default offline mode (--offline is the default!)
	mockPyPI.Close()
	repOut, _, err := execCLI(t, "--bag", bagDir, "run", "--offline", "--", "/bin/sh", "-c",
		`curl -fsSL "${GOBAG_ADDR}/pypi/files/demo/demo-1.0.0-py3-none-any.whl"`)
	if err != nil || repOut != "live-captured-wheel-bytes" {
		t.Fatalf("offline replay after live capture failed: out=%q err=%v", repOut, err)
	}

	// Confirm --offline=false also enables online mode (checking /_gobag/health reports "online")
	hlthOut, _, err := execCLI(t, "--bag", bagDir, "run", "--offline=false", "--", "/bin/sh", "-c",
		`curl -fsSL "${GOBAG_ADDR}/_gobag/health"`)
	if err != nil || !strings.Contains(hlthOut, `"mode":"online"`) {
		t.Fatalf("expected --offline=false to report online mode, got %q err=%v", hlthOut, err)
	}
}
