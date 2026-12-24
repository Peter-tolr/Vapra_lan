//go:build windows

package sendzip

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCreateReportsLockedFileAndCleansPartial(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "locked")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "busy.bin")
	if err := os.WriteFile(path, make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Skipf("cannot open a non-shared handle: %v", err)
	}
	defer windows.CloseHandle(h)
	staging := t.TempDir()
	_, _, err = Create(context.Background(), root, staging, "locked", 1<<20, nil)
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "ARCHIVE_READ_FAILED" {
		t.Fatalf("locked file error=%v want ARCHIVE_READ_FAILED", err)
	}
	if entries, e := os.ReadDir(staging); e != nil || len(entries) != 0 {
		t.Fatalf("partial ZIP left after read failure: %v %v", entries, e)
	}
}
