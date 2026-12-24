//go:build browser

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vapralan/internal/upload"

	"github.com/chromedp/chromedp"
)

func findBrowser(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	t.Skip("SKIP: 没有找到 Edge 或 Chrome 可执行文件，浏览器验收无法运行")
	return ""
}

func browserContext(t *testing.T) context.Context {
	t.Helper()
	return browserContextExtra(t)
}

func browserContextExtra(t *testing.T, extra ...chromedp.ExecAllocatorOption) context.Context {
	t.Helper()
	exe := findBrowser(t)
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(exe), chromedp.Headless, chromedp.UserDataDir(t.TempDir()),
		chromedp.WindowSize(390, 844), chromedp.Flag("no-first-run", true),
		chromedp.Flag("disable-gpu", true), chromedp.Flag("hide-scrollbars", true),
	)
	opts = append(opts, extra...)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	t.Cleanup(func() { cancelCtx(); cancelAlloc() })
	return ctx
}

type browserUploadUI struct {
	Title         string   `json:"title"`
	Inputs        int      `json:"inputs"`
	InlineStyles  int      `json:"inlineStyles"`
	StyledNodes   int      `json:"styledNodes"`
	InlineScripts int      `json:"inlineScripts"`
	Overflow      bool     `json:"overflow"`
	Fits          bool     `json:"fits"`
	Resources     []string `json:"resources"`
	FaviconData   bool     `json:"faviconData"`
	StyleSheets   int      `json:"styleSheets"`
	CSSApplied    bool     `json:"cssApplied"`
}

type browserLocalUI struct {
	SVGs         int  `json:"svgs"`
	Rects        int  `json:"rects"`
	InlineStyles int  `json:"inlineStyles"`
	StyledNodes  int  `json:"styledNodes"`
	Overflow     bool `json:"overflow"`
	HasDirectory bool `json:"hasDirectory"`
}

func TestBrowserEmbeddedPagesSmoke(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	ts := httptest.NewServer(e.app)
	defer ts.Close()
	ctx := browserContext(t)

	if err := chromedp.Do(ctx,
		chromedp.Navigate(ts.URL+"/u/"+testToken),
		chromedp.WaitReady(chromedp.CSS("#file-input")),
	); err != nil {
		t.Fatalf("could not open upload page: %v", err)
	}
	if _, err := chromedp.Run(ctx, chromedp.EmulateViewport(390, 844)); err != nil {
		t.Fatalf("could not emulate viewport: %v", err)
	}
	uploadExpr := `({
		title: document.title,
		inputs: document.querySelectorAll('input[type=file][multiple]').length,
		inlineStyles: document.querySelectorAll('style').length,
		styledNodes: document.querySelectorAll('[style]').length,
		inlineScripts: Array.from(document.scripts).filter(function (s) { return !s.src; }).length,
		overflow: document.documentElement.scrollWidth > window.innerWidth,
		fits: !!(window.VapraLan && window.VapraLan.version === 1),
		resources: performance.getEntriesByType('resource').map(function (r) { return r.name; }),
		faviconData: !!document.querySelector('link[rel~="icon"]') && document.querySelector('link[rel~="icon"]').href.indexOf('data:image/svg+xml') === 0,
		styleSheets: document.styleSheets.length,
		cssApplied: getComputedStyle(document.querySelector('.upload-card')).borderRadius !== '0px'
	})`
	u, err := chromedp.Run(ctx, chromedp.Evaluate[browserUploadUI](uploadExpr))
	if err != nil {
		t.Fatalf("could not inspect upload page: %v", err)
	}
	if u.Inputs != 1 || u.InlineStyles != 0 || u.StyledNodes != 0 || u.InlineScripts != 0 || u.Overflow || !u.Fits || !u.FaviconData || u.StyleSheets == 0 || !u.CSSApplied {
		t.Fatalf("page assertion failed: inputs=%d styles=%d styled=%d inlineScripts=%d overflow=%v fits=%v", u.Inputs, u.InlineStyles, u.StyledNodes, u.InlineScripts, u.Overflow, u.Fits)
	}
	if len(u.Resources) == 0 {
		t.Fatal("no embedded resources loaded")
	}
	for _, resource := range u.Resources {
		if !strings.HasPrefix(resource, ts.URL+"/") {
			t.Fatalf("external resource loaded: host=%s", resourceHost(resource))
		}
	}
	// The page should issue no requests other than itself, same-origin CSS and deferred JS.
	time.Sleep(200 * time.Millisecond)
	uploadLogs := e.logs.String()
	if strings.Contains(uploadLogs, "status=404") || strings.Contains(uploadLogs, "favicon") {
		t.Fatalf("upload page made a missing or favicon request")
	}
	for _, want := range []string{"route=/u/{token} status=200", "route=/assets/app.css status=200", "route=/assets/app.js status=200"} {
		if !strings.Contains(uploadLogs, want) {
			t.Fatalf("upload page access log missing %q", want)
		}
	}

	e.logs.Reset()
	if err := chromedp.Do(ctx,
		chromedp.Navigate(ts.URL+"/local/"+testToken),
		chromedp.WaitReady(chromedp.CSS("svg")),
	); err != nil {
		t.Fatalf("could not open local page: %v", err)
	}
	localExpr := fmt.Sprintf(`({
		svgs: document.querySelectorAll('svg').length,
		rects: document.querySelectorAll('svg rect').length,
		inlineStyles: document.querySelectorAll('style').length,
		styledNodes: document.querySelectorAll('[style]').length,
		overflow: document.documentElement.scrollWidth > window.innerWidth,
		hasDirectory: document.body.innerText.includes(%q)
	})`, e.root)
	l, err := chromedp.Run(ctx, chromedp.Evaluate[browserLocalUI](localExpr))
	if err != nil {
		t.Fatalf("could not inspect local page: %v", err)
	}
	expectedRects := 1 // white background
	for _, row := range e.app.QR().Matrix {
		for _, dark := range row {
			if dark {
				expectedRects++
			}
		}
	}
	if l.SVGs != 1 || l.Rects != expectedRects || l.InlineStyles != 0 || l.StyledNodes != 0 || l.Overflow || !l.HasDirectory {
		t.Fatalf("local page assertion failed: svgs=%d rects=%d expectedRects=%d styles=%d styled=%d overflow=%v dir=%v", l.SVGs, l.Rects, expectedRects, l.InlineStyles, l.StyledNodes, l.Overflow, l.HasDirectory)
	}
	time.Sleep(200 * time.Millisecond)
	localLogs := e.logs.String()
	if strings.Contains(localLogs, "status=404") || strings.Contains(localLogs, "favicon") {
		t.Fatal("local page made a missing or favicon request")
	}
	if !strings.Contains(localLogs, "route=/local/{token} status=200") || !strings.Contains(localLogs, "route=/assets/app.css status=200") {
		t.Fatal("local page access log missing page or CSS 200")
	}
}

func TestBrowserNoJavaScriptFallback(t *testing.T) {
	e := newTestEnv(t, 1<<20)
	ts := httptest.NewServer(e.app)
	defer ts.Close()
	ctx := browserContextExtra(t, chromedp.Flag("blink-settings", "scriptEnabled=false"))
	if err := chromedp.Do(ctx,
		chromedp.Navigate(ts.URL+"/u/"+testToken),
		chromedp.WaitVisible(chromedp.CSS(".choose-button")),
		chromedp.WaitVisible(chromedp.CSS(".noscript")),
	); err != nil {
		t.Fatalf("no-JavaScript fallback is not visible: %v", err)
	}
	html, err := chromedp.Run(ctx, chromedp.OuterHTML(chromedp.CSS("body")))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "选择文件") || !strings.Contains(html, "需要启用 JavaScript") {
		t.Fatal("no-JavaScript fallback lacks the visible choose label or explicit text")
	}
}

func resourceHost(raw string) string {
	// Only a host is returned for diagnostics; never echo a token-bearing URL.
	rest := raw
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if i := strings.Index(rest, "/"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

type browserReceipt struct {
	SavedName string `json:"savedName"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

type browserItem struct {
	Name           string          `json:"name"`
	Size           int64           `json:"size"`
	State          string          `json:"state"`
	TotalChunks    int             `json:"totalChunks"`
	NextChunk      int             `json:"nextChunk"`
	DigestIncluded []int           `json:"digestIncluded"`
	DigestHex      string          `json:"digestHex"`
	Receipt        *browserReceipt `json:"receipt"`
	ErrorCode      string          `json:"errorCode"`
	AutoResumable  bool            `json:"autoResumable"`
	ChecksumResets int             `json:"checksumResets"`
}

func browserItems(ctx context.Context) ([]browserItem, error) {
	return chromedp.Run(ctx, chromedp.Evaluate[[]browserItem]("window.VapraLan.getItems()"))
}

func waitBrowserState(ctx context.Context, predicate string, timeout time.Duration) error {
	expr := "window.VapraLan && (" + predicate + ")"
	ok, err := chromedp.Run(ctx, chromedp.Poll[bool](expr,
		chromedp.WithPollingInterval(50*time.Millisecond), chromedp.WithPollingTimeout(timeout)))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("browser state predicate did not become true")
	}
	return nil
}

func browserUploadPage(t *testing.T, e *testEnv, ts *httptest.Server) context.Context {
	t.Helper()
	ctx := browserContext(t)
	if err := chromedp.Do(ctx,
		chromedp.Navigate(ts.URL+"/u/"+testToken),
		chromedp.WaitReady(chromedp.CSS("#file-input")),
	); err != nil {
		t.Fatalf("could not open upload page: %v", err)
	}
	return ctx
}

func TestBrowserUploadsMultipleChunksWithClientSHA(t *testing.T) {
	e := newTestEnv(t, 1<<30)
	ts := httptest.NewServer(e.app)
	defer ts.Close()
	ctx := browserUploadPage(t, e, ts)

	dir := t.TempDir()
	big := make([]byte, int(upload.ChunkSize)+137)
	for i := range big {
		big[i] = byte((i*17 + 5) % 251)
	}
	small := []byte("hello from the embedded uploader\n")
	files := []struct {
		name string
		data []byte
	}{
		{"hello world.txt", small},
		{"报告.bin", big},
		{"empty.dat", nil},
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
		t.Fatalf("could not set files on the page: %v", err)
	}
	if err := waitBrowserState(ctx, "window.VapraLan.getItems().length === 3 && window.VapraLan.getItems().every(function (i) { return i.state === 'done'; })", 90*time.Second); err != nil {
		items, _ := browserItems(ctx)
		states := make([]string, 0, len(items))
		for _, it := range items {
			states = append(states, it.State+":"+it.ErrorCode)
		}
		t.Fatalf("browser uploads did not finish: %v states=%v", err, states)
	}
	items, err := browserItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != len(files) {
		t.Fatalf("items=%d want %d", len(items), len(files))
	}
	for i, file := range files {
		it := items[i]
		if it.State != "done" || it.Receipt == nil || it.DigestHex == "" || it.ChecksumResets != 0 {
			t.Fatalf("file %d did not complete with a receipt", i)
		}
		sum := sha256.Sum256(file.data)
		wantDigest := hex.EncodeToString(sum[:])
		if it.Receipt.SHA256 != wantDigest || it.DigestHex != wantDigest {
			t.Fatalf("file %d digest mismatch (want %s, got client %s, server %s)", i, wantDigest, it.DigestHex, it.Receipt.SHA256)
		}
		got, err := os.ReadFile(filepath.Join(e.root, it.Receipt.SavedName))
		if err != nil || !bytes.Equal(got, file.data) {
			t.Fatalf("file %d saved bytes differ: len=%d err=%v", i, len(got), err)
		}
		if len(it.DigestIncluded) != it.TotalChunks {
			t.Fatalf("file %d digestIncluded=%v totalChunks=%d", i, it.DigestIncluded, it.TotalChunks)
		}
		for j := range it.DigestIncluded {
			if it.DigestIncluded[j] != j {
				t.Fatalf("file %d digestIncluded not ascending: %v", i, it.DigestIncluded)
			}
		}
	}
	if len(items[1].DigestIncluded) != 2 || items[2].TotalChunks != 0 {
		t.Fatalf("chunk counts or zero-byte behavior differ: big=%v emptyChunks=%d", items[1].DigestIncluded, items[2].TotalChunks)
	}

	ui, err := chromedp.Run(ctx, chromedp.Evaluate[struct {
		Paths        []string  `json:"paths"`
		DigestStates []string  `json:"digestStates"`
		Progress     []float64 `json:"progress"`
		Summary      string    `json:"summary"`
		Overflow     bool      `json:"overflow"`
	}](`({
		paths: Array.from(document.querySelectorAll('.saved-path')).map(function (n) { return n.textContent; }),
		digestStates: Array.from(document.querySelectorAll('.digest-state')).map(function (n) { return n.textContent; }),
		progress: Array.from(document.querySelectorAll('progress')).map(function (n) { return Number(n.value); }),
		summary: document.getElementById('done-summary').textContent,
		overflow: document.documentElement.scrollWidth > window.innerWidth
	})`))
	if err != nil {
		t.Fatal(err)
	}
	if len(ui.Paths) != 3 || len(ui.DigestStates) != 3 || len(ui.Progress) != 3 || ui.Overflow {
		t.Fatalf("completion UI counts paths=%d states=%d progress=%d overflow=%v", len(ui.Paths), len(ui.DigestStates), len(ui.Progress), ui.Overflow)
	}
	for i := range ui.Paths {
		if ui.Paths[i] != items[i].Receipt.Path || !strings.HasPrefix(ui.DigestStates[i], "SHA-256 校验一致") || ui.Progress[i] != 100 {
			t.Fatalf("completion UI item %d mismatch: pathMatch=%v digestState=%q progress=%v", i, ui.Paths[i] == items[i].Receipt.Path, ui.DigestStates[i], ui.Progress[i])
		}
	}
	if !strings.Contains(ui.Summary, "3") || !strings.Contains(ui.Summary, "完成") {
		t.Fatalf("completion summary=%q", ui.Summary)
	}
}

func TestBrowserChunkNetworkFailureResumesWithoutRehash(t *testing.T) {
	e := newTestEnv(t, 1<<30)
	ts := httptest.NewServer(e.app)
	defer ts.Close()
	ctx := browserUploadPage(t, e, ts)
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(function () {
		window.__vapraOriginalFetch = window.fetch.bind(window);
		window.__vapraBlockChunk = 1;
		window.fetch = function (input, init) {
			var url = typeof input === 'string' ? input : input.url;
			if (window.__vapraBlockChunk === 1 && url.indexOf('/chunks/1') !== -1) {
				return Promise.reject(new TypeError('simulated network drop for chunk retry test'));
			}
			return window.__vapraOriginalFetch(input, init);
		};
		return true;
	})()`)); err != nil {
		t.Fatalf("could not install network-failure simulation: %v", err)
	}
	data := make([]byte, int(upload.ChunkSize)+333)
	for i := range data {
		data[i] = byte((i*13 + 3) % 251)
	}
	path := filepath.Join(t.TempDir(), "resume.bin")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.SetUploadFiles(chromedp.CSS("#file-input"), []string{path})); err != nil {
		t.Fatal(err)
	}
	if err := waitBrowserState(ctx, "window.VapraLan.getItems().length === 1 && window.VapraLan.getItems()[0].state === 'failed' && window.VapraLan.getItems()[0].errorCode === 'NETWORK_ERROR'", 30*time.Second); err != nil {
		items, _ := browserItems(ctx)
		t.Fatalf("network failure did not surface: %v items=%v", err, items)
	}
	items, _ := browserItems(ctx)
	if len(items) != 1 || items[0].NextChunk != 1 || len(items[0].DigestIncluded) != 2 || items[0].ErrorCode != "NETWORK_ERROR" || !items[0].AutoResumable {
		t.Fatalf("unexpected intermediate state after dropped chunk: %+v", items)
	}
	retryVisible, err := chromedp.Run(ctx, chromedp.Evaluate[bool]("document.querySelector('.retry-button').hidden === false"))
	if err != nil {
		t.Fatal(err)
	}
	if !retryVisible {
		t.Fatal("failed upload did not show its retry button")
	}
	// Return from a hidden/offline state: unblock and trigger the same resume path used by visibilitychange/online.
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(function () {
		window.__vapraBlockChunk = -1;
		document.dispatchEvent(new Event('visibilitychange'));
		return true;
	})()`)); err != nil {
		t.Fatal(err)
	}
	if err := waitBrowserState(ctx, "window.VapraLan.getItems()[0].state === 'done'", 45*time.Second); err != nil {
		items, _ := browserItems(ctx)
		t.Fatalf("resume did not finish: %v items=%v", err, items)
	}
	items, _ = browserItems(ctx)
	rc := items[0].Receipt
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if rc == nil || rc.SHA256 != digest || items[0].DigestHex != digest || items[0].ChecksumResets != 0 {
		t.Fatalf("resumed digest mismatch: receipt=%v", rc)
	}
	if len(items[0].DigestIncluded) != 2 || items[0].NextChunk != 2 {
		t.Fatalf("resumed chunk state wrong: %+v", items[0])
	}
	got, _ := os.ReadFile(filepath.Join(e.root, rc.SavedName))
	if !bytes.Equal(got, data) {
		t.Fatal("resumed saved bytes differ")
	}
}
