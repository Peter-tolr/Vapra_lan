package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"vapralan/internal/sendpc"
)

func attachTestSend(t *testing.T, e *testEnv, max int64) *sendpc.Server {
	t.Helper()
	srv, err := sendpc.Start(sendpc.Config{Port: 0, Host: "192.168.1.50", PCName: "Local page test", MaxFileBytes: max, StagingDir: t.TempDir(), Token: "local-send-api-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	e.app.send = srv
	e.app.integrated = true
	return srv
}

func localSendReq(e *testEnv, method, path string, body []byte, contentType, remote, origin, site string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.RemoteAddr = remote
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if site != "" {
		req.Header.Set("Sec-Fetch-Site", site)
	}
	rr := httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	return rr
}

func localSendJSON(t *testing.T, e *testEnv, action string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return localSendReq(e, "POST", "/local/"+e.token+"/api/"+action, b, "application/json", "127.0.0.1:41000", "http://example.com", "same-origin")
}

func TestLocalSendFileAPIValidationAndDirectQueue(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	srv := attachTestSend(t, e, 1<<20)
	path := "/local/" + e.token + "/api/send/file?name=" + url.QueryEscape("hello 世界.txt")
	rr := localSendReq(e, "POST", path, []byte("direct-file"), "application/octet-stream", "127.0.0.1:41000", "http://example.com", "same-origin")
	if rr.Code != 200 {
		t.Fatalf("file API=%d %s", rr.Code, rr.Body.String())
	}
	var ok struct {
		ID string `json:"id"`
	}
	decodeJSON(t, rr, 200, &ok)
	snap := srv.Snapshot()
	if len(snap.Items) != 1 || snap.Items[0].Name != "hello 世界.txt" || snap.Items[0].Kind != "" || snap.Items[0].State != "queued" {
		t.Fatalf("direct file was packaged or not queued: %+v", snap.Items)
	}
	for _, bad := range []string{"../evil.txt", "/abs.txt", "a\\b.txt", "bad\x00name.txt"} {
		p := "/local/" + e.token + "/api/send/file?name=" + url.QueryEscape(bad)
		r := localSendReq(e, "POST", p, []byte("x"), "application/octet-stream", "127.0.0.1:41000", "http://example.com", "same-origin")
		decodeError(t, r, 400, "INVALID_FILE_NAME")
	}
	r := localSendReq(e, "POST", path, []byte("x"), "application/octet-stream", "127.0.0.1:41000", "http://evil.example", "same-origin")
	decodeError(t, r, 403, "LOCAL_WRITE_FORBIDDEN")
	r = localSendReq(e, "POST", path, []byte("x"), "application/octet-stream", "127.0.0.1:41000", "http://example.com", "cross-site")
	decodeError(t, r, 403, "LOCAL_WRITE_FORBIDDEN")
	r = localSendReq(e, "POST", path, []byte("x"), "application/json", "127.0.0.1:41000", "", "")
	decodeError(t, r, 403, "LOCAL_WRITE_FORBIDDEN")
	r = localSendReq(e, "POST", path, []byte("x"), "application/octet-stream", "192.168.1.99:41000", "", "")
	decodeError(t, r, 403, "LOCAL_ONLY")
	r = localSendReq(e, "POST", "/local/wrong-token/api/send/file?name=x.txt", []byte("x"), "application/octet-stream", "127.0.0.1:41000", "", "")
	decodeError(t, r, 403, "TOKEN_INVALID")
	if got := len(srv.Snapshot().Items); got != 1 {
		t.Fatalf("rejected calls added queue items: %d", got)
	}
}

func TestLocalArchiveAPIBuildsZipAndAvoidsNameCollision(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	srv := attachTestSend(t, e, 1<<20)
	begin := localSendJSON(t, e, "send/archive", map[string]any{"name": "资料 集", "totalBytes": 27})
	var b struct {
		ID string `json:"id"`
	}
	decodeJSON(t, begin, 200, &b)
	if b.ID == "" {
		t.Fatal("missing import id")
	}
	for _, p := range []string{"send/archive/" + b.ID + "/dir", "send/archive/" + b.ID + "/file"} {
		// Invalid paths are rejected before body/path processing can mutate the archive.
		bad := localSendJSON(t, e, p, map[string]any{"path": "../escape"})
		if strings.HasSuffix(p, "/file") {
			bad = localSendReq(e, "POST", "/local/"+e.token+"/api/"+p+"?path="+url.QueryEscape("../escape"), []byte("x"), "application/octet-stream", "127.0.0.1:41000", "http://example.com", "same-origin")
		}
		decodeError(t, bad, 400, "INVALID_ARCHIVE_PATH")
	}
	dir := localSendJSON(t, e, "send/archive/"+b.ID+"/dir", map[string]any{"path": "空目录"})
	if dir.Code != 200 {
		t.Fatalf("dir=%d %s", dir.Code, dir.Body.String())
	}
	dir = localSendJSON(t, e, "send/archive/"+b.ID+"/dir", map[string]any{"path": "子 目录"})
	if dir.Code != 200 {
		t.Fatalf("nested dir=%d %s", dir.Code, dir.Body.String())
	}
	content := []byte("Unicode 内容")
	fr := localSendReq(e, "POST", "/local/"+e.token+"/api/send/archive/"+b.ID+"/file?path="+url.QueryEscape("子 目录/é 文件.txt"), content, "application/octet-stream", "127.0.0.1:41000", "http://example.com", "same-origin")
	if fr.Code != 200 {
		t.Fatalf("file=%d %s", fr.Code, fr.Body.String())
	}
	status := localSendReq(e, "GET", "/local/"+e.token+"/api/status", nil, "", "127.0.0.1:41000", "", "")
	if status.Code != 200 || !strings.Contains(status.Body.String(), "\"localImport\"") || !strings.Contains(status.Body.String(), "\"name\":\"资料 集\"") {
		t.Fatalf("local import progress missing: %s", status.Body.String())
	}
	complete := localSendJSON(t, e, "send/archive/"+b.ID+"/complete", map[string]any{})
	var done struct{ ID, ZipName string }
	decodeJSON(t, complete, 200, &done)
	if done.ZipName != "资料 集.zip" {
		t.Fatalf("zipName=%q", done.ZipName)
	}
	snap := srv.Snapshot()
	if len(snap.Items) != 1 || snap.Items[0].Kind != "archive" || snap.Items[0].Name != "资料 集.zip" || snap.Items[0].OriginalName != "资料 集" {
		t.Fatalf("archive item=%+v", snap.Items)
	}
	zr, err := zip.OpenReader(snap.Items[0].SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	want := map[string]string{"资料 集/": "dir", "资料 集/空目录/": "dir", "资料 集/子 目录/": "dir", "资料 集/子 目录/é 文件.txt": "Unicode 内容"}
	if len(zr.File) != len(want) {
		t.Fatalf("zip entries=%v", zr.File)
	}
	for _, f := range zr.File {
		v, ok := want[f.Name]
		if !ok {
			t.Fatalf("unexpected zip entry %q", f.Name)
		}
		if v == "dir" {
			if !f.FileInfo().IsDir() {
				t.Fatalf("%q not dir", f.Name)
			}
			continue
		}
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		got, e := io.ReadAll(r)
		r.Close()
		if e != nil || string(got) != v {
			t.Fatalf("entry %q=%q err=%v", f.Name, got, e)
		}
		sum := sha256.Sum256(got)
		if hex.EncodeToString(sum[:]) != hex.EncodeToString(sha256Bytes([]byte(v))) {
			t.Fatal("sha")
		}
	}
	// The same folder name again gets name(1).zip without overwriting the first.
	b2 := localSendJSON(t, e, "send/archive", map[string]any{"name": "资料 集", "totalBytes": 0})
	var b2v struct {
		ID string `json:"id"`
	}
	decodeJSON(t, b2, 200, &b2v)
	c2 := localSendJSON(t, e, "send/archive/"+b2v.ID+"/complete", map[string]any{})
	var d2 struct {
		ZipName string `json:"zipName"`
	}
	decodeJSON(t, c2, 200, &d2)
	if d2.ZipName != "资料 集(1).zip" {
		t.Fatalf("second zipName=%q", d2.ZipName)
	}
}

func sha256Bytes(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

func TestLocalArchiveCancelCleansAndAllowsNextSession(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	srv := attachTestSend(t, e, 1<<20)
	begin := localSendJSON(t, e, "send/archive", map[string]any{"name": "取消", "totalBytes": 100})
	var b struct {
		ID string `json:"id"`
	}
	decodeJSON(t, begin, 200, &b)
	fr := localSendReq(e, "POST", "/local/"+e.token+"/api/send/archive/"+b.ID+"/file?path="+url.QueryEscape("a.bin"), []byte("partial-import"), "application/octet-stream", "127.0.0.1:41000", "http://example.com", "same-origin")
	if fr.Code != 200 {
		t.Fatalf("file=%d %s", fr.Code, fr.Body.String())
	}
	cancel := localSendJSON(t, e, "send/archive/"+b.ID+"/cancel", map[string]any{})
	if cancel.Code != 200 {
		t.Fatalf("cancel=%d %s", cancel.Code, cancel.Body.String())
	}
	if entries, err := readDirNames(srv.StagingDir()); err != nil || len(entries) != 0 {
		t.Fatalf("staging after cancel=%v err=%v", entries, err)
	}
	status := localSendReq(e, "GET", "/local/"+e.token+"/api/status", nil, "", "127.0.0.1:41000", "", "")
	if strings.Contains(status.Body.String(), "\"localImport\"") {
		t.Fatalf("cancelled import still in status: %s", status.Body.String())
	}
	again := localSendJSON(t, e, "send/archive", map[string]any{"name": "再次", "totalBytes": 0})
	decodeJSON(t, again, 200, &b)
	localSendJSON(t, e, "send/archive/"+b.ID+"/cancel", map[string]any{})
	bad := localSendJSON(t, e, "send/archive", map[string]any{"name": "../bad", "totalBytes": 0})
	decodeError(t, bad, 400, "INVALID_ARCHIVE_NAME")
}

func readDirNames(p string) ([]string, error) {
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out, nil
}
func TestIntegratedLocalPageExposesSendDropZoneAndBrowserRecursion(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	attachTestSend(t, e, 1<<20)
	rr := localSendReq(e, "GET", "/local/"+e.token, nil, "", "127.0.0.1:41000", "", "")
	if rr.Code != 200 {
		t.Fatalf("local page=%d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{"id=\"send-drop-zone\"", "id=\"send-pick-files\"", "id=\"send-pick-folder\"", "id=\"send-import-cancel\"", "id=\"send-file-input\"", "webkitdirectory", "id=\"local-send-queue-list\""} {
		if !strings.Contains(body, want) {
			t.Fatalf("local page missing %q", want)
		}
	}
	js := e.request(t, "GET", "/assets/local.js", nil, testRemote)
	if js.Code != 200 {
		t.Fatalf("local.js=%d", js.Code)
	}
	for _, want := range []string{"webkitGetAsEntry", "createReader", "visibilitychange", "clearInterval", "取消导入"} {
		if !strings.Contains(js.Body.String(), want) {
			t.Fatalf("local.js missing %q", want)
		}
	}
}
