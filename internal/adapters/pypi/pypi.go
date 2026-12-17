package pypi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const (
	EcosystemName   = "pypi"
	DefaultUpstream = "https://pypi.org/simple"
	pep691MediaType = "application/vnd.pypi.simple.v1+json"
)

var normRe = regexp.MustCompile(`[-_.]+`)

// NormalizeName applies PEP 503 normalization to a Python package name.
func NormalizeName(name string) string {
	return strings.ToLower(normRe.ReplaceAllString(strings.TrimSpace(name), "-"))
}

type upstreamPyPIFile struct {
	Pkg            string
	Version        string
	Filename       string
	URL            string
	SHA256         string
	RequiresPython string
}

// Adapter serves PEP 503 (HTML) and PEP 691 (JSON) Simple API under /pypi/.
type Adapter struct {
	Upstream string
	Client   *http.Client

	mu            sync.RWMutex
	upstreamFiles map[string]upstreamPyPIFile
	pullMu        sync.Mutex
	pullLocks     map[string]*sync.Mutex
}

// NewAdapter constructs the PyPI HTTP adapter.
func NewAdapter(upstream string) *Adapter {
	if upstream == "" {
		upstream = os.Getenv("GOBAG_PYPI_UPSTREAM")
	}
	if upstream == "" {
		upstream = DefaultUpstream
	}
	return &Adapter{
		Upstream:      strings.TrimSuffix(upstream, "/"),
		upstreamFiles: make(map[string]upstreamPyPIFile),
		pullLocks:     make(map[string]*sync.Mutex),
	}
}

func (a *Adapter) httpClient() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return http.DefaultClient
}

func (a *Adapter) rememberUpstreamFile(servePath string, f upstreamPyPIFile) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.upstreamFiles == nil {
		a.upstreamFiles = make(map[string]upstreamPyPIFile)
	}
	a.upstreamFiles[servePath] = f
}

func (a *Adapter) getUpstreamFile(servePath string) (upstreamPyPIFile, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.upstreamFiles == nil {
		return upstreamPyPIFile{}, false
	}
	f, ok := a.upstreamFiles[servePath]
	return f, ok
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

func (a *Adapter) Ecosystem() string { return EcosystemName }
func (a *Adapter) Prefix() string    { return "/pypi/" }

func (a *Adapter) Handler(st *store.Store, online bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		trimmed := strings.TrimPrefix(r.URL.Path, "/pypi/")
		switch {
		case trimmed == "simple" || trimmed == "simple/":
			a.serveRootIndex(w, r, st)
		case strings.HasPrefix(trimmed, "simple/"):
			pkg := strings.Trim(strings.TrimPrefix(trimmed, "simple/"), "/")
			if pkg == "" || strings.Contains(pkg, "/") {
				server.WriteMiss(w, EcosystemName, r.URL.Path)
				return
			}
			a.serveProjectIndex(w, r, st, NormalizeName(pkg), online)
		case strings.HasPrefix(trimmed, "files/"):
			a.serveFile(w, r, st, online)
		default:
			server.WriteMiss(w, EcosystemName, r.URL.Path)
		}
	})
}

func (a *Adapter) serveRootIndex(w http.ResponseWriter, r *http.Request, st *store.Store) {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	seen := make(map[string]struct{})
	var names []string
	for _, it := range items {
		n := NormalizeName(it.Name)
		if _, ok := seen[n]; !ok {
			seen[n] = struct{}{}
			names = append(names, n)
		}
	}
	sort.Strings(names)

	if wantsPEP691(r) {
		type proj struct {
			Name string `json:"name"`
		}
		projects := make([]proj, 0, len(names))
		for _, n := range names {
			projects = append(projects, proj{Name: n})
		}
		w.Header().Set("Content-Type", pep691MediaType)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta":     map[string]string{"api-version": "1.1"},
			"projects": projects,
		})
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var b strings.Builder
	b.WriteString("<!DOCTYPE html><html><body>\n")
	for _, n := range names {
		fmt.Fprintf(&b, "<a href=\"%s/\">%s</a><br/>\n", html.EscapeString(n), html.EscapeString(n))
	}
	b.WriteString("</body></html>\n")
	_, _ = io.WriteString(w, b.String())
}

type projectIndexFile struct {
	Filename       string            `json:"filename"`
	URL            string            `json:"url"`
	Hashes         map[string]string `json:"hashes"`
	Size           int64             `json:"size,omitempty"`
	RequiresPython string            `json:"requires-python,omitempty"`
}

func (a *Adapter) fetchUpstreamProject(ctx context.Context, pkg string) ([]projectIndexFile, error) {
	upstream := strings.TrimSuffix(a.Upstream, "/")
	if upstream == "" {
		upstream = DefaultUpstream
	}
	reqURL := fmt.Sprintf("%s/%s/", upstream, url.PathEscape(pkg))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", pep691MediaType)
	req.Header.Set("User-Agent", "gobag")

	resp, err := a.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream pypi %s returned HTTP %d", reqURL, resp.StatusCode)
	}

	var proj simpleProjectResponse
	if err := json.NewDecoder(resp.Body).Decode(&proj); err != nil {
		return nil, err
	}

	files := make([]projectIndexFile, 0, len(proj.Files))
	for _, f := range proj.Files {
		if f.Filename == "" || f.URL == "" {
			continue
		}
		servePath := fmt.Sprintf("/pypi/files/%s/%s", pkg, f.Filename)
		absURL := resolveFileURL(reqURL, f.URL)
		ver := extractVersionFromFilename(f.Filename, pkg)
		sha := ""
		if f.Hashes != nil {
			sha = f.Hashes["sha256"]
		}
		a.rememberUpstreamFile(servePath, upstreamPyPIFile{
			Pkg:            pkg,
			Version:        ver,
			Filename:       f.Filename,
			URL:            absURL,
			SHA256:         sha,
			RequiresPython: f.RequiresPython,
		})
		hashes := map[string]string{}
		if sha != "" {
			hashes["sha256"] = sha
		}
		files = append(files, projectIndexFile{
			Filename:       f.Filename,
			URL:            servePath,
			Hashes:         hashes,
			RequiresPython: f.RequiresPython,
		})
	}
	return files, nil
}

func (a *Adapter) serveProjectIndex(w http.ResponseWriter, r *http.Request, st *store.Store, pkg string, online bool) {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName, Name: pkg})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var files []projectIndexFile
	seen := make(map[string]struct{})
	if online {
		if upFiles, upErr := a.fetchUpstreamProject(r.Context(), pkg); upErr == nil && len(upFiles) > 0 {
			for _, uf := range upFiles {
				seen[uf.URL] = struct{}{}
				files = append(files, uf)
			}
		}
	}

	for _, it := range items {
		if _, ok := seen[it.ServePath]; ok {
			continue
		}
		var meta map[string]string
		_ = json.Unmarshal([]byte(it.MetadataJSON), &meta)
		files = append(files, projectIndexFile{
			Filename:       it.Filename,
			URL:            it.ServePath,
			Hashes:         map[string]string{"sha256": it.BlobSHA256},
			Size:           it.SizeBytes,
			RequiresPython: meta["requires_python"],
		})
	}

	if len(files) == 0 {
		server.WriteMiss(w, EcosystemName, r.URL.Path)
		return
	}

	if wantsPEP691(r) {
		w.Header().Set("Content-Type", pep691MediaType)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta":  map[string]string{"api-version": "1.1"},
			"name":  pkg,
			"files": files,
		})
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var b strings.Builder
	b.WriteString("<!DOCTYPE html><html><body>\n")
	for _, f := range files {
		href := f.URL
		if sha := f.Hashes["sha256"]; sha != "" {
			href = fmt.Sprintf("%s#sha256=%s", f.URL, sha)
		}
		if f.RequiresPython != "" {
			fmt.Fprintf(&b, "<a href=\"%s\" data-requires-python=\"%s\">%s</a><br/>\n",
				html.EscapeString(href), html.EscapeString(f.RequiresPython), html.EscapeString(f.Filename))
		} else {
			fmt.Fprintf(&b, "<a href=\"%s\">%s</a><br/>\n", html.EscapeString(href), html.EscapeString(f.Filename))
		}
	}
	b.WriteString("</body></html>\n")
	_, _ = io.WriteString(w, b.String())
}

func (a *Adapter) serveFile(w http.ResponseWriter, r *http.Request, st *store.Store, online bool) {
	if art, err := st.FindByServePath(r.URL.Path); err == nil {
		server.ServeArtifactBlob(w, r, st, art)
		return
	}
	if !online {
		server.WriteMiss(w, EcosystemName, r.URL.Path)
		return
	}

	// Pull-through cache miss: lock per serve path to deduplicate concurrent downloads.
	pl := a.lockPath(r.URL.Path)
	pl.Lock()
	defer pl.Unlock()

	if art, err := st.FindByServePath(r.URL.Path); err == nil {
		server.ServeArtifactBlob(w, r, st, art)
		return
	}

	up, ok := a.getUpstreamFile(r.URL.Path)
	if !ok {
		trimmed := strings.TrimPrefix(r.URL.Path, "/pypi/files/")
		pkgRaw, _, hasSlash := strings.Cut(trimmed, "/")
		if hasSlash && pkgRaw != "" {
			_, _ = a.fetchUpstreamProject(r.Context(), NormalizeName(pkgRaw))
			up, ok = a.getUpstreamFile(r.URL.Path)
		}
	}
	if !ok {
		server.WriteMiss(w, EcosystemName, r.URL.Path)
		return
	}

	art, err := downloadPyPIFile(
		r.Context(), st, a.httpClient(),
		up.Pkg, up.Version, up.Filename, up.URL, up.SHA256, up.RequiresPython,
		false, nil,
	)
	if err != nil {
		http.Error(w, "pull-through pypi download failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	server.ServePulledArtifactBlob(w, r, st, art)
}

func wantsPEP691(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), pep691MediaType) ||
		strings.Contains(r.Header.Get("Accept"), "application/json")
}

// PullOptions configures pulling PyPI packages or uv.lock entries.
type PullOptions struct {
	Client    *http.Client
	Upstream  string
	Spec      string   // e.g. "requests==2.32.3" or "requests"
	Platforms []string // e.g. ["linux/amd64", "darwin/arm64", "windows/amd64"]
	Refresh   bool
	WrapRead  func(r io.Reader, total int64, label string) io.Reader
}

type simpleProjectResponse struct {
	Name  string       `json:"name"`
	Files []simpleFile `json:"files"`
}

type simpleFile struct {
	Filename       string            `json:"filename"`
	URL            string            `json:"url"`
	Hashes         map[string]string `json:"hashes"`
	RequiresPython string            `json:"requires-python"`
}

// ParseSpec splits "pkg==1.2.3" or "pkg" into normalized name and optional pinned version.
func ParseSpec(spec string) (string, string) {
	s := strings.TrimSpace(spec)
	for _, sep := range []string{"==", ">=", "<=", "~=", "!="} {
		if idx := strings.Index(s, sep); idx > 0 {
			name := NormalizeName(s[:idx])
			if sep == "==" {
				return name, strings.TrimSpace(s[idx+2:])
			}
			return name, ""
		}
	}
	return NormalizeName(s), ""
}

// PullPackage fetches wheels/sdists for a package spec matching target platforms via PEP 691 JSON.
func PullPackage(ctx context.Context, st *store.Store, opts PullOptions) ([]*store.Artifact, error) {
	name, pinnedVer := ParseSpec(opts.Spec)
	if name == "" {
		return nil, fmt.Errorf("empty pypi package spec")
	}
	upstream := strings.TrimSuffix(opts.Upstream, "/")
	if upstream == "" {
		upstream = DefaultUpstream
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	reqURL := fmt.Sprintf("%s/%s/", upstream, url.PathEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", pep691MediaType)
	req.Header.Set("User-Agent", "gobag")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query pypi %s: %w", reqURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pypi simple api %s returned HTTP %d", reqURL, resp.StatusCode)
	}

	var proj simpleProjectResponse
	if err := json.NewDecoder(resp.Body).Decode(&proj); err != nil {
		return nil, fmt.Errorf("decode pypi simple json for %s: %w", name, err)
	}

	targetVer := pinnedVer
	if targetVer == "" {
		targetVer = latestVersionFromFiles(proj.Files, name)
	}
	if targetVer == "" {
		return nil, fmt.Errorf("no files found for pypi package %s", name)
	}

	var matched []simpleFile
	for _, f := range proj.Files {
		ver := extractVersionFromFilename(f.Filename, name)
		if ver != targetVer {
			continue
		}
		if matchesWheelPlatforms(f.Filename, opts.Platforms) {
			matched = append(matched, f)
		}
	}
	if len(matched) == 0 {
		// Fallback: include sdist for targetVer if no wheels matched requested platforms.
		for _, f := range proj.Files {
			if extractVersionFromFilename(f.Filename, name) == targetVer && (strings.HasSuffix(f.Filename, ".tar.gz") || strings.HasSuffix(f.Filename, ".zip")) {
				matched = append(matched, f)
			}
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("no pypi files matched %s==%s for platforms %v", name, targetVer, opts.Platforms)
	}

	var out []*store.Artifact
	for _, f := range matched {
		fileURL := resolveFileURL(reqURL, f.URL)
		art, err := downloadPyPIFile(ctx, st, client, name, targetVer, f.Filename, fileURL, f.Hashes["sha256"], f.RequiresPython, opts.Refresh, opts.WrapRead)
		if err != nil {
			return out, err
		}
		out = append(out, art)
	}
	return out, nil
}

// PullUVLock parses a uv.lock file and downloads wheels/sdists matching opts.Platforms into st.
func PullUVLock(ctx context.Context, st *store.Store, lockPath string, opts PullOptions) ([]*store.Artifact, error) {
	data, err := readFileLines(lockPath)
	if err != nil {
		return nil, err
	}
	entries := parseUVLockEntries(data)
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	var out []*store.Artifact
	for _, e := range entries {
		if e.URL == "" {
			continue
		}
		filename := path.Base(e.URL)
		if idx := strings.Index(filename, "#"); idx >= 0 {
			filename = filename[:idx]
		}
		if !matchesWheelPlatforms(filename, opts.Platforms) && !e.IsSdist {
			continue
		}
		art, err := downloadPyPIFile(ctx, st, client, NormalizeName(e.Name), e.Version, filename, e.URL, e.SHA256, "", opts.Refresh, opts.WrapRead)
		if err != nil {
			return out, err
		}
		out = append(out, art)
	}
	return out, nil
}

type uvLockFile struct {
	Name    string
	Version string
	URL     string
	SHA256  string
	IsSdist bool
}

var (
	uvURLRe  = regexp.MustCompile(`url\s*=\s*"([^"]+)"`)
	uvHashRe = regexp.MustCompile(`hash\s*=\s*"sha256:([0-9a-fA-F]{64})"`)
	uvStrRe  = regexp.MustCompile(`^\s*(name|version)\s*=\s*"([^"]+)"`)
)

func parseUVLockEntries(lines []string) []uvLockFile {
	var out []uvLockFile
	var curName, curVer string
	inPkg := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "[[package]]" {
			inPkg = true
			curName, curVer = "", ""
			continue
		}
		if strings.HasPrefix(trim, "[") && trim != "[[package]]" {
			inPkg = false
			continue
		}
		if !inPkg {
			continue
		}
		if m := uvStrRe.FindStringSubmatch(trim); len(m) == 3 {
			if m[1] == "name" {
				curName = m[2]
			} else {
				curVer = m[2]
			}
			continue
		}
		if curName == "" {
			continue
		}
		if u := uvURLRe.FindStringSubmatch(trim); len(u) == 2 {
			hash := ""
			if h := uvHashRe.FindStringSubmatch(trim); len(h) == 2 {
				hash = strings.ToLower(h[1])
			}
			out = append(out, uvLockFile{
				Name:    curName,
				Version: curVer,
				URL:     u[1],
				SHA256:  hash,
				IsSdist: strings.HasPrefix(trim, "sdist"),
			})
		}
	}
	return out
}

func readFileLines(p string) ([]string, error) {
	f, err := openOSFile(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, sc.Err()
}

func downloadPyPIFile(
	ctx context.Context,
	st *store.Store,
	client *http.Client,
	pkg, ver, filename, fileURL, expectedSHA, reqPy string,
	refresh bool,
	wrap func(r io.Reader, total int64, label string) io.Reader,
) (*store.Artifact, error) {
	servePath := fmt.Sprintf("/pypi/files/%s/%s", pkg, filename)
	if !refresh {
		if existing, err := st.FindByServePath(servePath); err == nil {
			return existing, nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gobag")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download pypi file %s: %w", filename, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download pypi file %s: HTTP %d", filename, resp.StatusCode)
	}

	var body io.Reader = resp.Body
	if wrap != nil {
		body = wrap(body, resp.ContentLength, filename)
	}
	digest, size, err := st.PutBlob(body)
	if err != nil {
		return nil, err
	}
	if expectedSHA != "" && !strings.EqualFold(expectedSHA, digest) {
		return nil, fmt.Errorf("pypi sha256 mismatch for %s: got %s, want %s", filename, digest, expectedSHA)
	}
	metaBytes, _ := json.Marshal(map[string]string{
		"requires_python": reqPy,
	})
	art := &store.Artifact{
		Ecosystem:    EcosystemName,
		Name:         pkg,
		Version:      ver,
		Platform:     wheelPlatformLabel(filename),
		Filename:     filename,
		BlobSHA256:   digest,
		SizeBytes:    size,
		ContentType:  "application/octet-stream",
		SourceURL:    fileURL,
		ServePath:    servePath,
		MetadataJSON: string(metaBytes),
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, err
	}
	return art, nil
}

func resolveFileURL(baseURL, rawRef string) string {
	b, err1 := url.Parse(baseURL)
	r, err2 := url.Parse(rawRef)
	if err1 != nil || err2 != nil {
		return rawRef
	}
	return b.ResolveReference(r).String()
}

func extractVersionFromFilename(filename, normPkg string) string {
	lower := strings.ToLower(filename)
	if strings.HasSuffix(lower, ".whl") {
		parts := strings.Split(filename, "-")
		if len(parts) >= 5 {
			return parts[1]
		}
	}
	for _, ext := range []string{".tar.gz", ".zip"} {
		if strings.HasSuffix(lower, ext) {
			stem := filename[:len(filename)-len(ext)]
			prefix := strings.ReplaceAll(normPkg, "-", "_") + "-"
			altPrefix := normPkg + "-"
			lowerStem := strings.ToLower(stem)
			if strings.HasPrefix(lowerStem, prefix) {
				return stem[len(prefix):]
			}
			if strings.HasPrefix(lowerStem, altPrefix) {
				return stem[len(altPrefix):]
			}
		}
	}
	return ""
}

func latestVersionFromFiles(files []simpleFile, normPkg string) string {
	for i := len(files) - 1; i >= 0; i-- {
		if v := extractVersionFromFilename(files[i].Filename, normPkg); v != "" {
			return v
		}
	}
	return ""
}

func wheelPlatformLabel(filename string) string {
	lower := strings.ToLower(filename)
	if !strings.HasSuffix(lower, ".whl") || strings.Contains(lower, "-none-any.whl") {
		return "any"
	}
	switch {
	case strings.Contains(lower, "linux") && (strings.Contains(lower, "x86_64") || strings.Contains(lower, "amd64")):
		return "linux/amd64"
	case strings.Contains(lower, "linux") && (strings.Contains(lower, "aarch64") || strings.Contains(lower, "arm64")):
		return "linux/arm64"
	case strings.Contains(lower, "macosx") && strings.Contains(lower, "arm64"):
		return "darwin/arm64"
	case strings.Contains(lower, "macosx") && strings.Contains(lower, "x86_64"):
		return "darwin/amd64"
	case strings.Contains(lower, "macosx") && strings.Contains(lower, "universal2"):
		return "darwin/universal"
	case strings.Contains(lower, "win_amd64"):
		return "windows/amd64"
	case strings.Contains(lower, "win_arm64"):
		return "windows/arm64"
	default:
		return "any"
	}
}

func matchesWheelPlatforms(filename string, platforms []string) bool {
	lower := strings.ToLower(filename)
	if !strings.HasSuffix(lower, ".whl") {
		return false
	}
	if strings.Contains(lower, "-none-any.whl") || len(platforms) == 0 {
		return true
	}
	lbl := wheelPlatformLabel(filename)
	for _, p := range platforms {
		np := manifest.NormalizePlatform(p)
		if lbl == np {
			return true
		}
		if lbl == "darwin/universal" && strings.HasPrefix(np, "darwin/") {
			return true
		}
	}
	return false
}
