// Package startcli runs the LAN upload and PC-to-phone send services in one process.
package startcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"vapralan/internal/config"
	"vapralan/internal/faults"
	"vapralan/internal/netguard"
	"vapralan/internal/sendpc"
	"vapralan/internal/sendui"
	"vapralan/internal/server"
	"vapralan/internal/token"
	"vapralan/internal/upload"
	"vapralan/internal/windiag"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ";") }
func (s *stringList) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("send-file 路径不能为空")
	}
	*s = append(*s, v)
	return nil
}

type options struct {
	dir                                 string
	port, sendPort                      int
	lanIP                               string
	maxBytes                            int64
	uploadChunkSize                     int64
	noWindow, noOpen, openPage, allowFW bool
	pcName                              string
	files                               []string
	sendBuf                             int
}

func parse(args []string, errOut io.Writer) (options, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return options{}, fmt.Errorf("获取用户目录: %w", err)
	}
	fs := flag.NewFlagSet("vapralan start", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var o options
	var files stringList
	fs.StringVar(&o.dir, "dir", config.DefaultDir(home), "上传目录")
	fs.IntVar(&o.port, "port", config.DefaultPort, "HTTP 上传端口（默认 18080）")
	fs.IntVar(&o.sendPort, "send-port", sendpc.DefaultPort, "PC→手机发送端口（默认 18081）")
	fs.StringVar(&o.lanIP, "lan-ip", "", "要公布的 RFC1918 IPv4 地址")
	fs.Int64Var(&o.maxBytes, "max-file-bytes", config.DefaultMaxFileBytes, "两个方向共同使用的单文件上限")
	fs.Int64Var(&o.uploadChunkSize, "upload-chunk-size", upload.ChunkSize, "局域网上传分片字节数（1–16 MiB）")
	fs.BoolVar(&o.noWindow, "no-window", false, "不创建窗口（仅自动验收/排障）")
	fs.BoolVar(&o.openPage, "open-page", false, "显式自动用系统浏览器打开本地管理页（默认只显示浮窗）")
	fs.BoolVar(&o.noOpen, "no-open", false, "兼容旧脚本：明确不自动打开本地页（现在的默认行为）")
	fs.BoolVar(&o.allowFW, "allow-firewall", false, "管理员运行时为两个端口添加 private/domain 规则")
	fs.StringVar(&o.pcName, "pc-name", "", "APP 中显示的电脑名")
	fs.IntVar(&o.sendBuf, "send-sndbuf-bytes", 0, "SO_SNDBUF 请求值；0=系统自动调优（默认）")
	fs.Var(&files, "send-file", "启动时加入发送队列的文件（可重复）")
	fs.Usage = func() { fmt.Fprintln(errOut, "用法: vapralan start [选项] [发送文件 ...]"); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	o.files = append([]string(files), fs.Args()...)
	if o.openPage && o.noOpen {
		return options{}, errors.New("-open-page 与 -no-open 不能同时使用")
	}
	if o.port < 0 || o.port > 65535 {
		return options{}, errors.New("port 必须在 0 到 65535 之间")
	}
	if o.sendPort < 0 || o.sendPort > 65535 {
		return options{}, errors.New("send-port 必须在 0 到 65535 之间")
	}
	if o.port != 0 && o.port == o.sendPort {
		return options{}, fmt.Errorf("上传端口和发送端口不能相同（%d）；请用 -port 或 -send-port 修改其中一个", o.port)
	}
	if o.maxBytes <= 0 {
		return options{}, errors.New("max-file-bytes 必须大于 0")
	}
	if o.uploadChunkSize != upload.ChunkSize && (o.uploadChunkSize < 1<<20 || o.uploadChunkSize > upload.MaxLANChunkSize) {
		return options{}, errors.New("upload-chunk-size 必须在 1 MiB 到 16 MiB 之间")
	}
	if strings.TrimSpace(o.dir) == "" || strings.ContainsAny(o.dir, "\r\n") {
		return options{}, errors.New("上传目录不能为空或包含换行符")
	}
	abs, err := filepath.Abs(o.dir)
	if err != nil {
		return options{}, fmt.Errorf("解析上传目录: %w", err)
	}
	o.dir = abs
	return o, nil
}

type runtimeState struct {
	send    *sendpc.Server
	http    *http.Server
	ln      net.Listener
	manager *upload.Manager
	disk    *upload.Disk
	ready   atomic.Bool
}

func Run(args []string, stdout, stderr io.Writer) int {
	o, err := parse(args, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		quiet := false
		for _, a := range args {
			if a == "-no-window" || a == "--no-window" || strings.HasPrefix(a, "-no-window=") {
				quiet = true
			}
		}
		if !quiet {
			showStartupFailure("Vapra LAN 启动失败", err.Error())
		}
		return 2
	}
	code, msg := run(o, stdout, stderr)
	if code != 0 && !o.noWindow {
		showStartupFailure("Vapra LAN 启动失败", msg)
	}
	return code
}

func fail(stderr io.Writer, msg string) (int, string) {
	if msg != "" {
		fmt.Fprintln(stderr, "启动失败: "+msg)
	}
	return 1, msg
}

func run(o options, stdout, stderr io.Writer) (int, string) {
	windiagReport := windiag.Probe(o.port)
	snap, err := netguard.DiscoverWithOptions(o.lanIP, netguard.DiscoverOptions{VirtualAdapters: windiag.VirtualAdapterNames(windiagReport.Adapters)})
	if err != nil {
		return fail(stderr, fmt.Sprintf("网络诊断失败: %v", err))
	}
	if !snap.HasPrimary {
		return fail(stderr, "没有可用的 RFC1918 IPv4 地址；请连接普通局域网 Wi-Fi，或用 -lan-ip 指定本机地址。未启动任何服务。")
	}
	disk, err := upload.OpenDisk(o.dir)
	if err != nil {
		return fail(stderr, fmt.Sprintf("上传目录不可用: %v", err))
	}
	defer disk.Close()
	if err := disk.Cleanup(); err != nil {
		return fail(stderr, fmt.Sprintf("清理上传暂存失败: %v", err))
	}
	storage := faults.Wrap(disk)
	manager := upload.NewManager(storage, o.maxBytes)
	defer manager.Close()
	uploadTok, err := token.Generate()
	if err != nil {
		return fail(stderr, fmt.Sprintf("生成上传令牌失败: %v", err))
	}
	sendTok, err := token.Generate()
	if err != nil {
		return fail(stderr, fmt.Sprintf("生成发送令牌失败: %v", err))
	}
	for i := 0; sendTok == uploadTok && i < 4; i++ {
		sendTok, err = token.Generate()
		if err != nil {
			return fail(stderr, fmt.Sprintf("生成发送令牌失败: %v", err))
		}
	}
	if sendTok == uploadTok {
		return fail(stderr, "无法生成两个独立 token")
	}
	uploadLn, err := net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(o.port))
	if err != nil {
		return fail(stderr, fmt.Sprintf("上传端口 %d 不可用，可能已被占用；请关闭占用程序，或用 -port 指定其他端口。未启动发送服务。", o.port))
	}
	uploadPort := uploadLn.Addr().(*net.TCPAddr).Port
	defer uploadLn.Close()
	sendSrv, err := sendpc.Start(sendpc.Config{Port: o.sendPort, Host: snap.Primary.IP, PCName: o.pcName, MaxFileBytes: o.maxBytes, AccessLog: stderr, Token: sendTok, SendBufferBytes: o.sendBuf})
	if err != nil {
		return fail(stderr, fmt.Sprintf("发送端口 %d 不可用，可能已被占用；请关闭占用程序，或用 -send-port 指定其他端口。未保留上传服务。", o.sendPort))
	}
	defer sendSrv.Close()
	sendPort := sendSrv.Port()
	var ready atomic.Bool
	app, err := server.New(server.Options{Token: uploadTok, Port: uploadPort, Snapshot: snap, Manager: manager, Storage: storage, MaxFileBytes: o.maxBytes, UploadChunkSize: o.uploadChunkSize, AccessLog: stderr, Integrated: true, LockLAN: true, Send: sendSrv, SendStatus: func() server.SendStatus {
		p := sendSrv.Pairing()
		sn := sendSrv.Snapshot()
		return server.SendStatus{Ready: ready.Load(), Connected: sn.Connected, Device: sn.Device, Remote: sn.Remote, PCName: p.PCName, Host: p.Host, Port: p.Port, PairURI: p.URI, Token: p.Token, QR: sendSrv.QR()}
	}})
	if err != nil {
		return fail(stderr, fmt.Sprintf("初始化 HTTP 服务失败: %v", err))
	}
	defer app.Close()
	var createdRules []string
	startupOK := false
	if o.allowFW {
		createdRules, err = windiag.AddAllowRules([]windiag.NamedRule{{Name: windiag.AllowRuleName(uploadPort), Port: uploadPort, Kind: windiag.RuleUpload}, {Name: windiag.SendAllowRuleName(sendPort), Port: sendPort, Kind: windiag.RuleSend}})
		if err != nil {
			return fail(stderr, fmt.Sprintf("防火墙规则未添加：%v；已回滚本轮服务，可用管理员重试或用 -port/-send-port 换端口。%s", err, windiag.PublicNetworkWarning()))
		}
	}
	defer func() {
		if !startupOK && len(createdRules) > 0 {
			_ = windiag.RemoveRulesAddedThisRun(createdRules)
		}
	}()
	lines, advice := windiag.Format(uploadPort, windiagReport, snap)
	lines = append([]string{fmt.Sprintf("发送监听：0.0.0.0:%d（实际端口 %d，仅 tcp4）", sendPort, sendPort)}, lines...)
	lines = append(lines, fmt.Sprintf("发送防火墙规则名：Vapra LAN Send TCP %d", sendPort))
	if o.allowFW {
		lines = append([]string{"已请求防火墙放行：上传 TCP " + strconv.Itoa(uploadPort) + " 与发送 TCP " + strconv.Itoa(sendPort) + "，仅 private/domain；Public 网络下不适用。"}, lines...)
	}
	hs := &http.Server{Handler: app, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	serveErr := make(chan error, 1)
	go func() { serveErr <- hs.Serve(uploadLn) }()
	ready.Store(true)
	if len(o.files) > 0 {
		sendSrv.EnqueuePaths(o.files)
	}
	autoOpen := shouldOpenPage(o.openPage, o.noOpen)
	fmt.Fprintf(stdout, "MODE=lan\nROLES=upload,send\nAUTO_OPEN_PAGE=%t\nUPLOAD_URL=%s\nLOCAL_URL=%s\nUPLOAD_DIR=%s\nSEND_PAIR_URI=%s\nSEND_PORT=%d\nSEND_HOST=%s\n", autoOpen, app.ActiveUploadURL(), app.LocalURL(), o.dir, sendSrv.Pairing().URI, sendPort, snap.Primary.IP)
	fmt.Fprintln(stdout, "两个二维码用途不同：上传在手机浏览器扫；发送只在 Vapra Receiver APP 里扫。")
	fmt.Fprintln(stdout, "启动诊断：")
	for _, line := range lines {
		fmt.Fprintln(stdout, "  "+line)
	}
	fmt.Fprintln(stdout, "  "+advice)
	// start is window-first: opening a browser is an explicit opt-in. -no-open
	// remains accepted for old scripts and is equivalent to the new default.
	if autoOpen {
		_ = openBrowser(app.LocalURL())
	}
	startupOK = true
	if o.noWindow {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		select {
		case <-ctx.Done():
			_ = hs.Shutdown(context.Background())
		case e := <-serveErr:
			if e != nil && !errors.Is(e, http.ErrServerClosed) {
				msg := fmt.Sprintf("HTTP 服务异常退出：%v；发送服务已一并停止", e)
				fmt.Fprintln(stderr, "服务错误: "+msg)
				return 1, msg
			}
		}
		return 0, ""
	}
	uiErr := make(chan error, 1)
	go func() {
		uiErr <- sendui.RunIntegrated(sendSrv, func() sendui.UploadInfo {
			return sendui.UploadInfo{Ready: ready.Load(), URL: app.ActiveUploadURL(), QR: app.QR(), Dir: manager.ActiveStorage().RootPath(), Mode: "lan", LocalURL: app.LocalURL()}
		})
	}()
	select {
	case e := <-uiErr:
		if e != nil {
			msg := fmt.Sprintf("窗口启动失败：%v；两个监听已停止", e)
			fmt.Fprintln(stderr, "服务错误: "+msg)
			return 1, msg
		}
	case e := <-serveErr:
		if e != nil && !errors.Is(e, http.ErrServerClosed) {
			msg := fmt.Sprintf("HTTP 服务异常退出：%v；发送服务已一并停止", e)
			fmt.Fprintln(stderr, "服务错误: "+msg)
			return 1, msg
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(ctx)
	return 0, ""
}

func shouldOpenPage(openPage, legacyNoOpen bool) bool { return openPage && !legacyNoOpen }

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
