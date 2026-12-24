//go:build testfaults

// Package faults injects an ENOSPC error only in explicitly tagged test binaries.
package faults

import (
	"fmt"
	"io"
	"os"
	"syscall"

	"vapralan/internal/upload"
)

type injected struct {
	upload.Storage
	stage string
}

func Wrap(s upload.Storage) upload.Storage {
	switch os.Getenv("VAPRALAN_TEST_FAULT") {
	case "put", "merge", "publish":
		return &injected{Storage: s, stage: os.Getenv("VAPRALAN_TEST_FAULT")}
	default:
		return s
	}
}

func (f *injected) fail(stage string) error {
	if f.stage == stage {
		return fmt.Errorf("injected test fault at %s: %w", stage, syscall.ENOSPC)
	}
	return nil
}

func (f *injected) PutChunk(id string, index int, expected int64, r io.Reader) error {
	if err := f.fail("put"); err != nil {
		return err
	}
	return f.Storage.PutChunk(id, index, expected, r)
}

func (f *injected) Merge(id string, sizes []int64) (string, error) {
	if err := f.fail("merge"); err != nil {
		return "", err
	}
	return f.Storage.Merge(id, sizes)
}

func (f *injected) Publish(id, name string) (string, error) {
	if err := f.fail("publish"); err != nil {
		return "", err
	}
	return f.Storage.Publish(id, name)
}
