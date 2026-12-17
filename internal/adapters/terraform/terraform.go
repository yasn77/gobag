package terraform

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const (
	EcosystemProvider = "terraform"
	EcosystemModule   = "terraform_module"
	DefaultRegistry   = "https://registry.terraform.io"
	DefaultHostname   = "registry.terraform.io"
)

// Adapter serves the Terraform Provider Network Mirror Protocol under /terraform/.
type Adapter struct {
	Client      *http.Client
	RegistryURL string // optional override; falls back to GOBAG_TERRAFORM_REGISTRY or https://<hostname>

	pullMu    sync.Mutex
	pullLocks map[string]*sync.Mutex
}

// NewAdapter constructs the Terraform Provider Network Mirror adapter.
func NewAdapter() *Adapter {
	return &Adapter{pullLocks: make(map[string]*sync.Mutex)}
}

func (a *Adapter) Ecosystem() string { return EcosystemProvider }
func (a *Adapter) Prefix() string    { return "/terraform/" }

func (a *Adapter) httpClient() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return http.DefaultClient
}

func (a *Adapter) resolveRegistryURL(hostname string) string {
	if a.RegistryURL != "" {
		return strings.TrimSuffix(a.RegistryURL, "/")
	}
	if envURL := strings.TrimSuffix(os.Getenv("GOBAG_TERRAFORM_REGISTRY"), "/"); envURL != "" {
		return envURL
	}
	if hostname == "" || hostname == DefaultHostname {
		return DefaultRegistry
	}
	return "https://" + hostname
}

func (a *Adapter) lockPath(servePath string) *sync.Mutex {
	a.pullMu.Lock()
	defer a.pullMu.Unlock()
	if a.pullLocks == nil {
		a.pullLocks = make(map[string]*sync.Mutex)
	}
	m, ok := a.pullLocks[servePath]
	if !ok {
		m = &sync.Mutex{}
		a.pullLocks[servePath] = m
	}
	return m
}

type tfProviderVersionsResp struct {
	Versions []struct {
		Version   string `json:"version"`
		Platforms []struct {
			OS   string `json:"os"`
			Arch string `json:"arch"`
		} `json:"platforms"`
	} `json:"versions"`
}

func (a *Adapter) fetchUpstreamVersions(ctx context.Context, hostname, ns, ptype string) (*tfProviderVersionsResp, error) {
	apiURL := fmt.Sprintf("%s/v1/providers/%s/%s/versions", a.resolveRegistryURL(hostname), ns, ptype)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("terraform registry %s returned HTTP %d", apiURL, resp.StatusCode)
	}
	var doc tfProviderVersionsResp
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func parseProviderZipFilename(filename, ptype string) (ver, plat string, ok bool) {
	if !strings.HasSuffix(filename, ".zip") {
		return "", "", false
	}
	stem := strings.TrimSuffix(filename, ".zip")
	prefix := "terraform-provider-" + ptype + "_"
	rest, found := strings.CutPrefix(stem, prefix)
	if !found {
		return "", "", false
	}
	parts := strings.Split(rest, "_")
	if len(parts) < 3 {
		return "", "", false
	}
	arch := parts[len(parts)-1]
	goOS := parts[len(parts)-2]
	ver = strings.Join(parts[:len(parts)-2], "_")
	if ver == "" || goOS == "" || arch == "" {
		return "", "", false
	}
	return ver, manifest.NormalizePlatform(goOS + "/" + arch), true
}

func (a *Adapter) Handler(st *store.Store, online bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		trimmed := strings.TrimPrefix(r.URL.Path, "/terraform/")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) < 4 {
			server.WriteMiss(w, EcosystemProvider, r.URL.Path)
			return
		}
		hostname, namespace, ptype, leaf := parts[0], parts[1], parts[2], parts[3]
		providerName := fmt.Sprintf("%s/%s/%s", hostname, namespace, ptype)

		switch {
		case leaf == "index.json":
			versions := make(map[string]map[string]any)
			if items, err := st.List(store.ListFilter{Ecosystem: EcosystemProvider, Name: providerName}); err == nil {
				for _, it := range items {
					versions[it.Version] = map[string]any{}
				}
			}
			if online {
				if doc, err := a.fetchUpstreamVersions(r.Context(), hostname, namespace, ptype); err == nil {
					for _, v := range doc.Versions {
						if v.Version != "" {
							versions[v.Version] = map[string]any{}
						}
					}
				}
			}
			if len(versions) == 0 {
				server.WriteMiss(w, EcosystemProvider, r.URL.Path)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"versions": versions})

		case strings.HasSuffix(leaf, ".json"):
			ver := strings.TrimSuffix(leaf, ".json")
			items, err := st.List(store.ListFilter{Ecosystem: EcosystemProvider, Name: providerName})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			archives := make(map[string]map[string]any)
			for _, it := range items {
				if it.Version != ver {
					continue
				}
				osArch := strings.ReplaceAll(it.Platform, "/", "_")
				archives[osArch] = map[string]any{
					"url": it.Filename,
				}
			}
			if online {
				if doc, upErr := a.fetchUpstreamVersions(r.Context(), hostname, namespace, ptype); upErr == nil {
					for _, v := range doc.Versions {
						if v.Version != ver {
							continue
						}
						for _, p := range v.Platforms {
							osArch := p.OS + "_" + p.Arch
							if _, exists := archives[osArch]; !exists {
								archives[osArch] = map[string]any{
									"url": fmt.Sprintf("terraform-provider-%s_%s_%s_%s.zip", ptype, ver, p.OS, p.Arch),
								}
							}
						}
					}
				}
			}
			if len(archives) == 0 {
				server.WriteMiss(w, EcosystemProvider, r.URL.Path)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"archives": archives})

		default:
			if art, err := st.FindByServePath(r.URL.Path); err == nil {
				server.ServeArtifactBlob(w, r, st, art)
				return
			}
			if !online {
				server.WriteMiss(w, EcosystemProvider, r.URL.Path)
				return
			}
			pl := a.lockPath(r.URL.Path)
			pl.Lock()
			defer pl.Unlock()

			if art, err := st.FindByServePath(r.URL.Path); err == nil {
				server.ServeArtifactBlob(w, r, st, art)
				return
			}
			ver, plat, ok := parseProviderZipFilename(leaf, ptype)
			if !ok {
				server.WriteMiss(w, EcosystemProvider, r.URL.Path)
				return
			}
			pulled, err := PullProvider(r.Context(), st, PullProviderOptions{
				Client:      a.httpClient(),
				RegistryURL: a.resolveRegistryURL(hostname),
				Source:      providerName,
				Version:     ver,
				Platforms:   []string{plat},
			})
			if err != nil || len(pulled) == 0 {
				http.Error(w, fmt.Sprintf("pull-through terraform provider failed: %v", err), http.StatusBadGateway)
				return
			}
			art, err := st.FindByServePath(r.URL.Path)
			if err != nil {
				art = pulled[0]
			}
			server.ServePulledArtifactBlob(w, r, st, art)
		}
	})
}

// PullProviderOptions configures pulling Terraform provider zips for one or more platforms.
type PullProviderOptions struct {
	Client      *http.Client
	RegistryURL string // defaults to https://registry.terraform.io
	Source      string // e.g. "hashicorp/aws" or "registry.terraform.io/hashicorp/aws"
	Version     string
	Platforms   []string
	Refresh     bool
	WrapRead    func(r io.Reader, total int64, label string) io.Reader
}

// NormalizeProviderSource returns (hostname, namespace, type).
func NormalizeProviderSource(source string) (string, string, string, error) {
	parts := strings.Split(strings.Trim(strings.TrimSpace(source), "/"), "/")
	switch len(parts) {
	case 2:
		return DefaultHostname, parts[0], parts[1], nil
	case 3:
		return parts[0], parts[1], parts[2], nil
	default:
		return "", "", "", fmt.Errorf("invalid terraform provider source %q", source)
	}
}

type tfProviderDownloadResp struct {
	Filename    string `json:"filename"`
	DownloadURL string `json:"download_url"`
	Shasum      string `json:"shasum"`
}

// PullProvider downloads a Terraform provider zip for each platform in opts.Platforms.
func PullProvider(ctx context.Context, st *store.Store, opts PullProviderOptions) ([]*store.Artifact, error) {
	host, ns, ptype, err := NormalizeProviderSource(opts.Source)
	if err != nil {
		return nil, err
	}
	if opts.Version == "" {
		return nil, fmt.Errorf("terraform provider %s requires an explicit version", opts.Source)
	}
	regURL := strings.TrimSuffix(opts.RegistryURL, "/")
	if regURL == "" {
		regURL = strings.TrimSuffix(os.Getenv("GOBAG_TERRAFORM_REGISTRY"), "/")
	}
	if regURL == "" {
		regURL = DefaultRegistry
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}
	platforms := opts.Platforms
	if len(platforms) == 0 {
		platforms = []string{manifest.DefaultPlatform()}
	}

	providerName := fmt.Sprintf("%s/%s/%s", host, ns, ptype)
	var out []*store.Artifact
	for _, plat := range platforms {
		np := manifest.NormalizePlatform(plat)
		goOS, goArch, ok := strings.Cut(np, "/")
		if !ok {
			continue
		}

		apiURL := fmt.Sprintf("%s/v1/providers/%s/%s/%s/download/%s/%s", regURL, ns, ptype, opts.Version, goOS, goArch)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return out, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return out, fmt.Errorf("query terraform registry %s: %w", apiURL, err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return out, fmt.Errorf("terraform registry %s returned HTTP %d", apiURL, resp.StatusCode)
		}
		var dl tfProviderDownloadResp
		decErr := json.NewDecoder(resp.Body).Decode(&dl)
		_ = resp.Body.Close()
		if decErr != nil {
			return out, fmt.Errorf("decode provider download metadata: %w", decErr)
		}
		if dl.Filename == "" {
			dl.Filename = fmt.Sprintf("terraform-provider-%s_%s_%s_%s.zip", ptype, opts.Version, goOS, goArch)
		}
		servePath := fmt.Sprintf("/terraform/%s/%s/%s/%s", host, ns, ptype, dl.Filename)
		if !opts.Refresh {
			if existing, err := st.FindByServePath(servePath); err == nil {
				out = append(out, existing)
				continue
			}
		}

		dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dl.DownloadURL, nil)
		if err != nil {
			return out, err
		}
		dlResp, err := client.Do(dlReq)
		if err != nil {
			return out, fmt.Errorf("download provider %s: %w", dl.Filename, err)
		}
		if dlResp.StatusCode < 200 || dlResp.StatusCode >= 300 {
			_ = dlResp.Body.Close()
			return out, fmt.Errorf("download provider %s: HTTP %d", dl.Filename, dlResp.StatusCode)
		}
		var body io.Reader = dlResp.Body
		if opts.WrapRead != nil {
			body = opts.WrapRead(body, dlResp.ContentLength, dl.Filename)
		}
		digest, size, putErr := st.PutBlob(body)
		_ = dlResp.Body.Close()
		if putErr != nil {
			return out, putErr
		}
		if dl.Shasum != "" && !strings.EqualFold(dl.Shasum, digest) {
			return out, fmt.Errorf("provider sha256 mismatch for %s: got %s, want %s", dl.Filename, digest, dl.Shasum)
		}

		art := &store.Artifact{
			Ecosystem:   EcosystemProvider,
			Name:        providerName,
			Version:     opts.Version,
			Platform:    np,
			Filename:    dl.Filename,
			BlobSHA256:  digest,
			SizeBytes:   size,
			ContentType: "application/zip",
			SourceURL:   dl.DownloadURL,
			ServePath:   servePath,
		}
		if err := st.UpsertArtifact(art); err != nil {
			return out, err
		}
		out = append(out, art)
	}
	return out, nil
}

var (
	lockProviderRe = regexp.MustCompile(`provider\s+"([^"]+)"\s*\{`)
	lockVersionRe  = regexp.MustCompile(`version\s*=\s*"([^"]+)"`)
)

// ParseLockfile extracts provider sources and versions from a .terraform.lock.hcl file.
func ParseLockfile(lockPath string) ([]manifest.TerraformProviderSpec, error) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, fmt.Errorf("read terraform lockfile %s: %w", lockPath, err)
	}
	var out []manifest.TerraformProviderSpec
	var curSource string
	for _, line := range strings.Split(string(data), "\n") {
		if m := lockProviderRe.FindStringSubmatch(line); len(m) == 2 {
			curSource = m[1]
			continue
		}
		if curSource != "" {
			if m := lockVersionRe.FindStringSubmatch(line); len(m) == 2 {
				out = append(out, manifest.TerraformProviderSpec{Source: curSource, Version: m[1]})
				curSource = ""
			}
		}
	}
	return out, nil
}

// ExportFilesystemMirror materializes all stored Terraform provider zips into a local filesystem_mirror directory.
func ExportFilesystemMirror(st *store.Store, destDir string) (int, error) {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemProvider})
	if err != nil {
		return 0, err
	}
	exported := 0
	for _, it := range items {
		// it.Name is host/namespace/type
		dir := filepath.Join(destDir, filepath.FromSlash(it.Name))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return exported, err
		}
		dst := filepath.Join(dir, it.Filename)
		if _, err := os.Stat(dst); err == nil {
			exported++
			continue
		}
		f, err := st.OpenBlob(it.BlobSHA256)
		if err != nil {
			return exported, err
		}
		out, err := os.Create(dst)
		if err != nil {
			_ = f.Close()
			return exported, err
		}
		_, copyErr := io.Copy(out, f)
		_ = f.Close()
		_ = out.Close()
		if copyErr != nil {
			return exported, copyErr
		}
		exported++
	}
	return exported, nil
}

// PullModuleOptions configures fetching a Terraform Registry module tarball into the bag.
type PullModuleOptions struct {
	Client      *http.Client
	RegistryURL string
	Source      string // e.g. "terraform-aws-modules/vpc/aws"
	Version     string
	Refresh     bool
}

// PullModule downloads a Terraform Registry module archive via the Registry download endpoint.
func PullModule(ctx context.Context, st *store.Store, opts PullModuleOptions) (*store.Artifact, error) {
	parts := strings.Split(strings.Trim(opts.Source, "/"), "/")
	if len(parts) != 3 || opts.Version == "" {
		return nil, fmt.Errorf("terraform module requires namespace/name/provider and version, got %q@%q", opts.Source, opts.Version)
	}
	servePath := fmt.Sprintf("/terraform-modules/%s/%s/%s/%s.tar.gz", parts[0], parts[1], parts[2], opts.Version)
	if !opts.Refresh {
		if existing, err := st.FindByServePath(servePath); err == nil {
			return existing, nil
		}
	}
	regURL := strings.TrimSuffix(opts.RegistryURL, "/")
	if regURL == "" {
		regURL = strings.TrimSuffix(os.Getenv("GOBAG_TERRAFORM_REGISTRY"), "/")
	}
	if regURL == "" {
		regURL = DefaultRegistry
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	dlEndpoint := fmt.Sprintf("%s/v1/modules/%s/%s/%s/%s/download", regURL, parts[0], parts[1], parts[2], opts.Version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlEndpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query module download %s: %w", dlEndpoint, err)
	}
	_ = resp.Body.Close()
	target := resp.Header.Get("X-Terraform-Get")
	if target == "" {
		return nil, fmt.Errorf("terraform module registry %s missing X-Terraform-Get header (HTTP %d)", dlEndpoint, resp.StatusCode)
	}
	// Strip optional archive/git prefixes if an HTTP archive URL is returned.
	dlURL := strings.TrimPrefix(target, "archive::")
	if !strings.HasPrefix(dlURL, "http://") && !strings.HasPrefix(dlURL, "https://") {
		return nil, fmt.Errorf("module %s resolved to non-HTTP source %q; mirror it under git.repos instead", opts.Source, target)
	}

	arcReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, err
	}
	arcResp, err := client.Do(arcReq)
	if err != nil {
		return nil, fmt.Errorf("download module archive %s: %w", dlURL, err)
	}
	defer func() { _ = arcResp.Body.Close() }()
	if arcResp.StatusCode < 200 || arcResp.StatusCode >= 300 {
		return nil, fmt.Errorf("download module archive %s: HTTP %d", dlURL, arcResp.StatusCode)
	}
	digest, size, err := st.PutBlob(arcResp.Body)
	if err != nil {
		return nil, err
	}
	art := &store.Artifact{
		Ecosystem:   EcosystemModule,
		Name:        opts.Source,
		Version:     opts.Version,
		Platform:    "any",
		Filename:    fmt.Sprintf("%s-%s.tar.gz", parts[1], opts.Version),
		BlobSHA256:  digest,
		SizeBytes:   size,
		ContentType: "application/gzip",
		SourceURL:   dlURL,
		ServePath:   servePath,
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, err
	}
	return art, nil
}

// HydrateModules unpacks stored Terraform Registry modules into <projectDir>/.terraform/modules/
// and writes modules.json so `terraform init -get=false` runs offline without editing .tf files.
func HydrateModules(st *store.Store, projectDir string) (int, error) {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemModule})
	if err != nil || len(items) == 0 {
		return 0, err
	}
	modRoot := filepath.Join(projectDir, ".terraform", "modules")
	if err := os.MkdirAll(modRoot, 0o755); err != nil {
		return 0, err
	}

	type modEntry struct {
		Key     string `json:"Key"`
		Source  string `json:"Source"`
		Version string `json:"Version"`
		Dir     string `json:"Dir"`
	}
	manifestDoc := struct {
		Modules []modEntry `json:"Modules"`
	}{
		Modules: []modEntry{{Key: "", Source: "", Dir: "."}},
	}

	hydrated := 0
	for _, it := range items {
		key := strings.ReplaceAll(it.Name, "/", "_")
		dest := filepath.Join(modRoot, key)
		f, err := st.OpenBlob(it.BlobSHA256)
		if err != nil {
			return hydrated, err
		}
		err = untarGz(f, dest)
		_ = f.Close()
		if err != nil {
			return hydrated, fmt.Errorf("unpack module %s: %w", it.Name, err)
		}
		manifestDoc.Modules = append(manifestDoc.Modules, modEntry{
			Key:     key,
			Source:  "registry.terraform.io/" + it.Name,
			Version: it.Version,
			Dir:     filepath.ToSlash(filepath.Join(".terraform", "modules", key)),
		})
		hydrated++
	}

	data, err := json.MarshalIndent(manifestDoc, "", "  ")
	if err != nil {
		return hydrated, err
	}
	if err := os.WriteFile(filepath.Join(modRoot, "modules.json"), append(data, '\n'), 0o644); err != nil {
		return hydrated, err
	}
	return hydrated, nil
}

func untarGz(r io.Reader, dest string) error {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(dest) + string(os.PathSeparator)
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(filepath.Clean(filepath.FromSlash(hdr.Name)), string(os.PathSeparator))
		if rel == "." || rel == "" {
			continue
		}
		target := filepath.Join(dest, rel)
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), cleanDest) {
			return fmt.Errorf("illegal path in module archive: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			_ = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			_ = os.MkdirAll(filepath.Dir(target), 0o755)
			out, err := os.Create(target)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			_ = out.Close()
			if copyErr != nil {
				return copyErr
			}
		}
	}
	return nil
}
