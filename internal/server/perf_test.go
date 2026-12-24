package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func perfRequest(t *testing.T, e *testEnv, path string, body []byte, remote string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	req.RemoteAddr = remote
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	e.app.ServeHTTP(rr, req)
	return rr
}

func TestPerfEndpointValidationRateAndRedaction(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	e.logs.Reset()
	valid := []byte(`{"ttfbMs":1.5,"dclMs":3,"loadMs":4}`)
	rr := perfRequest(t, e, "/u/"+e.token+"/api/perf", valid, "192.168.1.77:4000")
	if rr.Code != 204 {
		t.Fatalf("valid status=%d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(e.logs.String(), "pageperf scope=upload ttfb_ms=1.500 dcl_ms=3.000 load_ms=4.000") || strings.Contains(e.logs.String(), e.token) {
		t.Fatalf("perf log wrong or leaked token: %q", e.logs.String())
	}
	bad := perfRequest(t, e, "/u/"+e.token+"/api/perf", []byte(`{"ttfbMs":1,"dclMs":2,"loadMs":3,"extra":4}`), "192.168.1.78:4000")
	if bad.Code != 400 {
		t.Fatalf("unknown field status=%d", bad.Code)
	}
	huge := perfRequest(t, e, "/u/"+e.token+"/api/perf", []byte(`{"ttfbMs":1,"dclMs":2,"loadMs":3,"pad":"`+strings.Repeat("x", 600)+`"}`), "192.168.1.79:4000")
	if huge.Code != 413 {
		t.Fatalf("oversize status=%d", huge.Code)
	}
	nonlocal := perfRequest(t, e, "/local/"+e.token+"/api/perf", valid, "192.168.1.80:4000")
	if nonlocal.Code != 403 {
		t.Fatalf("nonloopback local perf status=%d", nonlocal.Code)
	}
	local := perfRequest(t, e, "/local/"+e.token+"/api/perf", valid, "127.0.0.1:4000")
	if local.Code != 204 {
		t.Fatalf("local perf status=%d body=%s", local.Code, local.Body.String())
	}
	limited := 0
	for i := 0; i < 20; i++ {
		if perfRequest(t, e, "/u/"+e.token+"/api/perf", valid, "192.168.1.81:4000").Code == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("rate limiter never rejected")
	}
	var raw map[string]any
	jsonOK := json.Unmarshal([]byte(`{"ok":true}`), &raw) == nil
	if !jsonOK || raw["ok"] != true {
		t.Fatal("json helper failed")
	}
}

func TestPerfRingIsBoundedAndTimeWindowDrops(t *testing.T) {
	p := newPerfStore()
	now := time.Now()
	for i := 0; i < 12; i++ {
		if ok, _ := p.add("192.168.1.2", "upload", now.Add(time.Duration(i)*time.Millisecond), 1, 2, 3); !ok {
			t.Fatal("within limit rejected")
		}
	}
	if ok, _ := p.add("192.168.1.2", "upload", now.Add(time.Second), 1, 2, 3); ok {
		t.Fatal("over rate accepted")
	}
	for i := 0; i < 140; i++ {
		p.add(fmt.Sprintf("10.0.%d.%d", i/250, i%250), "upload", now.Add(time.Duration(i)*time.Second), float64(i), 2, 3)
	}
	if p.count != perfRingSize || p.dropped == 0 {
		t.Fatalf("ring count=%d dropped=%d", p.count, p.dropped)
	}
}
