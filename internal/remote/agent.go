package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"vapralan/internal/upload"
)

// Status is safe to show on the loopback-only local page and in logs.
type Status struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// Agent holds the PC side of an encrypted remote session and reconnects after
// a relay or phone disconnect. It never falls back to LAN/clear-text transport.
type Agent struct {
	target  *Target
	manager *upload.Manager
	log     io.Writer
	logMu   sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	stop   sync.Once

	mu     sync.Mutex
	state  string
	detail string
	conn   *websocket.Conn
}

func (a *Agent) roomPrefix() string {
	hex := a.target.RoomHex()
	if len(hex) > 12 {
		hex = hex[:12]
	}
	return hex
}

func oneLine(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		if b.Len() >= max {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func (a *Agent) logEvent(event, detail string) {
	if a.log == nil {
		return
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if detail == "" {
		_, _ = fmt.Fprintf(a.log, "remote event=%s room_prefix=%s\n", event, a.roomPrefix())
		return
	}
	_, _ = fmt.Fprintf(a.log, "remote event=%s room_prefix=%s detail=%q\n", event, a.roomPrefix(), oneLine(detail, 300))
}

func (a *Agent) setStatus(state, detail string) {
	a.mu.Lock()
	changed := a.state != state || a.detail != detail
	a.state, a.detail = state, detail
	a.mu.Unlock()
	if changed {
		a.logEvent("state_"+state, detail)
	}
}

// Status reports the current relay state for the local-only settings page.
func (a *Agent) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return Status{State: a.state, Detail: a.detail}
}

func (a *Agent) dial(ctx context.Context) (*websocket.Conn, error) {
	u, err := url.Parse(a.target.RelayURL)
	if err != nil {
		return nil, err
	}
	u.Scheme = "wss"
	u.Path = "/agent"
	q := u.Query()
	q.Set("room", a.target.RoomHex())
	u.RawQuery = q.Encode()
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     a.target.tls.Clone(),
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	}
	client := &http.Client{Transport: transport}
	conn, resp, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: client})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("连接远程中继失败: %w", err)
	}
	conn.SetReadLimit(maxWireMessage)
	return conn, nil
}

// StartAgent validates the initial relay reachability/registration before
// returning. A missing/unreachable relay therefore rejects the mode change
// instead of silently leaving a plaintext fallback active.
func StartAgent(parent context.Context, target *Target, manager *upload.Manager, log io.Writer) (*Agent, error) {
	if target == nil || manager == nil {
		return nil, errors.New("远程模式配置不完整")
	}
	ctx, cancel := context.WithCancel(parent)
	a := &Agent{target: target, manager: manager, log: log, ctx: ctx, cancel: cancel, done: make(chan struct{}), state: "connecting", detail: "正在连接远程中继"}
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := a.dial(dialCtx)
	dialCancel()
	if err != nil {
		cancel()
		return nil, err
	}
	a.mu.Lock()
	a.conn = conn
	state, detail := "waiting", "已连接远程中继，等待手机扫码"
	a.state, a.detail = state, detail
	a.mu.Unlock()
	a.logEvent("agent_connected", "")
	a.logEvent("state_"+state, detail)
	go a.run(conn)
	return a, nil
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (a *Agent) run(first *websocket.Conn) {
	defer close(a.done)
	conn := first
	delay := 400 * time.Millisecond
	for {
		if conn == nil {
			a.setStatus("reconnecting", "远程连接中断，正在重连")
			if !sleepContext(a.ctx, delay) {
				a.finishStopped()
				return
			}
			if delay < 5*time.Second {
				delay *= 2
				if delay > 5*time.Second {
					delay = 5 * time.Second
				}
			}
			dialCtx, dialCancel := context.WithTimeout(a.ctx, 10*time.Second)
			c, err := a.dial(dialCtx)
			dialCancel()
			if err != nil {
				if a.ctx.Err() != nil {
					a.finishStopped()
					return
				}
				a.setStatus("reconnecting", "无法连接远程中继，正在重试")
				continue
			}
			conn = c
			a.mu.Lock()
			a.conn = conn
			a.mu.Unlock()
			a.logEvent("agent_connected", "")
			delay = 400 * time.Millisecond
		}
		a.setStatus("waiting", "已连接远程中继，等待手机扫码")
		err := a.serve(conn)
		a.mu.Lock()
		if a.conn == conn {
			a.conn = nil
		}
		a.mu.Unlock()
		_ = conn.CloseNow()
		conn = nil
		if a.ctx.Err() != nil {
			a.finishStopped()
			return
		}
		if err != nil {
			a.logEvent("disconnected", "")
		}
		a.setStatus("reconnecting", "远程连接中断，正在重连")
	}
}

func (a *Agent) finishStopped() {
	a.setStatus("stopped", "远程模式已关闭")
	a.logEvent("stopped", "")
}

// Stop cancels the encrypted agent and closes its current WebSocket. It never
// changes the manager or closes upload sessions.
func (a *Agent) Stop() {
	if a == nil {
		return
	}
	a.stop.Do(func() {
		a.cancel()
		a.mu.Lock()
		c := a.conn
		a.mu.Unlock()
		if c != nil {
			_ = c.CloseNow()
		}
		<-a.done
	})
}

func (a *Agent) serve(conn *websocket.Conn) error {
	typ, msg, err := conn.Read(a.ctx)
	if err != nil {
		return err
	}
	if typ != websocket.MessageText || string(msg) != string(readyMessage) {
		return errors.New("中继握手顺序无效")
	}
	a.setStatus("pairing", "手机已接入，正在建立端到端加密")
	sc, err := newSecureConn(a.ctx, conn, roleAgent, a.target.Room, a.target.Token)
	if err != nil {
		return err
	}
	a.setStatus("connected", "已连接 · 端到端加密")
	for {
		plain, err := sc.readPlaintext(a.ctx)
		if err != nil {
			return err
		}
		if err := a.handlePlaintext(a.ctx, sc, plain); err != nil {
			return err
		}
	}
}
