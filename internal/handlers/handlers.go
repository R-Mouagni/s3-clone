package handlers

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/s3clone/s3clone/internal/storage"
)

const s3NS = "http://s3.amazonaws.com/doc/2006-03-01/"

// ── XML types ─────────────────────────────────────────────────────────────────

type ListAllMyBucketsResult struct {
	XMLName xml.Name    `xml:"ListAllMyBucketsResult"`
	Xmlns   string      `xml:"xmlns,attr"`
	Owner   xmlOwner    `xml:"Owner"`
	Buckets xmlBuckets  `xml:"Buckets"`
}

type xmlOwner struct {
	ID          string `xml:"ID"`
	DisplayName string `xml:"DisplayName"`
}

type xmlBuckets struct {
	Bucket []xmlBucket `xml:"Bucket"`
}

type xmlBucket struct {
	Name         string `xml:"Name"`
	CreationDate string `xml:"CreationDate"`
}

type ListBucketResult struct {
	XMLName        xml.Name         `xml:"ListBucketResult"`
	Xmlns          string           `xml:"xmlns,attr"`
	Name           string           `xml:"Name"`
	Prefix         string           `xml:"Prefix"`
	KeyCount       int              `xml:"KeyCount"`
	MaxKeys        int              `xml:"MaxKeys"`
	IsTruncated    bool             `xml:"IsTruncated"`
	Contents       []xmlObject      `xml:"Contents,omitempty"`
	CommonPrefixes []xmlPrefix      `xml:"CommonPrefixes,omitempty"`
}

type xmlObject struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int64  `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

type xmlPrefix struct {
	Prefix string `xml:"Prefix"`
}

type S3Error struct {
	XMLName   xml.Name `xml:"Error"`
	Code      string   `xml:"Code"`
	Message   string   `xml:"Message"`
	Resource  string   `xml:"Resource"`
	RequestID string   `xml:"RequestId"`
}

// ── Handler ───────────────────────────────────────────────────────────────────

type Handler struct {
	store *storage.Local
}

func New(store *storage.Local) *Handler {
	return &Handler{store: store}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	path = strings.TrimPrefix(path, "/")

	// GET / → list buckets
	if path == "" && r.Method == http.MethodGet {
		h.listBuckets(w, r)
		return
	}

	// Split into bucket + key
	parts := strings.SplitN(path, "/", 2)
	bucket := parts[0]
	key := ""
	if len(parts) == 2 {
		key = parts[1]
	}

	if key == "" {
		h.bucketOp(w, r, bucket)
	} else {
		h.objectOp(w, r, bucket, key)
	}
}

// ── Bucket operations ─────────────────────────────────────────────────────────

func (h *Handler) bucketOp(w http.ResponseWriter, r *http.Request, bucket string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		// check if list or head
		if r.Method == http.MethodHead {
			if !h.store.BucketExists(bucket) {
				s3err(w, r, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		h.listObjects(w, r, bucket)

	case http.MethodPut:
		err := h.store.CreateBucket(bucket)
		if err == storage.ErrBucketExists {
			// S3 returns 200 if the same owner creates it again
			w.WriteHeader(http.StatusOK)
			return
		}
		if err != nil {
			s3err(w, r, http.StatusInternalServerError, "InternalError", err.Error())
			return
		}
		w.Header().Set("Location", "/"+bucket)
		w.WriteHeader(http.StatusOK)

	case http.MethodDelete:
		err := h.store.DeleteBucket(bucket)
		if err == storage.ErrBucketNotFound {
			s3err(w, r, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
			return
		}
		if err != nil {
			s3err(w, r, http.StatusInternalServerError, "InternalError", err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		s3err(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", "")
	}
}

// ── Object operations ─────────────────────────────────────────────────────────

func (h *Handler) objectOp(w http.ResponseWriter, r *http.Request, bucket, key string) {
	switch r.Method {
	case http.MethodPut:
		h.putObject(w, r, bucket, key)
	case http.MethodGet:
		h.getObject(w, r, bucket, key)
	case http.MethodHead:
		h.headObject(w, r, bucket, key)
	case http.MethodDelete:
		h.deleteObject(w, r, bucket, key)
	default:
		s3err(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", "")
	}
}

func (h *Handler) putObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	contentType := r.Header.Get("Content-Type")
	userMeta := extractUserMeta(r)

	meta, err := h.store.PutObject(bucket, key, r.Body, contentType, userMeta)
	if err == storage.ErrBucketNotFound {
		s3err(w, r, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	if err != nil {
		s3err(w, r, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}

	w.Header().Set("ETag", meta.ETag)
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) getObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	meta, body, err := h.store.GetObject(bucket, key)
	if err == storage.ErrBucketNotFound {
		s3err(w, r, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	if err == storage.ErrObjectNotFound {
		s3err(w, r, http.StatusNotFound, "NoSuchKey", "The specified key does not exist")
		return
	}
	if err != nil {
		s3err(w, r, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}
	defer body.Close()

	w.Header().Set("Content-Type", meta.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("ETag", meta.ETag)
	w.Header().Set("Last-Modified", meta.LastModified.Format(http.TimeFormat))
	for k, v := range meta.UserMeta {
		w.Header().Set("x-amz-meta-"+k, v)
	}
	w.WriteHeader(http.StatusOK)
	io.Copy(w, body)
}

func (h *Handler) headObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	meta, err := h.store.HeadObject(bucket, key)
	if err == storage.ErrBucketNotFound {
		s3err(w, r, http.StatusNotFound, "NoSuchBucket", "")
		return
	}
	if err != nil {
		s3err(w, r, http.StatusNotFound, "NoSuchKey", "")
		return
	}

	w.Header().Set("Content-Type", meta.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("ETag", meta.ETag)
	w.Header().Set("Last-Modified", meta.LastModified.Format(http.TimeFormat))
	for k, v := range meta.UserMeta {
		w.Header().Set("x-amz-meta-"+k, v)
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) deleteObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	err := h.store.DeleteObject(bucket, key)
	if err == storage.ErrBucketNotFound {
		s3err(w, r, http.StatusNotFound, "NoSuchBucket", "")
		return
	}
	// S3 returns 204 even if key didn't exist
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listBuckets(w http.ResponseWriter, r *http.Request) {
	buckets, err := h.store.ListBuckets()
	if err != nil {
		s3err(w, r, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}

	result := ListAllMyBucketsResult{
		Xmlns: s3NS,
		Owner: xmlOwner{ID: "s3clone", DisplayName: "s3clone"},
	}
	for _, b := range buckets {
		result.Buckets.Bucket = append(result.Buckets.Bucket, xmlBucket{
			Name:         b.Name,
			CreationDate: b.Created.UTC().Format(time.RFC3339),
		})
	}

	xmlResp(w, http.StatusOK, result)
}

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")
	startAfter := q.Get("start-after")
	maxKeys := 1000
	if mk := q.Get("max-keys"); mk != "" {
		if v, err := strconv.Atoi(mk); err == nil && v > 0 {
			maxKeys = v
		}
	}

	objects, commonPrefixes, err := h.store.ListObjects(bucket, prefix, delimiter, startAfter, maxKeys)
	if err == storage.ErrBucketNotFound {
		s3err(w, r, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	if err != nil {
		s3err(w, r, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}

	result := ListBucketResult{
		Xmlns:       s3NS,
		Name:        bucket,
		Prefix:      prefix,
		MaxKeys:     maxKeys,
		KeyCount:    len(objects),
		IsTruncated: false,
	}
	for _, o := range objects {
		result.Contents = append(result.Contents, xmlObject{
			Key:          o.Key,
			LastModified: o.LastModified.UTC().Format(time.RFC3339Nano),
			ETag:         o.ETag,
			Size:         o.Size,
			StorageClass: "STANDARD",
		})
	}
	for _, cp := range commonPrefixes {
		result.CommonPrefixes = append(result.CommonPrefixes, xmlPrefix{Prefix: cp})
	}

	xmlResp(w, http.StatusOK, result)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func xmlResp(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(code)
	fmt.Fprint(w, xml.Header)
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	enc.Encode(v)
}

func s3err(w http.ResponseWriter, r *http.Request, code int, errCode, msg string) {
	e := S3Error{
		Code:      errCode,
		Message:   msg,
		Resource:  r.URL.Path,
		RequestID: "s3clone",
	}
	xmlResp(w, code, e)
}

func extractUserMeta(r *http.Request) map[string]string {
	meta := map[string]string{}
	for k, vs := range r.Header {
		k = strings.ToLower(k)
		if strings.HasPrefix(k, "x-amz-meta-") {
			meta[strings.TrimPrefix(k, "x-amz-meta-")] = vs[0]
		}
	}
	return meta
}
