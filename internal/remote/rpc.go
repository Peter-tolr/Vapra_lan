package remote

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"vapralan/internal/apperr"
	"vapralan/internal/oserr"
	"vapralan/internal/upload"
)

const (
	recordJSON  = byte(1)
	recordChunk = byte(2)
	maxControl  = 64 << 10
	maxChunkHdr = 16 << 10
)

type rpcSuccess struct {
	ID   uint64 `json:"id"`
	OK   bool   `json:"ok"`
	Data any    `json:"data"`
}

type rpcFailure struct {
	ID      uint64         `json:"id"`
	OK      bool           `json:"ok"`
	Error   string         `json:"error"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
	Status  int            `json:"status"`
}

func (a *Agent) writeSuccess(ctx context.Context, sc *secureConn, id uint64, data any) error {
	b, err := json.Marshal(rpcSuccess{ID: id, OK: true, Data: data})
	if err != nil {
		return err
	}
	return sc.writePlaintext(ctx, append([]byte{recordJSON}, b...))
}

func (a *Agent) writeFailure(ctx context.Context, sc *secureConn, id uint64, err error) error {
	ae := remoteAPIError(err)
	if ae.Status >= 500 {
		a.logEvent("remote_rpc_internal_error", "")
	}
	b, merr := json.Marshal(rpcFailure{ID: id, OK: false, Error: ae.Code, Message: ae.Message, Details: ae.Details, Status: ae.Status})
	if merr != nil {
		return merr
	}
	return sc.writePlaintext(ctx, append([]byte{recordJSON}, b...))
}

func remoteAPIError(err error) *apperr.Error {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	if oserr.IsDiskFull(err) {
		return apperr.New(507, "DISK_FULL", "上传目录所在的磁盘可用空间不足")
	}
	if errors.Is(err, upload.ErrChunkSize) || errors.Is(err, io.ErrUnexpectedEOF) {
		return apperr.New(400, "CHUNK_SIZE_MISMATCH", "分片实际字节数不正确")
	}
	return apperr.New(500, "INTERNAL_ERROR", "内部错误")
}

func pathLikeField(raw map[string]json.RawMessage) bool {
	for _, key := range []string{"path", "dir", "saveDir", "save_dir", "directory", "root"} {
		if _, ok := raw[key]; ok {
			return true
		}
	}
	return false
}

// decodeRemoteRequest decodes one strict control request and explicitly rejects
// client-supplied path fields before any initialize/status/complete operation.
func decodeRemoteRequest(data []byte, dst any) *apperr.Error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return apperr.New(400, "INVALID_JSON", "请求不是有效的 JSON")
	}
	if pathLikeField(raw) {
		return apperr.New(400, "CLIENT_PATH_FORBIDDEN", "上传路径由电脑端设置，手机请求不能携带路径字段")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.New(400, "INVALID_REQUEST", "请求包含无效或不支持的字段")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return apperr.New(400, "INVALID_REQUEST", "请求包含多余内容")
	}
	return nil
}

func (a *Agent) respondError(ctx context.Context, sc *secureConn, id uint64, ae *apperr.Error) error {
	if ae == nil {
		ae = apperr.New(500, "INTERNAL_ERROR", "内部错误")
	}
	if ae.Status >= 500 {
		a.logEvent("remote_rpc_internal_error", "")
	}
	b, err := json.Marshal(rpcFailure{ID: id, OK: false, Error: ae.Code, Message: ae.Message, Details: ae.Details, Status: ae.Status})
	if err != nil {
		return err
	}
	return sc.writePlaintext(ctx, append([]byte{recordJSON}, b...))
}

// handlePlaintext validates the decrypted application message and updates the
// same upload manager/session state as the LAN HTTP API. File bytes are opaque.
func (a *Agent) handlePlaintext(ctx context.Context, sc *secureConn, p []byte) error {
	if len(p) == 0 {
		return errors.New("empty remote application record")
	}
	switch p[0] {
	case recordJSON:
		return a.handleControl(ctx, sc, p[1:])
	case recordChunk:
		return a.handleChunkRecord(ctx, sc, p[1:])
	default:
		return errors.New("unknown remote application record")
	}
}

func (a *Agent) handleControl(ctx context.Context, sc *secureConn, data []byte) error {
	if len(data) > maxControl {
		return errors.New("remote control record too large")
	}
	var head struct {
		ID uint64 `json:"id"`
		Op string `json:"op"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return fmt.Errorf("decode remote control header: %w", err)
	}
	switch head.Op {
	case "init":
		var req struct {
			ID   uint64 `json:"id"`
			Op   string `json:"op"`
			Name string `json:"name"`
			Size *int64 `json:"size"`
		}
		if ae := decodeRemoteRequest(data, &req); ae != nil {
			return a.respondError(ctx, sc, head.ID, ae)
		}
		if req.Size == nil {
			return a.respondError(ctx, sc, head.ID, apperr.New(400, "INVALID_SIZE", "缺少文件大小"))
		}
		result, err := a.manager.Initialize(req.Name, *req.Size)
		if err != nil {
			return a.writeFailure(ctx, sc, head.ID, err)
		}
		return a.writeSuccess(ctx, sc, head.ID, result)
	case "status":
		var req struct {
			ID       uint64 `json:"id"`
			Op       string `json:"op"`
			UploadID string `json:"uploadId"`
		}
		if ae := decodeRemoteRequest(data, &req); ae != nil {
			return a.respondError(ctx, sc, head.ID, ae)
		}
		st, err := a.manager.Status(req.UploadID)
		if err != nil {
			return a.writeFailure(ctx, sc, head.ID, err)
		}
		return a.writeSuccess(ctx, sc, head.ID, st)
	case "complete":
		var req struct {
			ID       uint64 `json:"id"`
			Op       string `json:"op"`
			UploadID string `json:"uploadId"`
			SHA256   string `json:"sha256"`
		}
		if ae := decodeRemoteRequest(data, &req); ae != nil {
			return a.respondError(ctx, sc, head.ID, ae)
		}
		rc, err := a.manager.Complete(req.UploadID, req.SHA256)
		if err != nil {
			return a.writeFailure(ctx, sc, head.ID, err)
		}
		return a.writeSuccess(ctx, sc, head.ID, rc)
	default:
		return a.respondError(ctx, sc, head.ID, apperr.New(400, "INVALID_OPERATION", "不支持的远程操作"))
	}
}

func (a *Agent) handleChunkRecord(ctx context.Context, sc *secureConn, data []byte) error {
	if len(data) < 4 {
		return errors.New("remote chunk header length missing")
	}
	hdrLen := int(binary.BigEndian.Uint32(data[:4]))
	if hdrLen <= 0 || hdrLen > maxChunkHdr || hdrLen > len(data)-4 {
		return errors.New("remote chunk header length invalid")
	}
	header := data[4 : 4+hdrLen]
	body := data[4+hdrLen:]
	var req struct {
		ID       uint64 `json:"id"`
		Op       string `json:"op"`
		UploadID string `json:"uploadId"`
		Index    int    `json:"index"`
		Length   *int64 `json:"length"`
	}
	if err := json.Unmarshal(header, &req); err != nil {
		return errors.New("remote chunk header invalid JSON")
	}
	if req.Op != "chunk" {
		return a.respondError(ctx, sc, req.ID, apperr.New(400, "INVALID_OPERATION", "不支持的远程分片操作"))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(header, &raw); err != nil || pathLikeField(raw) {
		return a.respondError(ctx, sc, req.ID, apperr.New(400, "CLIENT_PATH_FORBIDDEN", "手机请求不能携带路径字段"))
	}
	dec := json.NewDecoder(bytes.NewReader(header))
	dec.DisallowUnknownFields()
	var strict struct {
		ID       uint64 `json:"id"`
		Op       string `json:"op"`
		UploadID string `json:"uploadId"`
		Index    int    `json:"index"`
		Length   *int64 `json:"length"`
	}
	if err := dec.Decode(&strict); err != nil {
		return a.respondError(ctx, sc, req.ID, apperr.New(400, "INVALID_REQUEST", "分片请求包含无效或不支持的字段"))
	}
	if strict.Length == nil || *strict.Length != int64(len(body)) {
		return a.respondError(ctx, sc, req.ID, apperr.WithDetails(400, "CHUNK_SIZE_MISMATCH", "分片长度不正确", map[string]any{"length": len(body)}))
	}
	if err := a.manager.PutChunk(strict.UploadID, strict.Index, int64(len(body)), bytes.NewReader(body)); err != nil {
		return a.writeFailure(ctx, sc, req.ID, err)
	}
	return a.writeSuccess(ctx, sc, req.ID, map[string]int{"received": strict.Index})
}
