package handlers_test

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/s3clone/s3clone/internal/handlers"
	"github.com/s3clone/s3clone/internal/storage"
)

func newHandler(t *testing.T) *handlers.Handler {
	t.Helper()
	return handlers.New(storage.NewLocal(t.TempDir()))
}

func do(h http.Handler, method, path string, body string) *httptest.ResponseRecorder {
	var b io.Reader
	if body != "" {
		b = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, b)
	if body != "" {
		req.Header.Set("Content-Type", "text/plain")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// ── Buckets ───────────────────────────────────────────────────────────────────

func TestCreateBucket(t *testing.T) {
	h := newHandler(t)
	w := do(h, http.MethodPut, "/mybucket", "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
}

func TestCreateBucketIdempotent(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/mybucket", "")
	w := do(h, http.MethodPut, "/mybucket", "")
	if w.Code != http.StatusOK {
		t.Fatalf("second PUT want 200, got %d", w.Code)
	}
}

func TestListBuckets(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/alpha", "")
	do(h, http.MethodPut, "/beta", "")

	w := do(h, http.MethodGet, "/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}

	var result struct {
		Buckets struct {
			Bucket []struct {
				Name string `xml:"Name"`
			} `xml:"Bucket"`
		} `xml:"Buckets"`
	}
	if err := xml.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("decode XML: %v", err)
	}
	if len(result.Buckets.Bucket) != 2 {
		t.Fatalf("want 2 buckets, got %d", len(result.Buckets.Bucket))
	}
}

func TestDeleteBucket(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	w := do(h, http.MethodDelete, "/b", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", w.Code)
	}
}

func TestDeleteBucketNotFound(t *testing.T) {
	h := newHandler(t)
	w := do(h, http.MethodDelete, "/nope", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
	}
	assertXMLCode(t, w.Body.String(), "NoSuchBucket")
}

func TestListObjectsBucketNotFound(t *testing.T) {
	h := newHandler(t)
	w := do(h, http.MethodGet, "/nope", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", w.Code)
	}
	assertXMLCode(t, w.Body.String(), "NoSuchBucket")
}

// ── Objects ───────────────────────────────────────────────────────────────────

func TestPutObject(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	w := do(h, http.MethodPut, "/b/hello.txt", "hello")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if w.Header().Get("ETag") == "" {
		t.Fatal("ETag header missing")
	}
}

func TestPutObjectBucketNotFound(t *testing.T) {
	h := newHandler(t)
	w := do(h, http.MethodPut, "/nope/key.txt", "data")
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", w.Code)
	}
	assertXMLCode(t, w.Body.String(), "NoSuchBucket")
}

func TestGetObject(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	do(h, http.MethodPut, "/b/file.txt", "world")

	w := do(h, http.MethodGet, "/b/file.txt", "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if w.Body.String() != "world" {
		t.Fatalf("body: want world, got %q", w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/plain" {
		t.Fatalf("Content-Type: %q", ct)
	}
}

func TestGetObjectNotFound(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	w := do(h, http.MethodGet, "/b/nope", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", w.Code)
	}
	assertXMLCode(t, w.Body.String(), "NoSuchKey")
}

func TestHeadObject(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	do(h, http.MethodPut, "/b/k", "data")

	w := do(h, http.MethodHead, "/b/k", "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if w.Header().Get("Content-Length") != "4" {
		t.Fatalf("Content-Length: %q", w.Header().Get("Content-Length"))
	}
	if w.Body.Len() != 0 {
		t.Fatal("HEAD response should have no body")
	}
}

func TestDeleteObject(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	do(h, http.MethodPut, "/b/k", "x")

	w := do(h, http.MethodDelete, "/b/k", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", w.Code)
	}
	w2 := do(h, http.MethodGet, "/b/k", "")
	if w2.Code != http.StatusNotFound {
		t.Fatalf("want 404 after delete, got %d", w2.Code)
	}
}

func TestDeleteObjectMissing(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	// S3 returns 204 even for missing keys
	w := do(h, http.MethodDelete, "/b/nope", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("want 204 for missing key, got %d", w.Code)
	}
}

func TestListObjectsWithPrefix(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	do(h, http.MethodPut, "/b/img/a.png", "x")
	do(h, http.MethodPut, "/b/doc/b.txt", "x")

	w := do(h, http.MethodGet, "/b?prefix=img/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}

	var result struct {
		Contents []struct {
			Key string `xml:"Key"`
		} `xml:"Contents"`
	}
	xml.NewDecoder(w.Body).Decode(&result)
	if len(result.Contents) != 1 {
		t.Fatalf("want 1 object, got %d", len(result.Contents))
	}
	if result.Contents[0].Key != "img/a.png" {
		t.Fatalf("unexpected key %q", result.Contents[0].Key)
	}
}

func TestListObjectsWithDelimiter(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	do(h, http.MethodPut, "/b/a/1", "x")
	do(h, http.MethodPut, "/b/b/1", "x")

	w := do(h, http.MethodGet, "/b?delimiter=/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "<Prefix>a/</Prefix>") {
		t.Fatalf("expected common prefix a/ in response:\n%s", body)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	h := newHandler(t)
	do(h, http.MethodPut, "/b", "")
	w := do(h, http.MethodPatch, "/b", "")
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("want 405, got %d", w.Code)
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func assertXMLCode(t *testing.T, body, wantCode string) {
	t.Helper()
	var e struct {
		Code string `xml:"Code"`
	}
	if err := xml.NewDecoder(strings.NewReader(body)).Decode(&e); err != nil {
		t.Fatalf("parse error XML: %v\nbody: %s", err, body)
	}
	if e.Code != wantCode {
		t.Fatalf("XML error code: want %q, got %q\nbody: %s", wantCode, e.Code, body)
	}
}
