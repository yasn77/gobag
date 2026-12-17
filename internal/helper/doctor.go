package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yasn77/gobag/internal/archive"
	"github.com/yasn77/gobag/internal/ui"
)

// CheckStatus represents the result level of a doctor diagnostic check.
type CheckStatus string

const (
	StatusPass CheckStatus = "pass"
	StatusWarn CheckStatus = "warn"
	StatusFail CheckStatus = "fail"
)

// CheckResult describes one diagnostic item produced by Doctor.
type CheckResult struct {
	Category string      `json:"category" yaml:"category"`
	Name     string      `json:"name" yaml:"name"`
	Status   CheckStatus `json:"status" yaml:"status"`
	Detail   string      `json:"detail" yaml:"detail"`
	Hint     string      `json:"hint,omitempty" yaml:"hint,omitempty"`
}

// DoctorReport aggregates all diagnostic checks.
type DoctorReport struct {
	Checks []CheckResult `json:"checks" yaml:"checks"`
	Passed int           `json:"passed" yaml:"passed"`
	Warned int           `json:"warned" yaml:"warned"`
	Failed int           `json:"failed" yaml:"failed"`
}

// DoctorOptions configures what gobag doctor inspects.
type DoctorOptions struct {
	BagPath    string
	ServerAddr string
	HomeDir    string
	WorkDir    string
	Env        func(string) string
	LookPath   func(string) (string, error)
	HTTPClient *http.Client
}

// RunDoctor executes environment, tool, config, bag, and server health checks.
func RunDoctor(ctx context.Context, opts DoctorOptions) DoctorReport {
	getenv := opts.Env
	if getenv == nil {
		getenv = os.Getenv
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	homeDir := opts.HomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	workDir := opts.WorkDir
	if workDir == "" {
		workDir, _ = os.Getwd()
	}

	var report DoctorReport
	add := func(c CheckResult) {
		report.Checks = append(report.Checks, c)
		switch c.Status {
		case StatusPass:
			report.Passed++
		case StatusWarn:
			report.Warned++
		case StatusFail:
			report.Failed++
		}
	}

	// 1. Installed developer CLIs.
	for _, tool := range []string{"uv", "pip", "npm", "pnpm", "terraform", "helm", "git", "docker"} {
		if path, err := lookPath(tool); err == nil {
			add(CheckResult{
				Category: "tools",
				Name:     tool,
				Status:   StatusPass,
				Detail:   "found at " + path,
			})
		} else {
			add(CheckResult{
				Category: "tools",
				Name:     tool,
				Status:   StatusWarn,
				Detail:   "not found on PATH",
				Hint:     fmt.Sprintf("install %s if you use it in this engagement", tool),
			})
		}
	}

	// 2. Proxy hijack check (HTTP_PROXY set without NO_PROXY covering localhost/127.0.0.1).
	httpProxy := firstNonEmpty(getenv("HTTP_PROXY"), getenv("http_proxy"), getenv("HTTPS_PROXY"), getenv("https_proxy"))
	noProxy := firstNonEmpty(getenv("NO_PROXY"), getenv("no_proxy"))
	if httpProxy != "" {
		lowerNo := strings.ToLower(noProxy)
		if !strings.Contains(lowerNo, "127.0.0.1") || !strings.Contains(lowerNo, "localhost") {
			add(CheckResult{
				Category: "network",
				Name:     "localhost proxy bypass",
				Status:   StatusFail,
				Detail:   fmt.Sprintf("proxy %q is set but NO_PROXY=%q may hijack local gobag traffic", httpProxy, noProxy),
				Hint:     "add '127.0.0.1,localhost' to NO_PROXY",
			})
		} else {
			add(CheckResult{
				Category: "network",
				Name:     "localhost proxy bypass",
				Status:   StatusPass,
				Detail:   "NO_PROXY excludes localhost and 127.0.0.1",
			})
		}
	} else {
		add(CheckResult{
			Category: "network",
			Name:     "localhost proxy bypass",
			Status:   StatusPass,
			Detail:   "no conflicting global HTTP(S)_PROXY detected",
		})
	}

	// 3. Tool wiring environment variables.
	envChecks := []struct {
		name string
		key  string
		hint string
	}{
		{"uv index", "UV_DEFAULT_INDEX", "run 'eval \"$(gobag env)\"' or 'gobag run' to wire uv"},
		{"npm registry", "NPM_CONFIG_REGISTRY", "run 'eval \"$(gobag env)\"' or 'gobag run' to wire npm"},
		{"npm lockfile host rewrite", "NPM_CONFIG_REPLACE_REGISTRY_HOST", "set NPM_CONFIG_REPLACE_REGISTRY_HOST=always for offline npm ci"},
		{"terraform CLI config", "TF_CLI_CONFIG_FILE", "run 'gobag setup terraform' or 'gobag run' to wire Terraform"},
		{"helm repository config", "HELM_REPOSITORY_CONFIG", "run 'gobag setup helm' or 'gobag run' to wire Helm"},
	}
	for _, ec := range envChecks {
		val := getenv(ec.key)
		if val != "" {
			add(CheckResult{
				Category: "env",
				Name:     ec.name,
				Status:   StatusPass,
				Detail:   fmt.Sprintf("%s=%s", ec.key, val),
			})
		} else {
			add(CheckResult{
				Category: "env",
				Name:     ec.name,
				Status:   StatusWarn,
				Detail:   ec.key + " is not set",
				Hint:     ec.hint,
			})
		}
	}

	// 4. Conflicting local config files.
	if workDir != "" {
		npmrc := filepath.Join(workDir, ".npmrc")
		if data, err := os.ReadFile(npmrc); err == nil && strings.Contains(string(data), "registry=") {
			add(CheckResult{
				Category: "config",
				Name:     "project .npmrc",
				Status:   StatusWarn,
				Detail:   npmrc + " pins a registry= entry which may override NPM_CONFIG_REGISTRY",
				Hint:     "verify registry in .npmrc or pass --registry during offline npm runs",
			})
		}
	}
	if homeDir != "" {
		tfrc := filepath.Join(homeDir, ".terraformrc")
		if _, err := os.Stat(tfrc); err == nil && getenv("TF_CLI_CONFIG_FILE") == "" {
			add(CheckResult{
				Category: "config",
				Name:     "~/.terraformrc",
				Status:   StatusWarn,
				Detail:   tfrc + " exists and TF_CLI_CONFIG_FILE is unset",
				Hint:     "use 'gobag run' or set TF_CLI_CONFIG_FILE to avoid conflicting provider rules",
			})
		}
	}

	// 5. Bag health & integrity check.
	if opts.BagPath != "" {
		opened, err := archive.OpenBag(opts.BagPath, true, nil)
		if err != nil {
			add(CheckResult{
				Category: "bag",
				Name:     "bag open",
				Status:   StatusFail,
				Detail:   fmt.Sprintf("cannot open %s: %v", opts.BagPath, err),
				Hint:     "check --bag path or run 'gobag sync -f gobag.yaml'",
			})
		} else {
			st, statErr := opened.Store.Stats(3)
			vres, verErr := opened.Store.Verify(nil)
			_ = opened.Close()
			if statErr != nil || verErr != nil {
				add(CheckResult{
					Category: "bag",
					Name:     "bag integrity",
					Status:   StatusFail,
					Detail:   fmt.Sprintf("error inspecting bag: %v %v", statErr, verErr),
				})
			} else if !vres.OK() {
				add(CheckResult{
					Category: "bag",
					Name:     "bag integrity",
					Status:   StatusFail,
					Detail:   fmt.Sprintf("%d missing, %d corrupt blobs", len(vres.MissingBlobs), len(vres.CorruptBlobs)),
					Hint:     "re-run 'gobag sync --refresh' while online to repair missing/corrupt blobs",
				})
			} else {
				kind := "directory"
				if opened.FromArchive {
					kind = "archive"
				}
				add(CheckResult{
					Category: "bag",
					Name:     "bag integrity",
					Status:   StatusPass,
					Detail:   fmt.Sprintf("%s OK (%d artefacts, %s on disk)", kind, st.ArtifactCount, ui.HumanBytes(st.DiskBytes)),
				})
			}
		}
	}

	// 6. Optional running server health probe.
	if opts.ServerAddr != "" {
		base := strings.TrimSuffix(opts.ServerAddr, "/")
		if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			base = "http://" + base
		}
		client := opts.HTTPClient
		if client == nil {
			client = &http.Client{Timeout: 3 * time.Second}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/_gobag/health", nil)
		if err == nil {
			resp, err := client.Do(req)
			if err != nil {
				add(CheckResult{
					Category: "server",
					Name:     "gobag server",
					Status:   StatusFail,
					Detail:   fmt.Sprintf("unreachable at %s: %v", base, err),
					Hint:     "start the server with 'gobag serve --bag <path>'",
				})
			} else {
				var payload map[string]any
				_ = json.NewDecoder(resp.Body).Decode(&payload)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					add(CheckResult{
						Category: "server",
						Name:     "gobag server",
						Status:   StatusPass,
						Detail:   fmt.Sprintf("healthy at %s (mode=%v)", base, payload["mode"]),
					})
				} else {
					add(CheckResult{
						Category: "server",
						Name:     "gobag server",
						Status:   StatusFail,
						Detail:   fmt.Sprintf("HTTP %d from %s/_gobag/health", resp.StatusCode, base),
					})
				}
			}
		}
	}

	return report
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
