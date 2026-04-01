package server

import (
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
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
	limiter   *rateLimiter
}

func New(cfg *config.Config, store *storage.Local, log *slog.Logger) *Server {
	s := &Server{
		cfg:       cfg,
		log:       log,
		s3Handler: handlers.New(store),
		uiHandler: ui.New(store, cfg),
	}
	if cfg.RateLimitRPS > 0 {
		s.limiter = newRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
	return s
}

func (s *Server) ListenAndServe() error {
	mux := http.NewServeMux()
	mux.Handle("/ui", http.HandlerFunc(s.uiHandler.ServeHTTP))
	mux.Handle("/ui/", http.HandlerFunc(s.uiHandler.ServeHTTP))
	mux.Handle("/", s.s3Middleware(s.s3Handler))
	return (&http.Server{
		Addr:              s.cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}).ListenAndServe()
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

		// Limit upload size
		if s.cfg.MaxObjectSize > 0 && r.Method == http.MethodPut {
			r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxObjectSize)
		}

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

		// Rate limit per AWS key (or IP if no auth)
		if s.limiter != nil {
			key := awsKeyFromRequest(r)
			if !s.limiter.allow(key) {
				w.Header().Set("Content-Type", "application/xml")
				w.Header().Set("Retry-After", "1")
				http.Error(w, `<?xml version="1.0"?><Error><Code>SlowDown</Code><Message>Reduce your request rate.</Message></Error>`, http.StatusTooManyRequests)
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

// awsKeyFromRequest extracts the access key from the Authorization header or
// presigned URL, falling back to the client IP.
func awsKeyFromRequest(r *http.Request) string {
	// Presigned URL: X-Amz-Credential=ACCESSKEY/...
	if cred := r.URL.Query().Get("X-Amz-Credential"); cred != "" {
		if i := strings.Index(cred, "/"); i > 0 {
			return cred[:i]
		}
	}
	// Header-based: Authorization: AWS4-HMAC-SHA256 Credential=ACCESSKEY/...
	for _, part := range strings.Split(r.Header.Get("Authorization"), ", ") {
		if strings.HasPrefix(part, "Credential=") {
			cred := strings.TrimPrefix(part, "Credential=")
			if i := strings.Index(cred, "/"); i > 0 {
				return cred[:i]
			}
		}
	}
	// Fall back to IP
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// ── Token bucket rate limiter ─────────────────────────────────────────────────

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateEntry
	rps     float64
	burst   float64
}

type rateEntry struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(rps float64, burst int) *rateLimiter {
	rl := &rateLimiter{
		buckets: make(map[string]*rateEntry),
		rps:     rps,
		burst:   float64(burst),
	}
	go rl.cleanup()
	return rl
}

func (rl *rateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	e, ok := rl.buckets[key]
	if !ok {
		e = &rateEntry{tokens: rl.burst, last: time.Now()}
		rl.buckets[key] = e
	}
	now := time.Now()
	e.tokens += now.Sub(e.last).Seconds() * rl.rps
	if e.tokens > rl.burst {
		e.tokens = rl.burst
	}
	e.last = now
	if e.tokens < 1 {
		return false
	}
	e.tokens--
	return true
}

// cleanup removes stale entries every 5 minutes to prevent unbounded growth.
func (rl *rateLimiter) cleanup() {
	for {
		time.Sleep(5 * time.Minute)
		cutoff := time.Now().Add(-5 * time.Minute)
		rl.mu.Lock()
		for k, e := range rl.buckets {
			if e.last.Before(cutoff) {
				delete(rl.buckets, k)
			}
		}
		rl.mu.Unlock()
	}
}

// ── Response recorder ─────────────────────────────────────────────────────────

type responseRecorder struct {
	http.ResponseWriter
	status       int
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
