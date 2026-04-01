package storage

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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

// ── In-memory sorted index ────────────────────────────────────────────────────

type bucketIndex struct {
	mu   sync.RWMutex
	keys []string              // sorted lexically (WalkDir order)
	meta map[string]ObjectMeta // key → meta
}

func newBucketIndex() *bucketIndex {
	return &bucketIndex{meta: make(map[string]ObjectMeta)}
}

func (idx *bucketIndex) insert(key string, m ObjectMeta) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	i := sort.SearchStrings(idx.keys, key)
	if i < len(idx.keys) && idx.keys[i] == key {
		idx.meta[key] = m
		return
	}
	idx.keys = append(idx.keys, "")
	copy(idx.keys[i+1:], idx.keys[i:])
	idx.keys[i] = key
	idx.meta[key] = m
}

func (idx *bucketIndex) remove(key string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	i := sort.SearchStrings(idx.keys, key)
	if i >= len(idx.keys) || idx.keys[i] != key {
		return
	}
	idx.keys = append(idx.keys[:i], idx.keys[i+1:]...)
	delete(idx.meta, key)
}

// list is O(log n + k) — binary search to start, then iterate.
func (idx *bucketIndex) list(prefix, delimiter, startAfter string, maxKeys int) ([]ObjectMeta, []string) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	// Binary search: jump to the earliest key we could return.
	searchFrom := prefix
	if startAfter > searchFrom {
		searchFrom = startAfter
	}
	start := 0
	if searchFrom != "" {
		start = sort.SearchStrings(idx.keys, searchFrom)
	}

	var objects []ObjectMeta
	prefixSet := map[string]struct{}{}

	for i := start; i < len(idx.keys); i++ {
		key := idx.keys[i]

		if startAfter != "" && key <= startAfter {
			continue
		}
		if prefix != "" {
			if !strings.HasPrefix(key, prefix) {
				if key > prefix {
					break // lexically past all possible prefix matches
				}
				continue
			}
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(key, prefix)
			if di := strings.Index(rest, delimiter); di >= 0 {
				cp := prefix + rest[:di+len(delimiter)]
				prefixSet[cp] = struct{}{}
				continue
			}
		}
		if m, ok := idx.meta[key]; ok {
			objects = append(objects, m)
		}
		if len(objects) >= maxKeys {
			break
		}
	}

	var commonPrefixes []string
	for cp := range prefixSet {
		commonPrefixes = append(commonPrefixes, cp)
	}
	return objects, commonPrefixes
}

// ── Local ─────────────────────────────────────────────────────────────────────

type Local struct {
	root    string
	idxMu   sync.RWMutex
	indexes map[string]*bucketIndex
}

func NewLocal(root string) *Local {
	os.MkdirAll(root, 0755)
	l := &Local{root: root, indexes: make(map[string]*bucketIndex)}
	l.buildIndexes()
	return l
}

// buildIndexes scans the filesystem once at startup.
func (l *Local) buildIndexes() {
	entries, _ := os.ReadDir(l.root)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		bucket := e.Name()
		idx := newBucketIndex()
		bucketRoot := filepath.Join(l.root, bucket)
		// WalkDir is lexical, so we append directly — no sort needed.
		filepath.WalkDir(bucketRoot, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, ".meta") {
				return nil
			}
			rel, _ := filepath.Rel(bucketRoot, path)
			key := filepath.ToSlash(rel)
			if m, err := l.readMeta(bucket, key); err == nil {
				idx.keys = append(idx.keys, key)
				idx.meta[key] = *m
			}
			return nil
		})
		l.idxMu.Lock()
		l.indexes[bucket] = idx
		l.idxMu.Unlock()
	}
}

func (l *Local) getIndex(bucket string) *bucketIndex {
	l.idxMu.RLock()
	defer l.idxMu.RUnlock()
	return l.indexes[bucket]
}

// ── Buckets ───────────────────────────────────────────────────────────────────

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
		buckets = append(buckets, BucketInfo{Name: e.Name(), Created: info.ModTime()})
	}
	return buckets, nil
}

func (l *Local) CreateBucket(name string) error {
	path := filepath.Join(l.root, name)
	if _, err := os.Stat(path); err == nil {
		return ErrBucketExists
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return err
	}
	l.idxMu.Lock()
	l.indexes[name] = newBucketIndex()
	l.idxMu.Unlock()
	return nil
}

func (l *Local) BucketExists(name string) bool {
	info, err := os.Stat(filepath.Join(l.root, name))
	return err == nil && info.IsDir()
}

func (l *Local) DeleteBucket(name string) error {
	if !l.BucketExists(name) {
		return ErrBucketNotFound
	}
	if err := os.RemoveAll(filepath.Join(l.root, name)); err != nil {
		return err
	}
	l.idxMu.Lock()
	delete(l.indexes, name)
	l.idxMu.Unlock()
	return nil
}

// ── Objects ───────────────────────────────────────────────────────────────────

// PutObject writes via a temp file then atomically renames, so concurrent
// writes to the same key never produce a partially-written object.
func (l *Local) PutObject(bucket, key string, body io.Reader, contentType string, userMeta map[string]string) (*ObjectMeta, error) {
	if !l.BucketExists(bucket) {
		return nil, ErrBucketNotFound
	}

	objPath := l.objectPath(bucket, key)
	if err := os.MkdirAll(filepath.Dir(objPath), 0755); err != nil {
		return nil, err
	}

	// Write data to a temp file in the same directory (same filesystem → rename is atomic).
	tmpData, err := os.CreateTemp(filepath.Dir(objPath), ".tmp-")
	if err != nil {
		return nil, err
	}
	tmpDataName := tmpData.Name()

	h := md5.New()
	size, err := io.Copy(io.MultiWriter(tmpData, h), body)
	tmpData.Close()
	if err != nil {
		os.Remove(tmpDataName)
		return nil, err
	}

	if contentType == "" {
		contentType = "application/octet-stream"
	}
	meta := &ObjectMeta{
		Key:          key,
		Size:         size,
		ETag:         `"` + hex.EncodeToString(h.Sum(nil)) + `"`,
		LastModified: time.Now().UTC(),
		ContentType:  contentType,
		UserMeta:     userMeta,
	}

	// Write meta to a temp file.
	metaPath := l.metaPath(bucket, key)
	tmpMeta, err := os.CreateTemp(filepath.Dir(metaPath), ".meta-tmp-")
	if err != nil {
		os.Remove(tmpDataName)
		return nil, err
	}
	tmpMetaName := tmpMeta.Name()
	encErr := json.NewEncoder(tmpMeta).Encode(meta)
	tmpMeta.Close()
	if encErr != nil {
		os.Remove(tmpDataName)
		os.Remove(tmpMetaName)
		return nil, encErr
	}

	// Atomic rename: data first so readers never see new meta with old data.
	if err := os.Rename(tmpDataName, objPath); err != nil {
		os.Remove(tmpDataName)
		os.Remove(tmpMetaName)
		return nil, err
	}
	if err := os.Rename(tmpMetaName, metaPath); err != nil {
		os.Remove(tmpMetaName)
		return nil, err
	}

	if idx := l.getIndex(bucket); idx != nil {
		idx.insert(key, *meta)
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
	err := os.Remove(l.objectPath(bucket, key))
	if os.IsNotExist(err) {
		err = nil
	}
	if idx := l.getIndex(bucket); idx != nil {
		idx.remove(key)
	}
	return err
}

func (l *Local) ListObjects(bucket, prefix, delimiter, startAfter string, maxKeys int) ([]ObjectMeta, []string, error) {
	if !l.BucketExists(bucket) {
		return nil, nil, ErrBucketNotFound
	}
	idx := l.getIndex(bucket)
	if idx == nil {
		return nil, nil, nil
	}
	objects, commonPrefixes := idx.list(prefix, delimiter, startAfter, maxKeys)
	return objects, commonPrefixes, nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func (l *Local) objectPath(bucket, key string) string {
	return filepath.Join(l.root, bucket, filepath.FromSlash(key))
}

func (l *Local) metaPath(bucket, key string) string {
	return l.objectPath(bucket, key) + ".meta"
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
