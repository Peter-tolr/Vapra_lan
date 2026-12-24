package upload

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerSwitchRootKeepsInFlightSessionBound(t *testing.T) {
	m, diskA, rootA := newTestManager(t, int64(3*ChunkSize))
	dataA := make([]byte, int(ChunkSize)+211)
	for i := range dataA {
		dataA[i] = byte(i*7 + 3)
	}
	initA, err := m.Initialize("in-flight.bin", int64(len(dataA)))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.PutChunk(initA.UploadID, 0, ChunkSize, bytes.NewReader(dataA[:ChunkSize])); err != nil {
		t.Fatal(err)
	}

	rootB := filepath.Join(t.TempDir(), "new-root")
	diskB, err := OpenDirectory(rootB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = diskB.Close() })
	if err := m.SwitchStorage(diskB); err != nil {
		t.Fatal(err)
	}
	if got := m.ActiveStorage().RootPath(); got != rootB {
		t.Fatalf("active root=%q want %q", got, rootB)
	}
	if got := diskA.RootPath(); got != rootA {
		t.Fatalf("old session root changed: %q", got)
	}

	dataB := []byte("new upload uses the switch target")
	rb, err := uploadWholeResult(m, "new-root.txt", dataB)
	if err != nil {
		t.Fatal(err)
	}
	if rb.Path != filepath.Join(rootB, "new-root.txt") {
		t.Fatalf("new receipt path=%q want under %q", rb.Path, rootB)
	}
	if got, err := os.ReadFile(rb.Path); err != nil || !bytes.Equal(got, dataB) {
		t.Fatalf("new root file mismatch: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(rootA, "new-root.txt")); !os.IsNotExist(err) {
		t.Fatalf("new upload also appeared in old root: %v", err)
	}

	// The old upload keeps using its initialization root after the switch.
	if err := m.PutChunk(initA.UploadID, 1, int64(len(dataA))-ChunkSize, bytes.NewReader(dataA[ChunkSize:])); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dataA)
	digest := hex.EncodeToString(sum[:])
	rcA, err := m.Complete(initA.UploadID, digest)
	if err != nil {
		t.Fatal(err)
	}
	if rcA.Path != filepath.Join(rootA, "in-flight.bin") {
		t.Fatalf("old receipt path=%q want under original root %q", rcA.Path, rootA)
	}
	if got, err := os.ReadFile(rcA.Path); err != nil || !bytes.Equal(got, dataA) {
		t.Fatalf("old root file mismatch: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(rootB, "in-flight.bin")); !os.IsNotExist(err) {
		t.Fatalf("old in-flight upload appeared under new root: %v", err)
	}

	// Per-root scratch directories belong to their own upload roots.
	for _, root := range []string{rootA, rootB} {
		if st, err := os.Stat(filepath.Join(root, tempRoot)); err != nil || !st.IsDir() {
			t.Fatalf("missing root-local scratch under %q: %v", root, err)
		}
	}
	if st, err := m.Status(initA.UploadID); err != nil || st.Receipt == nil || st.Receipt.Path != rcA.Path {
		t.Fatalf("completed old session status lost after switch: %+v err=%v", st, err)
	}
}

func TestOpenDirectoryValidatesAbsoluteAndWritableProbe(t *testing.T) {
	if _, err := OpenDirectory("relative/path"); err == nil {
		t.Fatal("relative save directory accepted")
	}
	if _, err := OpenDirectory("bad\npath"); err == nil {
		t.Fatal("control character save directory accepted")
	}
	base := t.TempDir()
	created := filepath.Join(base, "missing", "child")
	d, err := OpenDirectory(created)
	if err != nil {
		t.Fatalf("missing directory could not be created: %v", err)
	}
	if d.RootPath() != created {
		t.Fatalf("root path=%q want %q", d.RootPath(), created)
	}
	probes, err := filepath.Glob(filepath.Join(created, tempRoot, ".write-probe-*"))
	if err != nil || len(probes) != 0 {
		t.Fatalf("write probe left behind: %v %v", probes, err)
	}
	_ = d.Abandon()
	fileNotDir := filepath.Join(base, "a-file")
	if err := os.WriteFile(fileNotDir, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenDirectory(fileNotDir); err == nil {
		t.Fatal("existing file accepted as a save directory")
	}
	if _, err := OpenDirectory(filepath.Join(fileNotDir, "child")); err == nil {
		t.Fatal("directory under an existing file was accepted")
	}
	if got, _ := os.ReadFile(fileNotDir); !strings.EqualFold(string(got), "x") {
		t.Fatal("validation changed an existing file")
	}
}
