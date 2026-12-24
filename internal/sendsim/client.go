// Package sendsim is a Go simulated phone receiver for the LAN send protocol.
// It is intentionally a test/acceptance helper, not a phone app or server.
package sendsim

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"vapralan/internal/sendproto"
)

type RemoteError struct {
	Code    string
	Message string
}

func (e *RemoteError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

type Event struct {
	Type    string
	Begin   sendproto.FileBegin
	Chunk   sendproto.ChunkMeta
	Data    []byte
	End     sendproto.FileEnd
	Error   sendproto.Error
	Cancel  sendproto.Cancel
	Ack     sendproto.FileAck
	Control sendproto.IDControl
}

type Client struct {
	conn      net.Conn
	br        *bufio.Reader
	wmu       sync.Mutex
	events    chan Event
	done      chan struct{}
	closeOnce sync.Once

	errMu sync.Mutex
	err   error
}

// Dial performs the version-1 hello handshake. An invalid/empty token or busy
// phone yields *RemoteError with the server's stable error code.
func Dial(addr, tokenValue, device string) (*Client, error) {
	conn, err := net.DialTimeout("tcp4", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReaderSize(conn, 64<<10)
	if err := sendproto.WriteJSON(conn, sendproto.Hello{Type: "hello", V: sendproto.Version, Token: tokenValue, Device: device}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	kind, body, err := sendproto.ReadFrame(br, sendproto.MaxControlBody+1)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if kind != sendproto.FrameJSON {
		_ = conn.Close()
		return nil, errors.New("send handshake response is not JSON")
	}
	typ, err := sendproto.TypeName(body)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if typ == "error" {
		var e sendproto.Error
		_ = json.Unmarshal(body, &e)
		_ = conn.Close()
		return nil, &RemoteError{Code: e.Code, Message: e.Message}
	}
	if typ != "hello_ok" {
		_ = conn.Close()
		return nil, errors.New("unexpected send handshake response")
	}
	var ok sendproto.HelloOK
	if err := json.Unmarshal(body, &ok); err != nil || ok.V != sendproto.Version || ok.ChunkSize != sendproto.ChunkSize {
		_ = conn.Close()
		return nil, errors.New("send hello_ok protocol mismatch")
	}
	_ = conn.SetDeadline(time.Time{})
	c := &Client{conn: conn, br: br, events: make(chan Event, 2), done: make(chan struct{})}
	go c.readLoop()
	return c, nil
}

func (c *Client) Events() <-chan Event { return c.events }

func (c *Client) setReadError(err error) {
	c.errMu.Lock()
	c.err = err
	c.errMu.Unlock()
}

func (c *Client) ReadError() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

func (c *Client) sendJSON(v any) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
	return sendproto.WriteJSON(c.conn, v)
}

func (c *Client) push(ev Event) bool {
	select {
	case c.events <- ev:
		return true
	case <-c.done:
		return false
	}
}

func (c *Client) readLoop() {
	defer close(c.events)
	defer close(c.done)
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		kind, body, err := sendproto.ReadFrame(c.br, sendproto.MaxFrame)
		if err != nil {
			c.setReadError(err)
			return
		}
		if kind == sendproto.FrameChunk {
			meta, data, err := sendproto.ParseChunkBody(body)
			if err != nil {
				c.setReadError(err)
				return
			}
			// FrameReader reuses its buffer, so detach the payload before next().
			copied := append([]byte(nil), data...)
			if !c.push(Event{Type: "chunk", Chunk: meta, Data: copied}) {
				return
			}
			continue
		}
		if kind != sendproto.FrameJSON {
			c.setReadError(errors.New("unexpected send frame kind"))
			return
		}
		typ, err := sendproto.TypeName(body)
		if err != nil {
			c.setReadError(err)
			return
		}
		switch typ {
		case "heartbeat":
			if err := c.sendJSON(sendproto.TypeControl{Type: "heartbeat_ack"}); err != nil {
				c.setReadError(err)
				return
			}
		case "heartbeat_ack":
			// Server keeps its read deadline alive using these replies.
		case "file_begin":
			var m sendproto.FileBegin
			if json.Unmarshal(body, &m) != nil || !c.push(Event{Type: "file_begin", Begin: m}) {
				return
			}
		case "file_end":
			var m sendproto.FileEnd
			if json.Unmarshal(body, &m) != nil || !c.push(Event{Type: "file_end", End: m}) {
				return
			}
		case "error":
			var m sendproto.Error
			if json.Unmarshal(body, &m) != nil || !c.push(Event{Type: "error", Error: m}) {
				return
			}
		case "cancel":
			var m sendproto.Cancel
			if json.Unmarshal(body, &m) != nil || !c.push(Event{Type: "cancel", Cancel: m}) {
				return
			}
		case "cancel_ack":
			var m sendproto.IDControl
			if json.Unmarshal(body, &m) != nil || !c.push(Event{Type: "cancel_ack", Control: m}) {
				return
			}
		default:
			c.setReadError(errors.New("unknown server control message"))
			return
		}
	}
}

// Ack tells the PC that the phone durably published the file and reports its
// actual saved name/path. Tests choose values that match received bytes.
func (c *Client) Ack(a sendproto.FileAck) error {
	a.Type = "file_ack"
	return c.sendJSON(a)
}

func (c *Client) Cancel(id, reason string) error {
	return c.sendJSON(sendproto.Cancel{Type: "cancel", ID: id, Reason: reason})
}

func (c *Client) SendError(id, code, message string) error {
	return c.sendJSON(sendproto.Error{Type: "error", ID: id, Code: code, Message: message})
}

func (c *Client) Retry(id string) error {
	return c.sendJSON(sendproto.IDControl{Type: "retry", ID: id})
}

func (c *Client) CancelAck(id string) error {
	return c.sendJSON(sendproto.IDControl{Type: "cancel_ack", ID: id})
}

// SendControl exists for tests that need to emit a documented control frame
// (for example a custom error or heartbeat) without a server-side helper.
func (c *Client) SendControl(v any) error { return c.sendJSON(v) }

func (c *Client) HeartbeatAck() error {
	return c.sendJSON(sendproto.TypeControl{Type: "heartbeat_ack"})
}

func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		_ = c.conn.Close()
	})
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}
