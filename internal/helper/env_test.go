package helper

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/yasn77/gobag/internal/store"
)

func TestBuildToolEnvFormatsAndRun(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	// Seed a mirrored git repo so GIT_CONFIG_* insteadOf is emitted.
	d, sz, _ := st.PutBlob(strings.NewReader("git-bundle"))
	_ = st.UpsertArtifact(&store.Artifact{
		Ecosystem:  "git",
		Name:       "github.com/org/mod",
		Filename:   "repo.pack",
		BlobSHA256: d,
		SizeBytes:  sz,
		ServePath:  "/git/github.com/org/mod.git",
	})

	cfgDir := t.TempDir()
	te, err := BuildToolEnv(EnvOptions{
		Addr:         "127.0.0.1:8080",
		ConfigDir:    cfgDir,
		Store:        st,
		ExistingNoPx: "corp.local,10.0.0.0/8",
	})
	if err != nil {
		t.Fatalf("BuildToolEnv failed: %v", err)
	}
	if te.Vars["UV_DEFAULT_INDEX"] != "http://127.0.0.1:8080/pypi/simple/" {
		t.Fatalf("unexpected UV_DEFAULT_INDEX: %q", te.Vars["UV_DEFAULT_INDEX"])
	}
	if te.Vars["NPM_CONFIG_REPLACE_REGISTRY_HOST"] != "always" {
		t.Fatalf("missing NPM_CONFIG_REPLACE_REGISTRY_HOST")
	}
	if te.Vars["GIT_CONFIG_COUNT"] != "1" || !strings.Contains(te.Vars["GIT_CONFIG_KEY_0"], "/git/github.com/.insteadOf") {
		t.Fatalf("unexpected git config vars: %+v", te.Vars)
	}
	if !strings.Contains(te.Vars["NO_PROXY"], "127.0.0.1") || !strings.Contains(te.Vars["NO_PROXY"], "corp.local") {
		t.Fatalf("unexpected NO_PROXY: %q", te.Vars["NO_PROXY"])
	}
	if _, err := os.Stat(te.TerraformRCPath); err != nil {
		t.Fatalf("terraform.tfrc missing: %v", err)
	}
	if _, err := os.Stat(te.HelmReposPath); err != nil {
		t.Fatalf("helm repos yaml missing: %v", err)
	}

	// HTTPS addr generates network_mirror in terraform.tfrc
	teHTTPS, err := BuildToolEnv(EnvOptions{Addr: "https://gobag.internal:8443", ConfigDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tfrcBytes, _ := os.ReadFile(teHTTPS.TerraformRCPath)
	if !strings.Contains(string(tfrcBytes), "network_mirror") {
		t.Fatalf("expected network_mirror for HTTPS addr, got:\n%s", string(tfrcBytes))
	}

	// Shell export formats (bash, fish, powershell)
	for _, sh := range []string{"bash", "fish", "powershell"} {
		out := FormatExports(sh, te.Vars)
		if !strings.Contains(out, "UV_DEFAULT_INDEX") {
			t.Fatalf("FormatExports(%s) missing UV_DEFAULT_INDEX: %s", sh, out)
		}
	}

	// Setup instructions (single & all)
	if !strings.Contains(SetupInstructions("npm", "http://127.0.0.1:8080", te), "NPM_CONFIG_REGISTRY") {
		t.Fatal("missing npm setup instructions")
	}
	if !strings.Contains(SetupInstructions("all", "http://127.0.0.1:8080", te), "TF_CLI_CONFIG_FILE") {
		t.Fatal("missing all setup instructions")
	}

	// RunCommandOrSubshell with command
	var stdout, stderr bytes.Buffer
	if err := RunCommandOrSubshell(context.Background(), RunOptions{
		Args:   []string{"/bin/sh", "-c", "printf '%s' \"$NPM_CONFIG_REPLACE_REGISTRY_HOST\""},
		Env:    te.Vars,
		Stdout: &stdout,
		Stderr: &stderr,
	}); err != nil {
		t.Fatalf("RunCommandOrSubshell failed: %v stderr=%s", err, stderr.String())
	}
	if stdout.String() != "always" {
		t.Fatalf("expected 'always' from child process, got %q", stdout.String())
	}

	// Subshell launch via /bin/sh reading "exit 0\n" from Stdin + defaultInteractiveShell
	if sh, _ := defaultInteractiveShell("/bin/bash"); sh != "/bin/bash" {
		t.Fatalf("override shell = %q", sh)
	}
	t.Setenv("SHELL", "/bin/sh")
	if sh, _ := defaultInteractiveShell(""); sh != "/bin/sh" {
		t.Fatalf("env SHELL = %q", sh)
	}
	t.Setenv("SHELL", "")
	if sh, _ := defaultInteractiveShell(""); sh == "" {
		t.Fatal("expected non-empty fallback shell")
	}
	var subOut, subErr bytes.Buffer
	if err := RunCommandOrSubshell(context.Background(), RunOptions{
		Env:    te.Vars,
		Shell:  "/bin/sh",
		Stdin:  strings.NewReader("printf '%s' \"$GOBAG_SUBSHELL\"\nexit 0\n"),
		Stdout: &subOut,
		Stderr: &subErr,
	}); err != nil || subOut.String() != "1" {
		t.Fatalf("subshell run failed: out=%q err=%v stderr=%s", subOut.String(), err, subErr.String())
	}
}
