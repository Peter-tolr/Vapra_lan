// Package firewallcli adds only the named Vapra LAN firewall rules requested.
package firewallcli

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"vapralan/internal/windiag"
)

func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vapralan firewall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	scope := fs.String("scope", "all", "upload、send 或 all")
	up := fs.Int("port", 18080, "上传端口")
	send := fs.Int("send-port", 18081, "发送端口")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "不接受位置参数")
		return 2
	}
	scopes := strings.ToLower(strings.TrimSpace(*scope))
	if scopes != "upload" && scopes != "send" && scopes != "all" {
		fmt.Fprintln(stderr, "scope 只能是 upload、send 或 all")
		return 2
	}
	if *up < 1 || *up > 65535 {
		fmt.Fprintln(stderr, "port 必须在 1 到 65535 之间")
		return 2
	}
	if *send < 1 || *send > 65535 {
		fmt.Fprintln(stderr, "send-port 必须在 1 到 65535 之间")
		return 2
	}
	var rules []windiag.NamedRule
	if scopes == "upload" || scopes == "all" {
		rules = append(rules, windiag.NamedRule{Name: windiag.AllowRuleName(*up), Port: *up, Kind: windiag.RuleUpload})
	}
	if scopes == "send" || scopes == "all" {
		rules = append(rules, windiag.NamedRule{Name: windiag.SendAllowRuleName(*send), Port: *send, Kind: windiag.RuleSend})
	}
	created, err := windiag.AddAllowRules(rules)
	if err != nil {
		fmt.Fprintln(stderr, "防火墙规则未修改："+err.Error())
		fmt.Fprintln(stderr, "请右键相应 .cmd 选择「以管理员身份运行」，或使用管理员终端运行 vapralan.exe start -allow-firewall。")
		fmt.Fprintln(stderr, windiag.PublicNetworkWarning())
		return 1
	}
	for _, r := range rules {
		state := "已存在且符合要求（未修改）"
		for _, name := range created {
			if name == r.Name {
				state = "本轮已添加"
			}
		}
		fmt.Fprintf(stdout, "防火墙规则：%s，端口 %d（private/domain 入站；%s）\n", r.Name, r.Port, strconv.Itoa(r.Port)+"；"+state)
	}
	fmt.Fprintln(stdout, windiag.PublicNetworkWarning())
	return 0
}
