//go:build windows

package sendui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vapralan/internal/qr"
	"vapralan/internal/sendpc"
	"vapralan/internal/token"
)

func TestIntegratedWindowNarrowStackedQRBitmap(t *testing.T) {
	tok, _ := token.Generate()
	srv, err := sendpc.Start(sendpc.Config{Port: 0, Host: "192.0.2.1", PCName: "Narrow Stacked Acceptance", MaxFileBytes: 1 << 30, Token: tok})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	uploadURL := "http://192.0.2.1:18080/u/" + tok
	code, err := qr.Generate(uploadURL)
	if err != nil {
		t.Fatal(err)
	}
	img, err := RenderIntegratedImageSize(srv, UploadInfo{Ready: true, URL: uploadURL, LocalURL: "http://127.0.0.1:18080/local/" + tok, QR: &code, Dir: "C:/VapraNarrow", Mode: "lan"}, 800, 1200, 1)
	if err != nil {
		t.Fatal(err)
	}
	// At width 800 the cards are stacked below the top bar and 44px drop
	// row: upload QR starts at y=200, send below by card height 420 + gap 12.
	uploadCrop := img.SubImage(image.Rect(28, 196, 336, 504))
	sendCrop := img.SubImage(image.Rect(28, 628, 336, 936))
	gotUp, errUp := tryDecodeImageQR(uploadCrop)
	gotSend, errSend := tryDecodeImageQR(sendCrop)
	if errUp != nil || errSend != nil || gotUp != uploadURL || gotSend != srv.Pairing().URI {
		p := filepath.Join(os.TempDir(), "vapra-narrow-qr-failure.png")
		if f, e := os.Create(p); e == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
		t.Fatalf("narrow stacked QR mismatch: upErr=%v sendErr=%v uploadMatrix=%d sendMatrix=%d saved=%s", errUp, errSend, len(code.Matrix), len(srv.QR().Matrix), p)
	}
	if !strings.Contains(srv.Pairing().URI, "vapralan://pair?v=1&") {
		t.Fatal("unexpected pair URI")
	}
}

func TestRepaintPolicyImmediateTerminalAndThrottlePrimitives(t *testing.T) {
	prev := map[string]string{"a": "sending"}
	snap := sendpc.Snapshot{Version: 1, Items: []sendpc.Item{{ID: "a", State: "sending"}}}
	if snapshotNeedsImmediatePaint(prev, snap) {
		t.Fatal("progress-only update should stay on the throttled path")
	}
	for _, state := range []string{"packing", "done", "failed", "canceled", "verifying", "waiting"} {
		snap.Items[0].State = state
		if !snapshotNeedsImmediatePaint(prev, snap) {
			t.Fatalf("state %q should paint without waiting for the progress throttle", state)
		}
	}
	if snapshotNeedsImmediatePaint(nil, sendpc.Snapshot{}) != true {
		t.Fatal("first snapshot must paint")
	}
}

func TestRefreshSkipsWorkWhileHiddenAndOnlyInvalidatesOnChange(t *testing.T) {
	tok, _ := token.Generate()
	srv, err := sendpc.Start(sendpc.Config{Port: 0, Host: "192.0.2.1", PCName: "Repaint Policy",
		MaxFileBytes: 1 << 30, Token: tok})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	u := &sendUI{srv: srv, hwnd: 1, visible: false}
	u.refresh(true)
	if u.stateUpdateCount != 0 {
		t.Fatal("hidden window must not request a repaint")
	}
	u.visible = true
	u.refresh(true)
	if u.stateUpdateCount != 1 {
		t.Fatalf("initial visible refresh scheduled=%d want 1", u.stateUpdateCount)
	}
	u.refresh(false)
	if u.stateUpdateCount != 1 {
		t.Fatal("unchanged visible state must not request another repaint")
	}
	file := filepath.Join(t.TempDir(), "queue-item.bin")
	if err := os.WriteFile(file, []byte("repaint"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{file})
	u.refresh(false)
	if u.stateUpdateCount != 2 {
		t.Fatalf("new queue state should invalidate immediately, scheduled=%d", u.stateUpdateCount)
	}
	u.visible = false
	if err := os.WriteFile(filepath.Join(filepath.Dir(file), "second.bin"), []byte("hidden"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{file})
	u.refresh(false)
	if u.stateUpdateCount != 2 {
		t.Fatal("hidden window must not schedule repaint for a changed server snapshot")
	}
}
