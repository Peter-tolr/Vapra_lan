// Package sendcli implements the `vapralan.exe send` LAN PC-to-phone mode.
// It is intentionally separate from the existing upload/relay default startup.
package sendcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"vapralan/internal/config"
	"vapralan/internal/netguard"
	"vapralan/internal/qr"
	"vapralan/internal/sendpc"
	"vapralan/internal/sendui"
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

func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vapralan send", flag.ContinueOnError)
	fs.SetOutput(stderr)
	port := fs.Int("send-port", sendpc.DefaultPort, "PC→手机发送端口（tcp4；默认 18081）")
	lanIP := fs.String("lan-ip", "", "二维码中公布的 RFC1918 IPv4 地址")
	maxBytes := fs.Int64("max-file-bytes", config.DefaultMaxFileBytes, "单文件字节上限")
	allowFW := fs.Bool("allow-firewall", false, "管理员运行时添加发送端口的 private/domain 入站规则")
	noWindow := fs.Bool("no-window", false, "不开浮窗，仅运行发送服务（自动化/排障）")
	sndBuf := fs.Int("send-sndbuf-bytes", 0, "SO_SNDBUF 请求值；0=系统自动调优（默认）")
	pcName := fs.String("pc-name", "", "二维码和手机端显示的电脑名")
	var sendFiles stringList
	fs.Var(&sendFiles, "send-file", "启动时加入发送队列的文件（可重复）")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: vapralan send [选项] [文件 ...]")
		fmt.Fprintln(stderr, "只做局域网 PC → 手机 APP 发送；不做远程或 P2P。发送使用明文 TCP，仅 RFC1918/回环来源。")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *port < 0 || *port > 65535 {
		fmt.Fprintln(stderr, "send-port 必须在 0 到 65535 之间")
		return 2
	}
	if *maxBytes <= 0 {
		fmt.Fprintln(stderr, "max-file-bytes 必须大于 0")
		return 2
	}
	paths := append([]string(sendFiles), fs.Args()...)
	winProbe := windiag.Probe(*port)
	snapshot, err := netguard.DiscoverWithOptions(*lanIP, netguard.DiscoverOptions{VirtualAdapters: windiag.VirtualAdapterNames(winProbe.Adapters)})
	if err != nil {
		fmt.Fprintf(stderr, "发送设置失败: %v\n", err)
		return 2
	}
	if !snapshot.HasPrimary {
		fmt.Fprintln(stderr, "发送模式不可用：没有找到可用的 RFC1918 IPv4 地址；手机和电脑需要连接同一 Wi-Fi。")
		return 1
	}
	host := snapshot.Primary.IP
	srv, err := sendpc.Start(sendpc.Config{Port: *port, Host: host, PCName: *pcName, MaxFileBytes: *maxBytes, AccessLog: stderr, SendBufferBytes: *sndBuf})
	if err != nil {
		fmt.Fprintf(stderr, "发送启动失败: %v\n", err)
		return 1
	}
	defer srv.Close()
	actual := srv.Port()
	if *allowFW {
		if err := windiag.AddSendAllowRule(actual); err != nil {
			fmt.Fprintf(stderr, "发送启动失败: %v\n", err)
			fmt.Fprintln(stderr, windiag.PublicNetworkWarning())
			return 1
		}
	}
	if len(paths) > 0 {
		srv.EnqueuePaths(paths)
	}
	pair := srv.Pairing()

	// stdout machine lines and the terminal QR are pairing data. The token is
	// intentionally only present in the URI (never in logs, stderr or reports).
	var qrBuf strings.Builder
	if code := srv.QR(); code != nil {
		_ = qr.RenderTerminal(&qrBuf, code.Matrix)
		fmt.Fprint(stdout, qrBuf.String())
		fmt.Fprintln(stdout)
	}
	fmt.Fprintf(stdout, "SEND_PAIR_URI=%s\nSEND_HOST=%s\nSEND_PORT=%d\nSEND_NAME=%s\nSEND_PLAINTEXT_TCP=1\n", pair.URI, pair.Host, actual, pair.PCName)
	fmt.Fprintln(stdout, "用 Vapra Receiver 手机 APP 扫描二维码或手动输入 host/port/token；手机与电脑需同一 Wi-Fi、非访客网络、手机无 VPN/代理。")
	fmt.Fprintln(stdout, "LAN 发送为明文 TCP，仅限 RFC1918/回环来源；不要把发送端口映射到公网。")
	fmt.Fprintln(stdout, "电脑端：把文件拖到发送浮窗，或点“选择文件”；关闭窗口默认最小化到托盘，托盘菜单可明确退出。")
	if *noWindow {
		fmt.Fprintln(stdout, "当前 -no-window：未启动浮窗，按 Ctrl+C 退出。")
	}
	fmt.Fprintln(stdout, "发送诊断：")
	sendReport := windiag.ProbeNamed(actual, windiag.SendAllowRuleName(actual))
	for _, line := range sendDiagnosticLines(actual, snapshot, sendReport) {
		fmt.Fprintln(stdout, "  "+line)
	}
	fmt.Fprintf(stdout, "  建议：确认手机和电脑同一 Wi-Fi 且不是访客网络、手机无 VPN/代理；如需放行，以管理员运行 vapralan.exe send -allow-firewall（只添加 private,domain 的 TCP %d 入站规则，Public 不生效，不自动添加 Public 规则）。\n", actual)

	if *noWindow {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		<-ctx.Done()
		return 0
	}
	if err := sendui.Run(srv); err != nil {
		fmt.Fprintf(stderr, "发送浮窗失败: %v\n", err)
		return 1
	}
	return 0
}

func sendDiagnosticLines(port int, snap netguard.Snapshot, report windiag.Report) []string {
	lines := []string{fmt.Sprintf("发送监听：0.0.0.0:%d（实际端口 %d，仅 tcp4）", port, port)}
	for _, p := range report.Profiles {
		lines = append(lines, fmt.Sprintf("网络：%s（%s）→ %s", p.InterfaceAlias, p.Name, p.NetworkCategory))
	}
	if windiag.HasPublicNetwork(report) {
		lines = append(lines, windiag.PublicNetworkWarning())
	}
	if len(report.FirewallProfiles) > 0 {
		var states []string
		for _, f := range report.FirewallProfiles {
			state := "关闭"
			if f.Enabled {
				state = "启用"
			}
			states = append(states, f.Name+"="+state)
		}
		lines = append(lines, "Windows 防火墙："+strings.Join(states, "；"))
	}
	if len(report.MatchingRules) > 0 {
		lines = append(lines, fmt.Sprintf("当前发送端口已找到 %d 条 Vapra LAN Send TCP %d 入站规则", len(report.MatchingRules), port))
	} else {
		lines = append(lines, fmt.Sprintf("当前发送端口未找到 Vapra LAN Send TCP %d 入站规则", port))
	}
	lines = append(lines, fmt.Sprintf("二维码公布地址：%s（%s）", snap.Primary.IP, snap.Primary.Interface))
	for _, c := range snap.Candidates {
		if c.Virtual && c.IP != snap.Primary.IP {
			lines = append(lines, fmt.Sprintf("忽略虚拟/VPN 地址：%s（%s）", c.IP, c.Interface))
		}
	}
	return lines
}
