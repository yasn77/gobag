package git

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const EcosystemName = "git"

// Adapter serves mirrored bare Git repositories over read-only Git Dumb HTTP under /git/.
// Dumb HTTP works in pure Go with zero runtime dependency on the git binary inside scratch/distroless containers.
type Adapter struct {
	UpstreamScheme string // defaults to "https" when pulling through on cache miss

	mu        sync.Mutex
	cacheDir  string
	unpacked  map[string]string // servePath -> extracted bare repo dir
	pullMu    sync.Mutex
	pullLocks map[string]*sync.Mutex
}

// NewAdapter constructs the Git HTTP adapter.
func NewAdapter() *Adapter {
	return &Adapter{
		unpacked:  make(map[string]string),
		pullLocks: make(map[string]*sync.Mutex),
	}
}

func (a *Adapter) Ecosystem() string { return EcosystemName }
func (a *Adapter) Prefix() string    { return "/git/" }

func (a *Adapter) lockRepo(servePath string) *sync.Mutex {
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

func (a *Adapter) Handler(st *store.Store, online bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "read-only git mirror", http.StatusMethodNotAllowed)
			return
		}
		// Route format: /git/<host>/<owner>/<repo>.git/<git-file-path>
		// Split at ".git/"
		idx := strings.Index(r.URL.Path, ".git/")
		if idx < 0 {
			server.WriteMiss(w, EcosystemName, r.URL.Path)
			return
		}
		repoServePath := r.URL.Path[:idx+4] // includes .git
		relFile := strings.TrimPrefix(r.URL.Path[idx+5:], "/")

		art, err := st.FindByServePath(repoServePath)
		cachedNow := false
		if err != nil {
			if !online {
				server.WriteMiss(w, EcosystemName, r.URL.Path)
				return
			}
			pl := a.lockRepo(repoServePath)
			pl.Lock()
			art, err = st.FindByServePath(repoServePath)
			if err != nil {
				scheme := a.UpstreamScheme
				if scheme == "" {
					scheme = "https"
				}
				upstreamURL := fmt.Sprintf("%s://%s", scheme, strings.TrimPrefix(repoServePath, "/git/"))
				art, err = PullRepo(r.Context(), st, PullOptions{URL: upstreamURL})
				if err == nil {
					cachedNow = true
				}
			}
			pl.Unlock()
			if err != nil {
				http.Error(w, "pull-through git clone failed: "+err.Error(), http.StatusBadGateway)
				return
			}
		}
		bareDir, err := a.ensureExtracted(st, art)
		if err != nil {
			http.Error(w, "failed to prepare git mirror: "+err.Error(), http.StatusInternalServerError)
			return
		}

		cleanRel := filepath.Clean(filepath.FromSlash(relFile))
		if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
			http.Error(w, "invalid path", http.StatusBadRequest)
			return
		}
		fullPath := filepath.Join(bareDir, cleanRel)
		info, err := os.Stat(fullPath)
		if err != nil || info.IsDir() {
			server.WriteMiss(w, EcosystemName, r.URL.Path)
			return
		}
		if cachedNow {
			w.Header().Set("X-Gobag-Hit", "false")
			w.Header().Set("X-Gobag-Cached", "true")
		} else {
			w.Header().Set("X-Gobag-Hit", "true")
		}
		http.ServeFile(w, r, fullPath)
	})
}

func (a *Adapter) ensureExtracted(st *store.Store, art *store.Artifact) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := art.ServePath + "@" + art.BlobSHA256
	if dir, ok := a.unpacked[key]; ok {
		if _, err := os.Stat(dir); err == nil {
			return dir, nil
		}
	}
	if a.cacheDir == "" {
		dir, err := os.MkdirTemp("", "gobag-git-serve-*")
		if err != nil {
			return "", err
		}
		a.cacheDir = dir
	}
	target := filepath.Join(a.cacheDir, art.ID)
	_ = os.RemoveAll(target)
	f, err := st.OpenBlob(art.BlobSHA256)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if err := extractTarGz(f, target); err != nil {
		return "", err
	}
	a.unpacked[key] = target
	return target, nil
}

// CanonicalServePath maps a Git repo URL (e.g. https://github.com/org/repo.git) to /git/github.com/org/repo.git.
func CanonicalServePath(rawURL string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "", "", fmt.Errorf("invalid git repo url %q", rawURL)
	}
	cleanPath := strings.TrimPrefix(path.Clean("/"+u.Path), "/")
	if !strings.HasSuffix(cleanPath, ".git") {
		cleanPath += ".git"
	}
	name := u.Host + "/" + strings.TrimSuffix(cleanPath, ".git")
	return "/git/" + u.Host + "/" + cleanPath, name, nil
}

// PullOptions configures mirroring a Git repository into the bag.
type PullOptions struct {
	URL     string
	Refs    []string
	Refresh bool
}

// PullRepo clones a bare mirror of opts.URL, runs `git update-server-info`, and archives it into CAS.
func PullRepo(ctx context.Context, st *store.Store, opts PullOptions) (*store.Artifact, error) {
	servePath, name, err := CanonicalServePath(opts.URL)
	if err != nil {
		return nil, err
	}
	if !opts.Refresh {
		if existing, err := st.FindByServePath(servePath); err == nil {
			return existing, nil
		}
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git binary required on PATH to mirror repositories: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "gobag-git-clone-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	bareDir := filepath.Join(tmpDir, "repo.git")
	cloneCmd := exec.CommandContext(ctx, gitBin, "clone", "--bare", opts.URL, bareDir)
	if out, err := cloneCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("git clone --bare %s failed: %w (%s)", opts.URL, err, strings.TrimSpace(string(out)))
	}

	// Ensure dumb HTTP index files (info/refs, objects/info/packs) exist for zero-git serving.
	updCmd := exec.CommandContext(ctx, gitBin, "--git-dir", bareDir, "update-server-info")
	if out, err := updCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("git update-server-info failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	tarPath := filepath.Join(tmpDir, "repo.tar.gz")
	if err := archiveTarGz(bareDir, tarPath); err != nil {
		return nil, err
	}
	f, err := os.Open(tarPath)
	if err != nil {
		return nil, err
	}
	digest, size, putErr := st.PutBlob(f)
	_ = f.Close()
	if putErr != nil {
		return nil, putErr
	}

	ver := "mirror"
	if len(opts.Refs) > 0 {
		ver = strings.Join(opts.Refs, ",")
	}
	art := &store.Artifact{
		Ecosystem:   EcosystemName,
		Name:        name,
		Version:     ver,
		Platform:    "any",
		Filename:    path.Base(servePath) + ".tar.gz",
		BlobSHA256:  digest,
		SizeBytes:   size,
		ContentType: "application/gzip",
		SourceURL:   opts.URL,
		ServePath:   servePath,
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, err
	}
	return art, nil
}

func archiveTarGz(srcDir, dstFile string) error {
	f, err := os.Create(dstFile)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	err = filepath.WalkDir(srcDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || p == srcDir {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, in)
		_ = in.Close()
		return copyErr
	})
	if err != nil {
		_ = tw.Close()
		_ = gw.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	return f.Close()
}

func extractTarGz(r io.Reader, dstDir string) error {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(dstDir) + string(os.PathSeparator)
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
		target := filepath.Join(dstDir, rel)
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), cleanDest) {
			return fmt.Errorf("illegal path in git archive: %s", hdr.Name)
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
