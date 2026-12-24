// Package upload owns upload sessions and file-system streaming storage.
package upload

import (
	"errors"
	"io"
)

const ChunkSize int64 = 4 << 20

// MaxLANChunkSize bounds the optional larger LAN chunk size. The remote
// protocol record limit remains ChunkSize and is not affected.
const MaxLANChunkSize int64 = 16 << 20

var ErrChunkSize = errors.New("chunk size mismatch")

type Receipt struct {
	SavedName string `json:"savedName"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

// Storage is the seam for the real root-scoped disk implementation and fault-injection tests.
type Storage interface {
	Prepare(id string) error
	PutChunk(id string, index int, expected int64, r io.Reader) error
	ChunkReady(id string, index int, expected int64) (bool, error)
	Merge(id string, sizes []int64) (digest string, err error)
	Publish(id, name string) (savedName string, err error)
	DiscardMerged(id string) error
	RemoveUpload(id string) error
	Cleanup() error
	Close() error
	RootPath() string
}
