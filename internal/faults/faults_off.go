//go:build !testfaults

// Package faults is a no-op in production builds.
package faults

import "vapralan/internal/upload"

func Wrap(s upload.Storage) upload.Storage { return s }
