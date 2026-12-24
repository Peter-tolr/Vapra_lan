// Package windiag gathers Windows network/firewall diagnostics without changing state.
package windiag

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"vapralan/internal/netguard"
)

type NetworkProfile struct {
	InterfaceAlias   string `json:"InterfaceAlias"`
	Name             string `json:"Name"`
	NetworkCategory  string `json:"NetworkCategory"`
	IPv4Connectivity string `json:"IPv4Connectivity"`
}

type FirewallProfile struct {
	Name                 string `json:"Name"`
	Enabled              bool   `json:"Enabled"`
	DefaultInboundAction string `json:"DefaultInboundAction"`
}

type FirewallRule struct {
	DisplayName string `json:"DisplayName"`
	Profile     string `json:"Profile"`
	Program     string `json:"Program"`
	LocalPort   string `json:"LocalPort"`
	Protocol    string `json:"Protocol"`
	Enabled     bool   `json:"Enabled"`
	Direction   string `json:"Direction"`
	Action      string `json:"Action"`
}

type Adapter struct {
	Name                 string `json:"Name"`
	InterfaceDescription string `json:"InterfaceDescription"`
	Status               string `json:"Status"`
	Virtual              bool   `json:"Virtual"`
	HardwareInterface    bool   `json:"HardwareInterface"`
	IfIndex              int    `json:"IfIndex"`
}

type Report struct {
	Port             int
	Profiles         []NetworkProfile
	FirewallProfiles []FirewallProfile
	Adapters         []Adapter
	MatchingRules    []FirewallRule
	Error            string
}

func (r Report) Known() bool { return r.Error == "" }

const publicNetworkSettingsPath = "设置 > 网络和 Internet > 当前 Wi-Fi 属性"

// PublicNetworkWarning explains why the opt-in private/domain rule cannot
// make the upload work on a Public network and where the user can change the
// network category. It deliberately does not suggest adding a Public rule.
func PublicNetworkWarning() string {
	return "如果当前网络配置文件是 Public，Windows 防火墙的 private/domain 入站规则不生效，手机无法上传或连接电脑。" +
		"请到 Windows " + publicNetworkSettingsPath + " 中把网络类型改为“专用”。" +
		"程序不会自动添加 Public 规则。"
}

// HasPublicNetwork reports whether Windows currently classifies any active
// network connection as Public.
func HasPublicNetwork(report Report) bool {
	for _, p := range report.Profiles {
		if categoryKey(p.NetworkCategory) == "public" {
			return true
		}
	}
	return false
}

func AllowRuleName(port int) string {
	return fmt.Sprintf("Vapra LAN TCP %d", port)
}

// SendAllowRuleName distinguishes PC-to-phone TCP rules from upload rules.
func SendAllowRuleName(port int) string {
	return fmt.Sprintf("Vapra LAN Send TCP %d", port)
}

// RuleKind identifies which local service a firewall rule belongs to.
type RuleKind string

const (
	RuleUpload RuleKind = "upload"
	RuleSend   RuleKind = "send"
)

func RuleName(kind RuleKind, port int) string {
	if kind == RuleSend {
		return SendAllowRuleName(port)
	}
	return AllowRuleName(port)
}

// NamedRule is one exact Vapra firewall rule requested by the user.
type NamedRule struct {
	Name string
	Port int
	Kind RuleKind
}

// AllowRuleArgs returns the exact netsh add arguments for a named rule.
// It never adds a Public-profile rule. If Public support is ever added, the
// rule must also restrict RemoteAddress to RFC1918 subnets, and the exposure
// risk must be documented; do not add an unrestricted Public allow rule.
func AllowRuleArgs(name string, port int) []string {
	return []string{"advfirewall", "firewall", "add", "rule", "name=" + name,
		"dir=in", "action=allow", "protocol=TCP", "localport=" + strconv.Itoa(port),
		"profile=private,domain", "enable=yes"}
}

func DeleteRuleArgs(name string) []string {
	return []string{"advfirewall", "firewall", "delete", "rule", "name=" + name}
}

// RuleIsPrivateDomainAllow reports whether a rule has the exact safe shape
// Vapra creates. It is used to avoid silently replacing a conflicting rule.
func RuleIsPrivateDomainAllow(r FirewallRule) bool {
	if !r.Enabled || !strings.EqualFold(r.Direction, "Inbound") || !strings.EqualFold(r.Action, "Allow") {
		return false
	}
	hasPrivate, hasDomain := false, false
	for _, f := range strings.FieldsFunc(strings.ToLower(r.Profile), func(r rune) bool { return r == ',' || r == ' ' }) {
		if f == "private" {
			hasPrivate = true
		}
		if f == "domain" {
			hasDomain = true
		}
	}
	return hasPrivate && hasDomain
}

func addRuleArgs(port int) []string {
	return []string{"advfirewall", "firewall", "add", "rule", "name=" + AllowRuleName(port),
		"dir=in", "action=allow", "protocol=TCP", "localport=" + strconv.Itoa(port),
		"profile=private,domain", "enable=yes"}
}

func deleteRuleArgs(port int) []string {
	return []string{"advfirewall", "firewall", "delete", "rule", "name=" + AllowRuleName(port)}
}

// VirtualAdapterNames returns adapter names the Windows API identifies as virtual.
func VirtualAdapterNames(adapters []Adapter) map[string]bool {
	out := make(map[string]bool)
	for _, a := range adapters {
		if a.Virtual || !a.HardwareInterface {
			out[a.Name] = true
		}
	}
	return out
}

func virtualAdapterNamesList(report Report) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range report.Adapters {
		if a.Virtual || !a.HardwareInterface {
			if !seen[a.Name] {
				seen[a.Name] = true
				out = append(out, a.Name)
			}
		}
	}
	for _, c := range report.Adapters {
		_ = c
	}
	sort.Strings(out)
	return out
}

func categoryKey(category string) string {
	c := strings.ToLower(category)
	switch {
	case strings.Contains(c, "public"):
		return "public"
	case strings.Contains(c, "private"):
		return "private"
	case strings.Contains(c, "domain"):
		return "domain"
	default:
		return c
	}
}

func categoryLabel(category string) string {
	switch categoryKey(category) {
	case "public":
		return "公用（Public）"
	case "private":
		return "专用（Private）"
	case "domain":
		return "域（Domain）"
	default:
		return category
	}
}

func ruleCoversCategory(rule FirewallRule, category string) bool {
	key := categoryKey(category)
	fields := strings.FieldsFunc(strings.ToLower(rule.Profile), func(r rune) bool {
		return r == ',' || r == ' ' || r == ';' || r == '|'
	})
	for _, f := range fields {
		if f == "any" || f == "all" || f == key || (key == "domain" && f == "domainauthenticated") {
			return true
		}
	}
	return false
}

func firewallForCategory(report Report, category string) *FirewallProfile {
	key := categoryKey(category)
	for i := range report.FirewallProfiles {
		if categoryKey(report.FirewallProfiles[i].Name) == key {
			return &report.FirewallProfiles[i]
		}
	}
	return nil
}

func hasEffectiveAllowRule(report Report, category string) bool {
	for _, r := range report.MatchingRules {
		if r.Enabled && strings.EqualFold(r.Direction, "Inbound") && strings.EqualFold(r.Action, "Allow") && ruleCoversCategory(r, category) {
			return true
		}
	}
	return false
}

// Format builds token-free diagnostic lines shared by the terminal and local page.
func Format(port int, report Report, snap netguard.Snapshot) (lines []string, advice string) {
	lines = append(lines, fmt.Sprintf("监听地址：0.0.0.0:%d（实际端口 %d）", port, port))
	if report.Error != "" {
		lines = append(lines, "Windows 网络/防火墙诊断不可用："+report.Error)
	} else {
		if len(report.Profiles) == 0 {
			lines = append(lines, "Windows 网络配置：未检测到活动网络")
		}
		for _, p := range report.Profiles {
			lines = append(lines, fmt.Sprintf("网络配置：%s（%s）→ %s，IPv4 连通性 %s", p.InterfaceAlias, p.Name, categoryLabel(p.NetworkCategory), p.IPv4Connectivity))
		}
		if len(report.FirewallProfiles) == 0 {
			lines = append(lines, "Windows 防火墙：无法读取配置文件状态")
		} else {
			var parts []string
			for _, fp := range report.FirewallProfiles {
				state := "关闭"
				if fp.Enabled {
					state = "启用"
				}
				parts = append(parts, fmt.Sprintf("%s=%s", fp.Name, state))
			}
			lines = append(lines, "Windows 防火墙："+strings.Join(parts, "；"))
		}
		if len(report.MatchingRules) == 0 {
			lines = append(lines, fmt.Sprintf("当前端口入站规则：未找到 Vapra LAN TCP %d 的入站规则", port))
		} else {
			for _, r := range report.MatchingRules {
				lines = append(lines, fmt.Sprintf("当前端口入站规则：%s（启用=%v；方向=%s；动作=%s；Profile=%s；程序=%s；端口=%s）", r.DisplayName, r.Enabled, r.Direction, r.Action, r.Profile, r.Program, r.LocalPort))
			}
		}
	}
	if snap.DefaultRouteIP != "" {
		lines = append(lines, "默认路由地址："+snap.DefaultRouteIP)
	} else {
		lines = append(lines, "默认路由地址：未检测到")
	}
	if len(snap.Candidates) == 0 {
		lines = append(lines, "候选 RFC1918 地址：无")
	} else {
		lines = append(lines, "候选/忽略的 RFC1918 地址：")
		for _, c := range snap.Candidates {
			tag := "候选"
			if c.Virtual {
				tag = "忽略：VPN/虚拟网卡"
			} else if snap.HasPrimary && c.IP == snap.Primary.IP {
				tag = "首选"
			}
			if snap.DefaultRouteIP == c.IP {
				tag += "，默认路由"
			}
			lines = append(lines, fmt.Sprintf("  %s（%s）[%s]", c.IP, c.Interface, tag))
		}
	}
	for _, u := range snap.Unsupported {
		lines = append(lines, fmt.Sprintf("  忽略：%s（%s）[%s]", u.IP, u.Interface, u.Reason))
	}
	if report.Known() {
		virt := virtualAdapterNamesList(report)
		for _, c := range snap.Candidates {
			if c.Virtual && !contains(virt, c.Interface) {
				virt = append(virt, c.Interface)
			}
		}
		sort.Strings(virt)
		if len(virt) == 0 {
			lines = append(lines, "VPN/虚拟网卡：未检测到")
		} else {
			lines = append(lines, "VPN/虚拟网卡："+strings.Join(virt, "、"))
		}
	}

	blocked := false
	publicFound := HasPublicNetwork(report)
	if report.Known() {
		for _, p := range report.Profiles {
			fw := firewallForCategory(report, p.NetworkCategory)
			if fw != nil && fw.Enabled && !strings.EqualFold(fw.DefaultInboundAction, "Allow") && !hasEffectiveAllowRule(report, p.NetworkCategory) {
				blocked = true
			}
		}
	}
	if report.Known() && publicFound {
		lines = append(lines, "Public 网络提示："+PublicNetworkWarning())
	}
	if report.Error != "" {
		lines = append(lines, "诊断结论：无法确认 Windows 防火墙状态；若手机请求没有到服务端，请按下方建议排查。")
	} else if blocked {
		lines = append(lines, "诊断结论：Windows 防火墙缺少当前网络配置下适用于此端口的入站允许规则，可能拦截手机连接。")
	} else if publicFound {
		lines = append(lines, "诊断结论：当前网络为 Public，本程序的 private/domain 入站规则不生效；请先按上方提示改为“专用”网络再重试。")
	} else {
		lines = append(lines, "诊断结论：未发现 Windows 防火墙阻止当前网络的证据；若手机仍打不开，请查同一 Wi-Fi、AP 隔离、手机 VPN/代理和所选 IP。")
	}

	var tips []string
	if blocked || publicFound {
		tips = append(tips, "当前网络是 Public 时，请到 Windows "+publicNetworkSettingsPath+" 中把网络类型改为“专用”")
		tips = append(tips, "以管理员身份运行 vapralan.exe -allow-firewall（只添加 private,domain 入站规则，Public 不生效，不自动添加 Public 规则）")
	}
	tips = append(tips, "建议用系统浏览器或 Chrome；关闭手机 VPN/代理，确认手机和电脑在同一 Wi-Fi 且不是访客网络；仍失败时检查路由器的 AP 隔离")
	advice = "建议：" + strings.Join(tips, "；") + "。"
	return lines, advice
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
