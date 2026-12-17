package archive

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/klauspost/compress/zstd"
	"github.com/yasn77/gobag/internal/store"
)

// Format identifies a packed bag archive format.
type Format string

const (
	FormatDir    Format = "dir"
	FormatTarZst Format = "tar.zst"
	FormatTarGz  Format = "tar.gz"
	FormatTar    Format = "tar"
	FormatOCITar Format = "oci.tar"
)

// DetectFormat determines whether path is a directory or a supported archive file.
func DetectFormat(path string) (Format, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Treat non-existent path as directory unless it has an archive suffix.
			return formatFromName(path), nil
		}
		return "", err
	}
	if info.IsDir() {
		return FormatDir, nil
	}
	f := formatFromName(path)
	if f == FormatDir {
		return FormatTarZst, nil
	}
	return f, nil
}

func formatFromName(path string) Format {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".tar.zst"), strings.HasSuffix(lower, ".tzst"), strings.HasSuffix(lower, ".gobag"):
		return FormatTarZst
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return FormatTarGz
	case strings.HasSuffix(lower, ".oci.tar"):
		return FormatOCITar
	case strings.HasSuffix(lower, ".tar"):
		return FormatTar
	default:
		return FormatDir
	}
}

// IsArchive reports whether path refers to a packed archive rather than a bag directory.
func IsArchive(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return formatFromName(path) != FormatDir
	}
	return !info.IsDir()
}

// OpenedBag wraps a Store that may have been extracted from a packed archive into a temporary directory.
type OpenedBag struct {
	Store       *store.Store
	SourcePath  string
	FromArchive bool
	TempDir     string
}

// Close closes the underlying store and removes any temporary extracted directory.
func (o *OpenedBag) Close() error {
	if o == nil {
		return nil
	}
	var errs []error
	if o.Store != nil {
		if err := o.Store.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if o.TempDir != "" {
		if err := os.RemoveAll(o.TempDir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// OpenBag opens either a bag directory directly or transparently extracts an archive to a temp directory.
// If readOnly is false and path is an archive, an error is returned unless caller unpacks first.
func OpenBag(path string, readOnly bool, onBytes func(written, total int64)) (*OpenedBag, error) {
	if !IsArchive(path) {
		st, err := store.Open(path)
		if err != nil {
			return nil, err
		}
		return &OpenedBag{Store: st, SourcePath: path}, nil
	}
	if !readOnly {
		return nil, fmt.Errorf("%s is a packed archive; unpack it with 'gobag unpack' before modifying", path)
	}
	tmpDir, err := os.MkdirTemp("", "gobag-bag-*")
	if err != nil {
		return nil, fmt.Errorf("create temp extraction dir: %w", err)
	}
	fmtKind, _ := DetectFormat(path)
	if fmtKind == FormatOCITar {
		if err := extractOCITarBag(path, tmpDir); err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, fmt.Errorf("extract bag from OCI archive %s: %w", path, err)
		}
	} else if err := UnpackTarball(path, tmpDir, onBytes); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("extract bag archive %s: %w", path, err)
	}
	bagRoot := resolveExtractedRoot(tmpDir)
	st, err := store.Open(bagRoot)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("open extracted bag: %w", err)
	}
	return &OpenedBag{
		Store:       st,
		SourcePath:  path,
		FromArchive: true,
		TempDir:     tmpDir,
	}, nil
}

// resolveExtractedRoot handles archives that either place gobag.db at root or under a top-level folder (e.g. bag/).
func resolveExtractedRoot(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "gobag.db")); err == nil {
		return dir
	}
	if _, err := os.Stat(filepath.Join(dir, "bag", "gobag.db")); err == nil {
		return filepath.Join(dir, "bag")
	}
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		candidate := filepath.Join(dir, entries[0].Name())
		if _, err := os.Stat(filepath.Join(candidate, "gobag.db")); err == nil {
			return candidate
		}
	}
	return dir
}

// PackTarball archives bagDir into outPath (.tar.zst, .tar.gz, or .tar).
func PackTarball(bagDir, outPath string, onBytes func(written, total int64)) error {
	// Calculate total size for progress reporting.
	var total int64
	_ = filepath.WalkDir(bagDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if skipPackFile(bagDir, path) {
			return nil
		}
		if info, statErr := d.Info(); statErr == nil {
			total += info.Size()
		}
		return nil
	})

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	outFile, err := os.Create(outPath)
	if err != nil {
		return fmt.Errorf("create archive %s: %w", outPath, err)
	}
	defer func() { _ = outFile.Close() }()

	format := formatFromName(outPath)
	var compCloser io.Closer
	var tarOut io.Writer

	switch format {
	case FormatTarGz:
		gw := gzip.NewWriter(outFile)
		tarOut = gw
		compCloser = gw
	case FormatTar:
		tarOut = outFile
	default:
		zw, err := zstd.NewWriter(outFile, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			return fmt.Errorf("init zstd encoder: %w", err)
		}
		tarOut = zw
		compCloser = zw
	}

	tw := tar.NewWriter(tarOut)
	var written int64
	walkErr := filepath.WalkDir(bagDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == bagDir || skipPackFile(bagDir, path) {
			if d.IsDir() && strings.HasPrefix(filepath.Base(path), "tmp") && filepath.Base(filepath.Dir(path)) == "blobs" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(bagDir, path)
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
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(tw, f)
		_ = f.Close()
		if copyErr != nil {
			return copyErr
		}
		written += n
		if onBytes != nil {
			onBytes(written, total)
		}
		return nil
	})
	if walkErr != nil {
		_ = tw.Close()
		if compCloser != nil {
			_ = compCloser.Close()
		}
		return walkErr
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if compCloser != nil {
		if err := compCloser.Close(); err != nil {
			return err
		}
	}
	return outFile.Close()
}

func skipPackFile(bagDir, path string) bool {
	rel, err := filepath.Rel(bagDir, path)
	if err != nil {
		return false
	}
	slash := filepath.ToSlash(rel)
	if strings.HasPrefix(slash, "blobs/tmp") {
		return true
	}
	base := filepath.Base(path)
	return strings.HasSuffix(base, "-wal") || strings.HasSuffix(base, "-shm")
}

// UnpackTarball extracts a .tar.zst, .tar.gz, or .tar bag archive into destDir safely (preventing zip-slip).
func UnpackTarball(archivePath, destDir string, onBytes func(written, total int64)) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil {
		return err
	}
	total := stat.Size()

	var reader io.Reader = f
	if onBytes != nil {
		reader = &countingReader{r: f, total: total, onBytes: onBytes}
	}

	format, err := DetectFormat(archivePath)
	if err != nil {
		return err
	}

	var tarIn io.Reader
	var compCloser io.Closer

	switch format {
	case FormatTarGz:
		gr, err := gzip.NewReader(reader)
		if err != nil {
			return fmt.Errorf("open gzip stream: %w", err)
		}
		tarIn = gr
		compCloser = gr
	case FormatTar:
		tarIn = reader
	default:
		zr, err := zstd.NewReader(reader)
		if err != nil {
			return fmt.Errorf("open zstd stream: %w", err)
		}
		tarIn = zr
		defer zr.Close()
	}
	if compCloser != nil {
		defer func() { _ = compCloser.Close() }()
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)

	tr := tar.NewReader(tarIn)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}
		name := strings.TrimPrefix(filepath.Clean(filepath.FromSlash(hdr.Name)), string(os.PathSeparator))
		if name == "." || name == "" {
			continue
		}
		target := filepath.Join(destDir, name)
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), cleanDest) && filepath.Clean(target) != filepath.Clean(destDir) {
			return fmt.Errorf("illegal path in archive: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

type countingReader struct {
	r       io.Reader
	read    int64
	total   int64
	onBytes func(written, total int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.read += int64(n)
		c.onBytes(c.read, c.total)
	}
	return n, err
}

func extractOCITarBag(ociTarPath, destDir string) error {
	img, err := tarball.ImageFromPath(ociTarPath, nil)
	if err != nil {
		return err
	}
	layers, err := img.Layers()
	if err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	for _, layer := range layers {
		rc, err := layer.Uncompressed()
		if err != nil {
			return err
		}
		tr := tar.NewReader(rc)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = rc.Close()
				return err
			}
			cleanName := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+hdr.Name)), "/")
			if !strings.HasPrefix(cleanName, "bag/") {
				continue
			}
			target := filepath.Join(destDir, filepath.FromSlash(cleanName))
			if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), cleanDest) {
				_ = rc.Close()
				return fmt.Errorf("illegal path in OCI layer: %s", hdr.Name)
			}
			switch hdr.Typeflag {
			case tar.TypeDir:
				_ = os.MkdirAll(target, 0o755)
			case tar.TypeReg:
				_ = os.MkdirAll(filepath.Dir(target), 0o755)
				out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
				if err != nil {
					_ = rc.Close()
					return err
				}
				_, copyErr := io.Copy(out, tr)
				_ = out.Close()
				if copyErr != nil {
					_ = rc.Close()
					return copyErr
				}
			}
		}
		_ = rc.Close()
	}
	return nil
}
