package releases

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const EcosystemName = "github_release"

// Adapter serves mirrored GitHub Release assets under /releases/.
type Adapter struct{}

// NewAdapter constructs the GitHub Releases HTTP adapter.
func NewAdapter() *Adapter { return &Adapter{} }

func (a *Adapter) Ecosystem() string { return EcosystemName }
func (a *Adapter) Prefix() string    { return "/releases/" }

func (a *Adapter) Handler(st *store.Store, _ bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/releases/" || r.URL.Path == "/releases" {
			items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(items)
			return
		}

		// Direct tag download hit: /releases/<owner>/<repo>/releases/download/<tag>/<asset>
		if art, err := st.FindByServePath(r.URL.Path); err == nil {
			server.ServeArtifactBlob(w, r, st, art)
			return
		}

		// Latest alias resolution: /releases/<owner>/<repo>/releases/latest/download/<asset>
		trimmed := strings.TrimPrefix(r.URL.Path, "/releases/")
		parts := strings.Split(trimmed, "/")
		if len(parts) == 6 && parts[2] == "releases" && parts[3] == "latest" && parts[4] == "download" {
			repo := parts[0] + "/" + parts[1]
			assetName := parts[5]
			if art := findLatestAsset(st, repo, assetName); art != nil {
				server.ServeArtifactBlob(w, r, st, art)
				return
			}
		}

		// Latest listing: /releases/<owner>/<repo>/releases/latest
		if len(parts) == 4 && parts[2] == "releases" && parts[3] == "latest" {
			repo := parts[0] + "/" + parts[1]
			items, err := st.List(store.ListFilter{Ecosystem: EcosystemName, Name: repo})
			if err == nil && len(items) > 0 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				_ = json.NewEncoder(w).Encode(items)
				return
			}
		}

		server.WriteMiss(w, EcosystemName, r.URL.Path)
	})
}

func findLatestAsset(st *store.Store, repo, filename string) *store.Artifact {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName, Name: repo})
	if err != nil || len(items) == 0 {
		return nil
	}
	// Prefer most recently updated artifact matching filename.
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	for i := range items {
		if items[i].Filename == filename {
			return &items[i]
		}
	}
	return nil
}

// ParsedSpec holds the owner, repo, and optional tag parsed from a GitHub release URL or shorthand.
type ParsedSpec struct {
	Owner string
	Repo  string
	Tag   string // empty or "latest" means latest release
}

// FullRepo returns "owner/repo".
func (p ParsedSpec) FullRepo() string {
	return p.Owner + "/" + p.Repo
}

// ParseSpec parses a GitHub releases URL (latest or tag) or shorthand ("owner/repo" or "owner/repo@v1.0.0").
func ParseSpec(entry manifest.GitHubReleaseEntry) (ParsedSpec, error) {
	if entry.Repo != "" {
		repo := strings.TrimSpace(entry.Repo)
		tag := strings.TrimSpace(entry.Tag)
		if idx := strings.Index(repo, "@"); idx > 0 {
			if tag == "" {
				tag = repo[idx+1:]
			}
			repo = repo[:idx]
		}
		parts := strings.Split(strings.Trim(repo, "/"), "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return ParsedSpec{}, fmt.Errorf("invalid github repo %q (expected owner/repo)", entry.Repo)
		}
		if strings.EqualFold(tag, "latest") {
			tag = ""
		}
		return ParsedSpec{Owner: parts[0], Repo: parts[1], Tag: tag}, nil
	}

	rawURL := strings.TrimSpace(entry.URL)
	if rawURL == "" {
		return ParsedSpec{}, fmt.Errorf("github release entry requires url or repo")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ParsedSpec{}, fmt.Errorf("invalid github release url %q", rawURL)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 2 {
		return ParsedSpec{}, fmt.Errorf("cannot extract owner/repo from %q", rawURL)
	}
	spec := ParsedSpec{Owner: segs[0], Repo: strings.TrimSuffix(segs[1], ".git"), Tag: entry.Tag}
	if len(segs) >= 5 && segs[2] == "releases" && segs[3] == "tag" {
		spec.Tag = segs[4]
	}
	if strings.EqualFold(spec.Tag, "latest") {
		spec.Tag = ""
	}
	return spec, nil
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	ContentType        string `json:"content_type"`
	Size               int64  `json:"size"`
}

// PullOptions configures pulling assets from GitHub Releases.
type PullOptions struct {
	Client     *http.Client
	APIBaseURL string // defaults to https://api.github.com
	Token      string // defaults to os.Getenv("GITHUB_TOKEN")
	Entry      manifest.GitHubReleaseEntry
	Platforms  []string
	Refresh    bool
	WrapRead   func(r io.Reader, total int64, label string) io.Reader
}

// Pull fetches matching release assets (and verifies checksums when published) into st.
func Pull(ctx context.Context, st *store.Store, opts PullOptions) ([]*store.Artifact, error) {
	spec, err := ParseSpec(opts.Entry)
	if err != nil {
		return nil, err
	}
	apiBase := strings.TrimSuffix(opts.APIBaseURL, "/")
	if apiBase == "" {
		apiBase = strings.TrimSuffix(os.Getenv("GOBAG_GITHUB_API_URL"), "/")
	}
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	token := opts.Token
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	var apiURL string
	if spec.Tag == "" {
		apiURL = fmt.Sprintf("%s/repos/%s/%s/releases/latest", apiBase, spec.Owner, spec.Repo)
	} else {
		apiURL = fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", apiBase, spec.Owner, spec.Repo, url.PathEscape(spec.Tag))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gobag")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query github release %s: %w", spec.FullRepo(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github release api %s returned HTTP %d", apiURL, resp.StatusCode)
	}

	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode github release response: %w", err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("github release for %s had empty tag_name", spec.FullRepo())
	}

	// Fetch optional checksums map if a checksum file is published alongside release assets.
	checksums := fetchChecksums(ctx, client, token, rel.Assets)

	platforms := opts.Entry.Platforms
	if len(platforms) == 0 {
		platforms = opts.Platforms
	}

	selected := selectAssets(rel.Assets, platforms, opts.Entry.Match)
	if len(selected) == 0 {
		return nil, fmt.Errorf("no release assets matched for %s@%s (platforms=%v match=%v)", spec.FullRepo(), rel.TagName, platforms, opts.Entry.Match)
	}

	var stored []*store.Artifact
	for _, sel := range selected {
		servePath := fmt.Sprintf("/releases/%s/%s/releases/download/%s/%s", spec.Owner, spec.Repo, rel.TagName, sel.asset.Name)
		if !opts.Refresh {
			if existing, err := st.FindByServePath(servePath); err == nil {
				stored = append(stored, existing)
				continue
			}
		}

		dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sel.asset.BrowserDownloadURL, nil)
		if err != nil {
			return stored, err
		}
		dlReq.Header.Set("User-Agent", "gobag")
		if token != "" {
			dlReq.Header.Set("Authorization", "Bearer "+token)
		}
		dlResp, err := client.Do(dlReq)
		if err != nil {
			return stored, fmt.Errorf("download asset %s: %w", sel.asset.Name, err)
		}
		if dlResp.StatusCode < 200 || dlResp.StatusCode >= 300 {
			_ = dlResp.Body.Close()
			return stored, fmt.Errorf("download asset %s: HTTP %d", sel.asset.Name, dlResp.StatusCode)
		}
		var body io.Reader = dlResp.Body
		if opts.WrapRead != nil {
			body = opts.WrapRead(body, sel.asset.Size, sel.asset.Name)
		}
		digest, size, putErr := st.PutBlob(body)
		_ = dlResp.Body.Close()
		if putErr != nil {
			return stored, putErr
		}
		if want, ok := checksums[sel.asset.Name]; ok && want != digest {
			return stored, fmt.Errorf("checksum mismatch for %s: got %s, want %s", sel.asset.Name, digest, want)
		}

		ct := sel.asset.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		metaBytes, _ := json.Marshal(map[string]string{
			"owner":       spec.Owner,
			"repo":        spec.Repo,
			"tag":         rel.TagName,
			"latest_path": fmt.Sprintf("/releases/%s/%s/releases/latest/download/%s", spec.Owner, spec.Repo, sel.asset.Name),
		})
		art := &store.Artifact{
			Ecosystem:    EcosystemName,
			Name:         spec.FullRepo(),
			Version:      rel.TagName,
			Platform:     sel.platform,
			Filename:     sel.asset.Name,
			BlobSHA256:   digest,
			SizeBytes:    size,
			ContentType:  ct,
			SourceURL:    sel.asset.BrowserDownloadURL,
			ServePath:    servePath,
			MetadataJSON: string(metaBytes),
		}
		if err := st.UpsertArtifact(art); err != nil {
			return stored, err
		}
		stored = append(stored, art)
	}
	return stored, nil
}

type selectedAsset struct {
	asset    ghAsset
	platform string
}

func selectAssets(assets []ghAsset, platforms, globs []string) []selectedAsset {
	var out []selectedAsset
	seen := make(map[string]struct{})
	for _, a := range assets {
		if len(globs) > 0 && !matchesAnyGlob(a.Name, globs) {
			continue
		}
		if len(platforms) == 0 {
			if _, ok := seen[a.Name]; !ok {
				seen[a.Name] = struct{}{}
				out = append(out, selectedAsset{asset: a, platform: "any"})
			}
			continue
		}
		matchedPlatform := ""
		for _, p := range platforms {
			if manifest.MatchPlatformFilename(a.Name, p) {
				matchedPlatform = manifest.NormalizePlatform(p)
				break
			}
		}
		if matchedPlatform != "" {
			if _, ok := seen[a.Name]; !ok {
				seen[a.Name] = struct{}{}
				out = append(out, selectedAsset{asset: a, platform: matchedPlatform})
			}
		}
	}
	return out
}

func matchesAnyGlob(name string, globs []string) bool {
	for _, g := range globs {
		if ok, err := filepath.Match(g, name); err == nil && ok {
			return true
		}
		if ok, err := path.Match(g, name); err == nil && ok {
			return true
		}
	}
	return false
}

func fetchChecksums(ctx context.Context, client *http.Client, token string, assets []ghAsset) map[string]string {
	out := make(map[string]string)
	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		if !strings.Contains(lower, "checksum") && !strings.Contains(lower, "sha256sum") {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.BrowserDownloadURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "gobag")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				_ = resp.Body.Close()
			}
			continue
		}
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) >= 2 && len(fields[0]) == 64 {
				fname := strings.TrimPrefix(fields[1], "*")
				out[filepath.Base(fname)] = strings.ToLower(fields[0])
			}
		}
		_ = resp.Body.Close()
	}
	return out
}
