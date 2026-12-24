// Command perfbench measures the real executable's page, HTTP upload, and LAN send paths.
// It is a local development tool, not part of the product server path.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"vapralan/internal/sendpc"
	"vapralan/internal/sendproto"
	"vapralan/internal/sendsim"

	"github.com/chromedp/chromedp"
)

type pageSample struct {
	TTFBMs        float64 `json:"ttfb"`
	DCLMs         float64 `json:"dcl"`
	LoadMs        float64 `json:"load"`
	Requests      int     `json:"requests"`
	TransferBytes int64   `json:"transfer"`
	External      int     `json:"external"`
}

type pageResult struct {
	Address      string       `json:"address"`
	Samples      []pageSample `json:"samples"`
	MedianTTFBMs float64      `json:"medianTtfbMs"`
	MedianDCLMs  float64      `json:"medianDomContentLoadedMs"`
	MedianLoadMs float64      `json:"medianLoadMs"`
}

type httpResult struct {
	Bytes             int64   `json:"bytes"`
	ElapsedMs         float64 `json:"elapsedMs"`
	MBPerSec          float64 `json:"mbPerSec"`
	TotalChunks       int     `json:"totalChunks"`
	ChunkSize         int64   `json:"chunkSize"`
	AvgChunkMs        float64 `json:"avgChunkMs"`
	P50ChunkMs        float64 `json:"p50ChunkMs"`
	P95ChunkMs        float64 `json:"p95ChunkMs"`
	InitMs            float64 `json:"initMs"`
	CompleteMs        float64 `json:"completeMs"`
	ServerPeakMiB     float64 `json:"serverPeakMiB"`
	NewConnections    int64   `json:"newConnections"`
	ReusedConnections int64   `json:"reusedConnections"`
	SHA256OK          bool    `json:"sha256Ok"`
}

type jsHashResult struct {
	Bytes     int64   `json:"bytes"`
	ElapsedMs float64 `json:"elapsedMs"`
	MBPerSec  float64 `json:"mbPerSec"`
}

type browserUploadResult struct {
	Bytes     int64   `json:"bytes"`
	ElapsedMs float64 `json:"elapsedMs"`
	MBPerSec  float64 `json:"mbPerSec"`
	HashMs    float64 `json:"hashMs"`
	HashShare float64 `json:"hashShare"`
	SHA256OK  bool    `json:"sha256Ok"`
	State     string  `json:"state"`
}

type sendResult struct {
	Bytes            int64   `json:"bytes"`
	ElapsedMs        float64 `json:"elapsedMs"`
	MBPerSec         float64 `json:"mbPerSec"`
	Chunks           int     `json:"chunks"`
	ChunkSize        int     `json:"chunkSize"`
	AvgChunkMs       float64 `json:"avgChunkMs"`
	PCPeakMiB        float64 `json:"pcPeakMiB"`
	SimPeakMiB       float64 `json:"simPeakMiB"`
	SHA256OK         bool    `json:"sha256Ok"`
	SendBufRequested int     `json:"sendBufRequested"`
	SendBufAccepted  int     `json:"sendBufAccepted"`
	TCPNoDelay       bool    `json:"tcpNoDelay"`
}

type report struct {
	Schema          int                  `json:"schema"`
	Phase           string               `json:"phase"`
	GeneratedAt     string               `json:"generatedAt"`
	BinarySHA256    string               `json:"binarySha256"`
	Bytes           int64                `json:"bytes"`
	UploadChunkSize int64                `json:"uploadChunkSize,omitempty"`
	OS              string               `json:"os"`
	Arch            string               `json:"arch"`
	CPUs            int                  `json:"cpus"`
	GoVersion       string               `json:"goVersion"`
	Page            []pageResult         `json:"page"`
	HTTP            *httpResult          `json:"httpUpload,omitempty"`
	JSHash          *jsHashResult        `json:"jsSha256,omitempty"`
	BrowserUpload   *browserUploadResult `json:"browserUpload,omitempty"`
	Send            *sendResult          `json:"tcpSend,omitempty"`
}

type secretSet struct{ values []string }

func (s *secretSet) add(v string) {
	if v != "" {
		s.values = append(s.values, v, url.PathEscape(v))
	}
}
func (s *secretSet) redact(v string) string {
	for _, t := range s.values {
		if t != "" {
			v = strings.ReplaceAll(v, t, "[REDACTED]")
		}
	}
	return v
}

var secrets secretSet

func main() {
	binary := flag.String("binary", filepath.Join("dist", "vapralan.exe"), "measured production executable")
	out := flag.String("out", filepath.Join("docs", "perf-baseline.json"), "JSON report output")
	phase := flag.String("phase", "baseline", "label for this run")
	size := flag.Int64("bytes", 1<<30, "HTTP/TCP payload bytes")
	pageSamples := flag.Int("page-samples", 5, "samples per address")
	skipPage := flag.Bool("skip-page", false, "skip browser page measurements")
	skipHTTP := flag.Bool("skip-http", false, "skip 1 GiB HTTP upload")
	skipBrowser := flag.Bool("skip-browser-upload", false, "skip end-to-end browser upload and JS hash probe")
	skipSend := flag.Bool("skip-send", false, "skip 1 GiB TCP send")
	sendBuf := flag.Int("send-sndbuf-bytes", 0, "requested SO_SNDBUF for the measured send; 0 is OS auto")
	uploadChunk := flag.Int64("upload-chunk-size", 0, "LAN upload chunk override for A/B; 0 uses executable default")
	browserPath := flag.String("browser", "", "Edge/Chrome executable override")
	flag.Parse()
	if err := run(*binary, *out, *phase, *size, *pageSamples, !*skipPage, !*skipHTTP, !*skipBrowser, !*skipSend, *browserPath, *sendBuf, *uploadChunk); err != nil {
		fmt.Fprintln(os.Stderr, secrets.redact(err.Error()))
		os.Exit(1)
	}
}

func run(binary, out, phase string, size int64, pageSamples int, doPage, doHTTP, doBrowser, doSend bool, browserPath string, sendBuf int, uploadChunk int64) error {
	abs, err := filepath.Abs(binary)
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return err
	}
	bh, err := fileSHA(abs)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "vapralan-perfbench-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	rep := &report{Schema: 1, Phase: phase, GeneratedAt: time.Now().Format(time.RFC3339), BinarySHA256: bh, Bytes: size, UploadChunkSize: uploadChunk, OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), GoVersion: runtime.Version(), Page: []pageResult{}}
	source := filepath.Join(work, "perf-source.bin")
	sourceSum, err := makeLargeFile(source, size)
	if err != nil {
		return err
	}
	if doPage || doHTTP || doBrowser {
		dir := filepath.Join(work, "uploads")
		up, err := startUpload(abs, dir, uploadChunk)
		if err != nil {
			return err
		}
		defer up.stop()
		secrets.add(up.token)
		if doPage {
			browser := browserPath
			if browser == "" {
				browser = findBrowser()
			}
			if browser == "" {
				return errors.New("no Edge/Chrome executable found")
			}
			ps, err := measurePages(browser, up.uploadURL, up.port, pageSamples)
			if err != nil {
				return err
			}
			rep.Page = ps
		}
		if doHTTP {
			r, err := measureHTTP(up.uploadURL, up.pid, source, size, sourceSum)
			if err != nil {
				return err
			}
			rep.HTTP = r
		}
		if doBrowser {
			browser := browserPath
			if browser == "" {
				browser = findBrowser()
			}
			if browser == "" {
				return errors.New("no Edge/Chrome executable found")
			}
			js, bu, err := measureBrowserUpload(browser, up.uploadURL, source, size, sourceSum)
			if err != nil {
				return err
			}
			rep.JSHash, rep.BrowserUpload = js, bu
		}
		if err := up.stopChecked(); err != nil {
			return err
		}
		if err := checkNoSecret(up.stderr.String(), up.token); err != nil {
			return err
		}
	}
	if doSend {
		sr, err := measureSend(abs, work, source, size, sourceSum, sendBuf)
		if err != nil {
			return err
		}
		rep.Send = sr
	}
	if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if strings.Contains(secrets.redact(string(b)), "[REDACTED]") || hasAnySecret(b) {
		return errors.New("refusing to write report containing a secret")
	}
	if err := os.WriteFile(out, append(b, '\n'), 0644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "wrote %s (binary %s)\n", out, bh[:12])
	return nil
}

func hasAnySecret(b []byte) bool {
	for _, s := range secrets.values {
		if s != "" && strings.Contains(string(b), s) {
			return true
		}
	}
	return false
}
func checkNoSecret(s, tok string) error {
	if tok != "" && strings.Contains(s, tok) {
		return errors.New("stderr leaked token")
	}
	return nil
}

type uploadProc struct {
	cmd                 *exec.Cmd
	port                int
	uploadURL, localURL string
	token               string
	pid                 int
	stderr              strings.Builder
}

func (p *uploadProc) stop() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
	}
}
func (p *uploadProc) stopChecked() error { p.stop(); return nil }

func startUpload(binary, dir string, chunk int64) (*uploadProc, error) {
	args := []string{"-port", "0", "-no-open", "-dir", dir}
	if chunk > 0 {
		args = append(args, "-upload-chunk-size", strconv.FormatInt(chunk, 10))
	}
	cmd := exec.Command(binary, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &uploadProc{cmd: cmd, pid: cmd.Process.Pid, stderr: stderr}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	deadline := time.After(20 * time.Second)
	var u, l string
	for u == "" || l == "" {
		select {
		case line, ok := <-lines:
			if !ok {
				p.stop()
				return nil, errors.New("upload server ended before publishing URLs")
			}
			if strings.HasPrefix(line, "UPLOAD_URL=") {
				u = strings.TrimPrefix(line, "UPLOAD_URL=")
			}
			if strings.HasPrefix(line, "LOCAL_URL=") {
				l = strings.TrimPrefix(line, "LOCAL_URL=")
			}
		case <-deadline:
			p.stop()
			return nil, errors.New("upload startup timeout")
		}
	}
	go func() {
		for range lines {
		}
	}()
	pu, err := url.Parse(u)
	if err != nil {
		p.stop()
		return nil, err
	}
	su := strings.Split(strings.Trim(pu.Path, "/"), "/")
	if len(su) != 2 || su[0] != "u" || su[1] == "" {
		p.stop()
		return nil, errors.New("unexpected upload URL")
	}
	port, err := strconv.Atoi(pu.Port())
	if err != nil {
		p.stop()
		return nil, err
	}
	p.port, p.uploadURL, p.localURL, p.token = port, u, l, su[1]
	return p, nil
}

func measurePages(browser, uploadURL string, port, samples int) ([]pageResult, error) {
	if samples < 1 {
		return nil, errors.New("page samples must be positive")
	}
	u, err := url.Parse(uploadURL)
	if err != nil {
		return nil, err
	}
	loop := *u
	loop.Host = "127.0.0.1:" + strconv.Itoa(port)
	ctx, cancel := browserContext(browser)
	defer cancel()
	out := make([]pageResult, 0, 2)
	for _, pair := range []struct{ name, u string }{{"loopback", loop.String()}, {"lan", uploadURL}} {
		res := pageResult{Address: pair.name}
		for i := 0; i < samples; i++ {
			expr := `(async () => { await new Promise(resolve => { if (document.readyState === "complete") setTimeout(resolve, 0); else window.addEventListener("load", () => setTimeout(resolve, 0), {once:true}); }); const n=performance.getEntriesByType("navigation")[0]; const r=performance.getEntriesByType("resource"); const base=location.origin; return {ttfb:n.responseStart-n.startTime,dcl:n.domContentLoadedEventEnd-n.startTime,load:n.loadEventEnd-n.startTime,requests:r.length,transfer:r.reduce((a,x)=>a+(x.transferSize||0),0),external:r.filter(x=>{try{return new URL(x.name).origin!==base}catch(_){return true}}).length}; })()`
			if err := chromedp.Do(ctx, chromedp.Navigate(pair.u), chromedp.WaitReady(chromedp.CSS("#file-input"))); err != nil {
				return nil, fmt.Errorf("page navigation failed: %w", err)
			}
			got, err := chromedp.Run(ctx, chromedp.Evaluate[pageSample](expr, chromedp.EvalAwaitPromise))
			if err != nil {
				return nil, fmt.Errorf("page measurement failed: %w", err)
			}
			res.Samples = append(res.Samples, got)
		}
		res.MedianTTFBMs = medianSamples(res.Samples, func(x pageSample) float64 { return x.TTFBMs })
		res.MedianDCLMs = medianSamples(res.Samples, func(x pageSample) float64 { return x.DCLMs })
		res.MedianLoadMs = medianSamples(res.Samples, func(x pageSample) float64 { return x.LoadMs })
		out = append(out, res)
	}
	return out, nil
}

func medianSamples(s []pageSample, get func(pageSample) float64) float64 {
	v := make([]float64, len(s))
	for i := range s {
		v[i] = get(s[i])
	}
	sort.Float64s(v)
	return v[len(v)/2]
}

func newClient() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 30 * time.Second}}
}
func errResponse(r *http.Response) error {
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var e struct{ Error, Message string }
	_ = json.Unmarshal(b, &e)
	if e.Error == "" {
		e.Error = fmt.Sprintf("HTTP_%d", r.StatusCode)
	}
	return fmt.Errorf("server returned %s", e.Error)
}
func callJSON(c *http.Client, method, raw string, in []byte, out any) error {
	var rd io.Reader
	if in != nil {
		rd = strings.NewReader(string(in))
	}
	req, err := http.NewRequest(method, raw, rd)
	if err != nil {
		return errors.New("request build failed")
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("HTTP transport error")
	}
	if resp.StatusCode/100 != 2 {
		return errResponse(resp)
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return errors.New("response read failed")
	}
	return json.Unmarshal(b, out)
}

func measureHTTP(uploadURL string, pid int, source string, size int64, sourceSum string) (*httpResult, error) {
	u, err := url.Parse(uploadURL)
	if err != nil {
		return nil, err
	}
	base := u.Scheme + "://" + u.Host + "/u/" + u.Path[strings.LastIndex(u.Path, "/")+1:] // placeholder overwritten below
	base = uploadURL
	f, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := newClient()
	var newConn, reused atomic.Int64
	traceFn := func(req *http.Request) {
		tr := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			if i.Reused {
				reused.Add(1)
			} else {
				newConn.Add(1)
			}
		}}
		*req = *req.WithContext(httptrace.WithClientTrace(req.Context(), tr))
	}
	started := time.Now()
	initStart := time.Now()
	body, _ := json.Marshal(map[string]any{"name": "perf-http-1gib.bin", "size": size})
	req, _ := http.NewRequest("POST", base+"/api/uploads", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	traceFn(req)
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("init transport error")
	}
	if resp.StatusCode != 200 {
		return nil, errResponse(resp)
	}
	var init struct {
		UploadID    string `json:"uploadId"`
		ChunkSize   int64  `json:"chunkSize"`
		TotalChunks int    `json:"totalChunks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&init); err != nil {
		resp.Body.Close()
		return nil, errors.New("invalid init")
	}
	resp.Body.Close()
	initMs := float64(time.Since(initStart).Microseconds()) / 1000
	if init.ChunkSize <= 0 {
		return nil, errors.New("invalid chunk size")
	}
	chunkTimes := make([]float64, 0, init.TotalChunks)
	for i := 0; i < init.TotalChunks; i++ {
		start := time.Now()
		off := int64(i) * init.ChunkSize
		n := init.ChunkSize
		if remain := size - off; remain < n {
			n = remain
		}
		part := io.NewSectionReader(f, off, n)
		req, err = http.NewRequest("PUT", fmt.Sprintf("%s/api/uploads/%s/chunks/%d", base, init.UploadID, i), part)
		if err != nil {
			return nil, errors.New("chunk request build failed")
		}
		req.ContentLength = n
		req.Header.Set("Content-Type", "application/octet-stream")
		traceFn(req)
		resp, err = c.Do(req)
		if err != nil {
			return nil, fmt.Errorf("chunk %d transport error", i)
		}
		if resp.StatusCode != 200 {
			return nil, errResponse(resp)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		chunkTimes = append(chunkTimes, float64(time.Since(start).Microseconds())/1000)
	}
	compStart := time.Now()
	cb, _ := json.Marshal(map[string]string{"sha256": sourceSum})
	req, _ = http.NewRequest("POST", fmt.Sprintf("%s/api/uploads/%s/complete", base, init.UploadID), strings.NewReader(string(cb)))
	req.Header.Set("Content-Type", "application/json")
	traceFn(req)
	resp, err = c.Do(req)
	if err != nil {
		return nil, errors.New("complete transport error")
	}
	if resp.StatusCode != 200 {
		return nil, errResponse(resp)
	}
	var rc struct {
		SavedName string `json:"savedName"`
		Path      string `json:"path"`
		Size      int64  `json:"size"`
		SHA256    string `json:"sha256"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rc); err != nil {
		resp.Body.Close()
		return nil, errors.New("invalid complete response")
	}
	resp.Body.Close()
	compMs := float64(time.Since(compStart).Microseconds()) / 1000
	elapsed := time.Since(started)
	peak, err := peakWorkingSetBytes(pid)
	if err != nil {
		return nil, err
	}
	if rc.Size != size || rc.SHA256 != sourceSum {
		return nil, errors.New("upload receipt mismatch")
	}
	sort.Float64s(chunkTimes)
	avg := 0.0
	for _, x := range chunkTimes {
		avg += x
	}
	if len(chunkTimes) > 0 {
		avg /= float64(len(chunkTimes))
	}
	p50, p95 := 0.0, 0.0
	if len(chunkTimes) > 0 {
		p50 = chunkTimes[(len(chunkTimes)-1)*50/100]
		p95 = chunkTimes[(len(chunkTimes)-1)*95/100]
	}
	return &httpResult{Bytes: size, ElapsedMs: float64(elapsed.Microseconds()) / 1000, MBPerSec: float64(size) / elapsed.Seconds() / 1e6, TotalChunks: init.TotalChunks, ChunkSize: init.ChunkSize, AvgChunkMs: avg, P50ChunkMs: p50, P95ChunkMs: p95, InitMs: initMs, CompleteMs: compMs, ServerPeakMiB: float64(peak) / (1 << 20), NewConnections: newConn.Load(), ReusedConnections: reused.Load(), SHA256OK: true}, nil
}

func findBrowser() string {
	for _, p := range []string{filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"), filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe")} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
func browserContext(browser string) (context.Context, context.CancelFunc) {
	dir, _ := os.MkdirTemp("", "vapralan-perfbench-edge-")
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(browser), chromedp.Headless, chromedp.UserDataDir(dir), chromedp.WindowSize(390, 844), chromedp.Flag("no-first-run", true), chromedp.Flag("disable-gpu", true))
	actx, ac := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cc := chromedp.NewContext(actx)
	return ctx, func() { cc(); ac(); _ = os.RemoveAll(dir) }
}

type uploadItem struct {
	State, DigestHex, ErrorCode string
	Receipt                     *struct {
		SHA256 string `json:"sha256"`
	} `json:"receipt"`
}

func measureBrowserUpload(browser, uploadURL, source string, size int64, sourceSum string) (*jsHashResult, *browserUploadResult, error) {
	ctx, cancel := browserContext(browser)
	defer cancel()
	ctx, cancelTO := context.WithTimeout(ctx, 20*time.Minute)
	defer cancelTO()
	if err := chromedp.Do(ctx, chromedp.Navigate(uploadURL), chromedp.WaitReady(chromedp.CSS("#file-input"))); err != nil {
		return nil, nil, fmt.Errorf("browser page failed: %w", err)
	}
	var js jsHashResult
	hashExpr := `(async()=>{const s=new window.VapraLan.Sha256();const b=new Uint8Array(1<<20);const t0=performance.now();for(let i=0;i<1024;i++)s.update(b);const hex=s.hex();return {ms:performance.now()-t0,hex:hex};})()`
	type hashResult struct {
		Ms  float64 `json:"ms"`
		Hex string  `json:"hex"`
	}
	hashOut, err := chromedp.Run(ctx, chromedp.Evaluate[hashResult](hashExpr, chromedp.EvalAwaitPromise))
	if err != nil {
		return nil, nil, fmt.Errorf("js hash failed: %w", err)
	}
	js = jsHashResult{Bytes: 1 << 30, ElapsedMs: hashOut.Ms, MBPerSec: float64(1<<30) / (hashOut.Ms / 1000) / 1e6}
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(()=>{const orig=window.VapraLan.Sha256.prototype.update;window.__vapraHashMs=0;window.__vapraUser=orig;window.VapraLan.Sha256.prototype.update=function(x){const t=performance.now();const r=orig.call(this,x);window.__vapraHashMs+=performance.now()-t;return r};return true;})()`)); err != nil {
		return nil, nil, err
	}
	if err := chromedp.Do(ctx, chromedp.SetUploadFiles(chromedp.CSS("#file-input"), []string{source})); err != nil {
		return nil, nil, fmt.Errorf("browser choose file failed: %w", err)
	}
	start := time.Now()
	done := false
	deadline := time.Now().Add(19 * time.Minute)
	var items []uploadItem
	var hashMs float64
	for time.Now().Before(deadline) {
		var pollErr error
		items, pollErr = chromedp.Run(ctx, chromedp.Evaluate[[]uploadItem](`window.VapraLan.getItems()`))
		if pollErr != nil {
			return nil, nil, fmt.Errorf("browser poll failed: %w", pollErr)
		}
		if len(items) > 0 {
			switch items[0].State {
			case "done":
				done = true
			case "failed":
				return nil, nil, fmt.Errorf("browser upload failed: %s", items[0].ErrorCode)
			}
		}
		if done {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !done {
		return nil, nil, errors.New("browser upload timed out")
	}
	elapsed := time.Since(start)
	hashMs, _ = chromedp.Run(ctx, chromedp.Evaluate[float64](`window.__vapraHashMs`))
	if len(items) != 1 || items[0].DigestHex != sourceSum || items[0].Receipt == nil || items[0].Receipt.SHA256 != sourceSum {
		return nil, nil, errors.New("browser receipt/digest mismatch")
	}
	res := &browserUploadResult{Bytes: size, ElapsedMs: float64(elapsed.Microseconds()) / 1000, MBPerSec: float64(size) / elapsed.Seconds() / 1e6, HashMs: hashMs, HashShare: 0, SHA256OK: true, State: "done"}
	if elapsed > 0 {
		res.HashShare = hashMs / float64(elapsed.Microseconds()/1000)
	}
	return &js, res, nil
}

func measureSend(binary, work, source string, size int64, sourceSum string, sendBuf int) (*sendResult, error) {
	cmd := exec.Command(binary, "send", "-no-window", "-send-port", "0", "-send-file", source, "-max-file-bytes", strconv.FormatInt(1<<40, 10), "-send-sndbuf-bytes", strconv.Itoa(sendBuf))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	proc := &procWrap{cmd: cmd}
	defer proc.kill()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var pair *sendpc.Pairing
	var port int
	deadline := time.Now().Add(20 * time.Second)
	for pair == nil || port == 0 {
		if !sc.Scan() {
			return nil, errors.New("send ended before startup fields")
		}
		line := sc.Text()
		if strings.HasPrefix(line, "SEND_PAIR_URI=") {
			p, e := sendpc.ParsePairURI(strings.TrimPrefix(line, "SEND_PAIR_URI="))
			if e != nil {
				return nil, e
			}
			pair = &p
			secrets.add(p.Token)
		}
		if strings.HasPrefix(line, "SEND_PORT=") {
			port, _ = strconv.Atoi(strings.TrimPrefix(line, "SEND_PORT="))
		}
		if time.Now().After(deadline) {
			return nil, errors.New("send startup timeout")
		}
	}
	go func() {
		for sc.Scan() {
		}
	}()
	client, err := sendsim.Dial("127.0.0.1:"+strconv.Itoa(port), pair.Token, "Vapra perfbench simulated Android")
	if err != nil {
		return nil, err
	}
	defer client.Close()
	dest := filepath.Join(work, "send-received.bin")
	f, err := os.Create(dest)
	if err != nil {
		return nil, err
	}
	closed := false
	defer func() {
		if !closed {
			f.Close()
		}
	}()
	h := sha256.New()
	start := time.Now()
	lastChunk := start
	var n int64
	var idx int
	var chunkTimes []float64
	var expected string
	var ack sendproto.FileAck
	timer := time.NewTimer(20 * time.Minute)
	defer timer.Stop()
	for ack.ID == "" {
		select {
		case ev, ok := <-client.Events():
			if !ok {
				return nil, errors.New("sim receiver ended")
			}
			switch ev.Type {
			case "file_begin":
				n = ev.Begin.Size
			case "chunk":
				if n > size || int64(idx)*sendproto.ChunkSize+int64(len(ev.Data)) > size {
					return nil, errors.New("oversize chunk")
				}
				if _, werr := f.Write(ev.Data); werr != nil {
					return nil, werr
				}
				_, _ = h.Write(ev.Data)
				now := time.Now()
				chunkTimes = append(chunkTimes, float64(now.Sub(lastChunk).Microseconds())/1000)
				lastChunk = now
				idx++
			case "file_end":
				expected = ev.End.SHA256
				if err := f.Close(); err != nil {
					return nil, err
				}
				closed = true
				if n != size || int64(idx) != (size+sendproto.ChunkSize-1)/sendproto.ChunkSize || n > 0 && idx == 0 {
					return nil, errors.New("receiver size/count mismatch")
				}
				actual := hex.EncodeToString(h.Sum(nil))
				if actual != expected || actual != sourceSum {
					return nil, errors.New("receiver digest mismatch")
				}
				ack = sendproto.FileAck{ID: ev.End.ID, SavedName: "send-received.bin", SavedPath: dest, Size: n, SHA256: actual}
				if err := client.Ack(ack); err != nil {
					return nil, err
				}
			case "error":
				return nil, fmt.Errorf("send receiver got %s", ev.Error.Code)
			}
		case <-timer.C:
			return nil, errors.New("send benchmark timeout")
		}
	}
	elapsed := time.Since(start)
	time.Sleep(50 * time.Millisecond)
	pcPeak, err := peakWorkingSetBytes(proc.cmd.Process.Pid)
	if err != nil {
		return nil, err
	}
	simPeak, err := peakWorkingSetBytes(os.Getpid())
	if err != nil {
		return nil, err
	}
	avg := 0.0
	for _, x := range chunkTimes {
		avg += x
	}
	if len(chunkTimes) > 0 {
		avg /= float64(len(chunkTimes))
	}
	proc.kill()
	accepted := 0
	noDelay := false
	for _, line := range strings.Split(stderr.String(), "\n") {
		if !strings.Contains(line, "event=socket_options") {
			continue
		}
		noDelay = strings.Contains(line, "tcp_nodelay=true")
		if i := strings.Index(line, "sndbuf_actual="); i >= 0 {
			v := strings.Fields(line[i+len("sndbuf_actual="):])
			if len(v) > 0 {
				accepted, _ = strconv.Atoi(v[0])
			}
		}
	}
	if accepted <= 0 || !noDelay {
		return nil, errors.New("send socket options were not reported")
	}
	return &sendResult{Bytes: n, ElapsedMs: float64(elapsed.Microseconds()) / 1000, MBPerSec: float64(n) / elapsed.Seconds() / 1e6, Chunks: idx, ChunkSize: sendproto.ChunkSize, AvgChunkMs: avg, PCPeakMiB: float64(pcPeak) / (1 << 20), SimPeakMiB: float64(simPeak) / (1 << 20), SHA256OK: true, SendBufRequested: sendBuf, SendBufAccepted: accepted, TCPNoDelay: noDelay}, nil
}

type procWrap struct {
	cmd    *exec.Cmd
	killed bool
}

func (p *procWrap) kill() {
	if !p.killed && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
		p.killed = true
	}
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func makeLargeFile(path string, size int64) (string, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for i := range buf {
		buf[i] = byte((i*37 + 11) % 251)
	}
	remain := size
	for remain > 0 {
		n := int64(len(buf))
		if remain < n {
			n = remain
		}
		if _, err := f.Write(buf[:n]); err != nil {
			f.Close()
			return "", err
		}
		if _, err := h.Write(buf[:n]); err != nil {
			f.Close()
			return "", err
		}
		remain -= n
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
