package upload

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func newTestDisk(t *testing.T) (*Disk, string) {
	t.Helper()
	root := t.TempDir()
	d, err := OpenDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Cleanup(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, root
}

func seedMerged(t *testing.T, d *Disk, id string, data string) {
	t.Helper()
	if err := d.Prepare(id); err != nil {
		t.Fatal(err)
	}
	if err := d.PutChunk(id, 0, int64(len(data)), strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Merge(id, []int64{int64(len(data))}); err != nil {
		t.Fatal(err)
	}
}

func TestPutChunkTruncatesAndOnlyValidSizeCounts(t *testing.T) {
	d, _ := newTestDisk(t)
	if err := d.Prepare(testID); err != nil {
		t.Fatal(err)
	}
	if err := d.PutChunk(testID, 0, 4, strings.NewReader("AAAA")); err != nil {
		t.Fatal(err)
	}
	if err := d.PutChunk(testID, 0, 4, strings.NewReader("BBBB")); err != nil {
		t.Fatal(err)
	}
	got, err := d.root.ReadFile(chunkPath(testID, 0))
	if err != nil || string(got) != "BBBB" {
		t.Fatalf("chunk after retry = %q,%v", got, err)
	}
	if err := d.PutChunk(testID, 1, 3, strings.NewReader("XYZ")); err != nil {
		t.Fatal(err)
	}
	if err := d.PutChunk(testID, 1, 3, strings.NewReader("XY")); !errors.Is(err, ErrChunkSize) {
		t.Fatalf("short retry error=%v want ErrChunkSize", err)
	}
	if ready, _ := d.ChunkReady(testID, 1, 3); !ready {
		t.Fatal("failed retry removed the previous valid chunk")
	}
	got, _ = d.root.ReadFile(chunkPath(testID, 1))
	if string(got) != "XYZ" {
		t.Fatalf("previous valid chunk changed to %q", got)
	}
	if err := d.PutChunk(testID, 2, 2, strings.NewReader("LONG")); !errors.Is(err, ErrChunkSize) {
		t.Fatalf("oversize write error=%v", err)
	}
	if ready, _ := d.ChunkReady(testID, 2, 2); ready {
		t.Fatal("oversize chunk reported")
	}
	digest, err := d.Merge(testID, []int64{4, 3})
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("BBBBXYZ"))
	if digest != hex.EncodeToString(want[:]) {
		t.Fatalf("digest %s", digest)
	}
	merged, _ := d.root.ReadFile(mergedPath(testID))
	if string(merged) != "BBBBXYZ" {
		t.Fatalf("merged bytes %q", merged)
	}
}

func TestPublishCollisionsNeverOverwrite(t *testing.T) {
	d, root := newTestDisk(t)
	names := []string{"report.pdf", "report(1).pdf", "report(2).pdf"}
	for i, want := range names {
		id := strings.Repeat(string(rune('a'+i)), 32)
		data := "content-" + want
		seedMerged(t, d, id, data)
		got, err := d.Publish(id, "report.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("publish %d = %q want %q", i, got, want)
		}
		b, _ := os.ReadFile(filepath.Join(root, want))
		if string(b) != data {
			t.Fatalf("file %s bytes=%q", want, b)
		}
		if _, err := os.Stat(filepath.Join(root, "report.pdf")); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "report.pdf")); string(b) != "content-report.pdf" {
		t.Fatalf("original overwritten: %q", b)
	}
}

func TestPublishExtensionRules(t *testing.T) {
	d, _ := newTestDisk(t)
	// An existing first candidate forces the numbered candidate for each stem shape.
	if err := os.WriteFile(filepath.Join(d.rootPath, "archive.tar.gz"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.rootPath, ".env"), []byte("old-env"), 0600); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("c", 32)
	seedMerged(t, d, id, "new")
	got, err := d.Publish(id, "archive.tar.gz")
	if err != nil || got != "archive.tar(1).gz" {
		t.Fatalf("archive -> %q,%v", got, err)
	}
	id = strings.Repeat("d", 32)
	seedMerged(t, d, id, "newroot")
	got, err = d.Publish(id, ".env")
	if err != nil || got != ".env(1)" {
		t.Fatalf(".env -> %q,%v", got, err)
	}
}

func TestPublishPlaceholderFallbackAndCleanup(t *testing.T) {
	d, root := newTestDisk(t)
	if err := os.WriteFile(filepath.Join(root, "existing.bin"), []byte("old-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	d.linkOverride = func(oldname, newname string) error { return errors.New("hard links unsupported for test") }
	id := strings.Repeat("e", 32)
	seedMerged(t, d, id, "new-bytes")
	got, err := d.Publish(id, "existing.bin")
	if err != nil || got != "existing(1).bin" {
		t.Fatalf("fallback publish = %q,%v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "existing.bin")); string(b) != "old-bytes" {
		t.Fatalf("old file changed: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, got)); string(b) != "new-bytes" {
		t.Fatalf("new file=%q", b)
	}

	// Force the post-placeholder rename to fail; the placeholder must be removed and old bytes kept.
	id = strings.Repeat("f", 32)
	seedMerged(t, d, id, "never-published")
	d.renameOverride = func(oldname, newname string) error { return errors.New("rename failed for test") }
	if _, err := d.Publish(id, "fresh.bin"); err == nil {
		t.Fatal("rename failure was hidden")
	}
	if _, err := os.Stat(filepath.Join(root, "fresh.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("placeholder remains after failure: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "existing.bin")); string(b) != "old-bytes" {
		t.Fatalf("old file changed after failed fallback: %q", b)
	}
}

func TestCleanupOnlyRemovesAppTemps(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, tempRoot, "stale", "0.part")
	if err := os.MkdirAll(filepath.Dir(stale), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale temp survived startup cleanup: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "keep.txt")); string(b) != "kept" {
		t.Fatal("startup cleanup removed a finished file")
	}
}

func TestRootRejectsSymlinkEscapeWhenCreationAllowed(t *testing.T) {
	d, root := newTestDisk(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("SKIP: 无权限创建符号链接，目录外防护仍由 .. 和绝对路径测试覆盖: %v", err)
	}
	if b, err := d.root.ReadFile("escape/secret.txt"); err == nil {
		t.Fatalf("root-scoped read escaped through symlink: %q", b)
	}
}
