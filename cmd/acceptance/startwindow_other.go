//go:build !windows

package main

func checkStartWindowDefaultOnly(a *acceptanceRun, exe, tempRoot string) {
	a.add("start_default_window_only_no_browser", "默认 start 只显示一个统一浮窗", "SKIP", "非 Windows 环境无法验证真实 Win32 浮窗")
}
