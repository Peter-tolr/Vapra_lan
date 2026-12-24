package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"vapralan/internal/netguard"
	"vapralan/internal/upload"
)

const testToken = "token-for-server-unit-tests"
const testRemote = "127.0.0.1:43210"

type testEnv struct {
	app   *Server
	disk  *upload.Disk
	root  string
	token string
	max   int64
	logs  *bytes.Buffer
}

func newTestEnv(t *testing.T, max int64) *testEnv {
	t.Helper()
	disk, root := openTestDisk(t)
	return newTestEnvWithStorage(t, disk, root, max)
}

func openTestDisk(t *testing.T) (*upload.Disk, string) {
	t.Helper()
	root := t.TempDir()
	disk, err := upload.OpenDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.Cleanup(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	return disk, root
}

func newTestEnvWithStorage(t *testing.T, storage upload.Storage, root string, max int64) *testEnv {
	t.Helper()
	if max == 0 {
		max = 1 << 30
	}
	m := upload.NewManager(storage, max)
	t.Cleanup(func() { _ = m.Close() })
	snap := netguard.Snapshot{
		Candidates: []netguard.Candidate{{Interface: "test-lan", IP: "192.168.1.50"}},
		Primary:    netguard.Candidate{Interface: "test-lan", IP: "192.168.1.50"}, HasPrimary: true,
	}
	logs := &bytes.Buffer{}
	app, err := New(Options{Token: testToken, Port: 45678, Snapshot: snap, Manager: m, Storage: storage, MaxFileBytes: max, AccessLog: logs, DiagLines: []string{"test diag line"}, Advice: "test advice"})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{app: app, root: root, token: testToken, max: max, logs: logs}
}

func TestAccessLogIsStructuredAndTokenRedacted(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	e.logs.Reset()
	e.request(t, "GET", e.uploadPath(), nil, testRemote)
	e.request(t, "GET", e.uploadPath()+"/api/uploads/not-an-id", nil, testRemote)
	e.request(t, "POST", "/u/wrong-token/api/uploads", []byte(`{}`), "192.168.1.77:1234")
	e.request(t, "GET", "/assets/app.js", nil, testRemote)
	e.request(t, "GET", "/", nil, testRemote)
	logs := e.logs.String()
	for _, must := range []string{
		"remote=127.0.0.1 method=GET route=/u/{token} status=200 duration_ms=",
		"route=/u/{token}/api/uploads/{uploadId} status=404",
		"remote=192.168.1.77 method=POST route=/u/{token}/api/uploads status=403",
		"route=/assets/app.js status=200",
		"route=/ status=404",
	} {
		if !strings.Contains(logs, must) {
			t.Errorf("access log missing %q; log=%s", must, logs)
		}
	}
	for _, secret := range []string{e.token, "wrong-token"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("access log leaked a token")
		}
	}
	if strings.Count(logs, "duration_ms=") != 5 {
		t.Fatalf("want one access line per request, got %d", strings.Count(logs, "duration_ms="))
	}
}

func (e *testEnv) request(t *testing.T, method, path string, body []byte, remote string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.RemoteAddr = remote
	rr := httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	return rr
}

func (e *testEnv) uploadPath() string {
	return "/u/" + e.token
}

func decodeError(t *testing.T, rr *httptest.ResponseRecorder, status int, code string) map[string]any {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status=%d want %d; body=%s", rr.Code, status, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("error content-type=%q", ct)
	}
	var raw map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("error JSON: %v body=%s", err, rr.Body.String())
	}
	if len(raw) != 3 {
		t.Fatalf("error keys=%v want exactly error,message,details", raw)
	}
	if raw["error"] != code {
		t.Fatalf("error code=%v want %s body=%s", raw["error"], code, rr.Body.String())
	}
	if _, ok := raw["message"].(string); !ok {
		t.Fatalf("message is not string: %#v", raw["message"])
	}
	details, ok := raw["details"].(map[string]any)
	if !ok || details == nil {
		t.Fatalf("details is not a JSON object: %#v", raw["details"])
	}
	return details
}

func decodeJSON(t *testing.T, rr *httptest.ResponseRecorder, status int, v any) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status=%d want %d body=%s", rr.Code, status, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), v); err != nil {
		t.Fatalf("JSON: %v body=%s", err, rr.Body.String())
	}
}

func checkSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	for name, want := range map[string]string{
		"Content-Security-Policy": CSP,
		"Cache-Control":           "no-store",
		"Referrer-Policy":         "no-referrer",
		"X-Content-Type-Options":  "nosniff",
	} {
		if got := h.Get(name); got != want {
			t.Errorf("header %s=%q want %q", name, got, want)
		}
	}
}

func TestSecurityHeadersAndAuthBeforeAnyPayload(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	paths := []string{"/u/" + e.token, "/assets/app.css", "/no-such-path"}
	for _, p := range paths {
		rr := e.request(t, "GET", p, nil, testRemote)
		checkSecurityHeaders(t, rr.Header())
	}
	rr := e.request(t, "GET", e.uploadPath(), nil, testRemote)
	if rr.Code != 200 {
		t.Fatalf("upload page status=%d", rr.Code)
	}
	checkSecurityHeaders(t, rr.Header())
	if strings.Contains(rr.Body.String(), "style=") || strings.Contains(rr.Body.String(), "<style") {
		t.Fatal("upload page contains inline style")
	}

	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/u", 403}, {"GET", "/u/", 403}, {"GET", "/u/wrong-token", 403},
		{"POST", "/u/wrong-token/api/uploads", 403}, {"GET", "/local/wrong-token", 403},
	} {
		rr := e.request(t, tc.method, tc.path, []byte("{}"), testRemote)
		decodeError(t, rr, tc.code, "TOKEN_INVALID")
		checkSecurityHeaders(t, rr.Header())
	}
}

func TestSourceBoundaryAndLocalOnly(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	for _, remote := range []string{"8.8.8.8:1111", "100.64.1.2:1111", "100.127.255.255:1", "169.254.2.3:44", "[::1]:44"} {
		rr := e.request(t, "GET", e.uploadPath(), nil, remote)
		decodeError(t, rr, 403, "SOURCE_FORBIDDEN")
	}
	rr := e.request(t, "GET", "/local/"+e.token, nil, "192.168.1.70:1234")
	decodeError(t, rr, 403, "LOCAL_ONLY")
	rr = e.request(t, "GET", "/local/"+e.token, nil, testRemote)
	if rr.Code != 200 {
		t.Fatalf("loopback local page status=%d %s", rr.Code, rr.Body.String())
	}
	checkSecurityHeaders(t, rr.Header())

	// Spoofed forwarding headers cannot make a public direct connection acceptable.
	req := httptest.NewRequest("GET", e.uploadPath(), nil)
	req.RemoteAddr = "8.8.4.4:80"
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	rec := httptest.NewRecorder()
	e.app.ServeHTTP(rec, req)
	decodeError(t, rec, 403, "SOURCE_FORBIDDEN")
}

func TestMethodsUnknownPathsAndAssets(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	rr := e.request(t, "DELETE", e.uploadPath(), nil, testRemote)
	decodeError(t, rr, 405, "METHOD_NOT_ALLOWED")
	if rr.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("Allow=%q", rr.Header().Get("Allow"))
	}
	rr = e.request(t, "OPTIONS", e.uploadPath(), nil, testRemote)
	decodeError(t, rr, 405, "METHOD_NOT_ALLOWED")
	rr = e.request(t, "POST", "/assets/app.css", nil, testRemote)
	decodeError(t, rr, 405, "METHOD_NOT_ALLOWED")
	rr = e.request(t, "GET", "/whatever", nil, testRemote)
	decodeError(t, rr, 404, "NOT_FOUND")
	rr = e.request(t, "GET", "/assets/app.css", nil, testRemote)
	if rr.Code != 200 || !strings.Contains(rr.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("asset=%d %s", rr.Code, rr.Header().Get("Content-Type"))
	}
	if !strings.Contains(rr.Body.String(), ".upload-card") {
		t.Fatal("CSS body not embedded")
	}
	rr = e.request(t, "GET", "/assets/app.js", nil, testRemote)
	if rr.Code != 200 || !strings.Contains(rr.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("js=%d %s", rr.Code, rr.Header().Get("Content-Type"))
	}
	checkSecurityHeaders(t, rr.Header())
}

func (e *testEnv) rawRequest(t *testing.T, method, path string, body io.Reader, contentLength int64) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.RemoteAddr = testRemote
	req.ContentLength = contentLength
	rr := httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	return rr
}

func (e *testEnv) initialize(t *testing.T, name string, size int64) upload.InitResult {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"name": name, "size": size})
	rr := e.request(t, "POST", e.uploadPath()+"/api/uploads", b, testRemote)
	var out upload.InitResult
	decodeJSON(t, rr, 200, &out)
	return out
}

func (e *testEnv) status(t *testing.T, id string) upload.Status {
	t.Helper()
	rr := e.request(t, "GET", e.uploadPath()+"/api/uploads/"+id, nil, testRemote)
	var st upload.Status
	decodeJSON(t, rr, 200, &st)
	return st
}

func (e *testEnv) putChunk(t *testing.T, id string, index int, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	return e.request(t, "PUT", fmt.Sprintf("%s/api/uploads/%s/chunks/%d", e.uploadPath(), id, index), data, testRemote)
}

func (e *testEnv) complete(t *testing.T, id, digest string) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"sha256": digest})
	return e.request(t, "POST", e.uploadPath()+"/api/uploads/"+id+"/complete", b, testRemote)
}

func (e *testEnv) savedFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(e.root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if entry.Name() != ".vapralan-tmp" {
			out = append(out, entry.Name())
		}
	}
	return out
}

func TestHTTPChunkContractAndUploadFlow(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	data := []byte("hello over http")
	init := e.initialize(t, "photo.bin", int64(len(data)))
	if init.TotalChunks != 1 || init.ChunkSize != upload.ChunkSize || init.Name != "photo.bin" {
		t.Fatalf("init=%+v", init)
	}
	id := init.UploadID
	path := e.uploadPath() + "/api/uploads/" + id + "/chunks/0"

	// Wrong declared length must fail before touching any reportable chunk.
	rr := e.rawRequest(t, "PUT", path, bytes.NewReader(data), int64(len(data)-1))
	decodeError(t, rr, 400, "CHUNK_SIZE_MISMATCH")
	// A missing Content-Length is just as invalid.
	rr = e.rawRequest(t, "PUT", path, bytes.NewReader(data), -1)
	decodeError(t, rr, 400, "CHUNK_SIZE_MISMATCH")
	// Exact header but a short body must not become a reportable chunk.
	rr = e.rawRequest(t, "PUT", path, bytes.NewReader(data[:len(data)-1]), int64(len(data)))
	decodeError(t, rr, 400, "CHUNK_SIZE_MISMATCH")
	if st := e.status(t, id); len(st.Received) != 0 {
		t.Fatalf("failed writes were reported: %+v", st.Received)
	}
	rr = e.putChunk(t, id, 0, data)
	var putResponse struct {
		Received int `json:"received"`
	}
	decodeJSON(t, rr, 200, &putResponse)
	if putResponse.Received != 0 {
		t.Fatalf("put response=%+v", putResponse)
	}
	if st := e.status(t, id); len(st.Received) != 1 || st.Received[0] != 0 {
		t.Fatalf("status=%+v", st)
	}

	rr = e.complete(t, id, strings.Repeat("0", 64))
	decodeError(t, rr, 422, "CHECKSUM_MISMATCH")
	if files := e.savedFiles(t); len(files) != 0 {
		t.Fatalf("mismatch saved files: %v", files)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	rr = e.complete(t, id, digest)
	var receipt upload.Receipt
	decodeJSON(t, rr, 200, &receipt)
	if receipt.SavedName != "photo.bin" || receipt.Path != filepath.Join(e.root, "photo.bin") || receipt.SHA256 != digest || receipt.Size != int64(len(data)) {
		t.Fatalf("receipt=%+v", receipt)
	}
	got, err := os.ReadFile(receipt.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("saved=%q err=%v", got, err)
	}
	if st := e.status(t, id); st.State != "completed" || st.Receipt == nil || st.Receipt.SHA256 != digest {
		t.Fatalf("status after complete=%+v", st)
	}

	// Completed completion is idempotent for the same digest, but never hides a different digest.
	rr = e.complete(t, id, digest)
	var again upload.Receipt
	decodeJSON(t, rr, 200, &again)
	if again != receipt {
		t.Fatalf("idempotent receipt=%+v want %+v", again, receipt)
	}
	rr = e.complete(t, id, strings.Repeat("0", 64))
	decodeError(t, rr, 409, "CHECKSUM_CONFLICT")
	if files := e.savedFiles(t); len(files) != 1 {
		t.Fatalf("idempotent complete created files: %v", files)
	}

	// A second upload with the same name gets a numbered name and leaves the old bytes intact.
	data2 := []byte("different bytes")
	init2 := e.initialize(t, "photo.bin", int64(len(data2)))
	if rr := e.putChunk(t, init2.UploadID, 0, data2); rr.Code != 200 {
		t.Fatalf("second put=%s", rr.Body.String())
	}
	sum2 := sha256.Sum256(data2)
	rr = e.complete(t, init2.UploadID, hex.EncodeToString(sum2[:]))
	decodeJSON(t, rr, 200, &receipt)
	if receipt.SavedName != "photo(1).bin" {
		t.Fatalf("collision name=%q", receipt.SavedName)
	}
	if got, _ := os.ReadFile(filepath.Join(e.root, "photo.bin")); !bytes.Equal(got, data) {
		t.Fatal("first file was overwritten")
	}
}

func TestHTTPChunkMissingZeroAndMax(t *testing.T) {
	e := newTestEnv(t, int64(upload.ChunkSize)+1<<20)
	big := make([]byte, int(upload.ChunkSize)+1)
	init := e.initialize(t, "big.bin", int64(len(big)))
	if init.TotalChunks != 2 {
		t.Fatalf("total=%d", init.TotalChunks)
	}
	if rr := e.putChunk(t, init.UploadID, 0, big[:upload.ChunkSize]); rr.Code != 200 {
		t.Fatalf("put chunk 0: %s", rr.Body.String())
	}
	rr := e.complete(t, init.UploadID, strings.Repeat("0", 64))
	details := decodeError(t, rr, 409, "CHUNK_MISSING")
	if fmt.Sprint(details["missing"]) != "[1]" {
		t.Fatalf("missing=%v", details["missing"])
	}
	if files := e.savedFiles(t); len(files) != 0 {
		t.Fatalf("incomplete upload produced files: %v", files)
	}

	empty := e.initialize(t, "empty.dat", 0)
	if empty.TotalChunks != 0 {
		t.Fatalf("zero-byte total=%d", empty.TotalChunks)
	}
	emptyDigest := strings.ToLower(hex.EncodeToString(sha256.New().Sum(nil)))
	rr = e.complete(t, empty.UploadID, emptyDigest)
	var rc upload.Receipt
	decodeJSON(t, rr, 200, &rc)
	if rc.SavedName != "empty.dat" || rc.Size != 0 || rc.SHA256 != emptyDigest {
		t.Fatalf("empty receipt=%+v", rc)
	}
	st, err := os.Stat(rc.Path)
	if err != nil || st.Size() != 0 {
		t.Fatalf("empty file stat=%v err=%v", st, err)
	}

	small := newTestEnv(t, 5)
	rr = small.request(t, "POST", small.uploadPath()+"/api/uploads", []byte(`{"name":"too.bin","size":6}`), testRemote)
	decodeError(t, rr, 413, "FILE_TOO_LARGE")
}

func TestHTTPNameTraversalNoOutsideFile(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	outsideRelative := filepath.Join(filepath.Dir(e.root), "escaped-by-vapra.txt")
	for _, name := range []string{"../escaped-by-vapra.txt", "C:\\escaped-by-vapra.txt", "/etc/escaped-by-vapra.txt", "..\\escaped-by-vapra.txt"} {
		b, _ := json.Marshal(map[string]any{"name": name, "size": 1})
		rr := e.request(t, "POST", e.uploadPath()+"/api/uploads", b, testRemote)
		decodeError(t, rr, 400, "PATH_TRAVERSAL")
		if _, err := os.Stat(outsideRelative); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("outside file exists after %q: %v", name, err)
		}
	}
	if files := e.savedFiles(t); len(files) != 0 {
		t.Fatalf("rejected names created files: %v", files)
	}
}

func TestHTTPDiskFullPrecheckAndFaultCode(t *testing.T) {
	// A declared file requiring more than any normal volume can provide proves the GetDiskFreeSpaceEx check.
	huge := newTestEnv(t, 1<<50)
	b, _ := json.Marshal(map[string]any{"name": "huge.bin", "size": int64(1) << 50})
	rr := huge.request(t, "POST", huge.uploadPath()+"/api/uploads", b, testRemote)
	decodeError(t, rr, 507, "DISK_FULL")

	disk, root := openTestDisk(t)
	fault := &putENOSPCStorage{Storage: disk}
	e := newTestEnvWithStorage(t, fault, root, 1<<20)
	init := e.initialize(t, "disk-full.bin", 4)
	rr = e.putChunk(t, init.UploadID, 0, []byte("abcd"))
	decodeError(t, rr, 507, "DISK_FULL")
	if st := e.status(t, init.UploadID); len(st.Received) != 0 {
		t.Fatalf("failed chunk counted: %v", st.Received)
	}
}

type putENOSPCStorage struct{ upload.Storage }

func (p *putENOSPCStorage) PutChunk(id string, index int, expected int64, r io.Reader) error {
	return fmt.Errorf("mock disk full: %w", syscall.ENOSPC)
}

func TestHealthzPlainNoTokenAndSourceBoundary(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	rr := e.request(t, "GET", "/healthz", nil, testRemote)
	if rr.Code != 200 || rr.Body.String() != "ok\n" {
		t.Fatalf("healthz status=%d body=%q", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("healthz content-type=%q", rr.Header().Get("Content-Type"))
	}
	checkSecurityHeaders(t, rr.Header())
	for _, remote := range []string{"8.8.8.8:99", "100.64.0.1:99", "[::1]:99"} {
		bad := e.request(t, "GET", "/healthz", nil, remote)
		decodeError(t, bad, 403, "SOURCE_FORBIDDEN")
	}
	method := e.request(t, "POST", "/healthz", nil, testRemote)
	decodeError(t, method, 405, "METHOD_NOT_ALLOWED")
	if method.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("healthz Allow=%q", method.Header().Get("Allow"))
	}
	head := e.request(t, "HEAD", "/healthz", nil, testRemote)
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != "3" {
		t.Fatalf("healthz HEAD status=%d body=%d length=%q", head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
	}
}

func TestHeadNoBodyAndContentLengths(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	for _, path := range []string{e.uploadPath(), "/local/" + e.token, "/assets/app.css", "/assets/app.js", "/healthz"} {
		get := e.request(t, "GET", path, nil, testRemote)
		head := e.request(t, "HEAD", path, nil, testRemote)
		if get.Code != 200 || head.Code != get.Code {
			t.Fatalf("%s GET=%d HEAD=%d", path, get.Code, head.Code)
		}
		if head.Body.Len() != 0 {
			t.Fatalf("HEAD returned a body for a GET route, bytes=%d", head.Body.Len())
		}
		if got, want := head.Header().Get("Content-Length"), fmt.Sprint(get.Body.Len()); got != want || got == "" {
			t.Fatalf("HEAD Content-Length=%q want %q", got, want)
		}
		if get.Header().Get("Content-Length") != fmt.Sprint(get.Body.Len()) {
			t.Fatalf("GET Content-Length=%q body=%d", get.Header().Get("Content-Length"), get.Body.Len())
		}
	}
	// HEAD is only added to GET routes: other unlisted methods keep 405 + Allow.
	head := e.request(t, "HEAD", e.uploadPath()+"/api/uploads", nil, testRemote)
	if head.Code != 405 {
		t.Fatalf("HEAD on POST-only route status=%d want 405", head.Code)
	}
	if head.Header().Get("Allow") != "POST" || head.Body.Len() != 0 {
		t.Fatalf("HEAD on POST-only route: Allow=%q body=%d", head.Header().Get("Allow"), head.Body.Len())
	}
	patch := e.request(t, "PATCH", e.uploadPath(), nil, testRemote)
	decodeError(t, patch, 405, "METHOD_NOT_ALLOWED")
	if patch.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("PATCH Allow=%q", patch.Header().Get("Allow"))
	}
}

func TestFaviconDataDiagnosticAndNoInlineResources(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	upload := e.request(t, "GET", e.uploadPath(), nil, testRemote)
	if upload.Code != 200 {
		t.Fatalf("upload page=%d", upload.Code)
	}
	body := upload.Body.String()
	for _, want := range []string{"rel=\"icon\"", "data:image/svg+xml", "选择文件", "<noscript>", "/assets/app.css", "/assets/app.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("upload page missing %q", want)
		}
	}
	if strings.Contains(body, "/favicon.ico") || strings.Contains(body, "style=") || strings.Contains(body, "<style") {
		t.Fatal("upload page contains forbidden favicon/style markup")
	}
	local := e.request(t, "GET", "/local/"+e.token, nil, testRemote)
	if local.Code != 200 {
		t.Fatalf("local page=%d", local.Code)
	}
	lbody := local.Body.String()
	for _, want := range []string{"test diag line", "test advice", "rel=\"icon\"", "data:image/svg+xml"} {
		if !strings.Contains(lbody, want) {
			t.Errorf("local page missing %q", want)
		}
	}
}

func TestLocalPageCandidateURLsExcludeVirtualOnly(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	e.app.snapshot = netguard.Snapshot{
		Candidates: []netguard.Candidate{
			{Interface: "WLAN", IP: "192.168.1.50"},
			{Interface: "Ethernet", IP: "10.0.0.2"},
			{Interface: "corp-vpn", IP: "10.8.0.9", Virtual: true},
		},
		Primary:        netguard.Candidate{Interface: "WLAN", IP: "192.168.1.50"},
		HasPrimary:     true,
		DefaultRouteIP: "192.168.1.50",
	}
	rr := e.request(t, "GET", "/local/"+e.token, nil, testRemote)
	if rr.Code != 200 {
		t.Fatalf("local page status=%d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{
		"http://192.168.1.50:45678/u/" + e.token,
		"http://10.0.0.2:45678/u/" + e.token,
		"10.8.0.9", "VPN/虚拟网卡",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("local page missing %q", want)
		}
	}
	if strings.Contains(body, "http://10.8.0.9:45678/u/") {
		t.Fatal("virtual adapter URL was offered for upload")
	}
	urls := e.app.CandidateURLs()
	if len(urls) != 2 || urls[0] != "http://192.168.1.50:45678/u/"+e.token || strings.Contains(strings.Join(urls, " "), "10.8.0.9") {
		t.Fatalf("candidate URLs=%v", urls)
	}
}
