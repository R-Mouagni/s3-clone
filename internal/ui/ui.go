package ui

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/s3clone/s3clone/internal/auth"
	"github.com/s3clone/s3clone/internal/config"
	"github.com/s3clone/s3clone/internal/storage"
)

//go:embed static/index.html
var indexHTML []byte

type Handler struct {
	store *storage.Local
	cfg   *config.Config
}

func New(store *storage.Local, cfg *config.Config) *Handler {
	return &Handler{store: store, cfg: cfg}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/ui")

	if path == "" || path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
		return
	}

	if strings.HasPrefix(path, "/api/") {
		h.api(w, r, strings.TrimPrefix(path, "/api"))
		return
	}

	http.NotFound(w, r)
}

func (h *Handler) api(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Content-Type", "application/json")

	switch {
	// GET /api/buckets
	case path == "/buckets" && r.Method == http.MethodGet:
		h.apiBucketList(w, r)

	// POST /api/buckets  body: {"name":"..."}
	case path == "/buckets" && r.Method == http.MethodPost:
		h.apiBucketCreate(w, r)

	// DELETE /api/buckets?name=x
	case path == "/buckets" && r.Method == http.MethodDelete:
		h.apiBucketDelete(w, r)

	// GET /api/objects?bucket=x&prefix=y
	case path == "/objects" && r.Method == http.MethodGet:
		h.apiObjectList(w, r)

	// DELETE /api/objects?bucket=x&key=y
	case path == "/objects" && r.Method == http.MethodDelete:
		h.apiObjectDelete(w, r)

	// GET /api/presign?bucket=x&key=y&method=GET&expires=3600
	case path == "/presign" && r.Method == http.MethodGet:
		h.apiPresign(w, r)

	default:
		http.NotFound(w, r)
	}
}

// ── Bucket handlers ───────────────────────────────────────────────────────────

func (h *Handler) apiBucketList(w http.ResponseWriter, r *http.Request) {
	buckets, err := h.store.ListBuckets()
	if err != nil {
		jsonErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type bucket struct {
		Name    string `json:"name"`
		Created string `json:"created"`
	}
	out := make([]bucket, len(buckets))
	for i, b := range buckets {
		out[i] = bucket{Name: b.Name, Created: b.Created.UTC().Format("2006-01-02T15:04:05Z")}
	}
	json.NewEncoder(w).Encode(out)
}

func (h *Handler) apiBucketCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
		jsonErr(w, "missing name", http.StatusBadRequest)
		return
	}
	if err := h.store.CreateBucket(body.Name); err != nil && err != storage.ErrBucketExists {
		jsonErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]string{"name": body.Name})
}

func (h *Handler) apiBucketDelete(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		jsonErr(w, "missing name", http.StatusBadRequest)
		return
	}
	if err := h.store.DeleteBucket(name); err == storage.ErrBucketNotFound {
		jsonErr(w, "bucket not found", http.StatusNotFound)
		return
	} else if err != nil {
		jsonErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── Object handlers ───────────────────────────────────────────────────────────

func (h *Handler) apiObjectList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bucket := q.Get("bucket")
	prefix := q.Get("prefix")
	if bucket == "" {
		jsonErr(w, "missing bucket", http.StatusBadRequest)
		return
	}

	objects, _, err := h.store.ListObjects(bucket, prefix, "", "", 1000)
	if err == storage.ErrBucketNotFound {
		jsonErr(w, "bucket not found", http.StatusNotFound)
		return
	}
	if err != nil {
		jsonErr(w, err.Error(), http.StatusInternalServerError)
		return
	}

	type object struct {
		Key          string `json:"key"`
		Size         int64  `json:"size"`
		ETag         string `json:"etag"`
		LastModified string `json:"last_modified"`
		ContentType  string `json:"content_type"`
	}
	out := make([]object, len(objects))
	for i, o := range objects {
		out[i] = object{
			Key:          o.Key,
			Size:         o.Size,
			ETag:         o.ETag,
			LastModified: o.LastModified.UTC().Format("2006-01-02T15:04:05Z"),
			ContentType:  o.ContentType,
		}
	}
	json.NewEncoder(w).Encode(out)
}

func (h *Handler) apiObjectDelete(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bucket := q.Get("bucket")
	key := q.Get("key")
	if bucket == "" || key == "" {
		jsonErr(w, "missing bucket or key", http.StatusBadRequest)
		return
	}
	if err := h.store.DeleteObject(bucket, key); err == storage.ErrBucketNotFound {
		jsonErr(w, "bucket not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── Presign handler ───────────────────────────────────────────────────────────

func (h *Handler) apiPresign(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bucket := q.Get("bucket")
	key := q.Get("key")
	method := strings.ToUpper(q.Get("method"))
	expiresStr := q.Get("expires")

	if bucket == "" || method == "" {
		jsonErr(w, "missing bucket or method", http.StatusBadRequest)
		return
	}
	if method != "GET" && method != "PUT" {
		jsonErr(w, "method must be GET or PUT", http.StatusBadRequest)
		return
	}

	expires := 3600
	if expiresStr != "" {
		if v, err := strconv.Atoi(expiresStr); err == nil && v > 0 {
			expires = v
		}
	}

	host := r.Host
	u := auth.GeneratePresignedURL(host, method, bucket, key, h.cfg.AccessKey, h.cfg.SecretKey, h.cfg.Region, expires)
	json.NewEncoder(w).Encode(map[string]string{"url": u})
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func jsonErr(w http.ResponseWriter, msg string, code int) {
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
