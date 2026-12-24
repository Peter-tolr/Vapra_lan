//go:build windows

package sendui

import (
	"fmt"
	"time"

	"vapralan/internal/sendpc"
)

// refresh is the single repaint scheduler for both the integrated and the
// send-only window. It does no work while the window is hidden and compares a
// small state signature before asking Windows to repaint. Progress repaints are
// time-throttled; terminal and connection transitions bypass that throttle.
func (u *sendUI) refresh(force bool) {
	if u == nil || u.hwnd == 0 || !u.visible || u.srv == nil {
		return
	}
	snap := u.srv.Snapshot()
	var info UploadInfo
	if u.upload != nil {
		info = u.upload()
	}
	infoSig := uploadInfoSignature(info)
	if u.upload == nil {
		infoSig = ""
	}
	sig := fmt.Sprintf("%d|%s", snap.Version, infoSig)
	if !force && sig == u.lastRefreshSig {
		return
	}
	urgent := force || u.lastRefreshSig == "" || infoSig != u.lastUploadSig || connectionKey(snap) != u.lastConnKey
	if !urgent && snapshotNeedsImmediatePaint(u.lastStates, snap) {
		urgent = true
	}
	now := time.Now()
	if !urgent && !u.lastInvalidated.IsZero() && now.Sub(u.lastInvalidated) < 110*time.Millisecond {
		return
	}
	u.lastRefreshSig = sig
	u.lastUploadSig = infoSig
	u.lastStates = snapshotItemStates(snap)
	u.lastConnKey = connectionKey(snap)
	u.lastInvalidated = now
	u.stateUpdateCount++
	u.invalidate()
}

func uploadInfoSignature(info UploadInfo) string {
	qr := info.QR != nil
	return fmt.Sprintf("%t|%t|%s|%s|%s|%s", info.Ready, qr, info.URL, info.LocalURL, info.Dir, info.Mode)
}

func connectionKey(snap sendpc.Snapshot) string {
	return fmt.Sprintf("%t|%s|%s", snap.Connected, snap.Device, snap.Remote)
}

func snapshotItemStates(snap sendpc.Snapshot) map[string]string {
	out := make(map[string]string, len(snap.Items))
	for _, it := range snap.Items {
		out[it.ID] = it.State
	}
	return out
}

func snapshotNeedsImmediatePaint(prev map[string]string, snap sendpc.Snapshot) bool {
	if prev == nil || len(prev) != len(snap.Items) {
		return true
	}
	for _, it := range snap.Items {
		old, ok := prev[it.ID]
		if !ok {
			return true
		}
		if old == it.State {
			continue
		}
		switch it.State {
		case "packing", "done", "failed", "canceled", "verifying", "waiting", "canceling":
			return true
		}
	}
	return false
}
