package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vapralan/internal/apperr"
	"vapralan/internal/remote"
	"vapralan/internal/upload"
)

func localSettingPost(t *testing.T, e *testEnv, action string, payload any, origin string) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/local/"+e.token+"/api/"+action, bytes.NewReader(b))
	req.RemoteAddr = testRemote
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rr := httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	return rr
}

func requireRemoteErrorCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", code)
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("error=%v want code %s", err, code)
	}
}

func TestDirectorySettingAPISwitchAndRejections(t *testing.T) {
	e := newTestEnv(t, 1<<30)
	oldRoot := e.root
	oldData := make([]byte, int(upload.ChunkSize)+101)
	for i := range oldData {
		oldData[i] = byte(i*19 + 7)
	}
	oldInit := e.initialize(t, "started-before-switch.bin", int64(len(oldData)))
	if rr := e.putChunk(t, oldInit.UploadID, 0, oldData[:upload.ChunkSize]); rr.Code != 200 {
		t.Fatalf("old chunk failed: %d %s", rr.Code, rr.Body.String())
	}

	// Relative input and an uncreatable target are refused without changing the root.
	decodeError(t, localSettingPost(t, e, "directory", map[string]any{"saveDir": "relative\\nope"}, ""), 400, "INVALID_DIRECTORY")
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	rr := localSettingPost(t, e, "directory", map[string]any{"saveDir": filepath.Join(blocker, "child")}, "")
	decodeError(t, rr, 400, "DIRECTORY_UNAVAILABLE")
	if got := e.app.manager.ActiveStorage().RootPath(); got != oldRoot {
		t.Fatalf("failed directory validation changed active root to %q", got)
	}
	// A directory that fails the write probe/opener is also refused atomically.
	originalOpener := e.app.openDirectory
	e.app.openDirectory = func(string) (upload.Storage, error) { return nil, errors.New("simulated unwritable directory") }
	rr = localSettingPost(t, e, "directory", map[string]any{"saveDir": filepath.Join(t.TempDir(), "unwritable")}, "")
	decodeError(t, rr, 400, "DIRECTORY_UNAVAILABLE")
	e.app.openDirectory = originalOpener
	if got := e.app.manager.ActiveStorage().RootPath(); got != oldRoot {
		t.Fatalf("unwritable directory validation changed active root to %q", got)
	}

	newRoot := filepath.Join(t.TempDir(), "nested", "upload root")
	if rr := localSettingPost(t, e, "directory", map[string]any{"saveDir": newRoot}, "https://evil.example"); rr.Code != 403 {
		t.Fatalf("cross-origin local setting status=%d want 403", rr.Code)
	}
	if got := e.app.manager.ActiveStorage().RootPath(); got != oldRoot {
		t.Fatalf("cross-origin setting changed active root to %q", got)
	}

	rr = localSettingPost(t, e, "directory", map[string]any{"saveDir": newRoot}, "")
	if rr.Code != 200 {
		t.Fatalf("valid directory switch=%d %s", rr.Code, rr.Body.String())
	}
	var saved struct {
		SaveDir string `json:"saveDir"`
	}
	decodeJSON(t, rr, 200, &saved)
	if saved.SaveDir != newRoot || e.app.manager.ActiveStorage().RootPath() != newRoot {
		t.Fatalf("active saveDir=%q want %q (manager %q)", saved.SaveDir, newRoot, e.app.manager.ActiveStorage().RootPath())
	}
	localPage := e.request(t, "GET", "/local/"+e.token, nil, testRemote)
	if localPage.Code != 200 || !strings.Contains(localPage.Body.String(), newRoot) || !strings.Contains(localPage.Body.String(), "应用保存目录") {
		t.Fatalf("local page does not display switched absolute directory; status=%d", localPage.Code)
	}
	logText := e.logs.String()
	if !strings.Contains(logText, "settings event=directory_changed save_dir="+newRoot) {
		t.Fatalf("directory switch log lacks absolute path %q: %s", newRoot, logText)
	}
	if strings.Contains(logText, e.token) {
		t.Fatal("directory settings log leaked token")
	}

	// The upload initialized before the switch resumes and publishes only in its original root.
	if rr := e.putChunk(t, oldInit.UploadID, 1, oldData[upload.ChunkSize:]); rr.Code != 200 {
		t.Fatalf("old in-flight chunk after switch failed: %d %s", rr.Code, rr.Body.String())
	}
	sum := sha256.Sum256(oldData)
	rr = e.complete(t, oldInit.UploadID, hex.EncodeToString(sum[:]))
	var oldReceipt upload.Receipt
	decodeJSON(t, rr, 200, &oldReceipt)
	if oldReceipt.Path != filepath.Join(oldRoot, "started-before-switch.bin") {
		t.Fatalf("old receipt path=%q want original root %q", oldReceipt.Path, oldRoot)
	}
	if got, err := os.ReadFile(oldReceipt.Path); err != nil || !bytes.Equal(got, oldData) {
		t.Fatalf("old in-flight bytes lost: %v", err)
	}

	newData := []byte("new upload lands in the switched root")
	newInit := e.initialize(t, "after-switch.txt", int64(len(newData)))
	if rr := e.putChunk(t, newInit.UploadID, 0, newData); rr.Code != 200 {
		t.Fatalf("new root chunk failed: %d %s", rr.Code, rr.Body.String())
	}
	newSum := sha256.Sum256(newData)
	rr = e.complete(t, newInit.UploadID, hex.EncodeToString(newSum[:]))
	var newReceipt upload.Receipt
	decodeJSON(t, rr, 200, &newReceipt)
	if newReceipt.Path != filepath.Join(newRoot, "after-switch.txt") {
		t.Fatalf("new receipt path=%q want under new root %q", newReceipt.Path, newRoot)
	}
	if got, err := os.ReadFile(newReceipt.Path); err != nil || !bytes.Equal(got, newData) {
		t.Fatalf("new root bytes mismatch: %v", err)
	}

	// A phone/init request may not choose a save path, including after a switch.
	pathField := []byte(`{"name":"x.txt","size":1,"path":"C:\\outside\\escape.txt"}`)
	rr = e.request(t, "POST", e.uploadPath()+"/api/uploads", pathField, testRemote)
	decodeError(t, rr, 400, "CLIENT_PATH_FORBIDDEN")
	if _, err := os.Stat(`C:\\outside\\escape.txt`); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("client path was created: %v", err)
	}
}

func TestModeSettingRemoteRequiresReachableTLSAndLANReturns(t *testing.T) {
	e := newTestEnv(t, 1<<30)
	relayLogs := &syncTestBuffer{}
	relay := remote.NewRelay(relayLogs)
	ts := httptest.NewTLSServer(relay.Handler())
	t.Cleanup(ts.Close)
	t.Cleanup(relay.Close)
	t.Cleanup(e.app.Close)
	if e.request(t, "GET", e.uploadPath(), nil, testRemote).Code != 200 {
		t.Fatal("LAN upload page was not available before mode switch")
	}

	requireRemoteErrorCode(t, e.app.SetTransportMode("remote", "", ""), "REMOTE_CONFIG_INVALID")
	requireRemoteErrorCode(t, e.app.SetTransportMode("remote", "http://plain.example", ""), "REMOTE_CONFIG_INVALID")
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		addr := ln.Addr().String()
		_ = ln.Close()
		requireRemoteErrorCode(t, e.app.SetTransportMode("remote", "https://"+addr, ""), "REMOTE_UNAVAILABLE")
	}
	if e.request(t, "GET", e.uploadPath(), nil, testRemote).Code != 200 {
		t.Fatal("failed remote switch broke existing LAN mode")
	}

	caFile := filepath.Join(t.TempDir(), "relay-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	rr := localSettingPost(t, e, "mode", map[string]any{"mode": "remote", "relayUrl": ts.URL, "caFile": caFile}, "")
	if rr.Code != 200 {
		t.Fatalf("remote setting switch=%d %s", rr.Code, rr.Body.String())
	}
	remoteURL := e.app.ActiveUploadURL()
	if !strings.HasPrefix(remoteURL, ts.URL+"/remote/") || !strings.Contains(remoteURL, "#token=") {
		t.Fatalf("active remote URL has unexpected shape")
	}
	lanRemote := "192.168.1.77:12345"
	decodeError(t, e.request(t, "GET", e.uploadPath(), nil, lanRemote), 403, "MODE_UNAVAILABLE")
	localPage := e.request(t, "GET", "/local/"+e.token, nil, testRemote)
	page := localPage.Body.String()
	escapedURL := strings.ReplaceAll(remoteURL, "&", "&amp;")
	if localPage.Code != 200 || !strings.Contains(page, escapedURL) || !strings.Contains(page, `data-mode="remote"`) || !strings.Contains(page, "端到端加密") {
		t.Fatalf("local page lacks remote URL/encryption status: %d", localPage.Code)
	}

	rr = localSettingPost(t, e, "mode", map[string]any{"mode": "lan"}, "")
	if rr.Code != 200 {
		t.Fatalf("switch back to LAN=%d %s", rr.Code, rr.Body.String())
	}
	if e.app.ActiveUploadURL() != e.app.UploadURL() {
		t.Fatal("LAN URL not active after switching back")
	}
	if e.request(t, "GET", e.uploadPath(), nil, lanRemote).Code != 200 {
		t.Fatal("switching back to LAN did not restore the existing upload page")
	}
	// Re-enabling right away must work after the previous relay socket closes.
	if err := e.app.SetTransportMode("remote", ts.URL, caFile); err != nil {
		t.Fatalf("re-enabling remote immediately after LAN switch failed: %v", err)
	}
	if rr := localSettingPost(t, e, "mode", map[string]any{"mode": "lan"}, ""); rr.Code != 200 {
		t.Fatalf("final switch back to LAN=%d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(e.logs.String(), e.token) {
		t.Fatal("mode/agent logs leaked token")
	}
}

type syncTestBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncTestBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncTestBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var _ = time.Second
