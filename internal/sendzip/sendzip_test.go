package sendzip

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCreateDirectoryZipStructureAndUnicode(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "资料 集")
	if err := os.MkdirAll(filepath.Join(root, "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "子 folder", "深 层"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"hello.txt": []byte("hello zip\n"),
		filepath.Join("子 folder", "深 层", "é 文件.txt"): []byte("Unicode 内容"),
	}
	for rel, data := range files {
		mustWrite(t, filepath.Join(root, rel), data)
	}
	staging := t.TempDir()
	path, size, err := Create(context.Background(), root, staging, "资料 集", 1<<20, func(p int, n int64) {})
	if err != nil {
		t.Fatal(err)
	}
	if path == "" || !strings.HasPrefix(filepath.Base(path), ".vapra-send-zip-") {
		t.Fatalf("unexpected temp path %q", path)
	}
	if st, _ := os.Stat(path); size <= 0 || st.Size() != size {
		t.Fatalf("size=%d stat=%v", size, st)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	want := map[string]string{
		"资料 集/":                      "dir",
		"资料 集/空目录/":                  "dir",
		"资料 集/子 folder/":             "dir",
		"资料 集/子 folder/深 层/":         "dir",
		"资料 集/hello.txt":             "hello.txt",
		"资料 集/子 folder/深 层/é 文件.txt": filepath.Join("子 folder", "深 层", "é 文件.txt"),
	}
	if len(zr.File) != len(want) {
		t.Fatalf("entries=%v", zr.File)
	}
	for _, f := range zr.File {
		kind, ok := want[f.Name]
		if !ok {
			t.Fatalf("unexpected entry %q", f.Name)
		}
		if strings.Contains(f.Name, "\\") || strings.HasPrefix(f.Name, "/") {
			t.Fatalf("bad ZIP name %q", f.Name)
		}
		if kind == "dir" {
			if !f.FileInfo().IsDir() || !strings.HasSuffix(f.Name, "/") {
				t.Fatalf("want directory entry %q", f.Name)
			}
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != string(files[kind]) {
			t.Fatalf("entry %q data=%q", f.Name, data)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != hex.EncodeToString(shaBytes(files[kind])) {
			t.Fatalf("entry %q sha mismatch", f.Name)
		}
	}
	entries, _ := os.ReadDir(staging)
	if len(entries) != 1 {
		t.Fatalf("staging should contain exactly one final ZIP: %v", entries)
	}
}

func shaBytes(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

func TestCreateRejectsTraversalAndTooLargeAndCleansPartial(t *testing.T) {
	if _, err := EntryName("root", "../evil"); err == nil {
		t.Fatal("traversal accepted")
	}
	if _, err := EntryName("root", "/abs"); err == nil {
		t.Fatal("absolute accepted")
	}
	if _, err := EntryName("root", "a/../../b"); err == nil {
		t.Fatal("nested traversal accepted")
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "big")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 128<<10)
	for i := range data {
		data[i] = byte(i*37 + i/7)
	}
	mustWrite(t, filepath.Join(root, "random.bin"), data)
	staging := t.TempDir()
	_, _, err := Create(context.Background(), root, staging, "big", 1024, nil)
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "FILE_TOO_LARGE" {
		t.Fatalf("err=%v", err)
	}
	if entries, _ := os.ReadDir(staging); len(entries) != 0 {
		t.Fatalf("partial zip left: %v", entries)
	}
}

func TestCreateCancellationCleansPartialAndReturnsContextError(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "cancel")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 1<<20)
	mustWrite(t, filepath.Join(root, "a.bin"), data)
	mustWrite(t, filepath.Join(root, "b.bin"), data)
	staging := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	_, _, err := Create(ctx, root, staging, "cancel", 1<<30, func(p int, n int64) {
		if p > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if entries, _ := os.ReadDir(staging); len(entries) != 0 {
		t.Fatalf("partial zip left: %v", entries)
	}
}

func TestDiskFullErrorMapping(t *testing.T) {
	err := archiveErr(syscall.ENOSPC, "x")
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "DISK_FULL" {
		t.Fatalf("disk-full mapping=%v", err)
	}
}

func TestCreateDoesNotFollowDirectoryLink(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(outside, "secret.txt"), []byte("must not be included"))
	link := filepath.Join(root, "loop")
	if runtime.GOOS == "windows" {
		if err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run(); err != nil {
			t.Skipf("junction unavailable: %v", err)
		}
	} else if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	staging := t.TempDir()
	_, _, err := Create(context.Background(), root, staging, "root", 1<<20, nil)
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "REPARSE_POINT_NOT_FOLLOWED" {
		t.Fatalf("err=%v", err)
	}
	if entries, _ := os.ReadDir(staging); len(entries) != 0 {
		t.Fatalf("partial zip left: %v", entries)
	}
}
