//go:build browser

package server

import (
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"vapralan/internal/remote"
)

func TestBrowserLocalSettingsDirectoryThenRemoteMode(t *testing.T) {
	e := newTestEnv(t, 1<<30)
	oldRoot := e.root
	relay := remote.NewRelay(&syncTestBuffer{})
	relayTLS := httptest.NewTLSServer(relay.Handler())
	t.Cleanup(relayTLS.Close)
	t.Cleanup(relay.Close)
	t.Cleanup(e.app.Close)
	localHTTP := httptest.NewServer(e.app)
	t.Cleanup(localHTTP.Close)
	ctx := browserContext(t)
	localURL := localHTTP.URL + "/local/" + testToken
	if err := chromedp.Do(ctx, chromedp.Navigate(localURL), chromedp.WaitReady(chromedp.CSS("#directory-form"))); err != nil {
		t.Fatalf("open local settings page: %v", err)
	}

	quickCount, err := chromedp.Run(ctx, chromedp.Evaluate[int]("document.querySelectorAll('.quick-dir').length"))
	if err != nil || quickCount < 3 {
		t.Fatalf("common directory shortcuts count=%d err=%v", quickCount, err)
	}
	newRoot := filepath.Join(t.TempDir(), "browser chosen", "saved here")
	if _, err := chromedp.Run(ctx, chromedp.SetValue("#save-dir", newRoot)); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Click("#directory-form button[type=submit]", chromedp.NodeVisible)); err != nil {
		t.Fatalf("click directory submit: %v", err)
	}
	if !waitForServerCondition(t, 20*time.Second, func() bool { return e.app.manager.ActiveStorage().RootPath() == newRoot }) {
		t.Fatalf("browser directory setting did not switch manager root: %q", e.app.manager.ActiveStorage().RootPath())
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(localURL), chromedp.WaitReady(chromedp.CSS("#directory-form"))); err != nil {
		t.Fatalf("reload local page after directory switch: %v", err)
	}
	gotDir, err := chromedp.Run(ctx, chromedp.Evaluate[string]("document.getElementById('current-directory').textContent"))
	if err != nil || gotDir != newRoot {
		t.Fatalf("local page does not show new absolute directory: got=%q want=%q err=%v", gotDir, newRoot, err)
	}

	// Invalid manual input is refused by the browser UI without changing config.
	if _, err := chromedp.Run(ctx, chromedp.SetValue("#save-dir", "relative\\not-absolute")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Click("#directory-form button[type=submit]", chromedp.NodeVisible)); err != nil {
		t.Fatal(err)
	}
	badMsgJS := "document.getElementById('directory-message') && document.getElementById('directory-message').dataset.kind === 'error' && document.getElementById('directory-message').textContent.includes('绝对路径')"
	if _, err := chromedp.Run(ctx, chromedp.Poll[bool](badMsgJS, chromedp.WithPollingInterval(50*time.Millisecond), chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		t.Fatalf("invalid relative directory error not shown: %v", err)
	}
	if e.app.manager.ActiveStorage().RootPath() != newRoot {
		t.Fatal("rejected browser directory changed the active root")
	}

	// Use the local UI to select remote mode with a TLS relay and private CA.
	caFile := filepath.Join(t.TempDir(), "relay-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: relayTLS.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.SetValue("#remote-relay", relayTLS.URL)); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.SetValue("#remote-ca", caFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool]("(function(){ var r=document.querySelector('#mode-form input[value=remote]'); r.click(); return r.checked; })()")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Click("#mode-form button[type=submit]", chromedp.NodeVisible)); err != nil {
		t.Fatal(err)
	}
	if !waitForServerCondition(t, 20*time.Second, func() bool { return strings.HasPrefix(e.app.ActiveUploadURL(), relayTLS.URL+"/remote/") }) {
		t.Fatalf("local UI did not switch to remote mode; active URL prefix=%q", e.app.ActiveUploadURL())
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(localURL), chromedp.WaitReady(chromedp.CSS("#mode-form"))); err != nil {
		t.Fatalf("reload local page in remote mode: %v", err)
	}
	gotMode, err := chromedp.Run(ctx, chromedp.Evaluate[string]("document.body.dataset.mode"))
	if err != nil || gotMode != "remote" {
		t.Fatalf("local page does not show remote mode: %q err=%v", gotMode, err)
	}
	// Changing the relay while already remote is explicitly refused by the server.
	if _, err := chromedp.Run(ctx, chromedp.SetValue("#remote-relay", "https://different.example.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Click("#mode-form button[type=submit]", chromedp.NodeVisible)); err != nil {
		t.Fatal(err)
	}
	lockedJS := "document.getElementById('mode-message') && document.getElementById('mode-message').dataset.kind === 'error' && document.getElementById('mode-message').textContent.includes('先切换回局域网')"
	if _, err := chromedp.Run(ctx, chromedp.Poll[bool](lockedJS, chromedp.WithPollingInterval(50*time.Millisecond), chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		t.Fatalf("remote config lock error not shown: %v", err)
	}

	// Switch back to LAN using the same UI; existing delivery must return.
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool]("(function(){ var r=document.querySelector('#mode-form input[value=lan]'); r.click(); return r.checked; })()")); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Click("#mode-form button[type=submit]", chromedp.NodeVisible)); err != nil {
		t.Fatal(err)
	}
	if !waitForServerCondition(t, 20*time.Second, func() bool { return e.app.ActiveUploadURL() == e.app.UploadURL() }) {
		t.Fatal("local UI did not switch back to LAN")
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(localURL), chromedp.WaitReady(chromedp.CSS("#mode-form"))); err != nil {
		t.Fatalf("reload local page in LAN mode: %v", err)
	}
	gotLAN, err := chromedp.Run(ctx, chromedp.Evaluate[string]("document.body.dataset.mode"))
	if err != nil || gotLAN != "lan" {
		t.Fatalf("local page does not show LAN mode: %q err=%v", gotLAN, err)
	}
	if e.request(t, "GET", e.uploadPath(), nil, "192.168.1.77:12345").Code != 200 {
		t.Fatal("LAN upload page unavailable after UI switch back")
	}
	if e.app.manager.ActiveStorage().RootPath() != newRoot {
		t.Fatal("directory selection was lost across mode switches")
	}
	_ = oldRoot
}

func waitForServerCondition(t *testing.T, timeout time.Duration, condition func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(30 * time.Millisecond)
	}
	return condition()
}
