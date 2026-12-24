//go:build !windows

package windiag

import (
	"errors"
	"fmt"
)

func Probe(port int) Report {
	return Report{Port: port, Error: "Windows 网络/防火墙诊断仅支持 Windows"}
}

func AddAllowRule(port int) error {
	return errors.New("Windows 防火墙规则仅支持 Windows")
}

func AddSendAllowRule(port int) error {
	return errors.New("Windows 防火墙规则仅支持 Windows")
}

func ProbeNamed(port int, name string) Report {
	return Report{Port: port, Error: "Windows 网络/防火墙诊断仅支持 Windows"}
}

func AddAllowRules(rules []NamedRule) ([]string, error) {
	return nil, errors.New("Windows 防火墙规则仅支持 Windows")
}

func RemoveRulesAddedThisRun(names []string) error {
	if len(names) > 0 {
		return fmt.Errorf("Windows 防火墙规则仅支持 Windows")
	}
	return nil
}
