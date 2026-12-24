package upload

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestNegotiatedLANChunkSizePerSession(t *testing.T) {
	m, _, _ := newTestManager(t, 1<<30)
	const size = 8 << 20
	data := make([]byte, 2*size+123)
	for i := range data {
		data[i] = byte((i*13 + 7) % 251)
	}
	init, err := m.InitializeWithChunkSize("negotiated.bin", int64(len(data)), size)
	if err != nil {
		t.Fatal(err)
	}
	if init.ChunkSize != size || init.TotalChunks != 3 {
		t.Fatalf("init=%+v", init)
	}
	st, err := m.Status(init.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if st.ChunkSize != size || st.TotalChunks != 3 {
		t.Fatalf("status=%+v", st)
	}
	for i := 0; i < init.TotalChunks; i++ {
		want, _ := expectedChunkFor(int64(len(data)), i, size)
		start := int64(i) * size
		if err := m.PutChunk(init.UploadID, i, want, bytes.NewReader(data[start:start+want])); err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
	}
	sum := sha256.Sum256(data)
	rc, err := m.Complete(init.UploadID, hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	if rc.Size != int64(len(data)) || rc.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("receipt=%+v", rc)
	}
	other, err := m.Initialize("legacy-four-mib.bin", int64(ChunkSize)+1)
	if err != nil {
		t.Fatal(err)
	}
	if other.ChunkSize != ChunkSize || other.TotalChunks != 2 {
		t.Fatalf("default could have changed through negotiation: %+v", other)
	}
	if _, err := m.InitializeWithChunkSize("bad.bin", 1, 12345); err == nil {
		t.Fatal("invalid chunk size accepted")
	}
}
