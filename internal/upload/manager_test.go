package upload

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"vapralan/internal/apperr"
)

func newTestManager(t *testing.T, max int64) (*Manager, *Disk, string) {
	t.Helper()
	d, root := newTestDisk(t)
	m := NewManager(d, max)
	m.availableBytes = func(string) (uint64, error) { return 1 << 40, nil }
	return m, d, root
}

func apiCode(t *testing.T, err error, status int, code string) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("error %v is not apperr, want %s", err, code)
	}
	if ae.Status != status || ae.Code != code {
		t.Fatalf("error = %d %s, want %d %s", ae.Status, ae.Code, status, code)
	}
	return ae
}

func uploadWholeResult(m *Manager, name string, data []byte) (*Receipt, error) {
	init, err := m.Initialize(name, int64(len(data)))
	if err != nil {
		return nil, err
	}
	for i := 0; i < init.TotalChunks; i++ {
		want, _ := expectedChunk(int64(len(data)), i)
		start := int64(i) * ChunkSize
		end := start + want
		if err := m.PutChunk(init.UploadID, i, want, bytes.NewReader(data[start:end])); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256(data)
	rc, err := m.Complete(init.UploadID, hex.EncodeToString(sum[:]))
	if err != nil {
		return nil, err
	}
	return rc, nil
}

func uploadWhole(t *testing.T, m *Manager, name string, data []byte) *Receipt {
	t.Helper()
	rc, err := uploadWholeResult(m, name, data)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

func TestManagerMultiChunkCompleteAndReceipt(t *testing.T) {
	m, _, root := newTestManager(t, int64(2*ChunkSize+100))
	data := make([]byte, int(ChunkSize)+12345)
	for i := range data {
		data[i] = byte((i*31 + 7) % 251)
	}
	init, err := m.Initialize("report.bin", int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if init.TotalChunks != 2 || init.ChunkSize != ChunkSize {
		t.Fatalf("init=%+v", init)
	}
	st, err := m.Status(init.UploadID)
	if err != nil || st.State != "uploading" || len(st.Received) != 0 {
		t.Fatalf("initial status=%+v err=%v", st, err)
	}
	if err := m.PutChunk(init.UploadID, 0, ChunkSize, bytes.NewReader(data[:ChunkSize])); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(init.UploadID)
	if len(st.Received) != 1 || st.Received[0] != 0 {
		t.Fatalf("received=%v", st.Received)
	}
	missing := apiCode(t, func() error { _, e := m.Complete(init.UploadID, strings.Repeat("0", 64)); return e }(), 409, "CHUNK_MISSING")
	if list, ok := missing.Details["missing"].([]int); !ok || len(list) != 1 || list[0] != 1 {
		t.Fatalf("missing details=%#v", missing.Details)
	}
	if err := m.PutChunk(init.UploadID, 1, int64(len(data))-ChunkSize, bytes.NewReader(data[ChunkSize:])); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	rc, err := m.Complete(init.UploadID, digest)
	if err != nil {
		t.Fatal(err)
	}
	if rc.SavedName != "report.bin" || rc.Path != filepath.Join(root, "report.bin") || rc.Size != int64(len(data)) || rc.SHA256 != digest {
		t.Fatalf("receipt=%+v", rc)
	}
	got, err := os.ReadFile(rc.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("saved bytes differ: len=%d err=%v", len(got), err)
	}
	again, err := m.Complete(init.UploadID, digest)
	if err != nil || *again != *rc {
		t.Fatalf("idempotent complete=%+v,%v want %+v", again, err, rc)
	}
	_, err = m.Complete(init.UploadID, strings.Repeat("0", 64))
	if ae := apiCode(t, err, 409, "CHECKSUM_CONFLICT"); ae.Details == nil {
		t.Fatal("details must be an object")
	}
	st, _ = m.Status(init.UploadID)
	if st.State != "completed" || st.Receipt == nil || st.Receipt.SHA256 != digest {
		t.Fatalf("completed status=%+v", st)
	}
}

func TestManagerChecksumMismatchDoesNotPublish(t *testing.T) {
	m, _, root := newTestManager(t, 1<<20)
	data := []byte("checksum test bytes")
	init, err := m.Initialize("check.txt", int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.PutChunk(init.UploadID, 0, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	ae := apiCode(t, func() error { _, e := m.Complete(init.UploadID, strings.Repeat("1", 64)); return e }(), 422, "CHECKSUM_MISMATCH")
	if ae.Details["computedSha256"] == "" {
		t.Fatal("mismatch response lacks computed digest")
	}
	if _, err := os.Stat(filepath.Join(root, "check.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mismatch published a file: %v", err)
	}
	st, _ := m.Status(init.UploadID)
	if st.State != "uploading" || len(st.Received) != 1 {
		t.Fatalf("after mismatch status=%+v", st)
	}
	sum := sha256.Sum256(data)
	if _, err := m.Complete(init.UploadID, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("correct retry after mismatch: %v", err)
	}
}

func TestManagerZeroByteAndLimits(t *testing.T) {
	m, _, root := newTestManager(t, 5)
	init, err := m.Initialize("empty.bin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if init.TotalChunks != 0 {
		t.Fatalf("empty totalChunks=%d", init.TotalChunks)
	}
	if err := m.PutChunk(init.UploadID, 0, 1, strings.NewReader("x")); err == nil {
		t.Fatal("zero-byte upload accepted chunk 0")
	}
	emptyHash := strings.ToLower(hex.EncodeToString(sha256.New().Sum(nil)))
	rc, err := m.Complete(init.UploadID, emptyHash)
	if err != nil || rc.Size != 0 || rc.SHA256 != emptyHash || rc.SavedName != "empty.bin" {
		t.Fatalf("empty receipt=%+v err=%v", rc, err)
	}
	if st, err := os.Stat(filepath.Join(root, "empty.bin")); err != nil || st.Size() != 0 {
		t.Fatalf("empty file stat=%v,%v", st, err)
	}
	_, err = m.Initialize("too-large.bin", 6)
	apiCode(t, err, 413, "FILE_TOO_LARGE")
}

func TestManagerChunkLengthContract(t *testing.T) {
	m, _, _ := newTestManager(t, 1<<20)
	init, err := m.Initialize("chunks.bin", 8)
	if err != nil {
		t.Fatal(err)
	}
	apiCode(t, m.PutChunk(init.UploadID, 0, 4, strings.NewReader("1234")), 400, "CHUNK_SIZE_MISMATCH")
	apiCode(t, m.PutChunk(init.UploadID, 0, -1, strings.NewReader("12345678")), 400, "CHUNK_SIZE_MISMATCH")
	apiCode(t, m.PutChunk(init.UploadID, 0, 8, strings.NewReader("1234")), 400, "CHUNK_SIZE_MISMATCH")
	st, _ := m.Status(init.UploadID)
	if len(st.Received) != 0 {
		t.Fatalf("bad-length writes became reportable: %v", st.Received)
	}
	if err := m.PutChunk(init.UploadID, 0, 8, strings.NewReader("12345678")); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(init.UploadID)
	if len(st.Received) != 1 {
		t.Fatalf("valid chunk not reported: %v", st.Received)
	}
}

func TestManagerSpaceRequirementAndDiskFull(t *testing.T) {
	m, _, _ := newTestManager(t, 1<<20)
	need, ok := SpaceRequirement(10)
	if !ok || need != 20+spaceHeadroom {
		t.Fatalf("need=%d ok=%v", need, ok)
	}
	var free uint64 = need - 1
	m.availableBytes = func(string) (uint64, error) { return free, nil }
	_, err := m.Initialize("low.txt", 10)
	ae := apiCode(t, err, 507, "DISK_FULL")
	if ae.Details["required"] != float64(need) {
		// Details come from uint64 and are compared loosely here only when types allow.
		if fmt.Sprint(ae.Details["required"]) != fmt.Sprint(need) {
			t.Fatalf("required detail=%v", ae.Details["required"])
		}
	}
	free = need
	if _, err := m.Initialize("enough.txt", 10); err != nil {
		t.Fatalf("exact free-space boundary rejected: %v", err)
	}
	if _, ok := SpaceRequirement(-1); ok {
		t.Fatal("negative size had a space requirement")
	}
}

type faultStorage struct {
	Storage
	errAt string
	err   error
}

func (f *faultStorage) PutChunk(id string, index int, expected int64, r io.Reader) error {
	if f.errAt == "put" {
		return fmt.Errorf("injected put failure: %w", f.err)
	}
	return f.Storage.PutChunk(id, index, expected, r)
}
func (f *faultStorage) Merge(id string, sizes []int64) (string, error) {
	if f.errAt == "merge" {
		return "", fmt.Errorf("injected merge failure: %w", f.err)
	}
	return f.Storage.Merge(id, sizes)
}
func (f *faultStorage) Publish(id, name string) (string, error) {
	if f.errAt == "publish" {
		return "", fmt.Errorf("injected publish failure: %w", f.err)
	}
	return f.Storage.Publish(id, name)
}

func TestManagerInjectedENOSPCAtStages(t *testing.T) {
	disk, root := newTestDisk(t)
	fs := &faultStorage{Storage: disk, err: syscall.ENOSPC}
	m := NewManager(fs, 1<<20)
	m.availableBytes = func(string) (uint64, error) { return 1 << 40, nil }
	data := []byte("disk-full-injection")
	init, err := m.Initialize("full.bin", int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	fs.errAt = "put"
	if err := m.PutChunk(init.UploadID, 0, int64(len(data)), bytes.NewReader(data)); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("put error=%v", err)
	}
	fs.errAt = ""
	if err := m.PutChunk(init.UploadID, 0, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	fs.errAt = "merge"
	if _, err := m.Complete(init.UploadID, digest); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("merge error=%v", err)
	}
	fs.errAt = "publish"
	if _, err := m.Complete(init.UploadID, digest); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("publish error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "full.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed publish left a final file: %v", err)
	}
	fs.errAt = ""
	if rc, err := m.Complete(init.UploadID, digest); err != nil || rc.SavedName != "full.bin" {
		t.Fatalf("retry after failed stages=%+v,%v", rc, err)
	}
}

func TestManagerConcurrentSameName(t *testing.T) {
	m, _, root := newTestManager(t, 1<<20)
	const n = 6
	var wg sync.WaitGroup
	errs := make(chan error, n)
	results := make(chan *Receipt, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rc, err := uploadWholeResult(m, "same.txt", []byte(fmt.Sprintf("payload-%d", i)))
			if err != nil {
				errs <- err
				return
			}
			results <- rc
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	count := 0
	for rc := range results {
		count++
		if seen[rc.SavedName] {
			t.Fatalf("duplicate saved name %s", rc.SavedName)
		}
		seen[rc.SavedName] = true
		b, err := os.ReadFile(filepath.Join(root, rc.SavedName))
		if err != nil || len(b) == 0 {
			t.Fatalf("saved collision %s: %q %v", rc.SavedName, b, err)
		}
	}
	if count != n {
		t.Fatalf("receipts=%d want %d", count, n)
	}
	if !seen["same.txt"] || !seen["same(1).txt"] {
		t.Fatalf("unexpected collision names: %v", seen)
	}
}
