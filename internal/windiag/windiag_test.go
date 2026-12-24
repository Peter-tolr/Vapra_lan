package windiag

import (
	"strings"
	"testing"

	"vapralan/internal/netguard"
)

const probeFixture = `{"Profiles":[{"InterfaceAlias":"WLAN","Name":"Home","NetworkCategory":"Public","IPv4Connectivity":"Internet"}],"FirewallProfiles":[{"Name":"Domain","Enabled":false,"DefaultInboundAction":"NotConfigured"},{"Name":"Private","Enabled":false,"DefaultInboundAction":"NotConfigured"},{"Name":"Public","Enabled":true,"DefaultInboundAction":"NotConfigured"}],"Adapters":[{"Name":"WLAN","InterfaceDescription":"Realtek","Status":"Up","Virtual":false,"HardwareInterface":true,"IfIndex":17},{"Name":"Tailscale","InterfaceDescription":"Tailscale Tunnel","Status":"Up","Virtual":true,"HardwareInterface":false,"IfIndex":31}],"MatchingRules":[]}`

func testReport(t *testing.T) Report {
	t.Helper()
	r, err := parseProbe(18080, []byte(probeFixture))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseAndFormatBlockedPublicNetwork(t *testing.T) {
	r := testReport(t)
	if !r.Known() || len(r.Profiles) != 1 || len(r.Adapters) != 2 {
		t.Fatalf("probe parse=%+v", r)
	}
	snap := netguard.Snapshot{
		Candidates: []netguard.Candidate{
			{Interface: "WLAN", IP: "192.168.31.196"},
			{Interface: "Tailscale", IP: "100.100.1.2", Virtual: true},
		},
		Unsupported:    []netguard.Unsupported{{Interface: "Local*", IP: "169.254.1.2", Reason: "链路本地地址不在支持范围"}},
		Primary:        netguard.Candidate{Interface: "WLAN", IP: "192.168.31.196"},
		HasPrimary:     true,
		DefaultRouteIP: "192.168.31.196",
	}
	lines, advice := Format(18080, r, snap)
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"0.0.0.0:18080", "公用（Public）", "未找到 Vapra LAN TCP 18080", "默认路由地址：192.168.31.196",
		"忽略：VPN/虚拟网卡", "忽略：169.254.1.2", "可能拦截手机连接", "VPN/虚拟网卡：Tailscale",
		"当前网络配置文件是 Public", "private/domain 入站规则不生效", "手机无法上传",
		"设置 > 网络和 Internet > 当前 Wi-Fi 属性", "网络类型改为“专用”", "不会自动添加 Public 规则",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostic missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(advice, "专用") || !strings.Contains(advice, "设置 > 网络和 Internet > 当前 Wi-Fi 属性") || !strings.Contains(advice, "-allow-firewall") || !strings.Contains(advice, "AP 隔离") {
		t.Fatalf("advice=%q", advice)
	}
}

func TestPrivateNetworkHasNoPublicWarning(t *testing.T) {
	r := testReport(t)
	r.Profiles[0].NetworkCategory = "Private"
	lines, advice := Format(18080, r, netguard.Snapshot{HasPrimary: false})
	text := strings.Join(lines, "\n") + "\n" + advice
	if strings.Contains(text, "网络配置文件是 Public") || strings.Contains(text, "不会自动添加 Public 规则") {
		t.Fatalf("private network received Public-specific warning:\n%s", text)
	}
}

func TestEffectiveRuleChangesConclusion(t *testing.T) {
	r := testReport(t)
	r.MatchingRules = []FirewallRule{{DisplayName: "Vapra LAN TCP 18080", Profile: "Public", LocalPort: "18080", Enabled: true, Direction: "Inbound", Action: "Allow"}}
	snap := netguard.Snapshot{HasPrimary: false}
	lines, _ := Format(18080, r, snap)
	text := strings.Join(lines, "\n")
	if strings.Contains(text, "可能拦截手机连接") {
		t.Fatalf("effective rule still reported as blocking:\n%s", text)
	}
	r.MatchingRules[0].Profile = "Private, Domain"
	lines, _ = Format(18080, r, snap)
	if !strings.Contains(strings.Join(lines, "\n"), "可能拦截手机连接") {
		t.Fatal("private-only rule was incorrectly treated as effective on Public")
	}
	r.MatchingRules[0].Profile = "Public"
	r.MatchingRules[0].Enabled = false
	lines, _ = Format(18080, r, snap)
	if !strings.Contains(strings.Join(lines, "\n"), "可能拦截手机连接") {
		t.Fatal("disabled rule was incorrectly treated as effective")
	}
}

func TestAllowRuleArgumentsAreRestricted(t *testing.T) {
	args := strings.Join(addRuleArgs(18080), " ")
	for _, want := range []string{"name=Vapra LAN TCP 18080", "dir=in", "action=allow", "protocol=TCP", "localport=18080", "profile=private,domain", "enable=yes"} {
		if !strings.Contains(args, want) {
			t.Errorf("allow args missing %q: %s", want, args)
		}
	}
	if strings.Contains(strings.ToLower(args), "public") {
		t.Fatalf("rule must never include public profile: %s", args)
	}
	if !strings.Contains(strings.Join(deleteRuleArgs(18080), " "), "Vapra LAN TCP 18080") {
		t.Fatal("delete must target only the port-specific app rule")
	}
}
func TestSendRuleNameDistinct(t *testing.T) {
	if AllowRuleName(18081) == SendAllowRuleName(18081) || SendAllowRuleName(18081) != "Vapra LAN Send TCP 18081" {
		t.Fatal("send rule name must be distinct and explicit")
	}
	args := strings.Join(AllowRuleArgs(SendAllowRuleName(18081), 18081), " ")
	for _, want := range []string{"name=Vapra LAN Send TCP 18081", "dir=in", "action=allow", "protocol=TCP", "localport=18081", "profile=private,domain", "enable=yes"} {
		if !strings.Contains(args, want) {
			t.Errorf("send args missing %q: %s", want, args)
		}
	}
	if strings.Contains(strings.ToLower(args), "public") {
		t.Fatal("send rule must not include public")
	}
}
