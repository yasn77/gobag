package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/yasn77/gobag/internal/store"
	"github.com/yasn77/gobag/internal/version"
)

// Options configures the gobag HTTP registry server.
type Options struct {
	ListenAddr string
	Online     bool
	TLSCert    string
	TLSKey     string
	OnRequest  func(status int, ecosystem, method, reqPath string, dur time.Duration, hit, cached bool)
}

// Adapter mounts one ecosystem's routes onto the gobag HTTP server.
type Adapter interface {
	Ecosystem() string
	Prefix() string
	Handler(st *store.Store, online bool) http.Handler
}

// Server serves cached registry endpoints and gobag diagnostic endpoints.
type Server struct {
	store    *store.Store
	opts     Options
	mux      *http.ServeMux
	httpSrv  *http.Server
	adapters []Adapter
	listener net.Listener
}

// New constructs a Server backed by st with the supplied adapters.
func New(st *store.Store, opts Options, adapters ...Adapter) *Server {
	if opts.ListenAddr == "" {
		opts.ListenAddr = "127.0.0.1:8080"
	}
	s := &Server{
		store:    st,
		opts:     opts,
		mux:      http.NewServeMux(),
		adapters: adapters,
	}
	s.registerRoutes()
	s.httpSrv = &http.Server{
		Addr:              opts.ListenAddr,
		Handler:           s.mux,
		ReadHeaderTimeout: 30 * time.Second,
	}
	return s
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/_gobag/health", s.handleHealth)
	s.mux.HandleFunc("/_gobag/stats", s.handleStats)
	s.mux.HandleFunc("/_gobag/misses", s.handleMisses)
	s.mux.HandleFunc("/", s.handleRoot)

	for _, ad := range s.adapters {
		prefix := ad.Prefix()
		eco := ad.Ecosystem()
		h := ad.Handler(s.store, s.opts.Online)
		s.mux.Handle(prefix, s.wrapHandler(eco, h))
	}
}

// Handler returns the root http.Handler (useful for httptest.Server).
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Start binds the TCP listener and begins serving in the background, returning the bound address.
func (s *Server) Start() (string, error) {
	ln, err := net.Listen("tcp", s.opts.ListenAddr)
	if err != nil {
		return "", fmt.Errorf("listen %s: %w", s.opts.ListenAddr, err)
	}
	s.listener = ln
	go func() {
		var serveErr error
		if s.opts.TLSCert != "" && s.opts.TLSKey != "" {
			serveErr = s.httpSrv.ServeTLS(ln, s.opts.TLSCert, s.opts.TLSKey)
		} else {
			serveErr = s.httpSrv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			_, _ = fmt.Fprintf(os.Stderr, "gobag server error: %v\n", serveErr)
		}
	}()
	return ln.Addr().String(), nil
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) wrapHandler(ecosystem string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)

		hit := rw.status < 400
		cached := rw.Header().Get("X-Gobag-Cached") == "true"
		if rw.status == http.StatusNotFound || rw.status == http.StatusServiceUnavailable {
			_ = s.store.RecordMiss(ecosystem, r.Method, r.URL.Path, r.URL.RawQuery)
		}
		if s.opts.OnRequest != nil {
			s.opts.OnRequest(rw.status, ecosystem, r.Method, r.URL.Path, time.Since(start), hit, cached)
		}
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	mode := "offline"
	if s.opts.Online {
		mode = "online"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"mode":    mode,
		"version": version.Current(),
		"bag":     s.store.Root(),
	})
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	st, err := s.store.Stats(10)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleMisses(w http.ResponseWriter, _ *http.Request) {
	misses, err := s.store.ListMisses()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, misses)
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		_ = s.store.RecordMiss("unknown", r.Method, r.URL.Path, r.URL.RawQuery)
		http.NotFound(w, r)
		return
	}
	endpoints := make([]map[string]string, 0, len(s.adapters))
	for _, ad := range s.adapters {
		endpoints = append(endpoints, map[string]string{
			"ecosystem": ad.Ecosystem(),
			"prefix":    ad.Prefix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"service":   "gobag",
		"version":   version.Version,
		"online":    s.opts.Online,
		"endpoints": endpoints,
	})
}

// ServeArtifactBlob streams an artifact's CAS blob with ETag, Content-Type, and full HTTP Range support.
func ServeArtifactBlob(w http.ResponseWriter, r *http.Request, st *store.Store, a *store.Artifact) {
	f, err := st.OpenBlob(a.BlobSHA256)
	if err != nil {
		http.Error(w, "cached blob missing on disk", http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()

	if a.ContentType != "" {
		w.Header().Set("Content-Type", a.ContentType)
	}
	w.Header().Set("ETag", fmt.Sprintf("%q", a.BlobSHA256))
	if w.Header().Get("X-Gobag-Hit") == "" {
		w.Header().Set("X-Gobag-Hit", "true")
	}
	w.Header().Set("X-Gobag-SHA256", a.BlobSHA256)

	name := a.Filename
	if name == "" {
		name = path.Base(a.ServePath)
	}
	modTime := a.UpdatedAt
	if modTime.IsZero() {
		modTime = time.Now().UTC()
	}
	http.ServeContent(w, r, name, modTime, f)
}

// ServePulledArtifactBlob serves a freshly pulled-through artifact and marks it as cached on this request.
func ServePulledArtifactBlob(w http.ResponseWriter, r *http.Request, st *store.Store, a *store.Artifact) {
	w.Header().Set("X-Gobag-Hit", "false")
	w.Header().Set("X-Gobag-Cached", "true")
	ServeArtifactBlob(w, r, st, a)
}

// WriteMiss writes a clear offline miss response with diagnostic headers.
func WriteMiss(w http.ResponseWriter, ecosystem, reqPath string) {
	w.Header().Set("X-Gobag-Miss", "true")
	w.Header().Set("X-Gobag-Ecosystem", ecosystem)
	http.Error(w, fmt.Sprintf("gobag offline miss [%s]: %s (recorded in misses log)", ecosystem, reqPath), http.StatusNotFound)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// CleanJoinPrefix normalizes URL paths safely.
func CleanJoinPrefix(prefix, rest string) string {
	p := path.Clean("/" + strings.TrimPrefix(rest, "/"))
	return strings.TrimSuffix(prefix, "/") + p
}
