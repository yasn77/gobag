package helper

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/yasn77/gobag/internal/store"
)

// EnvOptions configures environment generation for developer tools.
type EnvOptions struct {
	Addr         string // e.g. http://127.0.0.1:8080
	ConfigDir    string // directory where generated config files (terraform.tfrc, helm repos) are placed
	Store        *store.Store
	TFFSMirror   string // optional local filesystem mirror directory for Terraform providers
	ExistingNoPx string // existing NO_PROXY value to preserve
}

// ToolEnv holds generated environment variables and generated config file paths.
type ToolEnv struct {
	Vars            map[string]string
	TerraformRCPath string
	HelmReposPath   string
	HelmCacheDir    string
}

// BuildToolEnv generates tool config files in opts.ConfigDir and returns all environment variables.
func BuildToolEnv(opts EnvOptions) (*ToolEnv, error) {
	base := strings.TrimSuffix(opts.Addr, "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}

	cfgDir := opts.ConfigDir
	if cfgDir == "" {
		var err error
		cfgDir, err = os.MkdirTemp("", "gobag-env-*")
		if err != nil {
			return nil, fmt.Errorf("create config dir: %w", err)
		}
	} else if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}

	vars := map[string]string{
		"GOBAG_ADDR":                       base,
		"UV_DEFAULT_INDEX":                 base + "/pypi/simple/",
		"PIP_INDEX_URL":                    base + "/pypi/simple/",
		"NPM_CONFIG_REGISTRY":              base + "/npm/",
		"NPM_CONFIG_REPLACE_REGISTRY_HOST": "always",
		"YARN_NPM_REGISTRY_SERVER":         base + "/npm/",
		"YARN_REGISTRY":                    base + "/npm/",
		"NO_PROXY":                         mergeNoProxy(opts.ExistingNoPx),
		"no_proxy":                         mergeNoProxy(opts.ExistingNoPx),
	}

	te := &ToolEnv{Vars: vars}

	// Write Terraform CLI config (prefers local filesystem_mirror over HTTPS network_mirror).
	tfrcPath := filepath.Join(cfgDir, "terraform.tfrc")
	var tfrcContent string
	if opts.TFFSMirror != "" {
		tfrcContent = fmt.Sprintf(`provider_installation {
  filesystem_mirror {
    path    = %q
    include = ["*/*"]
  }
}
`, filepath.ToSlash(opts.TFFSMirror))
	} else if strings.HasPrefix(base, "https://") {
		tfrcContent = fmt.Sprintf(`provider_installation {
  network_mirror {
    url = "%s/terraform/"
  }
}
`, base)
	} else {
		// Default local filesystem mirror directory inside cfgDir.
		fsMirror := filepath.Join(cfgDir, "tf-mirror")
		_ = os.MkdirAll(fsMirror, 0o755)
		tfrcContent = fmt.Sprintf(`provider_installation {
  filesystem_mirror {
    path    = %q
    include = ["*/*"]
  }
}
`, filepath.ToSlash(fsMirror))
	}
	if err := os.WriteFile(tfrcPath, []byte(tfrcContent), 0o644); err != nil {
		return nil, fmt.Errorf("write terraform.tfrc: %w", err)
	}
	te.TerraformRCPath = tfrcPath
	vars["TF_CLI_CONFIG_FILE"] = tfrcPath

	// Write Helm repository config and cache dir.
	helmCache := filepath.Join(cfgDir, "helm-cache")
	_ = os.MkdirAll(helmCache, 0o755)
	helmReposPath := filepath.Join(cfgDir, "helm-repositories.yaml")
	helmRepos := fmt.Sprintf("apiVersion: \"\"\ngenerated: \"2026-01-01T00:00:00Z\"\nrepositories:\n- name: gobag\n  url: %s/helm/\n", base)
	if err := os.WriteFile(helmReposPath, []byte(helmRepos), 0o644); err != nil {
		return nil, fmt.Errorf("write helm repositories.yaml: %w", err)
	}
	te.HelmReposPath = helmReposPath
	te.HelmCacheDir = helmCache
	vars["HELM_REPOSITORY_CONFIG"] = helmReposPath
	vars["HELM_REPOSITORY_CACHE"] = helmCache

	// Inject Git insteadOf rules ONLY for public Git hosts actually mirrored in the bag.
	if opts.Store != nil {
		gitHosts := discoverMirroredGitHosts(opts.Store)
		if len(gitHosts) > 0 {
			vars["GIT_CONFIG_COUNT"] = fmt.Sprintf("%d", len(gitHosts))
			for i, host := range gitHosts {
				vars[fmt.Sprintf("GIT_CONFIG_KEY_%d", i)] = fmt.Sprintf("url.%s/git/%s/.insteadOf", base, host)
				vars[fmt.Sprintf("GIT_CONFIG_VALUE_%d", i)] = fmt.Sprintf("https://%s/", host)
			}
		}
	}

	return te, nil
}

func discoverMirroredGitHosts(st *store.Store) []string {
	items, err := st.List(store.ListFilter{Ecosystem: "git"})
	if err != nil || len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	for _, it := range items {
		// ServePath format: /git/<host>/<owner>/<repo>.git
		trimmed := strings.TrimPrefix(it.ServePath, "/git/")
		host, _, ok := strings.Cut(trimmed, "/")
		if ok && host != "" {
			seen[host] = struct{}{}
		}
	}
	hosts := make([]string, 0, len(seen))
	for h := range seen {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	return hosts
}

func mergeNoProxy(existing string) string {
	parts := []string{"127.0.0.1", "localhost", "::1"}
	seen := map[string]struct{}{
		"127.0.0.1": {},
		"localhost": {},
		"::1":       {},
	}
	for _, item := range strings.Split(existing, ",") {
		trim := strings.TrimSpace(item)
		if trim == "" {
			continue
		}
		if _, ok := seen[strings.ToLower(trim)]; !ok {
			seen[strings.ToLower(trim)] = struct{}{}
			parts = append(parts, trim)
		}
	}
	return strings.Join(parts, ",")
}

// FormatExports formats env vars for bash/zsh, fish, or powershell.
func FormatExports(shell string, vars map[string]string) string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	sh := strings.ToLower(strings.TrimSpace(shell))
	if sh == "" {
		if runtime.GOOS == "windows" {
			sh = "powershell"
		} else {
			sh = "bash"
		}
	}

	var b strings.Builder
	for _, k := range keys {
		v := vars[k]
		switch sh {
		case "fish":
			fmt.Fprintf(&b, "set -gx %s %q\n", k, v)
		case "powershell", "pwsh":
			escaped := strings.ReplaceAll(v, "'", "''")
			fmt.Fprintf(&b, "$env:%s = '%s'\n", k, escaped)
		default:
			escaped := strings.ReplaceAll(v, "'", "'\\''")
			fmt.Fprintf(&b, "export %s='%s'\n", k, escaped)
		}
	}
	return b.String()
}

// SetupInstructions returns human-friendly setup guidance for one or all developer tools.
func SetupInstructions(tool, addr string, te *ToolEnv) string {
	base := strings.TrimSuffix(addr, "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	sections := map[string]string{
		"uv":        fmt.Sprintf("# uv / pip\nexport UV_DEFAULT_INDEX='%s/pypi/simple/'\nexport PIP_INDEX_URL='%s/pypi/simple/'\n", base, base),
		"npm":       fmt.Sprintf("# npm / pnpm / yarn\nexport NPM_CONFIG_REGISTRY='%s/npm/'\nexport NPM_CONFIG_REPLACE_REGISTRY_HOST='always'\nexport YARN_NPM_REGISTRY_SERVER='%s/npm/'\n", base, base),
		"terraform": fmt.Sprintf("# Terraform\nexport TF_CLI_CONFIG_FILE='%s'\n", te.TerraformRCPath),
		"helm":      fmt.Sprintf("# Helm\nexport HELM_REPOSITORY_CONFIG='%s'\nexport HELM_REPOSITORY_CACHE='%s'\n", te.HelmReposPath, te.HelmCacheDir),
		"git":       "# Git (automatic via GIT_CONFIG_* when git repos exist in the bag)\n# Run 'eval \"$(gobag env)\"' or 'gobag run' to activate.\n",
	}
	t := strings.ToLower(strings.TrimSpace(tool))
	if t != "" && t != "all" {
		if sec, ok := sections[t]; ok {
			return sec
		}
	}
	var b strings.Builder
	for _, k := range []string{"uv", "npm", "terraform", "helm", "git"} {
		b.WriteString(sections[k])
		b.WriteString("\n")
	}
	return b.String()
}

// RunOptions configures executing a command or interactive subshell with gobag wired in.
type RunOptions struct {
	Args   []string
	Env    map[string]string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Shell  string
}

// RunCommandOrSubshell runs opts.Args, or launches an interactive subshell when opts.Args is empty.
func RunCommandOrSubshell(ctx context.Context, opts RunOptions) error {
	env := os.Environ()
	for k, v := range opts.Env {
		env = append(env, k+"="+v)
	}

	var name string
	var cmdArgs []string
	if len(opts.Args) > 0 {
		name = opts.Args[0]
		cmdArgs = opts.Args[1:]
	} else {
		name, cmdArgs = defaultInteractiveShell(opts.Shell)
		env = append(env, "GOBAG_SUBSHELL=1")
	}

	cmd := exec.CommandContext(ctx, name, cmdArgs...)
	cmd.Env = env
	cmd.Stdin = opts.Stdin
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	return cmd.Run()
}

func defaultInteractiveShell(override string) (string, []string) {
	if override != "" {
		return override, nil
	}
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("pwsh"); err == nil {
			return p, []string{"-NoLogo"}
		}
		if p, err := exec.LookPath("powershell"); err == nil {
			return p, []string{"-NoLogo"}
		}
		return "cmd.exe", nil
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh, nil
	}
	return "/bin/sh", nil
}
