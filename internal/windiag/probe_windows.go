//go:build windows

package windiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const probePowerShell = `
$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$profiles = @(Get-NetConnectionProfile | ForEach-Object { [pscustomobject]@{InterfaceAlias=[string]$_.InterfaceAlias; Name=[string]$_.Name; NetworkCategory=[string]$_.NetworkCategory; IPv4Connectivity=[string]$_.IPv4Connectivity} })
$fw = @(Get-NetFirewallProfile | ForEach-Object { [pscustomobject]@{Name=[string]$_.Name; Enabled=[bool]$_.Enabled; DefaultInboundAction=[string]$_.DefaultInboundAction} })
$adapters = @(Get-NetAdapter | ForEach-Object { [pscustomobject]@{Name=[string]$_.Name; InterfaceDescription=[string]$_.InterfaceDescription; Status=[string]$_.Status; Virtual=[bool]$_.Virtual; HardwareInterface=[bool]$_.HardwareInterface; IfIndex=[int]$_.IfIndex} })
$rules = @()
foreach ($rule in @(Get-NetFirewallRule -DisplayName "@@RULE_NAME@@" -ErrorAction SilentlyContinue)) {
  $pf = $rule | Get-NetFirewallPortFilter
  $af = $rule | Get-NetFirewallApplicationFilter
  $rules += [pscustomobject]@{DisplayName=[string]$rule.DisplayName; Profile=[string]$rule.Profile; Program=[string]$af.Program; LocalPort=([string]$pf.LocalPort -replace ' ', ','); Protocol=[string]$pf.Protocol; Enabled=[bool]$rule.Enabled; Direction=[string]$rule.Direction; Action=[string]$rule.Action}
}
[pscustomobject]@{Profiles=$profiles; FirewallProfiles=$fw; Adapters=$adapters; MatchingRules=$rules} | ConvertTo-Json -Depth 6 -Compress
`

type probeJSON struct {
	Profiles         []NetworkProfile  `json:"Profiles"`
	FirewallProfiles []FirewallProfile `json:"FirewallProfiles"`
	Adapters         []Adapter         `json:"Adapters"`
	MatchingRules    []FirewallRule    `json:"MatchingRules"`
}

func parseProbe(port int, raw []byte) (Report, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return Report{}, fmt.Errorf("empty Windows diagnostics output")
	}
	var p probeJSON
	if err := json.Unmarshal(raw, &p); err != nil {
		return Report{}, fmt.Errorf("Windows diagnostics JSON invalid")
	}
	return Report{Port: port, Profiles: p.Profiles, FirewallProfiles: p.FirewallProfiles, Adapters: p.Adapters, MatchingRules: p.MatchingRules}, nil
}

// Probe reads network profile, firewall and adapter state. It never changes firewall state.
func Probe(port int) Report {
	return ProbeNamed(port, AllowRuleName(port))
}

// ProbeNamed reads only the rule with this exact Vapra name.
func ProbeNamed(port int, name string) Report {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	script := strings.ReplaceAll(probePowerShell, "@@RULE_NAME@@", strings.ReplaceAll(strings.ReplaceAll(name, "\"", ""), "`", ""))
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	out, err := cmd.Output()
	if err != nil {
		return Report{Port: port, Error: "无法读取 Windows 网络或防火墙状态"}
	}
	rep, err := parseProbe(port, out)
	if err != nil {
		rep.Port = port
		rep.Error = err.Error()
	}
	return rep
}

// RulesFor returns the exact upload/send rule names for the selected ports.
func RulesFor(uploadPort, sendPort int) []NamedRule {
	rules := []NamedRule{}
	if uploadPort > 0 {
		rules = append(rules, NamedRule{Name: AllowRuleName(uploadPort), Port: uploadPort, Kind: RuleUpload})
	}
	if sendPort > 0 {
		rules = append(rules, NamedRule{Name: SendAllowRuleName(sendPort), Port: sendPort, Kind: RuleSend})
	}
	return rules
}

func allowRulePresent(report Report, r NamedRule) bool {
	if !report.Known() {
		return false
	}
	for _, got := range report.MatchingRules {
		if got.DisplayName == r.Name && RuleIsPrivateDomainAllow(got) && strings.Contains(got.LocalPort, strconv.Itoa(r.Port)) {
			return true
		}
	}
	return false
}

// AddAllowRule adds the upload rule when it is absent. Existing rules are
// inspected, never deleted or replaced. This function does not require admin
// rights by itself; netsh reports the failure when rights are missing.
func AddAllowRule(port int) error {
	_, err := AddAllowRules([]NamedRule{{Name: AllowRuleName(port), Port: port, Kind: RuleUpload}})
	return err
}

func AddSendAllowRule(port int) error {
	_, err := AddAllowRules([]NamedRule{{Name: SendAllowRuleName(port), Port: port, Kind: RuleSend}})
	return err
}

// AddAllowRules adds only rules that are not already present. Any failure
// removes only rules created by this call. An existing matching rule is never
// rewritten. A conflicting same-name rule is reported and left untouched.
func AddAllowRules(rules []NamedRule) (created []string, retErr error) {
	if len(rules) == 0 {
		return nil, errors.New("没有要添加的防火墙规则")
	}
	for _, r := range rules {
		if r.Port <= 0 || r.Port > 65535 || r.Name == "" {
			return nil, fmt.Errorf("无效端口或规则名")
		}
		report := ProbeNamed(r.Port, r.Name)
		if !report.Known() {
			return nil, fmt.Errorf("无法检查现有防火墙规则，未做修改")
		}
		found := false
		for range report.MatchingRules {
			found = true
			if !allowRulePresent(report, r) {
				return nil, fmt.Errorf("已有同名规则“%s”与要求不符；为避免破坏现有规则，未修改，请人工检查", r.Name)
			}
		}
		if found {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, "netsh.exe", AllowRuleArgs(r.Name, r.Port)...)
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			_ = removeAllowRules(created)
			detail := strings.TrimSpace(string(out))
			if detail != "" {
				return nil, fmt.Errorf("添加 Windows 防火墙规则失败（请以管理员身份运行）：%s", tailRunes(detail, 180))
			}
			return nil, fmt.Errorf("添加 Windows 防火墙规则失败（请以管理员身份运行）")
		}
		created = append(created, r.Name)
	}
	return created, nil
}

func removeAllowRules(names []string) error {
	for _, name := range names {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := exec.CommandContext(ctx, "netsh.exe", DeleteRuleArgs(name)...).Run()
		cancel()
		if err != nil {
			return fmt.Errorf("清理本轮规则“%s”失败", name)
		}
	}
	return nil
}

// RemoveRulesAddedThisRun removes exact names returned by AddAllowRules.
func RemoveRulesAddedThisRun(names []string) error { return removeAllowRules(names) }

// AddAllowRuleLegacyArgs is kept for compatibility tests; no application path
// calls it to delete a pre-existing rule.
func AddAllowRuleLegacyArgs(port int) []string {
	if port <= 0 || port > 65535 {
		return nil
	}
	return addRuleArgs(port)
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}
