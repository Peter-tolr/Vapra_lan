package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"sync"
	"time"

	"vapralan/internal/apperr"
)

const (
	maxPerfBody  = 512
	perfRingSize = 128
	perfWindow   = 10 * time.Second
	perfLimit    = 12
	perfMaxMs    = 3_600_000.0
)

type perfPayload struct {
	TTFBMs *float64 `json:"ttfbMs"`
	DCLMs  *float64 `json:"dclMs"`
	LoadMs *float64 `json:"loadMs"`
}

type perfRecord struct {
	At                    time.Time
	Scope                 string
	TTFBMs, DCLMs, LoadMs float64
}

type perfStore struct {
	mu                    sync.Mutex
	ring                  [perfRingSize]perfRecord
	start, count, dropped uint64
	windows               map[string][]time.Time
}

func newPerfStore() *perfStore { return &perfStore{windows: make(map[string][]time.Time)} }

// add enforces both a per-source sliding window and a fixed in-memory ring.
func (p *perfStore) add(remote, scope string, now time.Time, ttfb, dcl, load float64) (accepted bool, dropped uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.windows[remote]
	cut := now.Add(-perfWindow)
	kept := w[:0]
	for _, t := range w {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= perfLimit {
		p.windows[remote] = kept
		p.dropped++
		return false, p.dropped
	}
	p.windows[remote] = append(kept, now)
	if p.count == perfRingSize {
		p.dropped++
	} else {
		p.count++
	}
	p.ring[p.start] = perfRecord{At: now, Scope: scope, TTFBMs: ttfb, DCLMs: dcl, LoadMs: load}
	p.start = (p.start + 1) % perfRingSize
	if len(p.windows) > 256 {
		for k, v := range p.windows {
			if len(v) == 0 || v[len(v)-1].Before(cut) {
				delete(p.windows, k)
			}
		}
	}
	return true, p.dropped
}

func validPerfDuration(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0 && *v <= perfMaxMs
}

func (s *Server) handlePerf(w http.ResponseWriter, r *http.Request, local bool) {
	ct := r.Header.Get("Content-Type")
	if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/json" {
		writeAPIError(w, apperr.New(415, "JSON_REQUIRED", "性能上报需要 application/json"))
		return
	}
	if r.ContentLength > maxPerfBody {
		writeAPIError(w, apperr.New(413, "PERF_TOO_LARGE", "性能上报过大"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPerfBody+1)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var in perfPayload
	if err := dec.Decode(&in); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAPIError(w, apperr.New(413, "PERF_TOO_LARGE", "性能上报过大"))
		} else {
			writeAPIError(w, apperr.New(400, "INVALID_JSON", "性能上报格式无效"))
		}
		return
	}
	if dec.More() {
		writeAPIError(w, apperr.New(400, "INVALID_JSON", "性能上报包含多余内容"))
		return
	}
	if !validPerfDuration(in.TTFBMs) || !validPerfDuration(in.DCLMs) || !validPerfDuration(in.LoadMs) {
		writeAPIError(w, apperr.New(400, "INVALID_PERF", "性能计时必须是有限且非负的毫秒数"))
		return
	}
	scope := "upload"
	if local {
		scope = "local"
	}
	ok, dropped := s.perf.add(remoteHostForLog(r.RemoteAddr), scope, time.Now(), *in.TTFBMs, *in.DCLMs, *in.LoadMs)
	if !ok {
		writeAPIError(w, apperr.New(429, "PERF_RATE_LIMITED", "性能上报过于频繁，已忽略"))
		return
	}
	if s.accessLog != nil {
		s.accessMu.Lock()
		_, _ = fmt.Fprintf(s.accessLog, "pageperf scope=%s ttfb_ms=%.3f dcl_ms=%.3f load_ms=%.3f dropped=%d\n", scope, *in.TTFBMs, *in.DCLMs, *in.LoadMs, dropped)
		s.accessMu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}
