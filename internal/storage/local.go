package storage

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrBucketNotFound = errors.New("bucket not found")
	ErrObjectNotFound = errors.New("object not found")
	ErrBucketExists   = errors.New("bucket already exists")
)

type ObjectMeta struct {
	Key          string            `json:"key"`
	Size         int64             `json:"size"`
	ETag         string            `json:"etag"`
	LastModified time.Time         `json:"last_modified"`
	ContentType  string            `json:"content_type"`
	UserMeta     map[string]string `json:"user_meta,omitempty"`
}

type BucketInfo struct {
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

type Local struct {
	root string
}

func NewLocal(root string) *Local {
	os.MkdirAll(root, 0755)
	return &Local{root: root}
}

// ── Buckets ──────────────────────────────────────────────────────────────────

func (l *Local) ListBuckets() ([]BucketInfo, error) {
	entries, err := os.ReadDir(l.root)
	if err != nil {
		return nil, err
	}
	var buckets []BucketInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		buckets = append(buckets, BucketInfo{
			Name:    e.Name(),
			Created: info.ModTime(),
		})
	}
	return buckets, nil
}

func (l *Local) CreateBucket(name string) error {
	path := filepath.Join(l.root, name)
	if _, err := os.Stat(path); err == nil {
		return ErrBucketExists
	}
	return os.MkdirAll(path, 0755)
}

func (l *Local) BucketExists(name string) bool {
	info, err := os.Stat(filepath.Join(l.root, name))
	return err == nil && info.IsDir()
}

func (l *Local) DeleteBucket(name string) error {
	path := filepath.Join(l.root, name)
	if !l.BucketExists(name) {
		return ErrBucketNotFound
	}
	return os.RemoveAll(path)
}

// ── Objects ───────────────────────────────────────────────────────────────────

func (l *Local) PutObject(bucket, key string, body io.Reader, contentType string, userMeta map[string]string) (*ObjectMeta, error) {
	if !l.BucketExists(bucket) {
		return nil, ErrBucketNotFound
	}

	objPath := l.objectPath(bucket, key)
	if err := os.MkdirAll(filepath.Dir(objPath), 0755); err != nil {
		return nil, err
	}

	f, err := os.Create(objPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	h := md5.New()
	w := io.MultiWriter(f, h)
	size, err := io.Copy(w, body)
	if err != nil {
		return nil, err
	}

	etag := `"` + hex.EncodeToString(h.Sum(nil)) + `"`
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	meta := &ObjectMeta{
		Key:          key,
		Size:         size,
		ETag:         etag,
		LastModified: time.Now().UTC(),
		ContentType:  contentType,
		UserMeta:     userMeta,
	}
	if err := l.writeMeta(bucket, key, meta); err != nil {
		return nil, err
	}
	return meta, nil
}

func (l *Local) GetObject(bucket, key string) (*ObjectMeta, io.ReadCloser, error) {
	if !l.BucketExists(bucket) {
		return nil, nil, ErrBucketNotFound
	}
	meta, err := l.readMeta(bucket, key)
	if err != nil {
		return nil, nil, ErrObjectNotFound
	}
	f, err := os.Open(l.objectPath(bucket, key))
	if err != nil {
		return nil, nil, ErrObjectNotFound
	}
	return meta, f, nil
}

func (l *Local) HeadObject(bucket, key string) (*ObjectMeta, error) {
	if !l.BucketExists(bucket) {
		return nil, ErrBucketNotFound
	}
	return l.readMeta(bucket, key)
}

func (l *Local) DeleteObject(bucket, key string) error {
	if !l.BucketExists(bucket) {
		return ErrBucketNotFound
	}
	_ = os.Remove(l.metaPath(bucket, key))
	return os.Remove(l.objectPath(bucket, key))
}

func (l *Local) ListObjects(bucket, prefix, delimiter, startAfter string, maxKeys int) ([]ObjectMeta, []string, error) {
	if !l.BucketExists(bucket) {
		return nil, nil, ErrBucketNotFound
	}

	bucketRoot := filepath.Join(l.root, bucket)
	var objects []ObjectMeta
	prefixSet := map[string]struct{}{}

	err := filepath.WalkDir(bucketRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(path, ".meta") {
			return nil
		}

		rel, _ := filepath.Rel(bucketRoot, path)
		key := filepath.ToSlash(rel)

		if prefix != "" && !strings.HasPrefix(key, prefix) {
			return nil
		}
		if startAfter != "" && key <= startAfter {
			return nil
		}

		// delimiter grouping
		if delimiter != "" {
			rest := strings.TrimPrefix(key, prefix)
			idx := strings.Index(rest, delimiter)
			if idx >= 0 {
				cp := prefix + rest[:idx+len(delimiter)]
				prefixSet[cp] = struct{}{}
				return nil
			}
		}

		meta, err := l.readMeta(bucket, key)
		if err != nil {
			return nil
		}
		objects = append(objects, *meta)
		return nil
	})

	if len(objects) > maxKeys {
		objects = objects[:maxKeys]
	}

	var commonPrefixes []string
	for cp := range prefixSet {
		commonPrefixes = append(commonPrefixes, cp)
	}

	return objects, commonPrefixes, err
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func (l *Local) objectPath(bucket, key string) string {
	return filepath.Join(l.root, bucket, filepath.FromSlash(key))
}

func (l *Local) metaPath(bucket, key string) string {
	return l.objectPath(bucket, key) + ".meta"
}

func (l *Local) writeMeta(bucket, key string, m *ObjectMeta) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(l.metaPath(bucket, key), data, 0644)
}

func (l *Local) readMeta(bucket, key string) (*ObjectMeta, error) {
	data, err := os.ReadFile(l.metaPath(bucket, key))
	if err != nil {
		return nil, ErrObjectNotFound
	}
	var m ObjectMeta
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}
