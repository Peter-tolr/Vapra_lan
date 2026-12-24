package sendproto

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestJSONAndChunkFrameRoundTripAndLimits(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, Hello{Type: "hello", V: Version, Token: "t", Device: "d"}); err != nil {
		t.Fatal(err)
	}
	kind, body, err := ReadFrame(&b, MaxFrame)
	if err != nil || kind != FrameJSON {
		t.Fatalf("kind=%d err=%v", kind, err)
	}
	if name, err := TypeName(body); err != nil || name != "hello" {
		t.Fatalf("name=%q err=%v", name, err)
	}
	b.Reset()
	data := []byte("opaque bytes")
	if err := WriteChunk(&b, "id-1", 0, data); err != nil {
		t.Fatal(err)
	}
	kind, body, err = ReadFrame(&b, MaxFrame)
	if err != nil || kind != FrameChunk {
		t.Fatalf("kind=%d err=%v", kind, err)
	}
	meta, payload, err := ParseChunkBody(body)
	if err != nil || meta.ID != "id-1" || meta.Index != 0 || meta.Length != len(data) || !bytes.Equal(payload, data) {
		t.Fatalf("meta=%+v payload=%q err=%v", meta, payload, err)
	}
	if err := WriteChunk(&b, "id-1", 0, nil); err == nil {
		t.Fatal("empty chunk accepted")
	}
	tooLarge := make([]byte, ChunkSize+1)
	if err := WriteChunk(&b, "id-1", 0, tooLarge); err == nil {
		t.Fatal("oversize chunk accepted")
	}
}

func TestFrameReaderRejectsBeforeUnboundedAllocation(t *testing.T) {
	for _, hdr := range [][]byte{{0, 0, 0, 0}, {0, 0, 0, 1}, {0xff, 0xff, 0xff, 0xff}} {
		_, _, err := ReadFrame(bytes.NewReader(hdr), MaxFrame)
		if !errors.Is(err, ErrInvalidFrame) && !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("header=%x err=%v", hdr, err)
		}
	}
	_, _, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 3, FrameJSON}), MaxFrame)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated err=%v", err)
	}
	good := []byte{0, 0, 0, 3, FrameJSON, '{'}
	_, _, err = ReadFrame(bytes.NewReader(good), MaxFrame)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated payload err=%v", err)
	}
}
