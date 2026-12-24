//go:build !windows

package main

func checkIntegratedWindowQR(a *acceptanceRun) {
	a.add("all_mode_window_gdi_qr_bitmap", "Windows GDI 浮窗位图二维码", "SKIP", "非 Windows 环境无法绘制 Win32 浮窗位图")
}
