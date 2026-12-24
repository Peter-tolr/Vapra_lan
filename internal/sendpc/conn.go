package sendpc

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
	"time"

	"vapralan/internal/netguard"
	"vapralan/internal/sendproto"
	"vapralan/internal/token"
)

const (
	sendHeartbeatInterval = 5 * time.Second
	sendReadIdleTimeout   = 60 * time.Second
	sendHandshakeTimeout  = 15 * time.Second
	sendWriteTimeout      = 30 * time.Second
)

type phoneConn struct {
	sock      net.Conn
	br        *bufio.Reader
	wmu       sync.Mutex
	closeOnce sync.Once
	closed    chan struct{}
	remote    string
	device    string
	ready     bool // protected by Server.mu
}

func (p *phoneConn) close() {
	p.closeOnce.Do(func() {
		close(p.closed)
		_ = p.sock.Close()
	})
}

func (p *phoneConn) writeJSON(v any) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_ = p.sock.SetWriteDeadline(time.Now().Add(sendWriteTimeout))
	return sendproto.WriteJSON(p.sock, v)
}

func (p *phoneConn) writeChunk(id string, index int, data []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_ = p.sock.SetWriteDeadline(time.Now().Add(sendWriteTimeout))
	return sendproto.WriteChunk(p.sock, id, index, data)
}

func (p *phoneConn) writeError(code, message string) {
	_ = p.writeJSON(sendproto.Error{Type: "error", Code: code, Message: message})
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			s.logf("send event=accept_error error=%q\n", safeLogText(err.Error(), 200))
			return
		}
		if tcp, ok := c.(*net.TCPConn); ok {
			_ = tcp.SetNoDelay(true)
			_ = tcp.SetKeepAlive(true)
			_ = tcp.SetKeepAlivePeriod(30 * time.Second)
			if s.sendBufferBytes > 0 {
				_ = tcp.SetWriteBuffer(s.sendBufferBytes)
			}
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(c)
		}()
	}
}

func (s *Server) handleConn(c net.Conn) {
	src, ok := netguard.SourceIPv4(c.RemoteAddr().String())
	if !ok || !netguard.AllowedSource(src) {
		s.logf("send event=source_rejected remote=%s reason=SOURCE_FORBIDDEN\n", safeLogText(c.RemoteAddr().String(), 80))
		_ = c.Close()
		return
	}
	remote := src.String()
	if actual, aerr := actualSendBuffer(c); aerr == nil {
		s.logf("send event=socket_options remote=%s sndbuf_requested=%d sndbuf_actual=%d tcp_nodelay=true\n", remote, s.sendBufferBytes, actual)
	}
	_ = c.SetDeadline(time.Now().Add(sendHandshakeTimeout))
	pc := &phoneConn{sock: c, br: bufio.NewReaderSize(c, 64<<10), closed: make(chan struct{}), remote: remote}
	kind, body, err := sendproto.ReadFrame(pc.br, sendproto.MaxControlBody+1)
	if err != nil {
		_ = c.Close()
		return
	}
	if kind != sendproto.FrameJSON {
		pc.writeError("PROTOCOL_ERROR", "第一帧必须是 hello JSON")
		_ = c.Close()
		s.logf("send event=handshake_rejected remote=%s reason=PROTOCOL_ERROR\n", remote)
		return
	}
	var hello sendproto.Hello
	if err := json.Unmarshal(body, &hello); err != nil || hello.Type != "hello" {
		pc.writeError("PROTOCOL_ERROR", "hello 握手格式无效")
		_ = c.Close()
		s.logf("send event=handshake_rejected remote=%s reason=PROTOCOL_ERROR\n", remote)
		return
	}
	if hello.V != sendproto.Version {
		pc.writeError("VERSION_UNSUPPORTED", "不支持的发送协议版本")
		_ = c.Close()
		s.logf("send event=handshake_rejected remote=%s reason=VERSION_UNSUPPORTED\n", remote)
		return
	}
	if hello.Token == "" || !token.Equal(s.token, hello.Token) {
		pc.writeError("TOKEN_INVALID", "配对码无效或已过期，请重新扫码")
		_ = c.Close()
		s.logf("send event=auth_rejected remote=%s reason=TOKEN_INVALID\n", remote)
		return
	}
	pc.device = sanitizeDisplayName(hello.Device)
	if pc.device == "" {
		pc.device = "Android"
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = c.Close()
		return
	}
	if s.active != nil {
		s.mu.Unlock()
		pc.writeError("PHONE_BUSY", "电脑上已连接一台手机；请先断开旧连接")
		_ = c.Close()
		s.logf("send event=phone_rejected remote=%s reason=PHONE_BUSY\n", remote)
		return
	}
	s.active = pc
	s.mu.Unlock()
	defer s.dropPhone(pc, "disconnected")

	if err := pc.writeJSON(sendproto.HelloOK{Type: "hello_ok", V: sendproto.Version, Name: s.pcName, ChunkSize: sendproto.ChunkSize, MaxFileBytes: s.maxFileBytes}); err != nil {
		return
	}
	s.mu.Lock()
	if s.active != pc || s.closed {
		s.mu.Unlock()
		return
	}
	pc.ready = true
	s.changed()
	s.cond.Broadcast()
	s.mu.Unlock()
	s.logf("send event=phone_connected remote=%s device_len=%d\n", remote, len(pc.device))
	go s.heartbeatLoop(pc)

	for {
		_ = c.SetReadDeadline(time.Now().Add(sendReadIdleTimeout))
		kind, body, err = sendproto.ReadFrame(pc.br, sendproto.MaxFrame)
		if err != nil {
			return
		}
		if kind != sendproto.FrameJSON {
			pc.writeError("PROTOCOL_ERROR", "手机只能发送 JSON 控制帧")
			return
		}
		typ, err := sendproto.TypeName(body)
		if err != nil {
			pc.writeError("PROTOCOL_ERROR", "手机消息不是有效 JSON")
			return
		}
		switch typ {
		case "heartbeat":
			if err := pc.writeJSON(sendproto.TypeControl{Type: "heartbeat_ack"}); err != nil {
				return
			}
		case "heartbeat_ack", "cancel_ack":
			// acknowledgements need no queue state mutation
		case "file_ack":
			var ack sendproto.FileAck
			if json.Unmarshal(body, &ack) != nil || ack.ID == "" || ack.SavedName == "" || ack.SavedPath == "" || ack.SHA256 == "" {
				pc.writeError("PROTOCOL_ERROR", "file_ack 字段不完整")
				return
			}
			s.eventForCurrent(pc, ack.ID, phoneEvent{kind: "ack", ack: ack})
		case "error":
			var e sendproto.Error
			if json.Unmarshal(body, &e) != nil || e.Code == "" {
				pc.writeError("PROTOCOL_ERROR", "error 字段不完整")
				return
			}
			if e.ID == "" {
				pc.writeError("PROTOCOL_ERROR", "error 必须带文件 id")
				return
			}
			s.eventForCurrent(pc, e.ID, phoneEvent{kind: "error", code: safeLogText(e.Code, 64), message: safeLogText(e.Message, 240)})
		case "cancel":
			var ctl sendproto.Cancel
			if json.Unmarshal(body, &ctl) != nil || ctl.ID == "" {
				pc.writeError("PROTOCOL_ERROR", "cancel 字段不完整")
				return
			}
			s.eventForCurrent(pc, ctl.ID, phoneEvent{kind: "cancel"})
		case "retry":
			var ctl sendproto.IDControl
			if json.Unmarshal(body, &ctl) != nil || ctl.ID == "" {
				pc.writeError("PROTOCOL_ERROR", "retry 字段不完整")
				return
			}
			s.retryFromPhone(ctl.ID)
		default:
			pc.writeError("PROTOCOL_ERROR", "未知的手机消息类型")
			return
		}
	}
}

func (s *Server) heartbeatLoop(pc *phoneConn) {
	t := time.NewTicker(sendHeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-pc.closed:
			return
		case <-t.C:
			if err := pc.writeJSON(sendproto.TypeControl{Type: "heartbeat"}); err != nil {
				s.dropPhone(pc, "heartbeat_failed")
				return
			}
		}
	}
}

func (s *Server) eventForCurrent(pc *phoneConn, id string, ev phoneEvent) {
	s.mu.Lock()
	att := s.current
	if att == nil || att.pc != pc || att.id != id {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	att.deliver(ev)
}

func (s *Server) retryFromPhone(id string) {
	s.mu.Lock()
	it := s.findItemLocked(id)
	if it == nil || (it.State != "failed" && it.State != "canceled") {
		s.mu.Unlock()
		return
	}
	clearItemResult(it)
	it.State = "queued"
	s.changed()
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *Server) dropPhone(pc *phoneConn, reason string) {
	var att *attempt
	s.mu.Lock()
	if s.active != pc {
		s.mu.Unlock()
		pc.close()
		return
	}
	s.active = nil
	att = s.current
	s.changed()
	s.cond.Broadcast()
	s.mu.Unlock()
	pc.close()
	if att != nil && att.pc == pc {
		att.deliver(phoneEvent{kind: "disconnected"})
	}
	s.logf("send event=phone_disconnected remote=%s reason=%s\n", pc.remote, reason)
}
