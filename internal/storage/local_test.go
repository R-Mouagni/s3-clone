package storage

import (
	"io"
	"sort"
	"strings"
	"testing"
)

func newStore(t *testing.T) *Local {
	t.Helper()
	return NewLocal(t.TempDir())
}

// ── Buckets ───────────────────────────────────────────────────────────────────

func TestCreateBucket(t *testing.T) {
	s := newStore(t)

	if err := s.CreateBucket("mybucket"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !s.BucketExists("mybucket") {
		t.Fatal("bucket should exist")
	}
	if err := s.CreateBucket("mybucket"); err != ErrBucketExists {
		t.Fatalf("want ErrBucketExists, got %v", err)
	}
}

func TestDeleteBucket(t *testing.T) {
	s := newStore(t)

	if err := s.DeleteBucket("nope"); err != ErrBucketNotFound {
		t.Fatalf("want ErrBucketNotFound, got %v", err)
	}

	s.CreateBucket("b")
	if err := s.DeleteBucket("b"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if s.BucketExists("b") {
		t.Fatal("bucket should be gone")
	}
}

func TestListBuckets(t *testing.T) {
	s := newStore(t)
	names := []string{"alpha", "beta", "gamma"}
	for _, n := range names {
		s.CreateBucket(n)
	}

	buckets, err := s.ListBuckets()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := make([]string, len(buckets))
	for i, b := range buckets {
		got[i] = b.Name
	}
	sort.Strings(got)
	sort.Strings(names)
	for i := range names {
		if got[i] != names[i] {
			t.Fatalf("bucket mismatch at %d: got %q want %q", i, got[i], names[i])
		}
	}
}

// ── Objects ───────────────────────────────────────────────────────────────────

func TestPutObjectBucketNotFound(t *testing.T) {
	s := newStore(t)
	_, err := s.PutObject("nope", "k", strings.NewReader("x"), "text/plain", nil)
	if err != ErrBucketNotFound {
		t.Fatalf("want ErrBucketNotFound, got %v", err)
	}
}

func TestPutGetRoundTrip(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")

	meta, err := s.PutObject("b", "hello.txt", strings.NewReader("hello"), "text/plain", nil)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if meta.Size != 5 {
		t.Fatalf("size: want 5, got %d", meta.Size)
	}
	if meta.ContentType != "text/plain" {
		t.Fatalf("content-type: %q", meta.ContentType)
	}
	if meta.ETag == "" || meta.ETag[0] != '"' {
		t.Fatalf("etag format: %q", meta.ETag)
	}

	m2, body, err := s.GetObject("b", "hello.txt")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer body.Close()
	data, _ := io.ReadAll(body)
	if string(data) != "hello" {
		t.Fatalf("body: want hello, got %q", data)
	}
	if m2.ETag != meta.ETag {
		t.Fatalf("etag mismatch")
	}
}

func TestPutOverwrites(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")

	s.PutObject("b", "k", strings.NewReader("first"), "text/plain", nil)
	s.PutObject("b", "k", strings.NewReader("second"), "text/plain", nil)

	_, body, _ := s.GetObject("b", "k")
	defer body.Close()
	data, _ := io.ReadAll(body)
	if string(data) != "second" {
		t.Fatalf("want second, got %q", data)
	}
}

func TestGetObjectNotFound(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")

	_, _, err := s.GetObject("b", "nope")
	if err != ErrObjectNotFound {
		t.Fatalf("want ErrObjectNotFound, got %v", err)
	}
}

func TestHeadObject(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")
	s.PutObject("b", "k", strings.NewReader("data"), "application/octet-stream", nil)

	meta, err := s.HeadObject("b", "k")
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	if meta.Size != 4 {
		t.Fatalf("size: want 4, got %d", meta.Size)
	}
}

func TestDeleteObject(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")
	s.PutObject("b", "k", strings.NewReader("x"), "text/plain", nil)

	if err := s.DeleteObject("b", "k"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	_, _, err := s.GetObject("b", "k")
	if err != ErrObjectNotFound {
		t.Fatalf("want ErrObjectNotFound after delete, got %v", err)
	}
	// Delete missing key — should not error (S3 semantics)
	if err := s.DeleteObject("b", "k"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

// ── ListObjects ───────────────────────────────────────────────────────────────

func TestListObjectsEmpty(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")

	objects, _, err := s.ListObjects("b", "", "", "", 1000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objects) != 0 {
		t.Fatalf("want empty, got %d", len(objects))
	}
}

func TestListObjectsPrefix(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")
	for _, k := range []string{"img/a.png", "img/b.png", "doc/c.txt"} {
		s.PutObject("b", k, strings.NewReader("x"), "text/plain", nil)
	}

	objects, _, err := s.ListObjects("b", "img/", "", "", 1000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objects) != 2 {
		t.Fatalf("want 2, got %d", len(objects))
	}
	for _, o := range objects {
		if !strings.HasPrefix(o.Key, "img/") {
			t.Fatalf("unexpected key %q", o.Key)
		}
	}
}

func TestListObjectsDelimiter(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")
	for _, k := range []string{"a/1", "a/2", "b/1"} {
		s.PutObject("b", k, strings.NewReader("x"), "text/plain", nil)
	}

	_, prefixes, err := s.ListObjects("b", "", "/", "", 1000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(prefixes) != 2 {
		t.Fatalf("want 2 common prefixes, got %d: %v", len(prefixes), prefixes)
	}
}

func TestListObjectsMaxKeys(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")
	for _, k := range []string{"k1", "k2", "k3", "k4", "k5"} {
		s.PutObject("b", k, strings.NewReader("x"), "text/plain", nil)
	}

	objects, _, err := s.ListObjects("b", "", "", "", 3)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objects) != 3 {
		t.Fatalf("want 3, got %d", len(objects))
	}
}

func TestListObjectsStartAfter(t *testing.T) {
	s := newStore(t)
	s.CreateBucket("b")
	for _, k := range []string{"k1", "k2", "k3"} {
		s.PutObject("b", k, strings.NewReader("x"), "text/plain", nil)
	}

	objects, _, err := s.ListObjects("b", "", "", "k1", 1000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objects) != 2 {
		t.Fatalf("want 2, got %d", len(objects))
	}
	for _, o := range objects {
		if o.Key <= "k1" {
			t.Fatalf("unexpected key %q (should be after k1)", o.Key)
		}
	}
}
