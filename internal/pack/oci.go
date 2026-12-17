package pack

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// OCIOptions configures packing a gobag directory into a runnable OCI image.
type OCIOptions struct {
	BagDir     string
	Tag        string            // image tag e.g. "client-bag:latest" or "ghcr.io/org/bag:v1"
	OutputPath string            // optional .oci.tar output file path
	PushRef    string            // optional remote registry reference to push directly
	BaseImage  string            // optional remote base image (e.g. ghcr.io/yasn77/gobag:latest)
	BaseTar    string            // optional local base OCI tarball
	BinaryPath string            // optional static linux gobag binary path to embed at /gobag
	Arch       string            // target arch when building from empty.Image + BinaryPath (default amd64)
	ListenAddr string            // default ":8080"
	Transport  http.RoundTripper // optional custom transport for tests/registries
}

// BuildOCI constructs a self-contained runnable OCI image containing the bag at /bag
// and either writes it as a Docker/OCI tarball, pushes it to a registry, or both.
func BuildOCI(ctx context.Context, opts OCIOptions) (v1.Image, error) {
	if opts.BagDir == "" {
		return nil, fmt.Errorf("bag directory is required")
	}
	if opts.Tag == "" {
		if opts.PushRef != "" {
			opts.Tag = opts.PushRef
		} else {
			opts.Tag = "gobag-bundle:latest"
		}
	}
	if opts.ListenAddr == "" {
		opts.ListenAddr = ":8080"
	}
	if opts.Arch == "" {
		opts.Arch = "amd64"
	}

	var base v1.Image
	var err error
	switch {
	case opts.BaseTar != "":
		base, err = tarball.ImageFromPath(opts.BaseTar, nil)
		if err != nil {
			return nil, fmt.Errorf("load base OCI tarball %s: %w", opts.BaseTar, err)
		}
	case opts.BaseImage != "":
		baseRef, err := name.ParseReference(opts.BaseImage, name.Insecure)
		if err != nil {
			return nil, fmt.Errorf("parse base image %q: %w", opts.BaseImage, err)
		}
		rOpts := []remote.Option{remote.WithContext(ctx)}
		if opts.Transport != nil {
			rOpts = append(rOpts, remote.WithTransport(opts.Transport))
		}
		base, err = remote.Image(baseRef, rOpts...)
		if err != nil {
			return nil, fmt.Errorf("pull base image %s: %w", opts.BaseImage, err)
		}
	default:
		base = empty.Image
	}

	var layers []v1.Layer

	// Optional static binary layer placing /gobag directly in the runnable container.
	if opts.BinaryPath != "" {
		binLayer, err := makeBinaryLayer(opts.BinaryPath)
		if err != nil {
			return nil, err
		}
		layers = append(layers, binLayer)
	}

	// Bag data layer placing all bag files under /bag/.
	bagLayer, err := makeBagLayer(opts.BagDir)
	if err != nil {
		return nil, err
	}
	layers = append(layers, bagLayer)

	img, err := mutate.AppendLayers(base, layers...)
	if err != nil {
		return nil, fmt.Errorf("append OCI layers: %w", err)
	}

	cf, err := img.ConfigFile()
	if err != nil {
		return nil, err
	}
	cf = cf.DeepCopy()
	if cf.OS == "" {
		cf.OS = "linux"
	}
	if cf.Architecture == "" {
		cf.Architecture = opts.Arch
	}
	cf.Config.Entrypoint = []string{"/gobag"}
	cf.Config.Cmd = []string{"serve", "--bag", "/bag", "--listen", opts.ListenAddr}
	cf.Config.ExposedPorts = map[string]struct{}{"8080/tcp": {}}
	cf.Config.Env = append(cf.Config.Env, "GOBAG_BAG=/bag")
	if cf.Config.Labels == nil {
		cf.Config.Labels = make(map[string]string)
	}
	cf.Config.Labels["org.opencontainers.image.title"] = "gobag"
	cf.Config.Labels["org.opencontainers.image.description"] = "Self-contained offline dependency registry bag"

	img, err = mutate.ConfigFile(img, cf)
	if err != nil {
		return nil, fmt.Errorf("configure OCI image: %w", err)
	}

	if opts.OutputPath != "" {
		tagRef, err := name.NewTag(opts.Tag, name.Insecure)
		if err != nil {
			return nil, fmt.Errorf("invalid image tag %q: %w", opts.Tag, err)
		}
		if err := os.MkdirAll(filepath.Dir(opts.OutputPath), 0o755); err != nil {
			return nil, err
		}
		if err := tarball.WriteToFile(opts.OutputPath, tagRef, img); err != nil {
			return nil, fmt.Errorf("write OCI tarball %s: %w", opts.OutputPath, err)
		}
	}

	if opts.PushRef != "" {
		pushRef, err := name.ParseReference(opts.PushRef, name.Insecure)
		if err != nil {
			return nil, fmt.Errorf("invalid push reference %q: %w", opts.PushRef, err)
		}
		rOpts := []remote.Option{remote.WithContext(ctx)}
		if opts.Transport != nil {
			rOpts = append(rOpts, remote.WithTransport(opts.Transport))
		}
		if err := remote.Write(pushRef, img, rOpts...); err != nil {
			return nil, fmt.Errorf("push OCI image %s: %w", opts.PushRef, err)
		}
	}

	return img, nil
}

func makeBinaryLayer(binaryPath string) (v1.Layer, error) {
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		return nil, fmt.Errorf("read binary %s: %w", binaryPath, err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name: "gobag",
		Mode: 0o755,
		Size: int64(len(data)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(data); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	tarBytes := buf.Bytes()
	return tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(tarBytes)), nil
	})
}

func makeBagLayer(bagDir string) (v1.Layer, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	err := filepath.WalkDir(bagDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == bagDir {
			return nil
		}
		rel, err := filepath.Rel(bagDir, p)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if strings.HasPrefix(slash, "blobs/tmp") || strings.HasSuffix(slash, "-wal") || strings.HasSuffix(slash, "-shm") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = "bag/" + slash
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, f)
		_ = f.Close()
		return copyErr
	})
	if err != nil {
		_ = tw.Close()
		return nil, fmt.Errorf("build bag OCI layer: %w", err)
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	tarBytes := buf.Bytes()
	return tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(tarBytes)), nil
	})
}
