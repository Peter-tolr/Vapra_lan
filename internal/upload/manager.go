package upload

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"vapralan/internal/apperr"
	"vapralan/internal/diskfree"
	"vapralan/internal/filename"
)

const spaceHeadroom uint64 = 64 << 20

type InitResult struct {
	UploadID    string `json:"uploadId"`
	ChunkSize   int64  `json:"chunkSize"`
	TotalChunks int    `json:"totalChunks"`
	Name        string `json:"name"`
}

type Status struct {
	UploadID    string   `json:"uploadId"`
	Name        string   `json:"name"`
	State       string   `json:"state"`
	Received    []int    `json:"received"`
	TotalChunks int      `json:"totalChunks"`
	ChunkSize   int64    `json:"chunkSize"`
	Receipt     *Receipt `json:"receipt,omitempty"`
}

type session struct {
	mu        sync.Mutex
	id        string
	name      string
	size      int64
	total     int
	chunkSize int64
	state     string
	receipt   *Receipt
	storage   Storage // fixed when the upload is initialized
}

type Manager struct {
	mu             sync.Mutex
	sessions       map[string]*session
	active         Storage
	roots          []Storage
	maxFileBytes   int64
	availableBytes func(string) (uint64, error)
	newID          func() (string, error)
}

func NewManager(storage Storage, maxFileBytes int64) *Manager {
	return &Manager{
		sessions:       make(map[string]*session),
		active:         storage,
		roots:          []Storage{storage},
		maxFileBytes:   maxFileBytes,
		availableBytes: diskfree.Available,
		newID:          randomUploadID,
	}
}

// ActiveStorage is the root used for new uploads. Existing sessions keep the
// storage they were initialized with, even after a runtime directory switch.
func (m *Manager) ActiveStorage() Storage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// SwitchStorage selects a validated root for future uploads. It never changes
// a session's bound storage and leaves old roots open for in-progress uploads.
func (m *Manager) SwitchStorage(next Storage) error {
	if next == nil {
		return errors.New("nil upload storage")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.roots == nil {
		return errors.New("upload manager is closed")
	}
	m.active = next
	m.roots = append(m.roots, next)
	return nil
}

// Close closes every root opened for this process. The caller must stop HTTP
// work first; completed receipts stay in memory and need no root handle.
func (m *Manager) Close() error {
	m.mu.Lock()
	roots := m.roots
	m.roots = nil
	var errs []error
	m.mu.Unlock()
	for _, root := range roots {
		if err := root.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func randomUploadID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成 uploadId: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func totalChunks(size int64) int { return totalChunksFor(size, ChunkSize) }

func totalChunksFor(size int64, chunkSize int64) int {
	if size <= 0 {
		return 0
	}
	return int((size-1)/chunkSize + 1)
}

func expectedChunk(size int64, index int) (int64, bool) {
	return expectedChunkFor(size, index, ChunkSize)
}

func expectedChunkFor(size int64, index int, chunkSize int64) (int64, bool) {
	if size <= 0 || index < 0 {
		return 0, false
	}
	start := int64(index) * chunkSize
	if start < 0 || start >= size {
		return 0, false
	}
	remain := size - start
	if remain > chunkSize {
		return chunkSize, true
	}
	return remain, true
}

func chunkLengths(size int64, total int) []int64 { return chunkLengthsFor(size, total, ChunkSize) }

func chunkLengthsFor(size int64, total int, chunkSize int64) []int64 {
	sizes := make([]int64, total)
	for i := range sizes {
		sizes[i], _ = expectedChunkFor(size, i, chunkSize)
	}
	return sizes
}

// SpaceRequirement is 2*size + 64 MiB, with an explicit overflow guard.
func SpaceRequirement(size int64) (uint64, bool) {
	if size < 0 {
		return 0, false
	}
	usize := uint64(size)
	if usize > (^uint64(0)-spaceHeadroom)/2 {
		return 0, false
	}
	return usize*2 + spaceHeadroom, true
}

func (m *Manager) Initialize(rawName string, size int64) (*InitResult, error) {
	return m.InitializeWithChunkSize(rawName, size, ChunkSize)
}

// InitializeWithChunkSize lets the LAN route choose a negotiated chunk size.
// The remote RPC path keeps calling Initialize and therefore stays at 4 MiB.
func (m *Manager) InitializeWithChunkSize(rawName string, size int64, chunkSize int64) (*InitResult, error) {
	if chunkSize != ChunkSize && (chunkSize < 1<<20 || chunkSize > MaxLANChunkSize) {
		return nil, apperr.New(400, "INVALID_CHUNK_SIZE", "分片大小不受支持")
	}
	name, nameErr := filename.Sanitize(rawName)
	if nameErr != nil {
		return nil, nameErr
	}
	if size < 0 {
		return nil, apperr.New(400, "INVALID_SIZE", "文件大小无效")
	}
	if size > m.maxFileBytes {
		return nil, apperr.New(413, "FILE_TOO_LARGE", "文件超过允许的大小")
	}
	need, ok := SpaceRequirement(size)
	if !ok {
		return nil, apperr.New(507, "DISK_FULL", "上传目录所在的磁盘可用空间不足")
	}
	storage := m.ActiveStorage()
	if storage == nil {
		return nil, errors.New("upload manager is closed")
	}
	free, err := m.availableBytes(storage.RootPath())
	if err != nil {
		return nil, fmt.Errorf("check disk space: %w", err)
	}
	if free < need {
		return nil, apperr.WithDetails(507, "DISK_FULL", "上传目录所在的磁盘可用空间不足", map[string]any{
			"required": need, "available": free,
		})
	}
	total := totalChunksFor(size, chunkSize)
	for attempt := 0; attempt < 8; attempt++ {
		id, err := m.newID()
		if err != nil {
			return nil, err
		}
		if err := storage.Prepare(id); err != nil {
			if isExist(err) || errors.Is(err, fs.ErrExist) {
				continue
			}
			return nil, fmt.Errorf("prepare upload: %w", err)
		}
		s := &session{id: id, name: name, size: size, total: total, chunkSize: chunkSize, state: "uploading", storage: storage}
		m.mu.Lock()
		m.sessions[id] = s
		m.mu.Unlock()
		return &InitResult{UploadID: id, ChunkSize: chunkSize, TotalChunks: total, Name: name}, nil
	}
	return nil, errors.New("could not allocate upload id")
}

func (m *Manager) session(id string) (*session, error) {
	if !validID(id) {
		return nil, apperr.New(404, "UPLOAD_NOT_FOUND", "上传会话不存在")
	}
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s == nil {
		return nil, apperr.New(404, "UPLOAD_NOT_FOUND", "上传会话不存在")
	}
	return s, nil
}

// Status reports only indexes whose final chunk file has exactly the expected size.
func (m *Manager) Status(id string) (*Status, error) {
	s, err := m.session(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := &Status{UploadID: s.id, Name: s.name, State: s.state, TotalChunks: s.total, ChunkSize: s.chunkSize}
	if s.state == "completed" && s.receipt != nil {
		rc := *s.receipt
		st.Receipt = &rc
		st.Received = make([]int, 0)
		return st, nil
	}
	st.Received = make([]int, 0, s.total)
	for i := 0; i < s.total; i++ {
		want, _ := expectedChunkFor(s.size, i, s.chunkSize)
		ready, err := s.storage.ChunkReady(s.id, i, want)
		if err != nil {
			return nil, fmt.Errorf("check chunk %d: %w", i, err)
		}
		if ready {
			st.Received = append(st.Received, i)
		}
	}
	if s.receipt != nil {
		rc := *s.receipt
		st.Receipt = &rc
	}
	return st, nil
}

// PutChunk validates the exact Content-Length before touching storage, then serializes the write.
func (m *Manager) PutChunk(id string, index int, contentLength int64, r io.Reader) error {
	s, err := m.session(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == "completed" {
		return apperr.New(409, "UPLOAD_COMPLETED", "上传已经完成")
	}
	want, ok := expectedChunkFor(s.size, index, s.chunkSize)
	if !ok {
		return apperr.New(400, "INVALID_CHUNK_INDEX", "分片索引无效")
	}
	if contentLength != want {
		return apperr.WithDetails(400, "CHUNK_SIZE_MISMATCH", "分片长度不正确", map[string]any{
			"expected": want, "contentLength": contentLength, "index": index,
		})
	}
	if err := s.storage.PutChunk(s.id, index, want, r); err != nil {
		if errors.Is(err, ErrChunkSize) {
			return apperr.WithDetails(400, "CHUNK_SIZE_MISMATCH", "分片实际字节数不正确", map[string]any{
				"expected": want, "index": index,
			})
		}
		return fmt.Errorf("put chunk: %w", err)
	}
	return nil
}

func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// Complete merges in ascending order, checks the digest, publishes without overwrite and
// returns an idempotent receipt only for an identical retry digest.
func (m *Manager) Complete(id, requestedDigest string) (*Receipt, error) {
	requestedDigest = strings.ToLower(requestedDigest)
	if !validSHA256(requestedDigest) {
		return nil, apperr.New(400, "INVALID_DIGEST", "SHA-256 摘要格式无效")
	}
	s, err := m.session(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == "completed" && s.receipt != nil {
		if requestedDigest == s.receipt.SHA256 {
			rc := *s.receipt
			return &rc, nil
		}
		return nil, apperr.New(409, "CHECKSUM_CONFLICT", "完成回执与该摘要不一致")
	}
	missing := make([]int, 0)
	for i := 0; i < s.total; i++ {
		want, _ := expectedChunkFor(s.size, i, s.chunkSize)
		ready, err := s.storage.ChunkReady(s.id, i, want)
		if err != nil {
			return nil, fmt.Errorf("check chunk %d before merge: %w", i, err)
		}
		if !ready {
			missing = append(missing, i)
		}
	}
	if len(missing) > 0 {
		return nil, apperr.WithDetails(409, "CHUNK_MISSING", "仍有分片未到齐", map[string]any{"missing": missing})
	}
	actual, err := s.storage.Merge(s.id, chunkLengthsFor(s.size, s.total, s.chunkSize))
	if err != nil {
		return nil, fmt.Errorf("merge upload: %w", err)
	}
	if actual != requestedDigest {
		_ = s.storage.DiscardMerged(s.id)
		return nil, apperr.WithDetails(422, "CHECKSUM_MISMATCH", "服务端 SHA-256 与源文件不一致，未保存", map[string]any{
			"computedSha256": actual, "expectedSha256": requestedDigest,
		})
	}
	saved, err := s.storage.Publish(s.id, s.name)
	if err != nil {
		_ = s.storage.DiscardMerged(s.id)
		return nil, fmt.Errorf("publish upload: %w", err)
	}
	rc := &Receipt{SavedName: saved, Path: filepath.Join(s.storage.RootPath(), saved), Size: s.size, SHA256: actual}
	s.receipt = rc
	s.state = "completed"
	// Temp chunks are no longer needed once the final name is published; the in-memory receipt remains.
	_ = s.storage.RemoveUpload(s.id)
	out := *rc
	return &out, nil
}
