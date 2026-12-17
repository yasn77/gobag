package helm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
	"gopkg.in/yaml.v3"
)

const EcosystemName = "helm"

// Adapter serves a Helm Chart Repository (index.yaml + .tgz archives) under /helm/.
type Adapter struct{}

// NewAdapter constructs the Helm HTTP adapter.
func NewAdapter() *Adapter { return &Adapter{} }

func (a *Adapter) Ecosystem() string { return EcosystemName }
func (a *Adapter) Prefix() string    { return "/helm/" }

func (a *Adapter) Handler(st *store.Store, _ bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/helm/index.yaml" || r.URL.Path == "/helm/" {
			serveIndexYAML(w, st)
			return
		}
		art, err := st.FindByServePath(r.URL.Path)
		if err != nil {
			server.WriteMiss(w, EcosystemName, r.URL.Path)
			return
		}
		server.ServeArtifactBlob(w, r, st, art)
	})
}

type helmIndex struct {
	APIVersion string                      `yaml:"apiVersion"`
	Generated  time.Time                   `yaml:"generated"`
	Entries    map[string][]helmIndexEntry `yaml:"entries"`
}

type helmIndexEntry struct {
	Name    string   `yaml:"name"`
	Version string   `yaml:"version"`
	Digest  string   `yaml:"digest,omitempty"`
	URLs    []string `yaml:"urls"`
}

func serveIndexYAML(w http.ResponseWriter, st *store.Store) {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idx := helmIndex{
		APIVersion: "v1",
		Generated:  time.Now().UTC(),
		Entries:    make(map[string][]helmIndexEntry),
	}
	for _, it := range items {
		idx.Entries[it.Name] = append(idx.Entries[it.Name], helmIndexEntry{
			Name:    it.Name,
			Version: it.Version,
			Digest:  it.BlobSHA256,
			URLs:    []string{"charts/" + it.Filename},
		})
	}
	data, err := yaml.Marshal(idx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
	_, _ = w.Write(data)
}

// PullOptions configures downloading a Helm chart from a classic HTTP chart repository.
type PullOptions struct {
	Client   *http.Client
	Spec     manifest.HelmChartSpec
	Refresh  bool
	WrapRead func(r io.Reader, total int64, label string) io.Reader
}

// PullChart fetches <repo>/index.yaml, resolves the chart version, downloads the .tgz, and stores it.
func PullChart(ctx context.Context, st *store.Store, opts PullOptions) (*store.Artifact, error) {
	if opts.Spec.Repo == "" || opts.Spec.Name == "" {
		return nil, fmt.Errorf("helm chart requires repo and name")
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}
	repoBase := strings.TrimSuffix(opts.Spec.Repo, "/")
	indexURL := repoBase + "/index.yaml"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch helm index %s: %w", indexURL, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("helm index %s returned HTTP %d", indexURL, resp.StatusCode)
	}
	var idx helmIndex
	decErr := yaml.NewDecoder(resp.Body).Decode(&idx)
	_ = resp.Body.Close()
	if decErr != nil {
		return nil, fmt.Errorf("parse helm index %s: %w", indexURL, decErr)
	}

	versions := idx.Entries[opts.Spec.Name]
	if len(versions) == 0 {
		return nil, fmt.Errorf("helm chart %q not found in %s", opts.Spec.Name, opts.Spec.Repo)
	}
	var chosen *helmIndexEntry
	for i := range versions {
		if opts.Spec.Version == "" || versions[i].Version == opts.Spec.Version {
			chosen = &versions[i]
			break
		}
	}
	if chosen == nil || len(chosen.URLs) == 0 {
		return nil, fmt.Errorf("helm chart %s@%s not found in %s", opts.Spec.Name, opts.Spec.Version, opts.Spec.Repo)
	}

	filename := fmt.Sprintf("%s-%s.tgz", chosen.Name, chosen.Version)
	servePath := "/helm/charts/" + filename
	if !opts.Refresh {
		if existing, err := st.FindByServePath(servePath); err == nil {
			return existing, nil
		}
	}

	chartURL := resolveChartURL(repoBase+"/", chosen.URLs[0])
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, chartURL, nil)
	if err != nil {
		return nil, err
	}
	dlResp, err := client.Do(dlReq)
	if err != nil {
		return nil, fmt.Errorf("download helm chart %s: %w", chartURL, err)
	}
	defer func() { _ = dlResp.Body.Close() }()
	if dlResp.StatusCode < 200 || dlResp.StatusCode >= 300 {
		return nil, fmt.Errorf("download helm chart %s: HTTP %d", chartURL, dlResp.StatusCode)
	}

	var body io.Reader = dlResp.Body
	if opts.WrapRead != nil {
		body = opts.WrapRead(body, dlResp.ContentLength, filename)
	}
	digest, size, err := st.PutBlob(body)
	if err != nil {
		return nil, err
	}
	if chosen.Digest != "" {
		want := strings.TrimPrefix(strings.ToLower(chosen.Digest), "sha256:")
		if want != digest {
			return nil, fmt.Errorf("helm chart %s digest mismatch: got %s, want %s", filename, digest, want)
		}
	}

	art := &store.Artifact{
		Ecosystem:   EcosystemName,
		Name:        chosen.Name,
		Version:     chosen.Version,
		Platform:    "any",
		Filename:    filename,
		BlobSHA256:  digest,
		SizeBytes:   size,
		ContentType: "application/gzip",
		SourceURL:   chartURL,
		ServePath:   servePath,
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, err
	}
	return art, nil
}

type chartLockDoc struct {
	Dependencies []struct {
		Name       string `yaml:"name"`
		Version    string `yaml:"version"`
		Repository string `yaml:"repository"`
	} `yaml:"dependencies"`
}

// ParseChartLock reads dependencies from a Helm Chart.lock or Chart.yaml file.
func ParseChartLock(lockPath string) ([]manifest.HelmChartSpec, error) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, fmt.Errorf("read chart lock %s: %w", lockPath, err)
	}
	var doc chartLockDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse chart lock %s: %w", lockPath, err)
	}
	out := make([]manifest.HelmChartSpec, 0, len(doc.Dependencies))
	for _, d := range doc.Dependencies {
		if strings.HasPrefix(d.Repository, "oci://") {
			out = append(out, manifest.HelmChartSpec{
				Ref:     strings.TrimSuffix(d.Repository, "/") + "/" + d.Name,
				Name:    d.Name,
				Version: d.Version,
			})
		} else if d.Repository != "" {
			out = append(out, manifest.HelmChartSpec{
				Repo:    d.Repository,
				Name:    d.Name,
				Version: d.Version,
			})
		}
	}
	return out, nil
}

// HydrateCharts copies matching chart .tgz files from the bag into <chartDir>/charts/
// so Helm works offline with zero modifications to Chart.yaml.
func HydrateCharts(st *store.Store, chartDir string) (int, error) {
	lockPath := filepath.Join(chartDir, "Chart.lock")
	if _, err := os.Stat(lockPath); os.IsNotExist(err) {
		lockPath = filepath.Join(chartDir, "Chart.yaml")
		if _, err := os.Stat(lockPath); os.IsNotExist(err) {
			return 0, nil
		}
	}
	specs, err := ParseChartLock(lockPath)
	if err != nil || len(specs) == 0 {
		return 0, err
	}

	chartsOut := filepath.Join(chartDir, "charts")
	if err := os.MkdirAll(chartsOut, 0o755); err != nil {
		return 0, err
	}
	hydrated := 0
	for _, sp := range specs {
		filename := fmt.Sprintf("%s-%s.tgz", sp.Name, sp.Version)
		art, err := st.FindByServePath("/helm/charts/" + filename)
		if err != nil {
			continue
		}
		f, err := st.OpenBlob(art.BlobSHA256)
		if err != nil {
			return hydrated, err
		}
		out, err := os.Create(filepath.Join(chartsOut, filename))
		if err != nil {
			_ = f.Close()
			return hydrated, err
		}
		_, copyErr := io.Copy(out, f)
		_ = f.Close()
		_ = out.Close()
		if copyErr != nil {
			return hydrated, copyErr
		}
		hydrated++
	}
	return hydrated, nil
}

func resolveChartURL(baseURL, ref string) string {
	b, err1 := url.Parse(baseURL)
	r, err2 := url.Parse(ref)
	if err1 != nil || err2 != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}
