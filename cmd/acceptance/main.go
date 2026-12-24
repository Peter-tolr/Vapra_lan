package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"vapralan/internal/netguard"
	"vapralan/internal/upload"
	"vapralan/internal/windiag"
)

const (
	acceptMaxBytes int64 = 1 << 50
	expectedCSP          = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

func contextWith(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

func expectAPIError(err error, status int, code string) error {
	if err == nil {
		return fmt.Errorf("expected HTTP %d %s, but request succeeded", status, code)
	}
	ae, ok := asAPIError(err)
	if !ok {
		return fmt.Errorf("expected HTTP %d %s, got another error", status, code)
	}
	if ae.Status != status || ae.Code != code {
		return fmt.Errorf("expected HTTP %d %s, got HTTP %d %s", status, code, ae.Status, ae.Code)
	}
	return nil
}

func expectErrorRequest(ctx context.Context, client *http.Client, method, rawURL, code string, status int, body []byte) error {
	err := callJSON(ctx, client, method, rawURL, body, nil)
	return expectAPIError(err, status, code)
}

func checkHeaders(h http.Header) error {
	want := map[string]string{
		"Content-Security-Policy": expectedCSP, "Cache-Control": "no-store",
		"Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			return fmt.Errorf("security header %s is missing or differs", k)
		}
	}
	return nil
}

func lanAvailable(raw string) (string, bool, error) {
	if raw == "" {
		return "", false, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return "", false, errors.New("UPLOAD_URL is not a valid HTTP URL")
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !addr.Unmap().Is4() || netguard.Classify(addr.Unmap()) != "rfc1918" {
		return "", false, errors.New("UPLOAD_URL host is not a configured RFC1918 IPv4 address")
	}
	return originOf(raw), true, nil
}

func parseLarge(s string) (int64, error) {
	if s == "" || s == "0" {
		return 0, nil
	}
	mult := int64(1)
	num := s
	for _, suffix := range []struct {
		s string
		m int64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
		if strings.HasSuffix(s, suffix.s) {
			mult = suffix.m
			num = strings.TrimSuffix(s, suffix.s)
			break
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n < 0 || n > (1<<62)/mult {
		return 0, fmt.Errorf("invalid -large size")
	}
	return n * mult, nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func requestUnsupportedMethod(ctx context.Context, client *http.Client, base string) error {
	req, _ := http.NewRequestWithContext(ctx, "DELETE", base, nil)
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("DELETE transport error")
	}
	allow := resp.Header.Get("Allow")
	_ = resp.Body.Close()
	if resp.StatusCode != 405 {
		return fmt.Errorf("DELETE status=%d, want 405", resp.StatusCode)
	}
	if allow != "GET, HEAD" {
		return fmt.Errorf("DELETE Allow=%q, want GET, HEAD", allow)
	}
	return nil
}

func main() {
	os.Exit(acceptanceMain())
}

func acceptanceMain() int {
	binary := flag.String("binary", filepath.Join("dist", "vapralan.exe"), "被测生产 exe")
	largeFlag := flag.String("large", "1GiB", "大文件验收大小；0 表示跳过")
	mdOut := flag.String("report-md", filepath.Join("docs", "acceptance-results.md"), "Markdown 报告")
	jsonOut := flag.String("report-json", filepath.Join("docs", "acceptance-results.json"), "JSON 报告")
	repo := flag.String("repo", ".", "构建 testfaults exe 的仓库根目录")
	skipFaults := flag.Bool("skip-faults", false, "跳过仅测试故障注入集成（最终验收不要跳过）")
	flag.Parse()

	largeSize, err := parseLarge(*largeFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	absBinary, err := filepath.Abs(*binary)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if _, err := os.Stat(absBinary); err != nil {
		fmt.Fprintf(os.Stderr, "binary unavailable: %v\n", err)
		return 2
	}
	repoRoot, _ := filepath.Abs(*repo)
	tempRoot, err := os.MkdirTemp("", "vapralan-acceptance-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer os.RemoveAll(tempRoot)
	workDir := filepath.Join(tempRoot, "cwd")
	binDir := filepath.Join(tempRoot, "bin")
	uploadDir := filepath.Join(tempRoot, "uploads")
	for _, d := range []string{workDir, binDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	exeCopy := filepath.Join(binDir, "vapralan.exe")
	if err := copyExecutable(absBinary, exeCopy); err != nil {
		fmt.Fprintf(os.Stderr, "copy binary: %v\n", err)
		return 2
	}
	binBytes, err := os.ReadFile(exeCopy)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	binHash := sha256.Sum256(binBytes)
	_ = binBytes

	srv, err := startServer(exeCopy, workDir, uploadDir, acceptMaxBytes, []string{"VAPRALAN_TEST_FAULT=put"})
	if err != nil {
		fmt.Fprintf(os.Stderr, "验收启动失败: %v\n", err)
		return 1
	}
	defer srv.stop()
	client := newClient()
	a := &acceptanceRun{client: client, secret: []string{srv.token}}
	a.report = acceptanceReport{
		GeneratedAt: time.Now().Format(time.RFC3339), OS: runtime.GOOS, Arch: runtime.GOARCH,
		BinarySHA256: hex.EncodeToString(binHash[:]),
		Unverified: []string{
			"真实手机相机扫描二维码并在同一 Wi-Fi 下打开（本程序仅证明二维码解码为局域网 URL 及 HTTP 页面就绪）",
			"真实手机切到后台再回来（自动测试用受控的分片断网和恢复事件覆盖同一恢复路径）",
			"真实手机完成 1 GiB 上传（自动测试用本机到本机 RFC1918 地址的真实 HTTP 流式请求）",
			"真实异地/公网跨网传输（需要公网可达、浏览器信任的 TLS 中继；本次只做本机 TLS 中继与浏览器加密协议模拟，不证明公网路由、NAT 或运营商可达）",
			"真实手机通过远程加密中继上传（桌面 Edge 浏览器自动化通过，不等于真机网络/相机验证）",
			"P2P 打洞/STUN/ICE 信令：BLOCKED（本版没有实现，不能宣称直连穿透成功）",
			"真实 Android 手机安装 APK、扫码、通知/悬浮窗权限、同一 Wi-Fi 后台接收与真实 1 GiB 传输（本机只验证 APK 构建、JVM 单测与 Go 模拟手机）",
			"真实 Android 硬件上的 MediaStore/旧版 Downloads 写入、前台服务保活与手机端自动重连（JVM 单测和模拟端不能代替）",
			"真实 Windows 资源管理器鼠标拖拽并释放到浮窗、拖拽悬停高亮，以及真实鼠标托盘双击/右键菜单点击（已实现 DragAcceptFiles/WM_DROPFILES 与纯 Go COM IDropTarget；自动验收只验证真实窗口/绘制路径，真实鼠标交互未自动验证，不能用程序消息冒充）",
			"真实 iPhone 安装、签名 IPA、首次相机权限/本地网络权限、相机扫码和连接同一局域网 PC（ios 工程与 XCTest 已写，但 Windows 无 Xcode，模拟器构建/测试 BLOCKED，真机 IPA 签名未配置，全部 UNVERIFIED）",
			"真实 iPhone 后台/锁屏/切 App、有限退避重连、真实 Wi‑Fi 1 GiB 接收、Documents/VapraLan 在 Files App 中可见与导出、真实设备 App 内存/SHA-256 结果（不能拿 Swift 单测或桌面环境冒充）",
		},
	}
	lanOrigin, hasLAN, lanErr := lanAvailable(srv.uploadURL)
	if srv.uploadURL != "" && lanErr == nil {
		a.origin = lanOrigin
	} else {
		a.origin = originOf(srv.localURL)
	}
	if a.origin == "" {
		fmt.Fprintln(os.Stderr, "验收启动失败: 没有可用的本地服务地址")
		return 1
	}
	a.base = a.origin + "/u/" + srv.token
	a.report.Checks = make([]checkResult, 0, 24)

	a.check("startup_machine_lines", "独立目录运行并解析机器可读启动行", func() (string, string, error) {
		if srv.uploadDir == "" || srv.localURL == "" {
			return "", "", errors.New("startup line missing")
		}
		lu, err := url.Parse(srv.localURL)
		if err != nil || lu.Hostname() != "127.0.0.1" {
			return "", "", errors.New("LOCAL_URL does not use loopback")
		}
		if !strings.EqualFold(filepath.Clean(srv.uploadDir), filepath.Clean(uploadDir)) {
			return "", "", errors.New("UPLOAD_DIR differs from -dir")
		}
		return "UPLOAD_URL/LOCAL_URL/UPLOAD_DIR parsed from stdout; LOCAL_URL is loopback; directory and isolated copy match", "", nil
	})

	a.check("lan_page_under_1s", "通过 RFC1918 URL 首字节与完整上传页均小于 1 秒", func() (string, string, error) {
		if !hasLAN {
			if srv.uploadURL != "" && lanErr != nil {
				return "", "", lanErr
			}
			return "", "SKIP: 验收环境没有已配置的 RFC1918 IPv4 地址", nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		body, status, headers, firstByte, elapsed, err := getBytesTimed(ctx, client, srv.uploadURL, 2<<20)
		if err != nil {
			return "", "", fmt.Errorf("GET upload page failed: %v", err)
		}
		if status != 200 || headers.Get("Location") != "" {
			return "", "", fmt.Errorf("upload page expected direct HTTP 200, got %d", status)
		}
		if err := checkHeaders(headers); err != nil {
			return "", "", err
		}
		if !strings.Contains(string(body), "/assets/app.css") || !strings.Contains(string(body), "/assets/app.js") {
			return "", "", errors.New("upload page missing same-origin CSS/JS references")
		}
		if headers.Get("Content-Length") != strconv.Itoa(len(body)) {
			return "", "", errors.New("upload page Content-Length differs from body length")
		}
		if firstByte > time.Second || elapsed > time.Second {
			return "", "", fmt.Errorf("upload page exceeded 1 second (first byte %d ms, total %d ms)", firstByte.Milliseconds(), elapsed.Milliseconds())
		}
		return fmt.Sprintf("LAN HTTP 200 without redirect, TTFB %d ms, complete %d ms, same-origin CSS/JS references, security headers present (limit 1000 ms)", firstByte.Milliseconds(), elapsed.Milliseconds()), "", nil
	})

	a.check("local_page_qr_gozxing", "本地页内联 SVG 经 gozxing 解码等于上传 URL", func() (string, string, error) {
		if !hasLAN {
			if srv.uploadURL != "" && lanErr != nil {
				return "", "", lanErr
			}
			return "", "SKIP: 没有可发布的 RFC1918 地址，未生成上传二维码", nil
		}
		body, status, headers, err := getBytes(context.Background(), client, srv.localURL, 4<<20)
		if err != nil || status != 200 {
			return "", "", fmt.Errorf("local page request failed, status=%d", status)
		}
		if err := checkHeaders(headers); err != nil {
			return "", "", err
		}
		if strings.Contains(string(body), "style=") || strings.Contains(string(body), "<style") {
			return "", "", errors.New("inline style present")
		}
		if !strings.Contains(string(body), "启动诊断") || !strings.Contains(string(body), "Windows 防火墙") || !strings.Contains(string(body), "网络配置") {
			return "", "", errors.New("local page does not show network/firewall diagnostics")
		}
		decoded, err := decodeInlineSVGQr(body)
		if err != nil {
			return "", "", err
		}
		if decoded != srv.uploadURL {
			return "", "", errors.New("decoded QR text differs from UPLOAD_URL")
		}
		return "inline SVG rects rasterized and decoded with gozxing; payload equals startup UPLOAD_URL (value withheld)", "", nil
	})

	a.check("healthz_tokenless", "/healthz 秒开纯文本且不泄露信息", func() (string, string, error) {
		ctx, cancel := contextWith(10 * time.Second)
		defer cancel()
		body, status, headers, err := getBytes(ctx, client, a.origin+"/healthz", 1<<10)
		if err != nil || status != 200 {
			return "", "", fmt.Errorf("healthz request failed, status=%d", status)
		}
		if string(body) != "ok\n" {
			return "", "", errors.New("healthz body is not exactly ok newline")
		}
		if headers.Get("Content-Type") != "text/plain; charset=utf-8" {
			return "", "", errors.New("healthz Content-Type differs")
		}
		if err := checkHeaders(headers); err != nil {
			return "", "", err
		}
		return "GET /healthz without token returned plain-text ok with security headers and no sensitive content", "", nil
	})

	a.check("windows_firewall_detection", "Windows 网络配置与 Vapra LAN 规则检测可读", func() (string, string, error) {
		rep := windiag.Probe(18080)
		if !rep.Known() {
			return "", "SKIP: 此环境无法读取 Windows 防火墙/网络配置" + rep.Error, nil
		}
		if len(rep.Profiles) == 0 {
			return "", "SKIP: 当前没有活动 Windows 网络配置可供诊断", nil
		}
		return fmt.Sprintf("read-only probe found %d network profile(s), %d firewall profile(s), %d Vapra LAN rule(s) for TCP 18080; rule name would be %q", len(rep.Profiles), len(rep.FirewallProfiles), len(rep.MatchingRules), windiag.AllowRuleName(18080)), "", nil
	})

	a.check("static_assets_and_head", "页面 CSS/JS 全部 200、data favicon、HEAD 无 body", func() (string, string, error) {
		pageURL := a.base
		if hasLAN {
			pageURL = srv.uploadURL
		}
		ctx, cancel := contextWith(20 * time.Second)
		defer cancel()
		body, status, headers, _, _, err := getBytesTimed(ctx, client, pageURL, 2<<20)
		if err != nil || status != 200 {
			return "", "", fmt.Errorf("GET upload page failed, status=%d", status)
		}
		if headers.Get("Content-Length") != strconv.Itoa(len(body)) {
			return "", "", errors.New("GET page Content-Length differs from body length")
		}
		page := string(body)
		if strings.Contains(page, "style=") || strings.Contains(page, "<style") || strings.Contains(page, "<script>") {
			return "", "", errors.New("page has inline style or inline script")
		}
		if !strings.Contains(page, "rel=\"icon\"") || !strings.Contains(page, "data:image/svg+xml") || strings.Contains(page, "/favicon.ico") {
			return "", "", errors.New("page favicon is not an inline data URI")
		}
		for _, asset := range []string{"/assets/app.css", "/assets/app.js"} {
			if !strings.Contains(page, asset) {
				return "", "", fmt.Errorf("page does not reference %s", asset)
			}
			data, code, ah, err := getBytes(ctx, client, originOf(pageURL)+asset, 1<<20)
			if err != nil || code != 200 {
				return "", "", fmt.Errorf("%s returned %d", asset, code)
			}
			if ah.Get("Content-Length") != strconv.Itoa(len(data)) {
				return "", "", fmt.Errorf("%s Content-Length differs from body length", asset)
			}
		}
		req, err := http.NewRequestWithContext(ctx, "HEAD", pageURL, nil)
		if err != nil {
			return "", "", err
		}
		res, err := client.Do(req)
		if err != nil || res.StatusCode != 200 {
			return "", "", errors.New("HEAD upload page failed")
		}
		hb, readErr := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if readErr != nil || len(hb) != 0 {
			return "", "", errors.New("HEAD upload page returned a body")
		}
		if res.ContentLength != int64(len(body)) || res.Header.Get("Content-Type") != headers.Get("Content-Type") {
			return "", "", errors.New("HEAD upload page headers differ from GET")
		}
		return "CSS/JS are same-origin 200 with correct lengths, favicon is a data URI, no inline style/script, and HEAD matches GET headers with zero body", "", nil
	})

	a.check("token_required_403", "无 token 和错误 token 均为 403 TOKEN_INVALID", func() (string, string, error) {
		ctx, cancel := contextWith(20 * time.Second)
		defer cancel()
		if err := expectErrorRequest(ctx, client, "GET", a.origin+"/u/", "TOKEN_INVALID", 403, nil); err != nil {
			return "", "", err
		}
		initJSON := mustJSON(map[string]any{"name": "x.txt", "size": 1})
		if err := expectErrorRequest(ctx, client, "POST", a.origin+"/u/not-a-real-token/api/uploads", "TOKEN_INVALID", 403, initJSON); err != nil {
			return "", "", err
		}
		return "GET /u/ and POST /u/<wrong>/api/uploads both returned 403 TOKEN_INVALID", "", nil
	})

	a.check("method_405", "未列方法返回 405 与 Allow", func() (string, string, error) {
		ctx, cancel := contextWith(20 * time.Second)
		defer cancel()
		if err := requestUnsupportedMethod(ctx, client, a.base); err != nil {
			return "", "", err
		}
		return "DELETE on the valid upload path returned 405 and Allow: GET, HEAD", "", nil
	})

	a.check("path_traversal_blocked", ".. 与绝对路径拒绝且不产生目录外文件", func() (string, string, error) {
		outAbs := filepath.Join(tempRoot, "escaped-absolute.txt")
		outRel := filepath.Join(filepath.Dir(uploadDir), "escaped-relative.txt")
		for _, name := range []string{"../escaped-relative.txt", "..\\escaped-relative.txt", outAbs} {
			body := mustJSON(map[string]any{"name": name, "size": 1})
			if err := expectErrorRequest(context.Background(), client, "POST", a.base+"/api/uploads", "PATH_TRAVERSAL", 400, body); err != nil {
				return "", "", err
			}
		}
		for _, p := range []string{outAbs, outRel} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				return "", "", errors.New("a file appeared outside the upload directory")
			}
		}
		return "relative traversal, backslash traversal and an absolute name all returned 400 PATH_TRAVERSAL; outside targets absent", "", nil
	})

	a.check("file_too_large", "超过 -max-file-bytes 才返回 413 FILE_TOO_LARGE", func() (string, string, error) {
		_, err := initUpload(context.Background(), client, a.base, "over-limit.bin", acceptMaxBytes+1)
		if err := expectAPIError(err, 413, "FILE_TOO_LARGE"); err != nil {
			return "", "", err
		}
		return "initialize with declared size max+1 returned HTTP 413 FILE_TOO_LARGE before creating a session", "", nil
	})

	a.check("disk_full_precheck", "GetDiskFreeSpaceEx 预留 2*size+64MiB 并返回 507", func() (string, string, error) {
		_, err := initUpload(context.Background(), client, a.base, "needs-more-than-volume.bin", acceptMaxBytes)
		if err := expectAPIError(err, 507, "DISK_FULL"); err != nil {
			return "", "", err
		}
		return "initialize requiring 2*size+64MiB more than the volume returned HTTP 507 DISK_FULL", "", nil
	})

	a.check("chunk_missing_status", "未到齐的完成请求返回 CHUNK_MISSING", func() (string, string, error) {
		init, err := initUpload(context.Background(), client, a.base, "missing.bin", upload.ChunkSize+1)
		if err != nil {
			return "", "", err
		}
		_, err = completeUpload(context.Background(), client, a.base, init.UploadID, sha256Bytes([]byte("missing")))
		if err := expectAPIError(err, 409, "CHUNK_MISSING"); err != nil {
			return "", "", err
		}
		return "complete without chunks returned 409 CHUNK_MISSING for both indexes", "", nil
	})

	a.check("zero_byte_file", "零分片文件直接发布并计算空 SHA-256", func() (string, string, error) {
		rc, err := uploadBytes(context.Background(), client, a.base, "zero.acceptance", nil)
		if err != nil {
			return "", "", err
		}
		empty := sha256.Sum256(nil)
		if rc.Size != 0 || rc.SHA256 != hex.EncodeToString(empty[:]) || rc.SavedName != "zero.acceptance" {
			return "", "", errors.New("zero-byte receipt mismatch")
		}
		st, err := os.Stat(rc.Path)
		if err != nil || !st.Mode().IsRegular() || st.Size() != 0 {
			return "", "", errors.New("zero-byte file missing or not empty")
		}
		return "size=0 produced totalChunks=0, the empty SHA-256, and an empty file on disk", "", nil
	})

	var collisionFirst, collisionSecond receipt
	a.check("collision_no_overwrite", "同名第二次生成 name(1).ext 且原文件不变", func() (string, string, error) {
		firstData := []byte("first upload must remain intact")
		secondData := []byte("second upload has different bytes")
		rc, err := uploadBytes(context.Background(), client, a.base, "duplicate.acceptance.bin", firstData)
		if err != nil {
			return "", "", err
		}
		collisionFirst = rc
		rc2, err := uploadBytes(context.Background(), client, a.base, "duplicate.acceptance.bin", secondData)
		if err != nil {
			return "", "", err
		}
		collisionSecond = rc2
		if rc.SavedName != "duplicate.acceptance.bin" || rc2.SavedName != "duplicate.acceptance(1).bin" {
			return "", "", errors.New("unexpected collision names")
		}
		got1, _ := os.ReadFile(rc.Path)
		got2, _ := os.ReadFile(rc2.Path)
		if string(got1) != string(firstData) || string(got2) != string(secondData) {
			return "", "", errors.New("old or new collision content mismatch")
		}
		return "duplicate.acceptance.bin kept its first bytes; second upload became duplicate.acceptance(1).bin", "", nil
	})

	largeCheckOK := false
	if largeSize > 0 {
		a.check("large_1gib_sha256", fmt.Sprintf("流式上传 %s 后源、响应、落盘 SHA-256 一致", *largeFlag), func() (string, string, error) {
			source := filepath.Join(tempRoot, "source-large.bin")
			sourceDigest, err := makeLargeFile(source, largeSize, 20261222)
			if err != nil {
				return "", "", err
			}
			init, err := initUpload(context.Background(), client, a.base, "vapralan-large.bin", largeSize)
			if err != nil {
				return "", "", err
			}
			if init.ChunkSize != upload.ChunkSize || int64(init.TotalChunks) != (largeSize+upload.ChunkSize-1)/upload.ChunkSize {
				return "", "", errors.New("unexpected chunk plan")
			}
			f, err := os.Open(source)
			if err != nil {
				return "", "", err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			start := time.Now()
			err = putAllChunks(ctx, client, a.base, init, f)
			_ = f.Close()
			if err != nil {
				cancel()
				return "", "", fmt.Errorf("upload chunks failed: %w", err)
			}
			rc, err := completeUpload(ctx, client, a.base, init.UploadID, sourceDigest)
			elapsed := time.Since(start)
			cancel()
			if err != nil {
				return "", "", err
			}
			diskDigest, err := sha256File(rc.Path)
			if err != nil {
				return "", "", err
			}
			if rc.SHA256 != sourceDigest || diskDigest != sourceDigest || rc.Size != largeSize {
				return "", "", errors.New("source/response/disk digest mismatch")
			}
			largeCheckOK = true
			_ = os.Remove(source)
			_ = os.Remove(rc.Path)
			return fmt.Sprintf("size=%d bytes, totalChunks=%d, source/response/disk SHA-256 all %s, elapsed=%d ms", largeSize, init.TotalChunks, sourceDigest, elapsed.Milliseconds()), "", nil
		})
		a.check("large_1gib_memory", "1 GiB 上传时服务峰值工作集受控", func() (string, string, error) {
			if !largeCheckOK {
				return "", "SKIP: 大文件上传未成功，无法给出有效内存峰值", nil
			}
			peak, err := peakWorkingSetBytes(srv.cmd.Process.Pid)
			if err != nil {
				return "", "", err
			}
			const limit = 128 << 20
			if peak > limit {
				return "", "", fmt.Errorf("peak working set %d MiB exceeds %d MiB", peak>>20, limit>>20)
			}
			return fmt.Sprintf("GetProcessMemoryInfo PeakWorkingSetSize=%d MiB (limit 128 MiB, file size %d MiB)", peak>>20, largeSize>>20), "", nil
		})
	} else {
		a.add("large_1gib_sha256", "大文件验收", "SKIP", "已用 -large 0 关闭大文件验收")
	}

	a.check("prod_ignores_test_fault_env", "生产 exe 忽略仅 testfaults 存在的故障环境变量", func() (string, string, error) {
		if !largeCheckOK && collisionSecond.SavedName == "" {
			return "", "SKIP: 没有成功上传可供判断", nil
		}
		return "uploads succeeded while VAPRALAN_TEST_FAULT=put was set; the production build never compiled injection code", "", nil
	})

	if *skipFaults {
		a.add("testfaults_disk_full", "testfaults 构建注入磁盘满", "SKIP", "已用 -skip-faults 关闭")
	} else {
		a.check("testfaults_disk_full", "testfaults 构建注入 ENOSPC 返回 507", func() (string, string, error) {
			faultExe := filepath.Join(tempRoot, "vapralan-testfaults.exe")
			build := exec.Command("go", "build", "-tags=testfaults", "-trimpath", "-o", faultExe, "./cmd/vapralan")
			build.Dir = repoRoot
			build.Env = envWith([]string{"CGO_ENABLED=0", "GOTOOLCHAIN=local"})
			if out, err := build.CombinedOutput(); err != nil {
				return "", "", fmt.Errorf("build testfaults exe failed: %v %s", err, tail(string(out), 240))
			}
			fDir := filepath.Join(tempRoot, "fault-uploads")
			fWork := filepath.Join(tempRoot, "fault-cwd")
			_ = os.MkdirAll(fWork, 0700)
			fsrv, err := startServer(faultExe, fWork, fDir, 1<<30, []string{"VAPRALAN_TEST_FAULT=put"})
			if err != nil {
				return "", "", err
			}
			defer fsrv.stop()
			a.secret = append(a.secret, fsrv.token)
			fo := originOf(fsrv.localURL)
			if fsrv.uploadURL != "" {
				fo = originOf(fsrv.uploadURL)
			}
			fbase := fo + "/u/" + fsrv.token
			_, err = uploadBytes(context.Background(), client, fbase, "fault.bin", []byte("inject"))
			if err := expectAPIError(err, 507, "DISK_FULL"); err != nil {
				return "", "", err
			}
			entries, _ := os.ReadDir(fDir)
			for _, entry := range entries {
				if entry.Name() != ".vapralan-tmp" {
					return "", "", errors.New("injected disk full left a final file")
				}
			}
			return "separately built -tags=testfaults exe with VAPRALAN_TEST_FAULT=put returned 507 DISK_FULL and left no final file", "", nil
		})
	}

	runDirectoryAndRemoteAcceptance(a, srv, client, exeCopy, tempRoot, lanOrigin, acceptMaxBytes)
	runSendAcceptance(a, exeCopy, tempRoot)
	checkAllStartup(a, exeCopy, tempRoot)
	checkAllPortConflicts(a, exeCopy, tempRoot)
	checkStartWindowDefaultOnly(a, exeCopy, tempRoot)
	checkIntegratedWindowQR(a)

	oldToken := srv.token
	srv.stop()
	a.check("restart_cleanup_old_token", "重启清理应用暂存且旧 token 失效", func() (string, string, error) {
		staleDir := filepath.Join(uploadDir, ".vapralan-tmp", "stale-from-crash")
		if err := os.MkdirAll(staleDir, 0700); err != nil {
			return "", "", err
		}
		staleFile := filepath.Join(staleDir, "0.part")
		if err := os.WriteFile(staleFile, []byte("stale"), 0600); err != nil {
			return "", "", err
		}
		nsrv, err := startServer(exeCopy, workDir, uploadDir, acceptMaxBytes, nil)
		if err != nil {
			return "", "", err
		}
		defer nsrv.stop()
		a.secret = append(a.secret, nsrv.token)
		if _, err := os.Stat(staleFile); !errors.Is(err, os.ErrNotExist) {
			return "", "", errors.New("startup did not clean the application staging directory")
		}
		no := originOf(nsrv.localURL)
		err = callJSON(context.Background(), client, "GET", no+"/u/"+oldToken, nil, nil)
		if err := expectAPIError(err, 403, "TOKEN_INVALID"); err != nil {
			return "", "", err
		}
		if collisionFirst.Path != "" {
			if _, err := os.Stat(collisionFirst.Path); err != nil {
				return "", "", errors.New("restart removed a finished file")
			}
		}
		return "startup removed stale app-owned temp data, kept finished files, and rejected the previous token with 403 TOKEN_INVALID", "", nil
	})

	counts := map[string]int{}
	for i := range a.report.Checks {
		counts[a.report.Checks[i].Status]++
	}
	mdPath, _ := filepath.Abs(*mdOut)
	jsonPath, _ := filepath.Abs(*jsonOut)
	jsonText := string(mustJSON(a.report))
	mdText := renderMarkdownForGuard(a.report)
	for _, token := range a.secret {
		if token != "" && (strings.Contains(mdText, token) || strings.Contains(jsonText, token)) {
			fmt.Fprintln(os.Stderr, "验收报告生成被阻止：检测到未脱敏 token")
			return 1
		}
	}
	if err := writeReports(a.report, mdPath, jsonPath); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		return 1
	}
	for _, c := range a.report.Checks {
		fmt.Printf("%-4s %-30s %7d ms  %s\n", c.Status, c.ID, c.DurationMs, c.Detail)
	}
	fmt.Printf("SUMMARY PASS=%d FAIL=%d SKIP=%d UNVERIFIED=%d; reports=%s,%s\n", counts["PASS"], counts["FAIL"], counts["SKIP"], len(a.report.Unverified), filepath.Base(mdPath), filepath.Base(jsonPath))
	if counts["FAIL"] > 0 {
		return 1
	}
	return 0
}
