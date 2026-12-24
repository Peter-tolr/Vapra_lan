package sendpc

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vapralan/internal/sendproto"
)

func TestSendPCancelDoesNotBlockNextFile(t *testing.T) {
	srv, _ := startTestSend(t, 128<<20)
	dir := t.TempDir()
	src := filepath.Join(dir, "cancel-src.bin")
	first := bytes.Repeat([]byte("0123456789abcdef"), (24<<20)/16) // 24 MiB
	if err := os.WriteFile(src, first, 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "after-cancel.txt")
	if err := os.WriteFile(other, []byte("next file should still arrive"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{src, other})
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, t.TempDir())
	r.collect(t, 20*time.Second, func() bool { return r.cur != nil && r.cur.written >= int64(sendproto.ChunkSize) })
	id := srv.Snapshot().Items[0].ID
	srv.Cancel(id)
	r.collect(t, 30*time.Second, func() bool { sn := srv.Snapshot(); return allFinal(sn.Items) })
	snap := srv.Snapshot()
	if snap.Items[0].State != "canceled" || snap.Items[0].ErrorCode != "CANCELED" {
		t.Fatalf("first after PC cancel=%+v", snap.Items[0])
	}
	if snap.Items[1].State != "done" {
		t.Fatalf("next file blocked by cancellation: %+v", snap.Items[1])
	}
	if strings.Contains(cancelLog(srv), srv.Pairing().Token) {
		t.Fatal("token leaked after cancel")
	}
}

func cancelLog(s *Server) string {
	if s.log == nil {
		return ""
	}
	if l, ok := s.log.(*lockedLog); ok {
		return l.String()
	}
	return ""
}

func TestSendPhoneCancelStopsCurrentAndContinues(t *testing.T) {
	srv, _ := startTestSend(t, 128<<20)
	dir := t.TempDir()
	src := filepath.Join(dir, "phone-cancel.bin")
	first := bytes.Repeat([]byte("abcdefghABCDEFGH"), (24<<20)/16)
	if err := os.WriteFile(src, first, 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "after-phone-cancel.txt")
	if err := os.WriteFile(other, []byte("arrived after phone cancel"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{src, other})
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, t.TempDir())
	r.collect(t, 20*time.Second, func() bool { return r.cur != nil && r.cur.written >= int64(sendproto.ChunkSize) })
	id := srv.Snapshot().Items[0].ID
	if err := c.Cancel(id, "user cancelled on phone"); err != nil {
		t.Fatal(err)
	}
	r.collect(t, 30*time.Second, func() bool { sn := srv.Snapshot(); return allFinal(sn.Items) })
	snap := srv.Snapshot()
	if snap.Items[0].State != "canceled" || snap.Items[1].State != "done" {
		t.Fatalf("phone cancel states=%+v", snap.Items)
	}
	if r.cur != nil {
		t.Fatal("cancelled phone temp was not cleaned")
	}
}

func TestSendDisconnectReconnectResendsCurrentFile(t *testing.T) {
	srv, _ := startTestSend(t, 128<<20)
	dir := t.TempDir()
	src := filepath.Join(dir, "disconnect-resend.bin")
	data := make([]byte, int(sendproto.ChunkSize)*2+333)
	for i := range data {
		data[i] = byte((i*13 + 9) % 251)
	}
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{src})
	c1 := dialTest(t, srv)
	r1 := newSimReceiver(t, c1, t.TempDir())
	r1.collect(t, 20*time.Second, func() bool { return r1.cur != nil && r1.cur.written >= int64(sendproto.ChunkSize) })
	_ = c1.Close()
	r1.abortCurrent() // phone removes its partial temp on socket loss
	waitSnap(t, srv, 10*time.Second, func(sn Snapshot) bool {
		return !sn.Connected && len(sn.Items) == 1 && sn.Items[0].State == "waiting"
	})
	c2 := dialTest(t, srv)
	r2 := newSimReceiver(t, c2, t.TempDir())
	r2.collect(t, 40*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 1 && sn.Items[0].State == "done" })
	receipt := r2.receipts[0]
	if receipt.size != int64(len(data)) || receipt.sha != srv.Snapshot().Items[0].SHA256 {
		t.Fatalf("resend receipt=%+v", receipt)
	}
	if got := mustRead(t, receipt.path); !bytes.Equal(got, data) {
		t.Fatal("resend bytes differ after reconnect")
	}
}

func TestSendFailureDoesNotBlockQueueAndBothRetriesWork(t *testing.T) {
	srv, _ := startTestSend(t, 16<<20)
	dir := t.TempDir()
	one := filepath.Join(dir, "retry-one.txt")
	two := filepath.Join(dir, "next-ok.txt")
	if err := os.WriteFile(one, []byte("retry one payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(two, []byte("next file succeeds after a failure"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{one, two})
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, t.TempDir())
	r.failNext = true
	r.collect(t, 20*time.Second, func() bool { sn := srv.Snapshot(); return allFinal(sn.Items) })
	snap := srv.Snapshot()
	if snap.Items[0].State != "failed" || snap.Items[0].ErrorCode != "CHECKSUM_MISMATCH" {
		t.Fatalf("first failure state=%+v", snap.Items[0])
	}
	if snap.Items[1].State != "done" {
		t.Fatalf("second file was blocked by first failure: %+v", snap.Items[1])
	}
	// PC-side Retry requeues just the failed file.
	srv.Retry(snap.Items[0].ID)
	r.collect(t, 20*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 2 && sn.Items[0].State == "done" })
	// Phone-side Retry asks PC to resend a failed new item.
	three := filepath.Join(dir, "phone-retry.txt")
	if err := os.WriteFile(three, []byte("phone requested retry"), 0600); err != nil {
		t.Fatal(err)
	}
	r.failNext = true
	srv.EnqueuePaths([]string{three})
	r.collect(t, 20*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 3 && sn.Items[2].State == "failed" })
	if err := c.Retry(srv.Snapshot().Items[2].ID); err != nil {
		t.Fatal(err)
	}
	r.collect(t, 20*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 3 && sn.Items[2].State == "done" })
	if len(r.receipts) != 3 {
		t.Fatalf("final receipt count=%d", len(r.receipts))
	}
}

type fakeTCPAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c fakeTCPAddrConn) RemoteAddr() net.Addr { return c.remote }

type rawAddr string

func (a rawAddr) Network() string { return "tcp4" }
func (a rawAddr) String() string  { return string(a) }

func TestSendSourceBoundaryRejectsNonPrivateBeforeProtocol(t *testing.T) {
	srv, logs := startTestSend(t, 1<<20)
	for _, addr := range []string{"8.8.8.8:4000", "100.64.1.2:4000", "169.254.1.2:4000", "[2001:db8::1]:4000"} {
		clientSide, serverSide := net.Pipe()
		fake := fakeTCPAddrConn{Conn: serverSide, remote: rawAddr(addr)}
		done := make(chan struct{})
		go func() { defer close(done); srv.handleConn(fake) }()
		_ = clientSide.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 1)
		if n, err := clientSide.Read(buf); err == nil || n != 0 {
			t.Fatalf("non-private %s unexpectedly got protocol bytes (n=%d err=%v)", addr, n, err)
		}
		_ = clientSide.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("source rejection did not close %s", addr)
		}
	}
	if !strings.Contains(logs.String(), "event=source_rejected") {
		t.Fatal("source rejection events were not logged")
	}
	if !strings.Contains(srv.ln.Addr().String(), ":") {
		t.Fatal("listener has no tcp4 address")
	}
}
