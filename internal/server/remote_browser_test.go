//go:build browser

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"vapralan/internal/remote"
	"vapralan/internal/upload"
)

func TestBrowserRemoteEncryptedMultiChunkUpload(t *testing.T) {
	e := newTestEnv(t, 1<<30)
	relayLogs := &syncTestBuffer{}
	relay := remote.NewRelay(relayLogs)
	ts := httptest.NewTLSServer(relay.Handler())
	t.Cleanup(ts.Close)
	t.Cleanup(relay.Close)
	t.Cleanup(e.app.Close)
	caFile := filepath.Join(t.TempDir(), "relay-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.app.SetTransportMode("remote", ts.URL, caFile); err != nil {
		t.Fatalf("set remote mode: %v", err)
	}
	remoteURL := e.app.RemoteURL()
	if remoteURL == "" {
		t.Fatal("remote URL missing after mode switch")
	}
	ctx := browserContextExtra(t, chromedp.Flag("ignore-certificate-errors", true))
	if err := chromedp.Do(ctx,
		chromedp.Navigate(remoteURL),
		chromedp.WaitReady(chromedp.CSS("#file-input")),
		chromedp.WaitReady(chromedp.CSS("#remote-status[data-kind=ok]")),
	); err != nil {
		t.Fatalf("open remote encrypted page: %v", err)
	}
	if _, err := chromedp.Run(ctx, chromedp.EmulateViewport(390, 844)); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	big := make([]byte, int(upload.ChunkSize)+137)
	for i := range big {
		big[i] = byte((i*17 + 5) % 251)
	}
	const payloadMarker = "BROWSER_REMOTE_E2E_MARKER_91acd_"
	copy(big[upload.ChunkSize-96:], payloadMarker)
	files := []struct {
		name string
		data []byte
	}{
		{"remote small.txt", []byte("browser remote encrypted\n")},
		{"remote big.bin", big},
		{"remote empty.dat", nil},
	}
	paths := make([]string, 0, len(files))
	for i := range files {
		p := filepath.Join(dir, files[i].name)
		if err := os.WriteFile(p, files[i].data, 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	if _, err := chromedp.Run(ctx, chromedp.SetUploadFiles(chromedp.CSS("#file-input"), paths)); err != nil {
		t.Fatalf("set remote files: %v", err)
	}
	if err := waitBrowserState(ctx, "window.VapraLan.getItems().length === 3 && window.VapraLan.getItems().every(function (i) { return i.state === 'done'; })", 120*time.Second); err != nil {
		items, _ := browserItems(ctx)
		states := make([]string, 0, len(items))
		for _, it := range items {
			states = append(states, it.State+":"+it.ErrorCode)
		}
		t.Fatalf("remote browser uploads did not finish: %v states=%v status=%s", err, states, remoteStatusText(ctx))
	}
	items, err := browserItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != len(files) {
		t.Fatalf("remote items=%d want %d", len(items), len(files))
	}
	for i, file := range files {
		it := items[i]
		if it.State != "done" || it.Receipt == nil || it.ChecksumResets != 0 {
			t.Fatalf("remote file %d incomplete: %+v", i, it)
		}
		sum := sha256.Sum256(file.data)
		wantDigest := hex.EncodeToString(sum[:])
		if it.Receipt.SHA256 != wantDigest || it.DigestHex != wantDigest {
			t.Fatalf("remote file %d digest mismatch", i)
		}
		if it.Receipt.Path != filepath.Join(e.root, file.name) || !filepath.IsAbs(it.Receipt.Path) {
			t.Fatalf("remote receipt path=%q want under %q", it.Receipt.Path, e.root)
		}
		got, err := os.ReadFile(it.Receipt.Path)
		if err != nil || !bytes.Equal(got, file.data) {
			t.Fatalf("remote file %d saved bytes differ: %v", i, err)
		}
	}
	if items[1].TotalChunks != 2 || items[2].TotalChunks != 0 {
		t.Fatalf("remote chunk counts: big=%d empty=%d", items[1].TotalChunks, items[2].TotalChunks)
	}
	ui, err := chromedp.Run(ctx, chromedp.Evaluate[struct {
		Connected bool   `json:"connected"`
		Status    string `json:"status"`
		Overflow  bool   `json:"overflow"`
	}](`({
		connected: !!(window.VapraRemoteTransport && window.VapraRemoteTransport.getConnected()),
		status: document.getElementById('remote-status').textContent,
		overflow: document.documentElement.scrollWidth > window.innerWidth
	})`))
	if err != nil {
		t.Fatal(err)
	}
	if !ui.Connected || !strings.Contains(ui.Status, "端到端加密") || ui.Overflow {
		t.Fatalf("remote UI state connected=%v overflow=%v status=%q", ui.Connected, ui.Overflow, ui.Status)
	}

	// Stop the agent before reading shared logs. Switching back to LAN is the
	// same path used by the local settings page.
	if err := e.app.SetTransportMode("lan", "", ""); err != nil {
		t.Fatal(err)
	}
	logs := relayLogs.String()
	if strings.Contains(logs, payloadMarker) || strings.Contains(logs, e.token) || strings.Contains(logs, items[1].Receipt.SHA256) {
		t.Fatal("relay log leaked payload bytes, digest or token during browser upload")
	}
	if !strings.Contains(logs, "relay paired") {
		t.Fatalf("relay logs do not contain pairing metadata: %s", logs)
	}
}

func remoteStatusText(ctx context.Context) string {
	text, _ := chromedp.Run(ctx, chromedp.Evaluate[string]("document.getElementById('remote-status') ? document.getElementById('remote-status').textContent : 'no-status'"))
	return text
}
