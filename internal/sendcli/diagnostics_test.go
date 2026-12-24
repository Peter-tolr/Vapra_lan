package sendcli

import (
	"strings"
	"testing"

	"vapralan/internal/netguard"
	"vapralan/internal/windiag"
)

func TestSendDiagnosticsIncludePublicWarning(t *testing.T) {
	report := windiag.Report{Profiles: []windiag.NetworkProfile{{InterfaceAlias: "WLAN", Name: "Home", NetworkCategory: "Public"}}}
	snap := netguard.Snapshot{Primary: netguard.Candidate{Interface: "WLAN", IP: "192.168.1.23"}}
	text := strings.Join(sendDiagnosticLines(18081, snap, report), "\n")
	for _, want := range []string{
		"当前网络配置文件是 Public", "private/domain 入站规则不生效", "手机无法上传",
		"设置 > 网络和 Internet > 当前 Wi-Fi 属性", "不会自动添加 Public 规则",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("send diagnostic missing %q:\n%s", want, text)
		}
	}
	report.Profiles[0].NetworkCategory = "Private"
	text = strings.Join(sendDiagnosticLines(18081, snap, report), "\n")
	if strings.Contains(text, "网络配置文件是 Public") || strings.Contains(text, "不会自动添加 Public 规则") {
		t.Fatalf("private network received Public-specific warning:\n%s", text)
	}
}
