package raw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const EcosystemName = "url"

// Adapter serves stored direct URLs under /raw/<host>/<path> and friendly aliases under /files/<alias>.
type Adapter struct {
	prefix string
}

// NewRawAdapter returns the /raw/ adapter.
func NewRawAdapter() *Adapter { return &Adapter{prefix: "/raw/"} }

// NewFilesAdapter returns the /files/ alias adapter.
func NewFilesAdapter() *Adapter { return &Adapter{prefix: "/files/"} }

func (a *Adapter) Ecosystem() string { return EcosystemName }
func (a *Adapter) Prefix() string    { return a.prefix }

func (a *Adapter) Handler(st *store.Store, _ bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == a.prefix || r.URL.Path == strings.TrimSuffix(a.prefix, "/") {
			serveIndex(w, st)
			return
		}
		art, err := st.FindByServePath(r.URL.Path)
		if err != nil {
			// Also check alternate serve path stored in metadata (raw vs alias).
			art = findByAltPath(st, r.URL.Path)
		}
		if art == nil {
			server.WriteMiss(w, EcosystemName, r.URL.Path)
			return
		}
		server.ServeArtifactBlob(w, r, st, art)
	})
}

func serveIndex(w http.ResponseWriter, st *store.Store) {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(items)
}

func findByAltPath(st *store.Store, reqPath string) *store.Artifact {
	items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
	if err != nil {
		return nil
	}
	for i := range items {
		var meta map[string]string
		if json.Unmarshal([]byte(items[i].MetadataJSON), &meta) == nil {
			if meta["raw_path"] == reqPath || meta["alias_path"] == reqPath {
				return &items[i]
			}
		}
	}
	return nil
}

// PullOptions controls pulling a direct URL into the store.
type PullOptions struct {
	Client   *http.Client
	Entry    manifest.URLEntry
	Refresh  bool
	WrapRead func(r io.Reader, total int64, label string) io.Reader
}

// Pull downloads a direct URL into st, verifying optional SHA-256 and never persisting auth headers.
func Pull(ctx context.Context, st *store.Store, opts PullOptions) (*store.Artifact, bool, error) {
	if opts.Entry.URL == "" {
		return nil, false, fmt.Errorf("url entry requires a non-empty url")
	}
	parsed, err := url.Parse(opts.Entry.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, false, fmt.Errorf("invalid url %q", opts.Entry.URL)
	}

	rawPath := "/raw/" + parsed.Host + path.Clean("/"+parsed.Path)
	aliasPath := ""
	servePath := rawPath
	if opts.Entry.As != "" {
		aliasPath = "/files/" + strings.TrimPrefix(path.Clean("/"+opts.Entry.As), "/")
		servePath = aliasPath
	}
	filename := path.Base(parsed.Path)
	if opts.Entry.As != "" {
		filename = path.Base(opts.Entry.As)
	}
	if filename == "." || filename == "/" || filename == "" {
		filename = "download"
	}
	name := filename
	if opts.Entry.As != "" {
		name = strings.TrimPrefix(opts.Entry.As, "/")
	}

	if !opts.Refresh {
		if existing, err := st.FindByServePath(servePath); err == nil {
			return existing, false, nil
		}
	}

	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.Entry.URL, nil)
	if err != nil {
		return nil, false, err
	}
	for k, v := range manifest.ExpandEnvHeaders(opts.Entry.Headers) {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("download %s: %w", opts.Entry.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("download %s: unexpected HTTP %d", opts.Entry.URL, resp.StatusCode)
	}

	var body io.Reader = resp.Body
	if opts.WrapRead != nil {
		body = opts.WrapRead(body, resp.ContentLength, filename)
	}

	digest, size, err := st.PutBlob(body)
	if err != nil {
		return nil, false, err
	}
	if want := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(opts.Entry.SHA256), "sha256:")); want != "" && want != digest {
		return nil, false, fmt.Errorf("checksum mismatch for %s: got %s, want %s", opts.Entry.URL, digest, want)
	}

	metaBytes, _ := json.Marshal(map[string]string{
		"raw_path":   rawPath,
		"alias_path": aliasPath,
	})
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	art := &store.Artifact{
		Ecosystem:    EcosystemName,
		Name:         name,
		Version:      "direct",
		Platform:     "any",
		Filename:     filename,
		BlobSHA256:   digest,
		SizeBytes:    size,
		ContentType:  ct,
		SourceURL:    opts.Entry.URL,
		ServePath:    servePath,
		MetadataJSON: string(metaBytes),
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, false, err
	}
	return art, true, nil
}
