package sendpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"time"

	"vapralan/internal/filename"
	"vapralan/internal/sendproto"
)

type phoneEvent struct {
	kind    string // ack, error, cancel, disconnected
	ack     sendproto.FileAck
	code    string
	message string
}

type attempt struct {
	id          string
	pc          *phoneConn
	item        *Item
	ctx         context.Context
	cancel      context.CancelFunc
	result      chan phoneEvent
	done        chan struct{}
	started     time.Time
	sampleAt    time.Time
	sampleBytes int64
}

// deliver never blocks forever after the attempt finishes or the server closes.
func (a *attempt) deliver(ev phoneEvent) {
	select {
	case a.result <- ev:
	case <-a.done:
	case <-a.ctx.Done():
	}
}

type attemptOutcome struct {
	kind    string // done, failed, canceled, disconnected
	code    string
	message string
	ack     *sendproto.FileAck
}

func (s *Server) nextRunnableLocked() *Item {
	for _, it := range s.items {
		switch it.State {
		case "done", "failed", "canceled":
			continue
		case "queued", "waiting":
			// Preserve queue order: a later file must not overtake an earlier
			// folder whose ZIP is still being produced.
			if it.Kind == "folder" && it.archivePath == "" {
				return nil
			}
			return it
		default:
			return nil
		}
	}
	return nil
}

func (s *Server) workerLoop() {
	defer s.wg.Done()
	buf := make([]byte, sendproto.ChunkSize)
	for {
		s.mu.Lock()
		for !s.closed && (s.active == nil || !s.active.ready || s.nextRunnableLocked() == nil) {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		it := s.nextRunnableLocked()
		pc := s.active
		clearItemResult(it)
		it.State = "sending"
		now := time.Now()
		it.StartedUnixNano = now.UnixNano()
		it.FinishedUnixNano = 0
		ctx, cancel := context.WithCancel(context.Background())
		att := &attempt{id: it.ID, pc: pc, item: it, ctx: ctx, cancel: cancel, result: make(chan phoneEvent, 8), done: make(chan struct{}), started: now, sampleAt: now}
		s.current = att
		s.changed()
		s.mu.Unlock()

		out := s.sendAttempt(att, buf)
		cancel()
		close(att.done)

		s.mu.Lock()
		it.FinishedUnixNano = time.Now().UnixNano()
		if s.current == att {
			s.current = nil
		}
		var remove string
		switch out.kind {
		case "done":
			it.State = "done"
			it.ErrorCode = ""
			it.ErrorMessage = ""
			it.Sent = it.Size
			it.SHA256 = out.ack.SHA256
			it.SavedName = out.ack.SavedName
			it.SavedPath = out.ack.SavedPath
			remove = detachTemporaryLocked(it)
		case "canceled":
			it.State = "canceled"
			it.ErrorCode = "CANCELED"
			it.ErrorMessage = out.message
			remove = detachTemporaryLocked(it)
		case "failed":
			it.State = "failed"
			it.ErrorCode = out.code
			it.ErrorMessage = out.message
			remove = detachTemporaryLocked(it)
		case "disconnected":
			it.State = "waiting"
			it.ErrorCode = ""
			it.ErrorMessage = "手机已断开，等待重新连接后重发当前文件"
		}
		s.changed()
		s.cond.Broadcast()
		s.mu.Unlock()
		if remove != "" {
			_ = os.Remove(remove)
		}
	}
}

// cancelError lets sendAttempt send the explicit cancel frame before returning.
func (s *Server) checkAttempt(att *attempt) *attemptOutcome {
	select {
	case <-att.ctx.Done():
		_ = att.pc.writeJSON(sendproto.Cancel{Type: "cancel", ID: att.id, Reason: "cancelled_by_pc"})
		return &attemptOutcome{kind: "canceled", message: "已取消"}
	default:
	}
	select {
	case ev := <-att.result:
		return s.outcomeFromEvent(att, ev, false)
	default:
	}
	return nil
}

func (s *Server) outcomeFromEvent(att *attempt, ev phoneEvent, ackExpected bool) *attemptOutcome {
	switch ev.kind {
	case "ack":
		if !ackExpected {
			return &attemptOutcome{kind: "failed", code: "ACK_EARLY", message: "手机在文件结束前返回了确认"}
		}
		return nil // handled while waiting for the final acknowledgement
	case "error":
		return &attemptOutcome{kind: "failed", code: ev.code, message: ev.message}
	case "cancel":
		_ = att.pc.writeJSON(sendproto.IDControl{Type: "cancel_ack", ID: att.id})
		return &attemptOutcome{kind: "canceled", message: "手机取消了发送"}
	case "disconnected":
		return &attemptOutcome{kind: "disconnected"}
	default:
		return &attemptOutcome{kind: "failed", code: "PROTOCOL_ERROR", message: "未知的手机事件"}
	}
}

func (s *Server) sendAttempt(att *attempt, buf []byte) attemptOutcome {
	if o := s.checkAttempt(att); o != nil {
		return *o
	}
	it := att.item
	f, err := os.Open(it.sendPath())
	if err != nil {
		return attemptOutcome{kind: "failed", code: "FILE_OPEN_FAILED", message: "无法打开源文件"}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return attemptOutcome{kind: "failed", code: "NOT_A_FILE", message: "源文件不存在或不是普通文件"}
	}
	size := st.Size()
	if size < 0 || size > s.maxFileBytes {
		return attemptOutcome{kind: "failed", code: "FILE_TOO_LARGE", message: "文件超过发送大小上限"}
	}
	s.mu.Lock()
	it.Size = size
	s.changed()
	s.mu.Unlock()
	if err := att.pc.writeJSON(sendproto.FileBegin{Type: "file_begin", ID: att.id, Name: it.Name, Size: size}); err != nil {
		s.dropPhone(att.pc, "write_failed")
		return attemptOutcome{kind: "disconnected"}
	}

	h := sha256.New()
	total := int((size + sendproto.ChunkSize - 1) / sendproto.ChunkSize)
	var off int64
	for i := 0; i < total; i++ {
		if o := s.checkAttempt(att); o != nil {
			return *o
		}
		want := int64(sendproto.ChunkSize)
		if remain := size - off; remain < want {
			want = remain
		}
		n, rerr := io.ReadFull(f, buf[:want])
		if rerr != nil || int64(n) != want {
			_ = att.pc.writeJSON(sendproto.Error{Type: "error", ID: att.id, Code: "SOURCE_READ_FAILED", Message: "读取源文件失败（文件可能已变化）"})
			return attemptOutcome{kind: "failed", code: "SOURCE_READ_FAILED", message: "读取源文件失败（文件可能已变化）"}
		}
		if _, err := h.Write(buf[:want]); err != nil {
			return attemptOutcome{kind: "failed", code: "INTERNAL_ERROR", message: "哈希计算失败"}
		}
		if err := att.pc.writeChunk(att.id, i, buf[:want]); err != nil {
			s.dropPhone(att.pc, "write_failed")
			return attemptOutcome{kind: "disconnected"}
		}
		off += want
		s.mu.Lock()
		it.Sent = off
		now := time.Now()
		if elapsed := now.Sub(att.sampleAt).Seconds(); elapsed >= 0.1 {
			it.RateBytesPerSec = float64(off-att.sampleBytes) / elapsed
			att.sampleAt, att.sampleBytes = now, off
		}
		s.changed()
		s.mu.Unlock()
	}
	if o := s.checkAttempt(att); o != nil {
		return *o
	}
	s.mu.Lock()
	if att.ctx.Err() != nil {
		s.mu.Unlock()
		_ = att.pc.writeJSON(sendproto.Cancel{Type: "cancel", ID: att.id, Reason: "cancelled_by_pc"})
		return attemptOutcome{kind: "canceled", message: "已取消"}
	}
	it.State = "verifying"
	s.changed()
	s.mu.Unlock()
	digest := hex.EncodeToString(h.Sum(nil))
	if err := att.pc.writeJSON(sendproto.FileEnd{Type: "file_end", ID: att.id, SHA256: digest}); err != nil {
		s.dropPhone(att.pc, "write_failed")
		return attemptOutcome{kind: "disconnected"}
	}

	for {
		select {
		case ev := <-att.result:
			switch ev.kind {
			case "ack":
				ack := ev.ack
				if ack.Size != size || !strings.EqualFold(ack.SHA256, digest) || ack.ID != att.id || ack.SavedName == "" || ack.SavedPath == "" {
					return attemptOutcome{kind: "failed", code: "ACK_MISMATCH", message: "手机确认的摘要或保存信息不一致"}
				}
				if clean, nerr := filename.Sanitize(ack.SavedName); nerr != nil || clean != ack.SavedName {
					return attemptOutcome{kind: "failed", code: "ACK_MISMATCH", message: "手机返回的保存名不安全"}
				}
				return attemptOutcome{kind: "done", ack: &ack}
			case "error":
				return attemptOutcome{kind: "failed", code: ev.code, message: ev.message}
			case "cancel":
				_ = att.pc.writeJSON(sendproto.IDControl{Type: "cancel_ack", ID: att.id})
				return attemptOutcome{kind: "canceled", message: "手机取消了发送"}
			case "disconnected":
				return attemptOutcome{kind: "disconnected"}
			}
		case <-att.ctx.Done():
			_ = att.pc.writeJSON(sendproto.Cancel{Type: "cancel", ID: att.id, Reason: "cancelled_by_pc"})
			return attemptOutcome{kind: "canceled", message: "已取消"}
		}
	}
}
