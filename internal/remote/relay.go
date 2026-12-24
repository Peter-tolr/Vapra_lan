package remote

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"

	"vapralan/internal/web"
)

const relayCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

type relayPeer struct {
	conn       *websocket.Conn
	writeMu    sync.Mutex
	readMsgs   atomic.Int64
	readBytes  atomic.Int64
	writeBytes atomic.Int64
}

type relayRoom struct {
	id       string
	relay    *Relay
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	agent    *relayPeer
	phone    *relayPeer
	paired   bool
	closed   bool
	closeOne sync.Once
}

// Relay accepts TLS WebSocket connections. It forwards message bytes without
// decrypting, parsing, naming, logging or writing them to disk. HTTP access
// logs are intentionally metadata-only.
type Relay struct {
	mu     sync.Mutex
	rooms  map[string]*relayRoom
	log    io.Writer
	logMu  sync.Mutex
	closed bool

	page    []byte
	assets  map[string][]byte
	loadErr error
}

func NewRelay(log io.Writer) *Relay {
	r := &Relay{rooms: make(map[string]*relayRoom), log: log, assets: make(map[string][]byte)}
	r.page, r.loadErr = web.FS.ReadFile("templates/remote.html")
	if r.loadErr == nil {
		for _, name := range []string{"app.css", "app.js", "remote-client.js"} {
			b, err := web.FS.ReadFile("assets/" + name)
			if err != nil {
				r.loadErr = err
				break
			}
			r.assets[name] = b
		}
	}
	return r
}

func (r *Relay) logf(format string, args ...any) {
	if r.log == nil {
		return
	}
	r.logMu.Lock()
	defer r.logMu.Unlock()
	_, _ = fmt.Fprintf(r.log, format, args...)
}

func roomPrefix(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func validRoomID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func setRelayHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", relayCSP)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeRelayBytes(w http.ResponseWriter, req *http.Request, contentType string, b []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if req.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

// Handler exposes the relay's fixed routes as an http.Handler for deployments
// and TLS test servers.
func (r *Relay) Handler() http.Handler { return r }

func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	setRelayHeaders(w)
	if r.loadErr != nil {
		http.Error(w, "relay assets unavailable", http.StatusInternalServerError)
		return
	}
	switch {
	case req.URL.Path == "/healthz":
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeRelayBytes(w, req, "text/plain; charset=utf-8", []byte("ok\n"))
		return
	case req.URL.Path == "/agent":
		if req.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.handleAgent(w, req)
		return
	case req.URL.Path == "/remote-ws":
		if req.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.handlePhone(w, req)
		return
	case strings.HasPrefix(req.URL.Path, "/remote/assets/"):
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(req.URL.Path, "/remote/assets/")
		b, ok := r.assets[name]
		if !ok {
			http.NotFound(w, req)
			return
		}
		ct := "text/javascript; charset=utf-8"
		if strings.HasSuffix(name, ".css") {
			ct = "text/css; charset=utf-8"
		}
		writeRelayBytes(w, req, ct, b)
		return
	case strings.HasPrefix(req.URL.Path, "/remote/"):
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		room := strings.TrimPrefix(req.URL.Path, "/remote/")
		if !validRoomID(room) {
			http.NotFound(w, req)
			return
		}
		writeRelayBytes(w, req, "text/html; charset=utf-8", r.page)
		return
	default:
		http.NotFound(w, req)
	}
}

// handleAgent reserves a room before the WebSocket upgrade so concurrent
// regressions cannot silently replace a live PC endpoint. The READY message is
// sent only after a phone attaches; application bytes are binary and opaque.
func (r *Relay) handleAgent(w http.ResponseWriter, req *http.Request) {
	roomID := req.URL.Query().Get("room")
	if !validRoomID(roomID) {
		http.Error(w, "invalid room", http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		http.Error(w, "relay shutting down", http.StatusServiceUnavailable)
		return
	}
	if _, exists := r.rooms[roomID]; exists {
		r.mu.Unlock()
		http.Error(w, "room busy", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	room := &relayRoom{id: roomID, relay: r, ctx: ctx, cancel: cancel}
	r.rooms[roomID] = room
	r.mu.Unlock()
	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		r.dropReservedRoom(room, cancel)
		return
	}
	conn.SetReadLimit(maxWireMessage)
	peer := &relayPeer{conn: conn}
	room.mu.Lock()
	if room.closed {
		room.mu.Unlock()
		_ = conn.CloseNow()
		return
	}
	room.agent = peer
	room.mu.Unlock()
	r.logf("relay agent_connected room_prefix=%s\n", roomPrefix(roomID))
	go r.readPeer(room, peer)
}

func (r *Relay) dropReservedRoom(room *relayRoom, cancel context.CancelFunc) {
	cancel()
	r.mu.Lock()
	if r.rooms[room.id] == room {
		delete(r.rooms, room.id)
	}
	r.mu.Unlock()
}

func (r *Relay) handlePhone(w http.ResponseWriter, req *http.Request) {
	roomID := req.URL.Query().Get("room")
	if !validRoomID(roomID) {
		http.Error(w, "invalid room", http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	room := r.rooms[roomID]
	r.mu.Unlock()
	if room == nil {
		http.Error(w, "no PC agent for this room", http.StatusConflict)
		return
	}
	room.mu.Lock()
	ready := !room.closed && room.agent != nil && room.phone == nil
	room.mu.Unlock()
	if !ready {
		http.Error(w, "room unavailable or busy", http.StatusConflict)
		return
	}
	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	conn.SetReadLimit(maxWireMessage)
	peer := &relayPeer{conn: conn}
	room.mu.Lock()
	if room.closed || room.phone != nil || room.agent == nil {
		room.mu.Unlock()
		_ = conn.CloseNow()
		return
	}
	room.phone = peer
	room.paired = true
	agent := room.agent
	room.mu.Unlock()
	r.logf("relay phone_connected room_prefix=%s\n", roomPrefix(roomID))
	// READY must reach the phone before the agent. The phone reader starts only
	// after both writes, so a fast browser cannot send its handshake before the
	// agent has processed READY.
	if err := r.writeRelayMessage(room, peer, websocket.MessageText, readyMessage); err != nil {
		r.closeRoom(room, "ready_phone_write")
		return
	}
	if err := r.writeRelayMessage(room, agent, websocket.MessageText, readyMessage); err != nil {
		r.closeRoom(room, "ready_agent_write")
		return
	}
	r.logf("relay paired room_prefix=%s encryption=end_to_end_opaque\n", roomPrefix(roomID))
	go r.readPeer(room, peer)
}

func (r *Relay) writeRelayMessage(room *relayRoom, peer *relayPeer, typ websocket.MessageType, data []byte) error {
	peer.writeMu.Lock()
	defer peer.writeMu.Unlock()
	if err := peer.conn.Write(room.ctx, typ, data); err != nil {
		return err
	}
	peer.writeBytes.Add(int64(len(data)))
	return nil
}

func (r *Relay) readPeer(room *relayRoom, peer *relayPeer) {
	for {
		typ, data, err := peer.conn.Read(room.ctx)
		if err != nil {
			r.closeRoom(room, "read_closed")
			return
		}
		peer.readMsgs.Add(1)
		peer.readBytes.Add(int64(len(data)))
		room.mu.Lock()
		paired, closed := room.paired, room.closed
		var dest *relayPeer
		if peer == room.agent {
			dest = room.phone
		} else if peer == room.phone {
			dest = room.agent
		}
		room.mu.Unlock()
		if closed || !paired || dest == nil {
			r.closeRoom(room, "early_message")
			return
		}
		if typ != websocket.MessageBinary {
			r.closeRoom(room, "nonbinary_application_message")
			return
		}
		if err := r.writeRelayMessage(room, dest, typ, data); err != nil {
			r.closeRoom(room, "write_failed")
			return
		}
	}
}

func (r *Relay) closeRoom(room *relayRoom, reason string) {
	room.closeOne.Do(func() {
		room.mu.Lock()
		room.closed = true
		agent, phone := room.agent, room.phone
		room.mu.Unlock()
		room.cancel()
		if agent != nil {
			_ = agent.conn.CloseNow()
		}
		if phone != nil {
			_ = phone.conn.CloseNow()
		}
		r.mu.Lock()
		if r.rooms[room.id] == room {
			delete(r.rooms, room.id)
		}
		r.mu.Unlock()
		var am, pm int64
		if agent != nil {
			am = agent.readMsgs.Load()
		}
		if phone != nil {
			pm = phone.readMsgs.Load()
		}
		r.logf("relay session_closed room_prefix=%s reason=%s agent_messages=%d phone_messages=%d\n", roomPrefix(room.id), reason, am, pm)
	})
}

// Close cancels all relays and closes their sockets. It is safe to call more
// than once. It never touches a user upload directory.
func (r *Relay) Close() {
	r.mu.Lock()
	r.closed = true
	rooms := make([]*relayRoom, 0, len(r.rooms))
	for _, room := range r.rooms {
		rooms = append(rooms, room)
	}
	r.mu.Unlock()
	for _, room := range rooms {
		r.closeRoom(room, "relay_shutdown")
	}
}
