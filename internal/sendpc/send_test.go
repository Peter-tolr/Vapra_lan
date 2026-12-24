package sendpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vapralan/internal/filename"
	"vapralan/internal/sendproto"
	"vapralan/internal/sendsim"
)

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func startTestSend(t *testing.T, max int64) (*Server, *lockedLog) {
	t.Helper()
	log := &lockedLog{}
	srv, err := Start(Config{Port: 0, Host: "192.168.1.50", PCName: "Test PC", MaxFileBytes: max, AccessLog: log, Token: "send-unit-test-token-1234567890", StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, log
}

func dialTest(t *testing.T, srv *Server) *sendsim.Client {
	t.Helper()
	c, err := sendsim.Dial("127.0.0.1:"+fmt.Sprint(srv.Port()), srv.Pairing().Token, "Go simulated Android")
	if err != nil {
		t.Fatalf("simulated phone dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func waitSnap(t *testing.T, s *Server, timeout time.Duration, pred func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		snap := s.Snapshot()
		if pred(snap) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot condition timeout: %+v", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type simCurrent struct {
	id, name, tmp string
	size, written int64
	next          int
	f             *os.File
	h             hash.Hash
}

type simReceipt struct {
	id, name, path, sha string
	size                int64
}

type simReceiver struct {
	t             *testing.T
	client        *sendsim.Client
	dir           string
	cur           *simCurrent
	receipts      []simReceipt
	errors        []sendproto.Error
	cancels       []sendproto.Cancel
	autoAck       bool
	forceMismatch bool
	failNext      bool
	debug         func() string
}

func newSimReceiver(t *testing.T, c *sendsim.Client, dir string) *simReceiver {
	return &simReceiver{t: t, client: c, dir: dir, autoAck: true}
}

func (r *simReceiver) abortCurrent() {
	if r.cur == nil {
		return
	}
	_ = r.cur.f.Close()
	_ = os.Remove(r.cur.tmp)
	r.cur = nil
}

func uniqueSimName(dir, name string) (string, error) {
	if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
		return name, nil
	}
	stem, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		stem, ext = name[:i], name[i:]
	}
	for n := 1; n < 1000; n++ {
		cand := fmt.Sprintf("%s(%d)%s", stem, n, ext)
		if _, err := os.Lstat(filepath.Join(dir, cand)); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", errors.New("could not allocate sim filename")
}

func (r *simReceiver) handle(ev sendsim.Event) {
	r.t.Helper()
	switch ev.Type {
	case "file_begin":
		if r.cur != nil {
			r.t.Fatalf("simultaneous file_begin %q while %q current", ev.Begin.ID, r.cur.id)
		}
		name, ae := filename.Sanitize(ev.Begin.Name)
		if ae != nil || name != ev.Begin.Name || ev.Begin.Size < 0 {
			r.abortCurrent()
			_ = r.client.SendError(ev.Begin.ID, "INVALID_NAME", "sim receiver rejected name")
			return
		}
		f, err := os.CreateTemp(r.dir, ".vaprasim-part-*")
		if err != nil {
			r.t.Fatal(err)
		}
		r.cur = &simCurrent{id: ev.Begin.ID, name: name, tmp: f.Name(), size: ev.Begin.Size, f: f, h: sha256.New()}
	case "chunk":
		if r.cur == nil || ev.Chunk.ID != r.cur.id {
			r.t.Fatalf("chunk for unexpected file: %+v current=%+v", ev.Chunk, r.cur)
		}
		want := int64(sendproto.ChunkSize)
		if rem := r.cur.size - r.cur.written; rem < want {
			want = rem
		}
		if ev.Chunk.Index != r.cur.next || int64(len(ev.Data)) != want {
			r.abortCurrent()
			_ = r.client.SendError(ev.Chunk.ID, "CHUNK_INVALID", "sim receiver rejected chunk geometry")
			return
		}
		if _, err := r.cur.f.Write(ev.Data); err != nil {
			r.t.Fatal(err)
		}
		_, _ = r.cur.h.Write(ev.Data)
		r.cur.written += int64(len(ev.Data))
		r.cur.next++
	case "file_end":
		if r.cur == nil || ev.End.ID != r.cur.id {
			r.t.Fatalf("file_end for unexpected id %q", ev.End.ID)
		}
		digest := hex.EncodeToString(r.cur.h.Sum(nil))
		failThis := r.forceMismatch || r.failNext
		r.failNext = false
		if r.cur.written != r.cur.size || digest != ev.End.SHA256 || failThis {
			id := r.cur.id
			r.abortCurrent()
			_ = r.client.SendError(id, "CHECKSUM_MISMATCH", "sim receiver verified a mismatch")
			return
		}
		if r.cur.f.Close() != nil {
			r.t.Fatal("close sim temp")
		}
		saved, err := uniqueSimName(r.dir, r.cur.name)
		if err != nil {
			r.t.Fatal(err)
		}
		dest := filepath.Join(r.dir, saved)
		if err := os.Rename(r.cur.tmp, dest); err != nil {
			r.t.Fatal(err)
		}
		id, size := r.cur.id, r.cur.size
		r.receipts = append(r.receipts, simReceipt{id: id, name: saved, path: dest, sha: digest, size: size})
		r.cur = nil
		if r.autoAck {
			if err := r.client.Ack(sendproto.FileAck{Type: "file_ack", ID: id, SavedName: saved, SavedPath: dest, Size: size, SHA256: digest}); err != nil {
				r.t.Fatal(err)
			}
		}
	case "cancel":
		if r.cur != nil && ev.Cancel.ID == r.cur.id {
			id := r.cur.id
			r.abortCurrent()
			_ = r.client.CancelAck(id)
		}
		r.cancels = append(r.cancels, ev.Cancel)
	case "error":
		if r.cur != nil && ev.Error.ID == r.cur.id {
			r.abortCurrent()
		}
		r.errors = append(r.errors, ev.Error)
	case "cancel_ack":
		if r.cur != nil && ev.Control.ID == r.cur.id {
			r.abortCurrent()
		}
	default:
		r.t.Fatalf("unknown sim event type %q", ev.Type)
	}
}

func (r *simReceiver) collect(t *testing.T, timeout time.Duration, stop func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !stop() {
		remain := time.Until(deadline)
		if remain <= 0 {
			extra := ""
			if r.debug != nil {
				extra = " debug=" + r.debug()
			}
			r.t.Fatalf("sim receiver timeout; cur=%+v receipts=%d errors=%d cancels=%v%s", r.cur, len(r.receipts), len(r.errors), r.cancels, extra)
		}
		select {
		case ev, ok := <-r.client.Events():
			if !ok {
				r.t.Fatalf("sim phone connection closed early: %v", r.client.ReadError())
			}
			r.handle(ev)
		case <-time.After(50 * time.Millisecond):
			// Re-evaluate the stop condition even when no further events arrive.
		}
	}
}

func digestOfFile(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestSendWrongAndEmptyTokenRejectedWithoutLeak(t *testing.T) {
	srv, logs := startTestSend(t, 1<<20)
	for _, tok := range []string{"", "wrong-token-value"} {
		_, err := sendsim.Dial("127.0.0.1:"+fmt.Sprint(srv.Port()), tok, "bad phone")
		var re *sendsim.RemoteError
		if !errors.As(err, &re) || re.Code != "TOKEN_INVALID" {
			t.Fatalf("token %q error=%v want TOKEN_INVALID", tok, err)
		}
	}
	if strings.Contains(logs.String(), srv.Pairing().Token) || strings.Contains(logs.String(), "wrong-token-value") {
		t.Fatal("send log leaked token")
	}
	if !strings.Contains(logs.String(), "send event=auth_rejected") {
		t.Fatal("missing sanitized auth rejection event")
	}
	// Correct token still works after rejected attempts.
	c := dialTest(t, srv)
	waitSnap(t, srv, 3*time.Second, func(sn Snapshot) bool { return sn.Connected })
	_ = c
}

func TestSendOnePhoneBusyAndReconnect(t *testing.T) {
	srv, _ := startTestSend(t, 1<<20)
	c1 := dialTest(t, srv)
	if _, err := sendsim.Dial("127.0.0.1:"+fmt.Sprint(srv.Port()), srv.Pairing().Token, "second"); err == nil {
		t.Fatal("second phone unexpectedly connected")
	} else {
		var re *sendsim.RemoteError
		if !errors.As(err, &re) || re.Code != "PHONE_BUSY" {
			t.Fatalf("second phone error=%v want PHONE_BUSY", err)
		}
	}
	_ = c1.Close()
	waitSnap(t, srv, 3*time.Second, func(sn Snapshot) bool { return !sn.Connected })
	c2 := dialTest(t, srv)
	waitSnap(t, srv, 3*time.Second, func(sn Snapshot) bool { return sn.Connected })
	_ = c2
}

func TestSendSmallMultiChunkZeroDuplicateAndUnicode(t *testing.T) {
	srv, _ := startTestSend(t, 64<<20)
	srcA := t.TempDir()
	srcB := t.TempDir()
	big := make([]byte, int(sendproto.ChunkSize)+137)
	for i := range big {
		big[i] = byte((i*31 + 5) % 251)
	}
	fileA := filepath.Join(srcA, "receiver-test-报告.bin")
	fileB := filepath.Join(srcB, "receiver-test-报告.bin")
	if err := os.WriteFile(fileA, big, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("second same name"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	zero := filepath.Join(srcA, "empty.dat")
	if err := os.WriteFile(zero, nil, 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{fileA, fileB, zero})
	snap := srv.Snapshot()
	if len(snap.Items) != 3 || snap.Items[0].State != "queued" {
		t.Fatalf("enqueue snapshot=%+v", snap.Items)
	}
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, dir)
	r.debug = func() string { return fmt.Sprintf("snapshot=%+v", srv.Snapshot()) }
	r.collect(t, 8*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 3 && allFinal(sn.Items) })
	if len(r.receipts) != 3 {
		t.Fatalf("receipts=%d", len(r.receipts))
	}
	gotNames := []string{r.receipts[0].name, r.receipts[1].name, r.receipts[2].name}
	want := []string{"receiver-test-报告.bin", "receiver-test-报告(1).bin", "empty.dat"}
	for i := range want {
		if gotNames[i] != want[i] {
			t.Fatalf("saved name %d=%q want %q", i, gotNames[i], want[i])
		}
	}
	if !bytes.Equal(mustRead(r.t, filepath.Join(dir, gotNames[0])), big) {
		t.Fatal("multi-chunk bytes differ")
	}
	if got := mustRead(t, filepath.Join(dir, gotNames[1])); string(got) != "second same name" {
		t.Fatal("duplicate did not keep separate second bytes")
	}
	snap = srv.Snapshot()
	for i, it := range snap.Items {
		if it.State != "done" || it.SHA256 != r.receipts[i].sha || it.SavedName != gotNames[i] || it.SavedPath != r.receipts[i].path {
			t.Fatalf("item %d receipt mismatch: %+v vs %+v", i, it, r.receipts[i])
		}
	}
}

func allFinal(items []Item) bool {
	for _, it := range items {
		if it.State != "done" && it.State != "failed" && it.State != "canceled" {
			return false
		}
	}
	return true
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEnqueueInvalidNameAndMissingFileAreVisibleFailures(t *testing.T) {
	srv, _ := startTestSend(t, 1<<20)
	dir := t.TempDir()
	srv.EnqueuePaths([]string{filepath.Join(dir, "CON"), filepath.Join(dir, "missing.txt"), dir})
	snap := srv.Snapshot()
	if len(snap.Items) != 3 {
		t.Fatalf("items=%+v", snap.Items)
	}
	if snap.Items[0].State != "failed" || snap.Items[0].ErrorCode != "INVALID_NAME" || snap.Items[1].ErrorCode != "FILE_NOT_FOUND" {
		t.Fatalf("invalid queue failures=%+v", snap.Items)
	}
	if snap.Items[2].Kind != "folder" || snap.Items[2].State == "failed" {
		t.Fatalf("directory should become a queued folder ZIP job, not NOT_A_FILE: %+v", snap.Items[2])
	}
}

var _ = context.Background
var _ = digestOfFile
