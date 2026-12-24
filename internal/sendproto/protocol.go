// Package sendproto defines the versioned LAN PC-to-phone send wire protocol.
package sendproto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	Version        = 1
	ChunkSize      = 4 << 20
	MaxControlBody = 64 << 10
	MaxFrame       = ChunkSize + 64<<10
	FrameJSON      = byte(1)
	FrameChunk     = byte(2)
)

var (
	ErrFrameTooLarge = errors.New("send frame exceeds protocol limit")
	ErrInvalidFrame  = errors.New("invalid send frame")
)

// ReadFrame reads one 4-byte big-endian length-prefixed frame. All frames start
// with a kind byte. The returned body excludes that kind byte. Length is checked
// before allocation so a peer cannot force an unbounded buffer.
func ReadFrame(r io.Reader, max int64) (kind byte, body []byte, err error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := uint64(binary.BigEndian.Uint32(hdr[:]))
	if n < 2 {
		return 0, nil, ErrInvalidFrame
	}
	if n > uint64(max) {
		return 0, nil, ErrFrameTooLarge
	}
	buf := make([]byte, int(n))
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

func writeFrame(w io.Writer, kind byte, body []byte) error {
	total := 1 + len(body)
	if total > MaxFrame {
		return ErrFrameTooLarge
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(total))
	hdr[4] = kind
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}

// WriteJSON writes one control frame. body is small and marshaled in memory.
func WriteJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxControlBody {
		return ErrFrameTooLarge
	}
	return writeFrame(w, FrameJSON, b)
}

type ChunkMeta struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Index  int    `json:"index"`
	Length int    `json:"length"`
}

// WriteChunk writes a chunk frame without copying the payload into another
// large buffer: the frame header, metadata and existing data slice are written
// separately by the caller's serialized writer.
func WriteChunk(w io.Writer, id string, index int, data []byte) error {
	if len(data) == 0 || len(data) > ChunkSize {
		return fmt.Errorf("chunk length %d outside protocol", len(data))
	}
	if id == "" || index < 0 {
		return ErrInvalidFrame
	}
	h, err := json.Marshal(ChunkMeta{Type: "chunk", ID: id, Index: index, Length: len(data)})
	if err != nil {
		return err
	}
	if len(h) > MaxControlBody {
		return ErrFrameTooLarge
	}
	total := 1 + 4 + len(h) + len(data)
	if total > MaxFrame {
		return ErrFrameTooLarge
	}
	prefix := make([]byte, 1+4+4+len(h))
	binary.BigEndian.PutUint32(prefix[:4], uint32(total))
	prefix[4] = FrameChunk
	binary.BigEndian.PutUint32(prefix[5:9], uint32(len(h)))
	copy(prefix[9:], h)
	if _, err := w.Write(prefix); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// ParseChunkBody validates the chunk metadata and returns slices aliasing body.
func ParseChunkBody(body []byte) (ChunkMeta, []byte, error) {
	if len(body) < 4+1 {
		return ChunkMeta{}, nil, ErrInvalidFrame
	}
	hlen := int(binary.BigEndian.Uint32(body[:4]))
	if hlen <= 0 || hlen > MaxControlBody || hlen > len(body)-4 {
		return ChunkMeta{}, nil, ErrInvalidFrame
	}
	var meta ChunkMeta
	if err := json.Unmarshal(body[4:4+hlen], &meta); err != nil {
		return ChunkMeta{}, nil, ErrInvalidFrame
	}
	payload := body[4+hlen:]
	if meta.Type != "chunk" || meta.ID == "" || meta.Index < 0 || meta.Length != len(payload) || len(payload) == 0 || len(payload) > ChunkSize {
		return ChunkMeta{}, nil, ErrInvalidFrame
	}
	return meta, payload, nil
}

// Control frame JSON types (v1). The token is only in Hello; it is never echoed
// in logs. Heartbeat/heartbeat_ack keep a long-lived connection observable
// during idle periods; sender file bytes keep it active while transferring.
type Hello struct {
	Type   string `json:"type"`
	V      int    `json:"v"`
	Token  string `json:"token"`
	Device string `json:"device,omitempty"`
}
type HelloOK struct {
	Type         string `json:"type"`
	V            int    `json:"v"`
	Name         string `json:"name"`
	ChunkSize    int    `json:"chunkSize"`
	MaxFileBytes int64  `json:"maxFileBytes"`
}
type FileBegin struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}
type FileEnd struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}
type FileAck struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	SavedName string `json:"savedName"`
	SavedPath string `json:"savedPath"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}
type Error struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
type Cancel struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
}
type IDControl struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}
type TypeControl struct {
	Type string `json:"type"`
}

// TypeName extracts just the JSON type for dispatching. It uses a tiny object
// and is used only after the frame limit and JSON validity checks.
func TypeName(body []byte) (string, error) {
	var t TypeControl
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&t); err != nil {
		return "", err
	}
	if t.Type == "" {
		return "", ErrInvalidFrame
	}
	return t.Type, nil
}
