package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// SchemaVersion is the current bag storage schema version.
	SchemaVersion = 1
	dbFilename    = "gobag.db"
	manifestFile  = "manifest.json"
)

// BagManifest stores top-level metadata for a portable gobag directory.
type BagManifest struct {
	SchemaVersion int       `json:"schema_version"`
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Artifact represents one stored package, binary, chart, or file entry in the bag.
type Artifact struct {
	ID           string    `json:"id" yaml:"id"`
	Ecosystem    string    `json:"ecosystem" yaml:"ecosystem"`
	Name         string    `json:"name" yaml:"name"`
	Version      string    `json:"version" yaml:"version"`
	Platform     string    `json:"platform" yaml:"platform"`
	Filename     string    `json:"filename" yaml:"filename"`
	BlobSHA256   string    `json:"blob_sha256" yaml:"blob_sha256"`
	SizeBytes    int64     `json:"size_bytes" yaml:"size_bytes"`
	ContentType  string    `json:"content_type" yaml:"content_type"`
	SourceURL    string    `json:"source_url" yaml:"source_url"`
	ServePath    string    `json:"serve_path" yaml:"serve_path"`
	MetadataJSON string    `json:"metadata_json,omitempty" yaml:"metadata_json,omitempty"`
	CreatedAt    time.Time `json:"created_at" yaml:"created_at"`
	UpdatedAt    time.Time `json:"updated_at" yaml:"updated_at"`
}

// Miss records a cache miss observed while serving offline.
type Miss struct {
	ID         int64     `json:"id" yaml:"id"`
	Ecosystem  string    `json:"ecosystem" yaml:"ecosystem"`
	Method     string    `json:"method" yaml:"method"`
	Path       string    `json:"path" yaml:"path"`
	Query      string    `json:"query,omitempty" yaml:"query,omitempty"`
	Count      int64     `json:"count" yaml:"count"`
	LastSeenAt time.Time `json:"last_seen_at" yaml:"last_seen_at"`
}

// ListFilter filters artifact queries.
type ListFilter struct {
	Ecosystem string
	Search    string
	Platform  string
	Name      string
}

// DeleteFilter selects artifacts to delete.
type DeleteFilter struct {
	IDOrPattern string
	Ecosystem   string
	All         bool
}

// EcosystemStat summarizes storage usage for a single ecosystem.
type EcosystemStat struct {
	Ecosystem  string `json:"ecosystem" yaml:"ecosystem"`
	Count      int64  `json:"count" yaml:"count"`
	TotalBytes int64  `json:"total_bytes" yaml:"total_bytes"`
}

// Stats summarizes bag inventory and deduplication savings.
type Stats struct {
	BagPath          string          `json:"bag_path" yaml:"bag_path"`
	ArtifactCount    int64           `json:"artifact_count" yaml:"artifact_count"`
	UniqueBlobs      int64           `json:"unique_blobs" yaml:"unique_blobs"`
	LogicalBytes     int64           `json:"logical_bytes" yaml:"logical_bytes"`
	DiskBytes        int64           `json:"disk_bytes" yaml:"disk_bytes"`
	DedupSavedBytes  int64           `json:"dedup_saved_bytes" yaml:"dedup_saved_bytes"`
	MissCount        int64           `json:"miss_count" yaml:"miss_count"`
	ByEcosystem      []EcosystemStat `json:"by_ecosystem" yaml:"by_ecosystem"`
	LargestArtifacts []Artifact      `json:"largest_artifacts" yaml:"largest_artifacts"`
}

// VerifyResult reports the outcome of verifying bag integrity.
type VerifyResult struct {
	CheckedArtifacts int      `json:"checked_artifacts" yaml:"checked_artifacts"`
	CheckedBlobs     int      `json:"checked_blobs" yaml:"checked_blobs"`
	MissingBlobs     []string `json:"missing_blobs,omitempty" yaml:"missing_blobs,omitempty"`
	CorruptBlobs     []string `json:"corrupt_blobs,omitempty" yaml:"corrupt_blobs,omitempty"`
	OrphanedBlobs    []string `json:"orphaned_blobs,omitempty" yaml:"orphaned_blobs,omitempty"`
}

// OK reports whether verification found zero missing or corrupt blobs.
func (v VerifyResult) OK() bool {
	return len(v.MissingBlobs) == 0 && len(v.CorruptBlobs) == 0
}

// DiffResult describes differences between two bags.
type DiffResult struct {
	OnlyInA []Artifact `json:"only_in_a" yaml:"only_in_a"`
	OnlyInB []Artifact `json:"only_in_b" yaml:"only_in_b"`
	Changed []Artifact `json:"changed" yaml:"changed"`
}

// Store manages a gobag directory (SQLite index + SHA-256 content-addressed blobs).
type Store struct {
	root string
	db   *sql.DB
}

// Open opens or initializes a gobag store at root.
func Open(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("bag path must not be empty")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve bag path: %w", err)
	}
	for _, sub := range []string{
		absRoot,
		filepath.Join(absRoot, "blobs", "sha256"),
		filepath.Join(absRoot, "blobs", "tmp"),
	} {
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return nil, fmt.Errorf("create bag directory %s: %w", sub, err)
		}
	}

	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)",
		filepath.ToSlash(filepath.Join(absRoot, dbFilename)))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	db.SetMaxOpenConns(1)

	s := &Store{root: absRoot, db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.ensureManifest(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying SQLite database cleanly.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	// Checkpoint WAL so the bag directory is self-contained when copied or packed.
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return s.db.Close()
}

// Root returns the absolute root path of the bag.
func (s *Store) Root() string {
	return s.root
}

func (s *Store) migrate() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS artifacts (
	id TEXT PRIMARY KEY,
	ecosystem TEXT NOT NULL,
	name TEXT NOT NULL,
	version TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT 'any',
	filename TEXT NOT NULL,
	blob_sha256 TEXT NOT NULL,
	size_bytes INTEGER NOT NULL,
	content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
	source_url TEXT NOT NULL DEFAULT '',
	serve_path TEXT NOT NULL,
	metadata_json TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifacts_eco_name ON artifacts(ecosystem, name);
CREATE INDEX IF NOT EXISTS idx_artifacts_serve_path ON artifacts(serve_path);
CREATE INDEX IF NOT EXISTS idx_artifacts_blob ON artifacts(blob_sha256);

CREATE TABLE IF NOT EXISTS misses (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ecosystem TEXT NOT NULL,
	method TEXT NOT NULL,
	path TEXT NOT NULL,
	query TEXT NOT NULL DEFAULT '',
	count INTEGER NOT NULL DEFAULT 1,
	last_seen_at TEXT NOT NULL,
	UNIQUE(ecosystem, method, path, query)
);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}
	return nil
}

func (s *Store) ensureManifest() error {
	path := filepath.Join(s.root, manifestFile)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	now := time.Now().UTC()
	m := BagManifest{
		SchemaVersion: SchemaVersion,
		Name:          filepath.Base(s.root),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	return s.writeManifest(m)
}

// Manifest reads the bag's manifest.json.
func (s *Store) Manifest() (BagManifest, error) {
	data, err := os.ReadFile(filepath.Join(s.root, manifestFile))
	if err != nil {
		return BagManifest{}, fmt.Errorf("read manifest: %w", err)
	}
	var m BagManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return BagManifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	return m, nil
}

func (s *Store) writeManifest(m BagManifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(filepath.Join(s.root, manifestFile), data, 0o644)
}

func (s *Store) touchManifest() {
	m, err := s.Manifest()
	if err != nil {
		return
	}
	m.UpdatedAt = time.Now().UTC()
	_ = s.writeManifest(m)
}

// ComputeID returns a deterministic 12-char hex identifier for an artifact key.
func ComputeID(ecosystem, name, version, platform, filename, servePath string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{
		ecosystem, name, version, platform, filename, servePath,
	}, "\x00")))
	return hex.EncodeToString(h[:6])
}

// BlobPath returns the filesystem path for a SHA-256 blob digest.
func (s *Store) BlobPath(digest string) string {
	clean := strings.ToLower(strings.TrimPrefix(digest, "sha256:"))
	if len(clean) < 2 {
		return filepath.Join(s.root, "blobs", "sha256", clean)
	}
	return filepath.Join(s.root, "blobs", "sha256", clean[:2], clean)
}

// PutBlob streams r to a temporary file, computes its SHA-256, and atomically moves it into CAS.
func (s *Store) PutBlob(r io.Reader) (string, int64, error) {
	tmpDir := filepath.Join(s.root, "blobs", "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create tmp dir: %w", err)
	}
	tmp, err := os.CreateTemp(tmpDir, "blob-*")
	if err != nil {
		return "", 0, fmt.Errorf("create temp blob: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return "", 0, fmt.Errorf("write blob data: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("close temp blob: %w", err)
	}

	digest := hex.EncodeToString(h.Sum(nil))
	dst := s.BlobPath(digest)
	if _, err := os.Stat(dst); err == nil {
		// Already exists in CAS; discard duplicate temp file.
		return digest, size, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", 0, fmt.Errorf("create cas shard dir: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return "", 0, fmt.Errorf("commit cas blob: %w", err)
	}
	cleanup = false
	return digest, size, nil
}

// OpenBlob opens a stored CAS blob for reading and seeking.
func (s *Store) OpenBlob(digest string) (*os.File, error) {
	return os.Open(s.BlobPath(digest))
}

// UpsertArtifact inserts or updates an artifact record.
func (s *Store) UpsertArtifact(a *Artifact) error {
	if a.Ecosystem == "" || a.Name == "" || a.BlobSHA256 == "" || a.ServePath == "" {
		return errors.New("artifact requires ecosystem, name, blob_sha256, and serve_path")
	}
	if a.Platform == "" {
		a.Platform = "any"
	}
	if a.Version == "" {
		a.Version = "latest"
	}
	if a.ContentType == "" {
		a.ContentType = "application/octet-stream"
	}
	if a.MetadataJSON == "" {
		a.MetadataJSON = "{}"
	}
	if a.ID == "" {
		a.ID = ComputeID(a.Ecosystem, a.Name, a.Version, a.Platform, a.Filename, a.ServePath)
	}
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now

	const q = `
INSERT INTO artifacts (
	id, ecosystem, name, version, platform, filename, blob_sha256,
	size_bytes, content_type, source_url, serve_path, metadata_json, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	blob_sha256 = excluded.blob_sha256,
	size_bytes = excluded.size_bytes,
	content_type = excluded.content_type,
	source_url = excluded.source_url,
	serve_path = excluded.serve_path,
	metadata_json = excluded.metadata_json,
	updated_at = excluded.updated_at
`
	_, err := s.db.Exec(q,
		a.ID, a.Ecosystem, a.Name, a.Version, a.Platform, a.Filename, a.BlobSHA256,
		a.SizeBytes, a.ContentType, a.SourceURL, a.ServePath, a.MetadataJSON,
		a.CreatedAt.Format(time.RFC3339Nano), a.UpdatedAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("upsert artifact: %w", err)
	}
	s.touchManifest()
	return nil
}

func scanArtifact(scanner interface{ Scan(...any) error }) (Artifact, error) {
	var a Artifact
	var createdStr, updatedStr string
	err := scanner.Scan(
		&a.ID, &a.Ecosystem, &a.Name, &a.Version, &a.Platform, &a.Filename, &a.BlobSHA256,
		&a.SizeBytes, &a.ContentType, &a.SourceURL, &a.ServePath, &a.MetadataJSON,
		&createdStr, &updatedStr,
	)
	if err != nil {
		return Artifact{}, err
	}
	a.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return a, nil
}

const selectArtifactCols = `
SELECT id, ecosystem, name, version, platform, filename, blob_sha256,
       size_bytes, content_type, source_url, serve_path, metadata_json, created_at, updated_at
FROM artifacts`

// List returns artifacts matching filter ordered by ecosystem, name, version.
func (s *Store) List(f ListFilter) ([]Artifact, error) {
	var conds []string
	var args []any
	if f.Ecosystem != "" {
		conds = append(conds, "ecosystem = ?")
		args = append(args, f.Ecosystem)
	}
	if f.Platform != "" {
		conds = append(conds, "platform = ?")
		args = append(args, f.Platform)
	}
	if f.Name != "" {
		conds = append(conds, "name = ?")
		args = append(args, f.Name)
	}
	if f.Search != "" {
		like := "%" + strings.ToLower(f.Search) + "%"
		conds = append(conds, "(LOWER(id) LIKE ? OR LOWER(name) LIKE ? OR LOWER(version) LIKE ? OR LOWER(filename) LIKE ? OR LOWER(serve_path) LIKE ?)")
		args = append(args, like, like, like, like, like)
	}

	q := selectArtifactCols
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY ecosystem, name, version, platform, filename"

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Get fetches a single artifact by exact ID, ID prefix, serve path, or exact name.
func (s *Store) Get(key string) (*Artifact, error) {
	row := s.db.QueryRow(selectArtifactCols+" WHERE id = ? OR serve_path = ? LIMIT 1", key, key)
	a, err := scanArtifact(row)
	if err == nil {
		return &a, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Fallback to prefix match on id or exact name match.
	row = s.db.QueryRow(selectArtifactCols+" WHERE id LIKE ? OR name = ? OR filename = ? ORDER BY updated_at DESC LIMIT 1", key+"%", key, key)
	a, err = scanArtifact(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	return &a, nil
}

// FindByServePath looks up an artifact by its canonical HTTP serve path.
func (s *Store) FindByServePath(servePath string) (*Artifact, error) {
	row := s.db.QueryRow(selectArtifactCols+" WHERE serve_path = ? ORDER BY updated_at DESC LIMIT 1", servePath)
	a, err := scanArtifact(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	return &a, nil
}

// Delete removes matching artifacts and runs GC to reclaim unreferenced blobs.
func (s *Store) Delete(f DeleteFilter) (int64, int64, error) {
	var res sql.Result
	var err error
	switch {
	case f.All:
		if f.Ecosystem != "" {
			res, err = s.db.Exec("DELETE FROM artifacts WHERE ecosystem = ?", f.Ecosystem)
		} else {
			res, err = s.db.Exec("DELETE FROM artifacts")
		}
	case f.IDOrPattern != "":
		pat := strings.ReplaceAll(f.IDOrPattern, "*", "%")
		if f.Ecosystem != "" {
			res, err = s.db.Exec("DELETE FROM artifacts WHERE ecosystem = ? AND (id = ? OR id LIKE ? OR name LIKE ? OR filename LIKE ?)",
				f.Ecosystem, f.IDOrPattern, pat, pat, pat)
		} else {
			res, err = s.db.Exec("DELETE FROM artifacts WHERE id = ? OR id LIKE ? OR name LIKE ? OR filename LIKE ?",
				f.IDOrPattern, pat, pat, pat)
		}
	case f.Ecosystem != "":
		res, err = s.db.Exec("DELETE FROM artifacts WHERE ecosystem = ?", f.Ecosystem)
	default:
		return 0, 0, errors.New("delete requires an id/pattern, --type, or --all")
	}
	if err != nil {
		return 0, 0, fmt.Errorf("delete artifacts: %w", err)
	}
	deleted, _ := res.RowsAffected()
	_, reclaimed, gcErr := s.GC()
	if gcErr != nil {
		return deleted, 0, gcErr
	}
	s.touchManifest()
	return deleted, reclaimed, nil
}

// GC removes unreferenced CAS blobs from disk and vacuums SQLite.
func (s *Store) GC() (int, int64, error) {
	referenced := make(map[string]struct{})
	rows, err := s.db.Query("SELECT DISTINCT blob_sha256 FROM artifacts")
	if err != nil {
		return 0, 0, fmt.Errorf("query referenced blobs: %w", err)
	}
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		referenced[strings.ToLower(digest)] = struct{}{}
	}
	_ = rows.Close()

	var removed int
	var reclaimed int64
	blobRoot := filepath.Join(s.root, "blobs", "sha256")
	err = filepath.WalkDir(blobRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		digest := strings.ToLower(d.Name())
		if _, ok := referenced[digest]; ok {
			return nil
		}
		info, statErr := d.Info()
		if statErr == nil {
			reclaimed += info.Size()
		}
		if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
			return rmErr
		}
		removed++
		return nil
	})
	if err != nil {
		return removed, reclaimed, fmt.Errorf("walk cas blobs: %w", err)
	}
	_, _ = s.db.Exec("VACUUM")
	return removed, reclaimed, nil
}

// Stats returns storage metrics, per-ecosystem breakdown, and largest artifacts.
func (s *Store) Stats(topN int) (Stats, error) {
	if topN <= 0 {
		topN = 10
	}
	st := Stats{BagPath: s.root}

	if err := s.db.QueryRow("SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM artifacts").Scan(&st.ArtifactCount, &st.LogicalBytes); err != nil {
		return st, err
	}
	if err := s.db.QueryRow("SELECT COUNT(*) FROM misses").Scan(&st.MissCount); err != nil {
		return st, err
	}

	// Unique blobs and actual on-disk size.
	rows, err := s.db.Query("SELECT DISTINCT blob_sha256, size_bytes FROM artifacts")
	if err != nil {
		return st, err
	}
	seen := make(map[string]int64)
	for rows.Next() {
		var digest string
		var sz int64
		if err := rows.Scan(&digest, &sz); err != nil {
			_ = rows.Close()
			return st, err
		}
		if _, ok := seen[digest]; !ok {
			seen[digest] = sz
			st.UniqueBlobs++
			st.DiskBytes += sz
		}
	}
	_ = rows.Close()
	if st.LogicalBytes > st.DiskBytes {
		st.DedupSavedBytes = st.LogicalBytes - st.DiskBytes
	}

	ecoRows, err := s.db.Query("SELECT ecosystem, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM artifacts GROUP BY ecosystem ORDER BY SUM(size_bytes) DESC")
	if err != nil {
		return st, err
	}
	for ecoRows.Next() {
		var es EcosystemStat
		if err := ecoRows.Scan(&es.Ecosystem, &es.Count, &es.TotalBytes); err != nil {
			_ = ecoRows.Close()
			return st, err
		}
		st.ByEcosystem = append(st.ByEcosystem, es)
	}
	_ = ecoRows.Close()

	topRows, err := s.db.Query(selectArtifactCols+" ORDER BY size_bytes DESC LIMIT ?", topN)
	if err != nil {
		return st, err
	}
	for topRows.Next() {
		a, err := scanArtifact(topRows)
		if err != nil {
			_ = topRows.Close()
			return st, err
		}
		st.LargestArtifacts = append(st.LargestArtifacts, a)
	}
	_ = topRows.Close()
	return st, nil
}

// Verify checks every artifact's CAS blob existence and SHA-256 integrity, plus orphaned blobs.
func (s *Store) Verify(onProgress func(checked, total int, digest string)) (VerifyResult, error) {
	artifacts, err := s.List(ListFilter{})
	if err != nil {
		return VerifyResult{}, err
	}
	res := VerifyResult{CheckedArtifacts: len(artifacts)}

	uniqueDigests := make(map[string]struct{})
	for _, a := range artifacts {
		uniqueDigests[strings.ToLower(a.BlobSHA256)] = struct{}{}
	}
	digests := make([]string, 0, len(uniqueDigests))
	for d := range uniqueDigests {
		digests = append(digests, d)
	}
	sort.Strings(digests)

	for i, d := range digests {
		if onProgress != nil {
			onProgress(i+1, len(digests), d)
		}
		f, err := s.OpenBlob(d)
		if err != nil {
			if os.IsNotExist(err) {
				res.MissingBlobs = append(res.MissingBlobs, d)
				continue
			}
			return res, err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, f)
		_ = f.Close()
		res.CheckedBlobs++
		if copyErr != nil {
			return res, copyErr
		}
		actual := hex.EncodeToString(h.Sum(nil))
		if actual != d {
			res.CorruptBlobs = append(res.CorruptBlobs, d)
		}
	}

	blobRoot := filepath.Join(s.root, "blobs", "sha256")
	_ = filepath.WalkDir(blobRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if _, ok := uniqueDigests[name]; !ok {
			res.OrphanedBlobs = append(res.OrphanedBlobs, name)
		}
		return nil
	})
	return res, nil
}

// Diff compares s against other by artifact ID and blob digest.
func (s *Store) Diff(other *Store) (DiffResult, error) {
	listA, err := s.List(ListFilter{})
	if err != nil {
		return DiffResult{}, err
	}
	listB, err := other.List(ListFilter{})
	if err != nil {
		return DiffResult{}, err
	}
	mapA := make(map[string]Artifact, len(listA))
	for _, a := range listA {
		mapA[a.ID] = a
	}
	mapB := make(map[string]Artifact, len(listB))
	for _, b := range listB {
		mapB[b.ID] = b
	}

	var diff DiffResult
	for _, a := range listA {
		b, ok := mapB[a.ID]
		if !ok {
			diff.OnlyInA = append(diff.OnlyInA, a)
		} else if a.BlobSHA256 != b.BlobSHA256 {
			diff.Changed = append(diff.Changed, b)
		}
	}
	for _, b := range listB {
		if _, ok := mapA[b.ID]; !ok {
			diff.OnlyInB = append(diff.OnlyInB, b)
		}
	}
	return diff, nil
}

// MergeFrom copies all artifacts and missing blobs from src into s.
func (s *Store) MergeFrom(src *Store) (int, error) {
	items, err := src.List(ListFilter{})
	if err != nil {
		return 0, err
	}
	merged := 0
	for _, a := range items {
		if _, err := os.Stat(s.BlobPath(a.BlobSHA256)); os.IsNotExist(err) {
			f, err := src.OpenBlob(a.BlobSHA256)
			if err != nil {
				return merged, fmt.Errorf("open source blob %s: %w", a.BlobSHA256, err)
			}
			_, _, putErr := s.PutBlob(f)
			_ = f.Close()
			if putErr != nil {
				return merged, putErr
			}
		}
		cp := a
		if err := s.UpsertArtifact(&cp); err != nil {
			return merged, err
		}
		merged++
	}
	return merged, nil
}

// RecordMiss increments or inserts an offline miss record.
func (s *Store) RecordMiss(ecosystem, method, reqPath, query string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	const q = `
INSERT INTO misses (ecosystem, method, path, query, count, last_seen_at)
VALUES (?, ?, ?, ?, 1, ?)
ON CONFLICT(ecosystem, method, path, query) DO UPDATE SET
	count = misses.count + 1,
	last_seen_at = excluded.last_seen_at
`
	_, err := s.db.Exec(q, ecosystem, method, reqPath, query, now)
	return err
}

// ListMisses returns all recorded cache misses ordered by most recent.
func (s *Store) ListMisses() ([]Miss, error) {
	rows, err := s.db.Query("SELECT id, ecosystem, method, path, query, count, last_seen_at FROM misses ORDER BY last_seen_at DESC")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Miss
	for rows.Next() {
		var m Miss
		var ts string
		if err := rows.Scan(&m.ID, &m.Ecosystem, &m.Method, &m.Path, &m.Query, &m.Count, &ts); err != nil {
			return nil, err
		}
		m.LastSeenAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ClearMisses deletes all recorded miss entries.
func (s *Store) ClearMisses() error {
	_, err := s.db.Exec("DELETE FROM misses")
	return err
}
