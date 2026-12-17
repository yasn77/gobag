package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/yasn77/gobag/internal/manifest"
	"github.com/yasn77/gobag/internal/server"
	"github.com/yasn77/gobag/internal/store"
)

const EcosystemName = "oci"

// Adapter serves a read-only OCI Distribution Spec registry under /v2/.
type Adapter struct {
	UpstreamRegistry string // optional upstream registry host for pull-through (defaults to Docker Hub / embedded host)
	Transport        http.RoundTripper

	pullMu    sync.Mutex
	pullLocks map[string]*sync.Mutex
}

// NewAdapter constructs the OCI /v2/ HTTP adapter.
func NewAdapter() *Adapter {
	return &Adapter{
		UpstreamRegistry: os.Getenv("GOBAG_OCI_UPSTREAM"),
		pullLocks:        make(map[string]*sync.Mutex),
	}
}

func (a *Adapter) Ecosystem() string { return EcosystemName }
func (a *Adapter) Prefix() string    { return "/v2/" }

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

func (a *Adapter) Handler(st *store.Store, online bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "read-only oci registry", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/v2/" || r.URL.Path == "/v2" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
			return
		}
		if r.URL.Path == "/v2/_catalog" {
			items, err := st.List(store.ListFilter{Ecosystem: EcosystemName})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			seen := make(map[string]struct{})
			var repos []string
			for _, it := range items {
				if _, ok := seen[it.Name]; !ok {
					seen[it.Name] = struct{}{}
					repos = append(repos, it.Name)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"repositories": repos})
			return
		}

		// Direct lookup by ServePath: /v2/<repo>/manifests/<ref> or /v2/<repo>/blobs/<digest>
		if art, err := st.FindByServePath(r.URL.Path); err == nil {
			w.Header().Set("Docker-Content-Digest", "sha256:"+art.BlobSHA256)
			server.ServeArtifactBlob(w, r, st, art)
			return
		}

		if online {
			trimmed := strings.TrimPrefix(r.URL.Path, "/v2/")
			if repo, ref, ok := strings.Cut(trimmed, "/manifests/"); ok && repo != "" && ref != "" {
				pl := a.lockPath(r.URL.Path)
				pl.Lock()
				defer pl.Unlock()

				if art, err := st.FindByServePath(r.URL.Path); err == nil {
					w.Header().Set("Docker-Content-Digest", "sha256:"+art.BlobSHA256)
					server.ServeArtifactBlob(w, r, st, art)
					return
				}

				baseRepo := repo
				if a.UpstreamRegistry != "" {
					baseRepo = strings.TrimSuffix(a.UpstreamRegistry, "/") + "/" + repo
				}
				imgRef := baseRepo + ":" + ref
				if strings.HasPrefix(ref, "sha256:") {
					imgRef = baseRepo + "@" + ref
				}
				if _, err := PullImage(r.Context(), st, PullOptions{
					Ref:       imgRef,
					Platforms: []string{manifest.DefaultPlatform()},
					Transport: a.Transport,
				}); err != nil {
					http.Error(w, "pull-through oci image failed: "+err.Error(), http.StatusBadGateway)
					return
				}
				if art, err := st.FindByServePath(r.URL.Path); err == nil {
					w.Header().Set("Docker-Content-Digest", "sha256:"+art.BlobSHA256)
					server.ServePulledArtifactBlob(w, r, st, art)
					return
				}
			}
		}

		server.WriteMiss(w, EcosystemName, r.URL.Path)
	})
}

// PullOptions configures pulling an OCI image or Helm OCI chart into the bag.
type PullOptions struct {
	Ref       string // e.g. "nginx:1.27-alpine" or "oci://registry/repo:tag"
	Platforms []string
	Transport http.RoundTripper
	Refresh   bool
}

// PullImage fetches an OCI image (or multi-arch image index filtered by opts.Platforms) into st.
func PullImage(ctx context.Context, st *store.Store, opts PullOptions) ([]*store.Artifact, error) {
	refStr := strings.TrimPrefix(strings.TrimSpace(opts.Ref), "oci://")
	if refStr == "" {
		return nil, fmt.Errorf("empty oci image reference")
	}
	ref, err := name.ParseReference(refStr, name.Insecure)
	if err != nil {
		return nil, fmt.Errorf("parse oci reference %q: %w", refStr, err)
	}

	repoPath := ref.Context().RepositoryStr()
	tagOrDigest := ref.Identifier()

	remoteOpts := []remote.Option{remote.WithContext(ctx)}
	if opts.Transport != nil {
		remoteOpts = append(remoteOpts, remote.WithTransport(opts.Transport))
	}

	desc, err := remote.Get(ref, remoteOpts...)
	if err != nil {
		return nil, fmt.Errorf("fetch oci descriptor %s: %w", refStr, err)
	}

	var stored []*store.Artifact
	if desc.MediaType.IsIndex() {
		idx, err := desc.ImageIndex()
		if err != nil {
			return nil, fmt.Errorf("read oci image index %s: %w", refStr, err)
		}
		rawIdx, err := idx.RawManifest()
		if err != nil {
			return nil, err
		}
		idxArt, err := storeManifest(st, repoPath, tagOrDigest, "multi", string(desc.MediaType), refStr, rawIdx)
		if err != nil {
			return nil, err
		}
		stored = append(stored, idxArt)

		im, err := idx.IndexManifest()
		if err != nil {
			return stored, err
		}
		for _, m := range im.Manifests {
			plat := "any"
			if m.Platform != nil && m.Platform.OS != "" {
				plat = manifest.NormalizePlatform(m.Platform.OS + "/" + m.Platform.Architecture)
				if !platformAllowed(plat, opts.Platforms) {
					continue
				}
			}
			img, err := idx.Image(m.Digest)
			if err != nil {
				continue
			}
			imgArts, err := storeImage(st, repoPath, m.Digest.String(), plat, refStr, img)
			if err != nil {
				return stored, err
			}
			stored = append(stored, imgArts...)
		}
		return stored, nil
	}

	img, err := desc.Image()
	if err != nil {
		return nil, fmt.Errorf("read oci image %s: %w", refStr, err)
	}
	plat := "any"
	if cf, err := img.ConfigFile(); err == nil && cf.OS != "" {
		plat = manifest.NormalizePlatform(cf.OS + "/" + cf.Architecture)
	}
	return storeImage(st, repoPath, tagOrDigest, plat, refStr, img)
}

func storeImage(st *store.Store, repoPath, refID, plat, srcURL string, img v1.Image) ([]*store.Artifact, error) {
	var out []*store.Artifact

	rawManifest, err := img.RawManifest()
	if err != nil {
		return nil, err
	}
	mt, _ := img.MediaType()
	manArt, err := storeManifest(st, repoPath, refID, plat, string(mt), srcURL, rawManifest)
	if err != nil {
		return nil, err
	}
	out = append(out, manArt)

	// Store config blob
	rawCfg, err := img.RawConfigFile()
	if err == nil && len(rawCfg) > 0 {
		cfgDigest, cfgSize, err := st.PutBlob(bytes.NewReader(rawCfg))
		if err != nil {
			return out, err
		}
		cfgArt := &store.Artifact{
			Ecosystem:   EcosystemName,
			Name:        repoPath,
			Version:     refID,
			Platform:    plat,
			Filename:    "config-" + cfgDigest[:12] + ".json",
			BlobSHA256:  cfgDigest,
			SizeBytes:   cfgSize,
			ContentType: "application/vnd.oci.image.config.v1+json",
			SourceURL:   srcURL,
			ServePath:   fmt.Sprintf("/v2/%s/blobs/sha256:%s", repoPath, cfgDigest),
		}
		if err := st.UpsertArtifact(cfgArt); err != nil {
			return out, err
		}
		out = append(out, cfgArt)
	}

	// Store every layer blob
	layers, err := img.Layers()
	if err != nil {
		return out, err
	}
	for _, layer := range layers {
		rc, err := layer.Compressed()
		if err != nil {
			return out, err
		}
		lDigest, lSize, putErr := st.PutBlob(rc)
		_ = rc.Close()
		if putErr != nil {
			return out, putErr
		}
		lmt, _ := layer.MediaType()
		lArt := &store.Artifact{
			Ecosystem:   EcosystemName,
			Name:        repoPath,
			Version:     refID,
			Platform:    plat,
			Filename:    "layer-" + lDigest[:12] + ".blob",
			BlobSHA256:  lDigest,
			SizeBytes:   lSize,
			ContentType: string(lmt),
			SourceURL:   srcURL,
			ServePath:   fmt.Sprintf("/v2/%s/blobs/sha256:%s", repoPath, lDigest),
		}
		if err := st.UpsertArtifact(lArt); err != nil {
			return out, err
		}
		out = append(out, lArt)
	}
	return out, nil
}

func storeManifest(st *store.Store, repoPath, refID, plat, mediaType, srcURL string, raw []byte) (*store.Artifact, error) {
	digest, size, err := st.PutBlob(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if mediaType == "" {
		mediaType = "application/vnd.oci.image.manifest.v1+json"
	}
	// Store under tag/ref AND also under digest path so digest lookups always succeed.
	art := &store.Artifact{
		Ecosystem:   EcosystemName,
		Name:        repoPath,
		Version:     refID,
		Platform:    plat,
		Filename:    "manifest-" + refID + ".json",
		BlobSHA256:  digest,
		SizeBytes:   size,
		ContentType: mediaType,
		SourceURL:   srcURL,
		ServePath:   fmt.Sprintf("/v2/%s/manifests/%s", repoPath, refID),
	}
	if err := st.UpsertArtifact(art); err != nil {
		return nil, err
	}
	digestRef := "sha256:" + digest
	if refID != digestRef {
		byDigest := *art
		byDigest.ID = ""
		byDigest.Version = digestRef
		byDigest.Filename = "manifest-" + digest[:12] + ".json"
		byDigest.ServePath = fmt.Sprintf("/v2/%s/manifests/%s", repoPath, digestRef)
		_ = st.UpsertArtifact(&byDigest)
	}
	return art, nil
}

func platformAllowed(plat string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if manifest.NormalizePlatform(a) == plat {
			return true
		}
	}
	return false
}
