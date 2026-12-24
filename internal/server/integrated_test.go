package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIntegratedLocalStatusLoopbackOnlyAndModeLocked(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	e.app.lockLAN = true
	e.app.integrated = true
	e.app.sendStatus = func() SendStatus { return SendStatus{Ready: true, PCName: "pc", Host: "192.168.1.5", Port: 18081} }
	req := httptest.NewRequest("GET", "/local/"+e.token+"/api/status", nil)
	req.RemoteAddr = "192.168.1.70:4321"
	rr := httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	if rr.Code != 403 {
		t.Fatalf("non-loopback status status=%d", rr.Code)
	}
	req = httptest.NewRequest("GET", "/local/"+e.token+"/api/status", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	rr = httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "\"roles\":\"upload,send\"") || strings.Contains(rr.Body.String(), e.token) {
		t.Fatalf("status body=%s", rr.Body.String())
	}
	req = httptest.NewRequest("POST", "/local/"+e.token+"/api/mode", strings.NewReader("{\"mode\":\"remote\",\"relayUrl\":\"https://127.0.0.1:1\"}"))
	req.RemoteAddr = "127.0.0.1:4321"
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "MODE_LOCKED") {
		t.Fatalf("locked mode status=%d body=%s", rr.Code, rr.Body.String())
	}
}
