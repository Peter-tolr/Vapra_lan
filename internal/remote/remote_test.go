package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vapralan/internal/upload"
)

type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func writeCertPEM(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	if ts.Certificate() == nil {
		t.Fatal("httptest TLS server has no certificate")
	}
	p := filepath.Join(t.TempDir(), "relay-ca.pem")
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

type phoneTestClient struct {
	conn   *websocket.Conn
	sc     *secureConn
	ctx    context.Context
	nextID uint64
}

func dialPhoneTest(t *testing.T, ctx context.Context, ts *httptest.Server, target *Target) *phoneTestClient {
	t.Helper()
	u := strings.Replace(target.RelayURL, "https://", "wss://", 1) + "/remote-ws?room=" + target.RoomHex()
	conn, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: ts.Client()})
	if err != nil {
		t.Fatalf("dial phone room: %v", err)
	}
	conn.SetReadLimit(maxWireMessage)
	typ, msg, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText || string(msg) != string(readyMessage) {
		t.Fatalf("wait READY: type=%v err=%v msg=%q", typ, err, msg)
	}
	sc, err := newSecureConn(ctx, conn, rolePhone, target.Room, target.Token)
	if err != nil {
		t.Fatalf("browser-equivalent ECDH handshake: %v", err)
	}
	return &phoneTestClient{conn: conn, sc: sc, ctx: ctx}
}

type phoneResponse struct {
	ID      uint64          `json:"id"`
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Message string          `json:"message"`
	Details map[string]any  `json:"details"`
	Status  int             `json:"status"`
}

func (p *phoneTestClient) call(t *testing.T, msg map[string]any) phoneResponse {
	t.Helper()
	p.nextID++
	msg["id"] = p.nextID
	b, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.sc.writePlaintext(p.ctx, append([]byte{recordJSON}, b...)); err != nil {
		t.Fatalf("send remote RPC: %v", err)
	}
	plain, err := p.sc.readPlaintext(p.ctx)
	if err != nil {
		t.Fatalf("read remote RPC: %v", err)
	}
	if len(plain) < 2 || plain[0] != recordJSON {
		t.Fatalf("remote response record type invalid: %v", plain[:min(2, len(plain))])
	}
	var r phoneResponse
	if err := json.Unmarshal(plain[1:], &r); err != nil {
		t.Fatalf("decode remote response: %v", err)
	}
	return r
}

func (p *phoneTestClient) chunk(t *testing.T, uploadID string, index int, data []byte) phoneResponse {
	t.Helper()
	p.nextID++
	h, _ := json.Marshal(map[string]any{"id": p.nextID, "op": "chunk", "uploadId": uploadID, "index": index, "length": len(data)})
	plain := make([]byte, 1+4+len(h)+len(data))
	plain[0] = recordChunk
	binary.BigEndian.PutUint32(plain[1:5], uint32(len(h)))
	copy(plain[5:], h)
	copy(plain[5+len(h):], data)
	if err := p.sc.writePlaintext(p.ctx, plain); err != nil {
		t.Fatalf("send remote chunk: %v", err)
	}
	res, err := p.sc.readPlaintext(p.ctx)
	if err != nil {
		t.Fatalf("read remote chunk response: %v", err)
	}
	var out phoneResponse
	if err := json.Unmarshal(res[1:], &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTargetRequiresHTTPSAndHidesTokenFromQuery(t *testing.T) {
	for _, bad := range []string{"", "http://relay.example.com", "ws://relay.example.com", "https://relay.example.com/path", "https://u:p@relay.example.com", "https://relay.example.com/?x=1"} {
		if _, err := NormalizeRelay(bad); err == nil {
			t.Fatalf("NormalizeRelay(%q) succeeded, want TLS-origin validation failure", bad)
		}
	}
	target, err := NewTarget("https://relay.example.com:443/", "tok-for-target-test", "")
	if err != nil {
		t.Fatal(err)
	}
	u := target.RemoteURL(1 << 30)
	if strings.Contains(strings.Split(u, "#")[0], "tok-for-target-test") {
		t.Fatal("token leaked into URL query/path")
	}
	if !strings.HasSuffix(u, "#token=tok-for-target-test") {
		t.Fatalf("fragment token missing")
	}
	if !strings.HasPrefix(u, "https://relay.example.com:443/remote/") {
		t.Fatalf("unexpected remote URL shape %q", u)
	}
}

func TestRelayEncryptedUploadOpaqueAndWrongTokenRejected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	token := "remote-test-token-not-for-production"
	relayLogs := &safeBuf{}
	relay := NewRelay(relayLogs)
	ts := httptest.NewTLSServer(relay.Handler())
	defer ts.Close()
	defer relay.Close()
	caFile := writeCertPEM(t, ts)
	target, err := NewTarget(ts.URL, token, caFile)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	disk, err := upload.OpenDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.Cleanup(); err != nil {
		t.Fatal(err)
	}
	manager := upload.NewManager(disk, 1<<30)
	defer manager.Close()
	agentLogs := &safeBuf{}
	agent, err := StartAgent(ctx, target, manager, agentLogs)
	if err != nil {
		t.Fatalf("start relay agent: %v", err)
	}
	defer agent.Stop()
	phone := dialPhoneTest(t, ctx, ts, target)
	defer phone.conn.CloseNow()

	// A phone-supplied path field is rejected before creating a session.
	bad := phone.call(t, map[string]any{"op": "init", "name": "x.bin", "size": int64(1), "path": "C:/outside"})
	if bad.OK || bad.Status != 400 || bad.Error != "CLIENT_PATH_FORBIDDEN" {
		t.Fatalf("path field response=%+v", bad)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "outside")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside path unexpectedly exists: %v", err)
	}

	data := make([]byte, int(upload.ChunkSize)+137)
	for i := range data {
		data[i] = byte((i*31 + 11) % 251)
	}
	const marker = "REMOTE_PAYLOAD_MARKER_7f9c0b_"
	copy(data[upload.ChunkSize-80:], marker)
	initRes := phone.call(t, map[string]any{"op": "init", "name": "remote proof.bin", "size": int64(len(data))})
	if !initRes.OK {
		t.Fatalf("remote init failed: %+v", initRes)
	}
	var init upload.InitResult
	if err := json.Unmarshal(initRes.Data, &init); err != nil {
		t.Fatal(err)
	}
	if init.TotalChunks != 2 || init.ChunkSize != upload.ChunkSize {
		t.Fatalf("init=%+v", init)
	}
	for i := 0; i < init.TotalChunks; i++ {
		start := i * int(upload.ChunkSize)
		end := start + int(upload.ChunkSize)
		if end > len(data) {
			end = len(data)
		}
		res := phone.chunk(t, init.UploadID, i, data[start:end])
		if !res.OK {
			t.Fatalf("remote chunk %d failed: %+v", i, res)
		}
	}
	stRes := phone.call(t, map[string]any{"op": "status", "uploadId": init.UploadID})
	if !stRes.OK {
		t.Fatalf("remote status failed: %+v", stRes)
	}
	var st upload.Status
	if err := json.Unmarshal(stRes.Data, &st); err != nil || st.State != "uploading" || len(st.Received) != 2 {
		t.Fatalf("status=%+v err=%v", st, err)
	}
	empty := phone.call(t, map[string]any{"op": "complete", "uploadId": init.UploadID, "sha256": strings.Repeat("0", 64)})
	if empty.OK || empty.Status != 422 || empty.Error != "CHECKSUM_MISMATCH" {
		t.Fatalf("checksum mismatch response=%+v", empty)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	// A checksum mismatch discards the merged file but keeps the chunks; complete again.
	rcRes := phone.call(t, map[string]any{"op": "complete", "uploadId": init.UploadID, "sha256": digest})
	if !rcRes.OK {
		t.Fatalf("remote complete failed: %+v", rcRes)
	}
	var rc upload.Receipt
	if err := json.Unmarshal(rcRes.Data, &rc); err != nil {
		t.Fatal(err)
	}
	if rc.SHA256 != digest || rc.Size != int64(len(data)) || !filepath.IsAbs(rc.Path) {
		t.Fatalf("receipt=%+v", rc)
	}
	if filepath.Dir(rc.Path) != root {
		t.Fatalf("receipt path %q is not under active root %q", rc.Path, root)
	}
	got, err := os.ReadFile(rc.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("saved remote bytes differ: err=%v len=%d", err, len(got))
	}

	logs := relayLogs.String()
	if strings.Contains(logs, marker) || strings.Contains(logs, token) || strings.Contains(logs, digest) {
		t.Fatal("relay log leaked payload, digest or token")
	}
	if !strings.Contains(logs, "relay paired") || !strings.Contains(logs, "encryption=end_to_end_opaque") {
		t.Fatalf("relay pairing metadata missing: %s", logs)
	}
	if strings.Contains(agentLogs.String(), token) || strings.Contains(agentLogs.String(), marker) {
		t.Fatal("agent log leaked token or payload")
	}

	// Plain HTTP to the TLS relay must not be accepted as an upload path.
	plainClient := &http.Client{Timeout: 3 * time.Second}
	resp, err := plainClient.Get(strings.Replace(ts.URL, "https://", "http://", 1) + "/healthz")
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("plain HTTP to TLS relay status=%d, want rejected transport (400)", resp.StatusCode)
		}
	}
}

func TestWrongTokenHandshakeRejected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	relay := NewRelay(nil)
	ts := httptest.NewTLSServer(relay.Handler())
	defer ts.Close()
	defer relay.Close()
	ta, err := NewTarget(ts.URL, "correct-token-value", writeCertPEM(t, ts))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	disk, err := upload.OpenDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	manager := upload.NewManager(disk, 1<<20)
	defer manager.Close()
	agent, err := StartAgent(ctx, ta, manager, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Stop()
	u := strings.Replace(ta.RelayURL, "https://", "wss://", 1) + "/remote-ws?room=" + ta.RoomHex()
	conn, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	typ, msg, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText || string(msg) != string(readyMessage) {
		t.Fatalf("READY: %v %v", typ, err)
	}
	if _, err := newSecureConn(ctx, conn, rolePhone, ta.Room, "wrong-token-value"); err == nil {
		t.Fatal("wrong token was accepted by handshake")
	}
}

func TestStartAgentReportsUnreachableRelay(t *testing.T) {
	target, err := NewTarget("https://127.0.0.1:1", "unreachable-test-token", "")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	disk, err := upload.OpenDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	manager := upload.NewManager(disk, 1<<20)
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := StartAgent(ctx, target, manager, nil); err == nil {
		t.Fatal("unreachable relay StartAgent succeeded; remote mode must fail explicitly")
	}
}
