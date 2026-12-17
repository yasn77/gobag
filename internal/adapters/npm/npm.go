package npm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const (
	EcosystemName   = "npm"
	DefaultUpstream = "https://registry.npmjs.org"
)

// Adapter serves the npm Registry HTTP API under /npm/ (including scoped @scope/pkg packages).
type Adapter struct {
	Upstream string
	Client   *http.Client

	mu           sync.RWMutex
	upstreamMeta map[string]npmVersionMeta // servePath -> upstream version metadata
	pullMu       sync.Mutex
	pullLocks    map[string]*sync.Mutex
}

// NewAdapter constructs the npm HTTP adapter.
func NewAdapter(upstream string) *Adapter {
	if upstream == "" {
		upstream = os.Getenv("GOBAG_NPM_UPSTREAM")
	}
	if upstream == "" {
		upstream = DefaultUpstream
	}
	return &Adapter{
		Upstream:     strings.TrimSuffix(upstream, "/"),
		upstreamMeta: make(map[string]npmVersionMeta),
		pullLocks:    make(map[string]*sync.Mutex),
	}
}

func (a *Adapter) httpClient() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return http.DefaultClient
}

func (a *Adapter) rememberMeta(servePath string, vm npmVersionMeta) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.upstreamMeta == nil {
		a.upstreamMeta = make(map[string]npmVersionMeta)
	}
	a.upstreamMeta[servePath] = vm
}

func (a *Adapter) getMeta(servePath string) (npmVersionMeta, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.upstreamMeta == nil {
		return npmVersionMeta{}, false
	}
	vm, ok := a.upstreamMeta[servePath]
	return vm, ok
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
func (a *Adapter) Prefix() string    { return "/npm/" }

func (a *Adapter) Handler(st *store.Store, online bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.RawPath
		if rawPath == "" {
			rawPath = r.URL.Path
		}
		trimmed := strings.TrimPrefix(rawPath, "/npm/")
		trimmed = strings.TrimPrefix(trimmed, "/")
		if trimmed == "" {
			items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(items)
			return
		}

		// Tarball download: /npm/<pkg>/-/<tarball>.tgz (including /npm/@scope/pkg/-/<tarball>.tgz)
		if strings.Contains(trimmed, "/-/") {
			pkgPart, filePart, _ := strings.Cut(trimmed, "/-/")
			pkgName, _ := url.PathUnescape(pkgPart)
			servePath := fmt.Sprintf("/npm/%s/-/%s", pkgName, filePart)
			a.serveTarball(w, r, st, pkgName, filePart, servePath, online)
			return
		}

		// Packument request: /npm/<pkg> or /npm/@scope%2fpkg
		pkgName, err := url.PathUnescape(strings.TrimSuffix(trimmed, "/"))
		if err != nil || pkgName == "" {
			server.WriteMiss(w, EcosystemName, r.URL.Path)
			return
		}
		a.servePackument(w, r, st, pkgName, online)
	})
}

func (a *Adapter) fetchUpstreamPackument(ctx context.Context, pkgName, baseURL string) (map[string]any, error) {
	upstream := strings.TrimSuffix(a.Upstream, "/")
	if upstream == "" {
		upstream = DefaultUpstream
	}
	reqURL := fmt.Sprintf("%s/%s", upstream, escapePkgName(pkgName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gobag")

	resp, err := a.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream npm %s returned HTTP %d", reqURL, resp.StatusCode)
	}

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var typed npmPackument
	if err := json.Unmarshal(rawBody, &typed); err != nil {
		return nil, err
	}
	var generic map[string]any
	if err := json.Unmarshal(rawBody, &generic); err != nil {
		return nil, err
	}

	versionsMap, _ := generic["versions"].(map[string]any)
	for ver, vm := range typed.Versions {
		if vm.Name == "" {
			vm.Name = pkgName
		}
		if vm.Version == "" {
			vm.Version = ver
		}
		if vm.Dist.Tarball == "" {
			continue
		}
		filename := tarballFilename(vm.Dist.Tarball, vm.Name, vm.Version)
		servePath := fmt.Sprintf("/npm/%s/-/%s", vm.Name, filename)
		a.rememberMeta(servePath, vm)

		if verObj, ok := versionsMap[ver].(map[string]any); ok {
			if distObj, ok := verObj["dist"].(map[string]any); ok && baseURL != "" {
				distObj["tarball"] = baseURL + servePath
			}
		}
	}
	return generic, nil
}

func (a *Adapter) serveTarball(w http.ResponseWriter, r *http.Request, st *store.Store, pkgName, filePart, servePath string, online bool) {
	if art, err := st.FindByServePath(servePath); err == nil {
		server.ServeArtifactBlob(w, r, st, art)
		return
	}
	if !online {
		server.WriteMiss(w, EcosystemName, servePath)
		return
	}

	pl := a.lockPath(servePath)
	pl.Lock()
	defer pl.Unlock()

	if art, err := st.FindByServePath(servePath); err == nil {
		server.ServeArtifactBlob(w, r, st, art)
		return
	}

	vm, ok := a.getMeta(servePath)
	if !ok {
		_, _ = a.fetchUpstreamPackument(r.Context(), pkgName, "")
		vm, ok = a.getMeta(servePath)
	}
	if !ok {
		upstream := strings.TrimSuffix(a.Upstream, "/")
		if upstream == "" {
			upstream = DefaultUpstream
		}
		vm = npmVersionMeta{
			Name:    pkgName,
			Version: inferVersionFromTarball(pkgName, filePart),
		}
		vm.Dist.Tarball = fmt.Sprintf("%s/%s/-/%s", upstream, escapePkgName(pkgName), filePart)
	}

	art, err := downloadTarball(r.Context(), st, a.httpClient(), vm, false, nil)
	if err != nil {
		http.Error(w, "pull-through npm download failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	server.ServePulledArtifactBlob(w, r, st, art)
}

func tarballFilename(tarballURL, pkgName, ver string) string {
	filename := path.Base(tarballURL)
	if idx := strings.Index(filename, "?"); idx >= 0 {
		filename = filename[:idx]
	}
	if filename == "" || filename == "." {
		filename = fmt.Sprintf("%s-%s.tgz", path.Base(pkgName), ver)
	}
	return filename
}

func inferVersionFromTarball(pkgName, filePart string) string {
	base := strings.TrimSuffix(filePart, ".tgz")
	shortPkg := path.Base(pkgName)
	if after, ok := strings.CutPrefix(base, shortPkg+"-"); ok && after != "" {
		return after
	}
	return "unknown"
}

func (a *Adapter) servePackument(w http.ResponseWriter, r *http.Request, st *store.Store, pkgName string, online bool) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	baseURL := fmt.Sprintf("%s://%s", scheme, r.Host)

	if online {
		if packument, err := a.fetchUpstreamPackument(r.Context(), pkgName, baseURL); err == nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(packument)
			return
		}
	}

	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName, Name: pkgName})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(items) == 0 {
		server.WriteMiss(w, EcosystemName, r.URL.Path)
		return
	}

	versions := make(map[string]any, len(items))
	latestVer := ""
	for _, it := range items {
		var meta map[string]any
		_ = json.Unmarshal([]byte(it.MetadataJSON), &meta)
		if meta == nil {
			meta = map[string]any{}
		}
		verObj := map[string]any{
			"name":    pkgName,
			"version": it.Version,
		}
		if deps, ok := meta["dependencies"]; ok {
			verObj["dependencies"] = deps
		}
		if optDeps, ok := meta["optionalDependencies"]; ok {
			verObj["optionalDependencies"] = optDeps
		}
		if peerDeps, ok := meta["peerDependencies"]; ok {
			verObj["peerDependencies"] = peerDeps
		}
		if osList, ok := meta["os"]; ok {
			verObj["os"] = osList
		}
		if cpuList, ok := meta["cpu"]; ok {
			verObj["cpu"] = cpuList
		}
		if bin, ok := meta["bin"]; ok {
			verObj["bin"] = bin
		}
		dist := map[string]any{
			"tarball": baseURL + it.ServePath,
		}
		if sri, ok := meta["integrity"].(string); ok && sri != "" {
			dist["integrity"] = sri
		}
		if shasum, ok := meta["shasum"].(string); ok && shasum != "" {
			dist["shasum"] = shasum
		}
		verObj["dist"] = dist
		versions[it.Version] = verObj
		latestVer = it.Version
	}

	packument := map[string]any{
		"name":      pkgName,
		"dist-tags": map[string]string{"latest": latestVer},
		"versions":  versions,
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(packument)
}

// PullOptions configures pulling npm packages or package-lock.json dependencies.
type PullOptions struct {
	Client    *http.Client
	Upstream  string
	Spec      string   // e.g. "typescript@5.7.2", "@biomejs/biome@1.9.4", or "lodash"
	Platforms []string // e.g. ["linux/amd64", "darwin/arm64", "windows/amd64"]
	Refresh   bool
	WrapRead  func(r io.Reader, total int64, label string) io.Reader
}

// ParseSpec splits "pkg@1.2.3" or "@scope/pkg@1.2.3" into name and version.
func ParseSpec(spec string) (string, string) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", ""
	}
	if strings.HasPrefix(s, "@") {
		if idx := strings.LastIndex(s, "@"); idx > 0 {
			return s[:idx], s[idx+1:]
		}
		return s, ""
	}
	if idx := strings.Index(s, "@"); idx > 0 {
		return s[:idx], s[idx+1:]
	}
	return s, ""
}

type npmPackument struct {
	Name     string                    `json:"name"`
	DistTags map[string]string         `json:"dist-tags"`
	Versions map[string]npmVersionMeta `json:"versions"`
}

type npmVersionMeta struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	Dependencies         map[string]string `json:"dependencies,omitempty"`
	OptionalDependencies map[string]string `json:"optionalDependencies,omitempty"`
	PeerDependencies     map[string]string `json:"peerDependencies,omitempty"`
	OS                   []string          `json:"os,omitempty"`
	CPU                  []string          `json:"cpu,omitempty"`
	Bin                  any               `json:"bin,omitempty"`
	Dist                 struct {
		Tarball   string `json:"tarball"`
		Shasum    string `json:"shasum"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

// PullPackage fetches a package (and any platform-matching optionalDependencies) from an npm registry.
func PullPackage(ctx context.Context, st *store.Store, opts PullOptions) ([]*store.Artifact, error) {
	name, ver := ParseSpec(opts.Spec)
	if name == "" {
		return nil, fmt.Errorf("empty npm package spec")
	}
	upstream := strings.TrimSuffix(opts.Upstream, "/")
	if upstream == "" {
		upstream = DefaultUpstream
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	reqURL := fmt.Sprintf("%s/%s", upstream, escapePkgName(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gobag")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query npm registry %s: %w", reqURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("npm registry %s returned HTTP %d", reqURL, resp.StatusCode)
	}

	var doc npmPackument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode npm packument for %s: %w", name, err)
	}
	if ver == "" || ver == "latest" {
		ver = doc.DistTags["latest"]
	}
	vm, ok := doc.Versions[ver]
	if !ok {
		return nil, fmt.Errorf("npm version %s@%s not found", name, ver)
	}
	if vm.Dist.Tarball == "" {
		return nil, fmt.Errorf("npm version %s@%s missing dist.tarball", name, ver)
	}

	art, err := downloadTarball(ctx, st, client, vm, opts.Refresh, opts.WrapRead)
	if err != nil {
		return nil, err
	}
	out := []*store.Artifact{art}

	// Pull platform-matching optionalDependencies (e.g. @esbuild/linux-x64, @rollup/rollup-win32-x64-msvc).
	for optName, optVer := range vm.OptionalDependencies {
		cleanVer := strings.TrimLeft(strings.TrimSpace(optVer), "^~=")
		if cleanVer == "" {
			continue
		}
		if len(opts.Platforms) > 0 && !optionalDepMatchesPlatforms(optName, opts.Platforms) {
			continue
		}
		sub, subErr := PullPackage(ctx, st, PullOptions{
			Client:    client,
			Upstream:  upstream,
			Spec:      optName + "@" + cleanVer,
			Platforms: opts.Platforms,
			Refresh:   opts.Refresh,
			WrapRead:  opts.WrapRead,
		})
		if subErr == nil {
			out = append(out, sub...)
		}
	}
	return out, nil
}

// PullPackageLock parses a package-lock.json (v2/v3) and downloads tarballs matching opts.Platforms.
func PullPackageLock(ctx context.Context, st *store.Store, lockPath string, opts PullOptions) ([]*store.Artifact, error) {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, fmt.Errorf("read package-lock %s: %w", lockPath, err)
	}
	var lock struct {
		Packages map[string]struct {
			Name                 string            `json:"name"`
			Version              string            `json:"version"`
			Resolved             string            `json:"resolved"`
			Integrity            string            `json:"integrity"`
			Dependencies         map[string]string `json:"dependencies"`
			OptionalDependencies map[string]string `json:"optionalDependencies"`
			OS                   []string          `json:"os"`
			CPU                  []string          `json:"cpu"`
			Optional             bool              `json:"optional"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("parse package-lock %s: %w", lockPath, err)
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}

	var out []*store.Artifact
	for pkgPath, entry := range lock.Packages {
		if pkgPath == "" || entry.Resolved == "" || entry.Version == "" {
			continue
		}
		if !matchesOSCPU(entry.OS, entry.CPU, opts.Platforms) {
			continue
		}
		pkgName := entry.Name
		if pkgName == "" {
			pkgName = extractPkgNameFromLockPath(pkgPath)
		}
		if pkgName == "" {
			continue
		}
		vm := npmVersionMeta{
			Name:                 pkgName,
			Version:              entry.Version,
			Dependencies:         entry.Dependencies,
			OptionalDependencies: entry.OptionalDependencies,
			OS:                   entry.OS,
			CPU:                  entry.CPU,
		}
		vm.Dist.Tarball = entry.Resolved
		vm.Dist.Integrity = entry.Integrity

		art, err := downloadTarball(ctx, st, client, vm, opts.Refresh, opts.WrapRead)
		if err != nil {
			return out, err
		}
		out = append(out, art)
	}
	return out, nil
}

func downloadTarball(
	ctx context.Context,
	st *store.Store,
	client *http.Client,
	vm npmVersionMeta,
	refresh bool,
	wrap func(r io.Reader, total int64, label string) io.Reader,
) (*store.Artifact, error) {
	filename := path.Base(vm.Dist.Tarball)
	if idx := strings.Index(filename, "?"); idx >= 0 {
		filename = filename[:idx]
	}
	if filename == "" || filename == "." {
		filename = fmt.Sprintf("%s-%s.tgz", path.Base(vm.Name), vm.Version)
	}
	servePath := fmt.Sprintf("/npm/%s/-/%s", vm.Name, filename)
	if !refresh {
		if existing, err := st.FindByServePath(servePath); err == nil {
			return existing, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vm.Dist.Tarball, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gobag")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download npm tarball %s: %w", vm.Dist.Tarball, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download npm tarball %s: HTTP %d", vm.Dist.Tarball, resp.StatusCode)
	}

	var body io.Reader = resp.Body
	if wrap != nil {
		body = wrap(body, resp.ContentLength, filename)
	}
	digest, size, err := st.PutBlob(body)
	if err != nil {
		return nil, err
	}

	metaMap := map[string]any{
		"integrity":            vm.Dist.Integrity,
		"shasum":               vm.Dist.Shasum,
		"dependencies":         vm.Dependencies,
		"optionalDependencies": vm.OptionalDependencies,
		"peerDependencies":     vm.PeerDependencies,
		"os":                   vm.OS,
		"cpu":                  vm.CPU,
		"bin":                  vm.Bin,
	}
	metaBytes, _ := json.Marshal(metaMap)

	platform := "any"
	if len(vm.OS) == 1 && len(vm.CPU) == 1 {
		platform = manifest.NormalizePlatform(vm.OS[0] + "/" + vm.CPU[0])
	}

	art := &store.Artifact{
		Ecosystem:    EcosystemName,
		Name:         vm.Name,
		Version:      vm.Version,
		Platform:     platform,
		Filename:     filename,
		BlobSHA256:   digest,
		SizeBytes:    size,
		ContentType:  "application/gzip",
		SourceURL:    vm.Dist.Tarball,
		ServePath:    servePath,
		MetadataJSON: string(metaBytes),
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, err
	}
	return art, nil
}

func escapePkgName(name string) string {
	if strings.HasPrefix(name, "@") {
		return "@" + url.PathEscape(strings.TrimPrefix(name, "@"))
	}
	return url.PathEscape(name)
}

func extractPkgNameFromLockPath(pkgPath string) string {
	idx := strings.LastIndex(pkgPath, "node_modules/")
	if idx < 0 {
		return ""
	}
	return pkgPath[idx+len("node_modules/"):]
}

func matchesOSCPU(osList, cpuList, platforms []string) bool {
	if len(osList) == 0 && len(cpuList) == 0 {
		return true
	}
	if len(platforms) == 0 {
		return true
	}
	for _, p := range platforms {
		np := manifest.NormalizePlatform(p)
		goOS, goArch, ok := strings.Cut(np, "/")
		if !ok {
			continue
		}
		npmOS := goOS
		if goOS == "windows" {
			npmOS = "win32"
		}
		npmCPU := goArch
		if goArch == "amd64" {
			npmCPU = "x64"
		}
		osOK := len(osList) == 0 || containsNPMToken(osList, npmOS)
		cpuOK := len(cpuList) == 0 || containsNPMToken(cpuList, npmCPU)
		if osOK && cpuOK {
			return true
		}
	}
	return false
}

func containsNPMToken(list []string, target string) bool {
	hasPositive := false
	for _, item := range list {
		if strings.HasPrefix(item, "!") {
			if strings.EqualFold(item[1:], target) {
				return false
			}
			continue
		}
		hasPositive = true
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return !hasPositive
}

func optionalDepMatchesPlatforms(name string, platforms []string) bool {
	lower := strings.ToLower(name)
	hasOSHint := strings.Contains(lower, "linux") || strings.Contains(lower, "darwin") || strings.Contains(lower, "win32") || strings.Contains(lower, "windows")
	if !hasOSHint {
		return true
	}
	for _, p := range platforms {
		if manifest.MatchPlatformFilename(name, p) {
			return true
		}
	}
	return false
}
