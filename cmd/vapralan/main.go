package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"vapralan/internal/config"
	"vapralan/internal/faults"
	"vapralan/internal/firewallcli"
	"vapralan/internal/netguard"
	"vapralan/internal/qr"
	"vapralan/internal/relaycli"
	"vapralan/internal/sendcli"
	"vapralan/internal/server"
	"vapralan/internal/startcli"
	"vapralan/internal/token"
	"vapralan/internal/upload"
	"vapralan/internal/windiag"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "relay" {
		return relaycli.Run(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "send" {
		return sendcli.Run(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "start" {
		return startcli.Run(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "firewall" {
		return firewallcli.Run(args[1:], stdout, stderr)
	}
	cfg, err := config.Parse(args, "", stderr)
	if err != nil {
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return 2
	}
	disk, err := upload.OpenDisk(cfg.Dir)
	if err != nil {
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return 1
	}
	defer disk.Close()
	if err := disk.Cleanup(); err != nil {
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return 1
	}
	storage := faults.Wrap(disk)
	tok, err := token.Generate()
	if err != nil {
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return 1
	}
	ln, err := net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(cfg.Port))
	if err != nil {
		fmt.Fprintf(stderr, "启动失败: 端口 %d 不可用，可能已被占用；请关闭占用该端口的程序，或用 -port 指定其他端口（%v）。\n", cfg.Port, err)
		return 1
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	if cfg.AllowFirewall {
		if err := windiag.AddAllowRule(actualPort); err != nil {
			_ = ln.Close()
			fmt.Fprintf(stderr, "启动失败: %v\n", err)
			fmt.Fprintln(stderr, windiag.PublicNetworkWarning())
			return 1
		}
	}
	winReport := windiag.Probe(actualPort)
	snapshot, err := netguard.DiscoverWithOptions(cfg.LANIP, netguard.DiscoverOptions{VirtualAdapters: windiag.VirtualAdapterNames(winReport.Adapters)})
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return 1
	}
	diagLines, advice := windiag.Format(actualPort, winReport, snapshot)
	if cfg.AllowFirewall {
		diagLines = append([]string{fmt.Sprintf("已请求防火墙放行：TCP %d，仅 private/domain；若当前网络是 Public，该规则尚不适用。", actualPort)}, diagLines...)
	}
	manager := upload.NewManager(storage, cfg.MaxFileBytes)
	defer manager.Close()
	app, err := server.New(server.Options{Token: tok, Port: actualPort, Snapshot: snapshot, Manager: manager, Storage: storage, MaxFileBytes: cfg.MaxFileBytes, UploadChunkSize: cfg.UploadChunkSize, AccessLog: stderr, DiagLines: diagLines, Advice: advice, RemoteRelay: cfg.RemoteRelay, RemoteCAFile: cfg.RemoteCAFile})
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "启动失败: %v\n", err)
		return 1
	}
	defer app.Close()
	if cfg.Mode == "remote" {
		if err := app.SetTransportMode("remote", cfg.RemoteRelay, cfg.RemoteCAFile); err != nil {
			_ = ln.Close()
			fmt.Fprintf(stderr, "启动失败: %v\n", err)
			return 1
		}
	}
	httpServer := &http.Server{
		Handler: app, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0),
	}
	serveLn := &modeFilteringListener{Listener: ln, isRemote: func() bool { return app.Mode() == server.ModeRemote }}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.Serve(serveLn) }()

	// User-facing startup output is stdout-only. These machine-readable lines are parsed by acceptance.
	if app.QR() != nil {
		fmt.Fprintln(stdout)
		_ = qr.RenderTerminal(stdout, app.QR().Matrix)
		fmt.Fprintln(stdout)
	} else {
		fmt.Fprintln(stdout, "当前网络不在支持范围：没有可用的 RFC1918 IPv4 地址，未生成上传二维码。")
	}
	fmt.Fprintf(stdout, "MODE=%s\nUPLOAD_URL=%s\nLOCAL_URL=%s\nUPLOAD_DIR=%s\n", cfg.Mode, app.ActiveUploadURL(), app.LocalURL(), cfg.Dir)
	if cfg.Mode == "remote" && app.RemoteURL() != "" {
		fmt.Fprintf(stdout, "REMOTE_URL=%s\n", app.RemoteURL())
		fmt.Fprintln(stdout, "当前为远程模式：扫描上方二维码，通过加密中继上传；局域网直连上传入口已关闭。")
	} else {
		fmt.Fprintln(stdout, "在手机与电脑连接同一个局域网 Wi-Fi 后，扫描上方二维码或打开 UPLOAD_URL。")
	}
	fmt.Fprintln(stdout, "\n启动诊断：")
	for _, line := range diagLines {
		fmt.Fprintln(stdout, "  "+line)
	}
	fmt.Fprintln(stdout, "  "+advice)
	if urls := app.CandidateURLs(); cfg.Mode == "lan" && len(urls) > 0 {
		fmt.Fprintln(stdout, "候选上传 URL（首选在前）：")
		for _, u := range urls {
			fmt.Fprintln(stdout, "  "+u)
		}
	}
	if !cfg.NoOpen {
		_ = openBrowser(app.LocalURL())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "服务错误: %v\n", err)
			return 1
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = httpServer.Shutdown(shutdownCtx)
		cancel()
	}
	return 0
}

// modeFilteringListener closes non-loopback TCP connections before any HTTP is
// parsed while remote mode is active. The application source guard and mode
// gate remain as defense in depth; switching back to LAN re-enables the socket.
type modeFilteringListener struct {
	net.Listener
	isRemote func() bool
}

func (l *modeFilteringListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.isRemote == nil || !l.isRemote() {
			return c, nil
		}
		src, ok := netguard.SourceIPv4(c.RemoteAddr().String())
		if ok && src.IsLoopback() {
			return c, nil
		}
		_ = c.Close()
	}
}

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
