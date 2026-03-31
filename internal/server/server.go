package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/s3clone/s3clone/internal/auth"
	"github.com/s3clone/s3clone/internal/config"
	"github.com/s3clone/s3clone/internal/handlers"
	"github.com/s3clone/s3clone/internal/storage"
	"github.com/s3clone/s3clone/internal/ui"
)

type Server struct {
	cfg       *config.Config
	log       *slog.Logger
	s3Handler *handlers.Handler
	uiHandler *ui.Handler
}

func New(cfg *config.Config, store *storage.Local, log *slog.Logger) *Server {
	return &Server{
		cfg:       cfg,
		log:       log,
		s3Handler: handlers.New(store),
		uiHandler: ui.New(store, cfg),
	}
}

func (s *Server) ListenAndServe() error {
	mux := http.NewServeMux()
	mux.Handle("/ui", http.HandlerFunc(s.uiHandler.ServeHTTP))
	mux.Handle("/ui/", http.HandlerFunc(s.uiHandler.ServeHTTP))
	mux.Handle("/", s.s3Middleware(s.s3Handler))
	return (&http.Server{Addr: s.cfg.Listen, Handler: mux}).ListenAndServe()
}

// ── Middleware ────────────────────────────────────────────────────────────────

func (s *Server) s3Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Redirect browser root to UI
		if r.URL.Path == "/" && r.Method == http.MethodGet &&
			strings.Contains(r.Header.Get("Accept"), "text/html") {
			http.Redirect(w, r, "/ui/", http.StatusFound)
			return
		}

		// CORS
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, PUT, DELETE, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, x-amz-date, x-amz-content-sha256, x-amz-security-token")
		w.Header().Set("Access-Control-Expose-Headers", "ETag, x-amz-request-id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		w.Header().Set("Server", "s3clone")
		w.Header().Set("x-amz-request-id", "s3clone")

		// Auth
		if s.cfg.AuthEnabled && !strings.HasPrefix(r.URL.Path, "/ui") {
			var ok bool
			if auth.IsPresigned(r) {
				ok = auth.ValidatePresigned(r, s.cfg.AccessKey, s.cfg.SecretKey, s.cfg.Region)
			} else {
				ok = auth.Validate(r, s.cfg.AccessKey, s.cfg.SecretKey, s.cfg.Region)
			}
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				http.Error(w, `<?xml version="1.0"?><Error><Code>SignatureDoesNotMatch</Code><Message>The request signature we calculated does not match the signature you provided.</Message></Error>`, http.StatusForbidden)
				return
			}
		}

		rec := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r)

		s.log.Info("request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.Int64("bytes", rec.bytesWritten),
			slog.String("remote", r.RemoteAddr),
		)
	})
}

// ── Response recorder ─────────────────────────────────────────────────────────

type responseRecorder struct {
	http.ResponseWriter
	status      int
	bytesWritten int64
	wroteHeader  bool
}

func (r *responseRecorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.status = status
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(status)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytesWritten += int64(n)
	return n, err
}

func (r *responseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
