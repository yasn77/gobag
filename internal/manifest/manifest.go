package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest represents a declarative gobag.yaml configuration.
type Manifest struct {
	Version        int                  `yaml:"version"`
	Platforms      []string             `yaml:"platforms,omitempty"`
	Projects       []ProjectRef         `yaml:"projects,omitempty"`
	PyPI           PyPISection          `yaml:"pypi,omitempty"`
	NPM            NPMSection           `yaml:"npm,omitempty"`
	Terraform      TerraformSection     `yaml:"terraform,omitempty"`
	Helm           HelmSection          `yaml:"helm,omitempty"`
	OCI            OCISection           `yaml:"oci,omitempty"`
	Git            GitSection           `yaml:"git,omitempty"`
	GitHubReleases []GitHubReleaseEntry `yaml:"github_releases,omitempty"`
	URLs           []URLEntry           `yaml:"urls,omitempty"`
}

// ProjectRef points to a local directory whose lockfiles should be auto-discovered.
type ProjectRef struct {
	Path string `yaml:"path"`
}

// PyPISection declares Python packages and uv.lock files.
type PyPISection struct {
	Upstream  string   `yaml:"upstream,omitempty"`
	Lockfiles []string `yaml:"lockfiles,omitempty"`
	Packages  []string `yaml:"packages,omitempty"`
}

// NPMSection declares npm packages and package-lock.json files.
type NPMSection struct {
	Upstream  string   `yaml:"upstream,omitempty"`
	Lockfiles []string `yaml:"lockfiles,omitempty"`
	Packages  []string `yaml:"packages,omitempty"`
}

// TerraformSection declares Terraform lockfiles, providers, and registry modules.
type TerraformSection struct {
	Lockfiles []string                `yaml:"lockfiles,omitempty"`
	Providers []TerraformProviderSpec `yaml:"providers,omitempty"`
	Modules   []TerraformModuleSpec   `yaml:"modules,omitempty"`
}

// TerraformProviderSpec identifies a Terraform provider and version.
type TerraformProviderSpec struct {
	Source    string   `yaml:"source"`
	Version   string   `yaml:"version"`
	Platforms []string `yaml:"platforms,omitempty"`
}

// TerraformModuleSpec identifies a Terraform Registry module and version.
type TerraformModuleSpec struct {
	Source  string `yaml:"source"`
	Version string `yaml:"version"`
}

// HelmSection declares Helm charts and Chart.lock files.
type HelmSection struct {
	Lockfiles []string        `yaml:"lockfiles,omitempty"`
	Charts    []HelmChartSpec `yaml:"charts,omitempty"`
}

// HelmChartSpec identifies a Helm chart in an HTTP or OCI repository.
type HelmChartSpec struct {
	Repo    string `yaml:"repo,omitempty"`
	Ref     string `yaml:"ref,omitempty"`
	Name    string `yaml:"name,omitempty"`
	Version string `yaml:"version"`
}

// OCISection declares container images to mirror.
type OCISection struct {
	Images []string `yaml:"images,omitempty"`
}

// GitSection declares Git repositories to mirror for offline Git Smart HTTP.
type GitSection struct {
	Repos []GitRepoSpec `yaml:"repos,omitempty"`
}

// GitRepoSpec identifies a Git repository URL and optional refs/tags.
type GitRepoSpec struct {
	URL  string   `yaml:"url"`
	Refs []string `yaml:"refs,omitempty"`
}

// GitHubReleaseEntry declares a GitHub Release to mirror (latest or specific tag).
type GitHubReleaseEntry struct {
	URL       string   `yaml:"url,omitempty"`
	Repo      string   `yaml:"repo,omitempty"`
	Tag       string   `yaml:"tag,omitempty"`
	Match     []string `yaml:"match,omitempty"`
	Platforms []string `yaml:"platforms,omitempty"`
}

// URLEntry declares a direct URL file/binary download.
type URLEntry struct {
	URL     string            `yaml:"url"`
	As      string            `yaml:"as,omitempty"`
	SHA256  string            `yaml:"sha256,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
}

// Load reads, parses, and validates a gobag.yaml file, resolving relative project/lockfile paths.
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	return Parse(data, filepath.Dir(path))
}

// Parse parses raw YAML bytes into a validated Manifest using baseDir for relative path resolution.
func Parse(data []byte, baseDir string) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse manifest yaml: %w", err)
	}
	if m.Version == 0 {
		m.Version = 1
	}
	if m.Version != 1 {
		return nil, fmt.Errorf("unsupported manifest version %d (expected 1)", m.Version)
	}
	if len(m.Platforms) == 0 {
		m.Platforms = []string{DefaultPlatform()}
	}
	for i, p := range m.Platforms {
		m.Platforms[i] = NormalizePlatform(p)
	}
	if m.PyPI.Upstream == "" {
		m.PyPI.Upstream = "https://pypi.org/simple"
	}
	if m.NPM.Upstream == "" {
		m.NPM.Upstream = "https://registry.npmjs.org"
	}

	resolveList := func(items []string) []string {
		out := make([]string, len(items))
		for i, p := range items {
			out[i] = resolvePath(baseDir, p)
		}
		return out
	}

	m.PyPI.Lockfiles = resolveList(m.PyPI.Lockfiles)
	m.NPM.Lockfiles = resolveList(m.NPM.Lockfiles)
	m.Terraform.Lockfiles = resolveList(m.Terraform.Lockfiles)
	m.Helm.Lockfiles = resolveList(m.Helm.Lockfiles)

	for i := range m.Projects {
		m.Projects[i].Path = resolvePath(baseDir, m.Projects[i].Path)
		m.discoverProject(m.Projects[i].Path)
	}

	return &m, nil
}

func resolvePath(baseDir, p string) string {
	if p == "" || filepath.IsAbs(p) || baseDir == "" {
		return p
	}
	return filepath.Join(baseDir, p)
}

func (m *Manifest) discoverProject(dir string) {
	addUnique := func(list *[]string, candidate string) {
		if _, err := os.Stat(candidate); err != nil {
			return
		}
		for _, existing := range *list {
			if existing == candidate {
				return
			}
		}
		*list = append(*list, candidate)
	}
	addUnique(&m.PyPI.Lockfiles, filepath.Join(dir, "uv.lock"))
	addUnique(&m.NPM.Lockfiles, filepath.Join(dir, "package-lock.json"))
	addUnique(&m.Terraform.Lockfiles, filepath.Join(dir, ".terraform.lock.hcl"))
	addUnique(&m.Helm.Lockfiles, filepath.Join(dir, "Chart.lock"))
}

// DefaultPlatform returns the current host's os/arch string.
func DefaultPlatform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// NormalizePlatform normalizes common OS/arch aliases into Go-style os/arch (e.g. linux/amd64).
func NormalizePlatform(p string) string {
	s := strings.ToLower(strings.TrimSpace(p))
	var osPart, archPart string
	var ok bool
	if strings.Contains(s, "/") {
		osPart, archPart, ok = strings.Cut(s, "/")
	} else {
		osPart, archPart, ok = strings.Cut(s, "_")
	}
	if !ok {
		return s
	}
	switch osPart {
	case "macos", "osx":
		osPart = "darwin"
	case "win", "win32", "win64":
		osPart = "windows"
	}
	switch archPart {
	case "x86_64", "x64":
		archPart = "amd64"
	case "aarch64":
		archPart = "arm64"
	case "i386", "i686", "x86":
		archPart = "386"
	}
	return osPart + "/" + archPart
}

// MatchPlatformFilename reports whether a release asset filename matches a normalized os/arch platform.
func MatchPlatformFilename(filename, platform string) bool {
	p := NormalizePlatform(platform)
	parts := strings.Split(p, "/")
	if len(parts) != 2 {
		return false
	}
	targetOS, targetArch := parts[0], parts[1]
	lower := strings.ToLower(filename)

	// Exclude common metadata / checksum / signature files from binary platform matching.
	for _, skip := range []string{".sha256", ".sha512", ".sig", ".asc", ".sbom", "checksums", "sha256sums", ".pem", ".pub"} {
		if strings.Contains(lower, skip) {
			return false
		}
	}

	osTokens := map[string][]string{
		"linux":   {"linux"},
		"darwin":  {"darwin", "macos", "osx", "apple"},
		"windows": {"windows", "win64", "win32", ".exe", "win_"},
	}
	archTokens := map[string][]string{
		"amd64": {"amd64", "x86_64", "x64", "64bit", "64-bit"},
		"arm64": {"arm64", "aarch64"},
		"386":   {"386", "i386", "i686", "x86", "32bit"},
	}

	osMatched := false
	for _, tok := range osTokens[targetOS] {
		if strings.Contains(lower, tok) {
			osMatched = true
			break
		}
	}
	if !osMatched {
		return false
	}

	// Universal macOS binaries match both darwin/amd64 and darwin/arm64.
	if targetOS == "darwin" && strings.Contains(lower, "universal") {
		return true
	}

	for _, tok := range archTokens[targetArch] {
		if strings.Contains(lower, tok) {
			// Guard against "x86_64" matching "x86" for 386.
			if targetArch == "386" && (strings.Contains(lower, "x86_64") || strings.Contains(lower, "amd64")) {
				continue
			}
			return true
		}
	}
	return false
}

// ExpandEnvHeaders returns a copy of headers with ${VAR} expanded from environment variables.
func ExpandEnvHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = os.ExpandEnv(v)
	}
	return out
}
