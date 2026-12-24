//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type topWindowInfo struct {
	Hwnd  windows.HWND
	Class string
}

var topWindowEnum struct {
	mu     sync.Mutex
	pid    uint32
	result []topWindowInfo
}

var enumTopWindowCallback = syscall.NewCallback(func(hwnd windows.HWND, lparam uintptr) uintptr {
	var pid uint32
	_, _ = windows.GetWindowThreadProcessId(hwnd, &pid)
	if pid == topWindowEnum.pid && windows.IsWindowVisible(hwnd) {
		var buf [256]uint16
		n, _ := windows.GetClassName(hwnd, &buf[0], int32(len(buf)))
		class := ""
		if n > 0 {
			class = windows.UTF16ToString(buf[:n])
		}
		topWindowEnum.result = append(topWindowEnum.result, topWindowInfo{Hwnd: hwnd, Class: class})
	}
	return 1
})

func visibleTopWindowsForPid(pid uint32) []topWindowInfo {
	topWindowEnum.mu.Lock()
	defer topWindowEnum.mu.Unlock()
	topWindowEnum.pid = pid
	topWindowEnum.result = nil
	_ = windows.EnumWindows(enumTopWindowCallback, nil)
	out := make([]topWindowInfo, len(topWindowEnum.result))
	copy(out, topWindowEnum.result)
	return out
}

type procRecord struct {
	pid    uint32
	parent uint32
	name   string
}

func processSnapshot() ([]procRecord, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []procRecord
	if err := windows.Process32First(snap, &e); err != nil {
		return nil, err
	}
	for {
		out = append(out, procRecord{pid: e.ProcessID, parent: e.ParentProcessID, name: windows.UTF16ToString(e.ExeFile[:])})
		if err := windows.Process32Next(snap, &e); err != nil {
			break
		}
	}
	return out, nil
}

func descendantProcessNames(root uint32) ([]string, error) {
	procs, err := processSnapshot()
	if err != nil {
		return nil, err
	}
	children := map[uint32][]procRecord{}
	for _, p := range procs {
		children[p.parent] = append(children[p.parent], p)
	}
	queue := []uint32{root}
	seen := map[uint32]bool{root: true}
	var out []string
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, c := range children[p] {
			if seen[c.pid] {
				continue
			}
			seen[c.pid] = true
			queue = append(queue, c.pid)
			out = append(out, c.name)
		}
	}
	return out, nil
}

func browserProcessName(names []string) string {
	for _, n := range names {
		switch strings.ToLower(strings.TrimSpace(n)) {
		case "msedge.exe", "chrome.exe", "firefox.exe", "iexplore.exe", "rundll32.exe":
			return n
		}
	}
	return ""
}

func checkStartWindowDefaultOnly(a *acceptanceRun, exe, tempRoot string) {
	a.check("start_default_window_only_no_browser", "默认 start 只显示一个统一浮窗：不自动开本地页或浏览器；显式 -no-open 兼容", func() (string, string, error) {
		dir := filepath.Join(tempRoot, "start-window-only-upload")
		work := filepath.Join(tempRoot, "start-window-only-work")
		_ = os.MkdirAll(dir, 0700)
		_ = os.MkdirAll(work, 0700)
		state := filepath.Join(tempRoot, "start-window-only-state.json")
		oldState, hadState := os.LookupEnv("VAPRALAN_WINDOW_STATE")
		_ = os.Setenv("VAPRALAN_WINDOW_STATE", state)
		defer func() {
			if hadState {
				_ = os.Setenv("VAPRALAN_WINDOW_STATE", oldState)
			} else {
				_ = os.Unsetenv("VAPRALAN_WINDOW_STATE")
			}
		}()
		// Base startAllExe adds automation-only flags. Passing the explicit false
		// values last restores the product default: real window, no browser.
		ra, err := startAllExe(exe, work, dir, 1<<30, "-no-window=false", "-no-open=false")
		if err != nil {
			return "", "", err
		}
		defer ra.stop()
		a.secret = append(a.secret, ra.uploadToken, ra.sendToken)
		if ra.autoOpenPage != "false" {
			return "", "", fmt.Errorf("default start AUTO_OPEN_PAGE=%q; default must be false", ra.autoOpenPage)
		}
		deadline := time.Now().Add(12 * time.Second)
		var wins []topWindowInfo
		for time.Now().Before(deadline) {
			wins = visibleTopWindowsForPid(uint32(ra.cmd.Process.Pid))
			if len(wins) > 0 {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		if len(wins) != 1 || wins[0].Class != "VapraLanSendWindow" {
			return "", "", fmt.Errorf("default start visible top-level window count=%d (want one VapraLanSendWindow)", len(wins))
		}
		// Edge/browser startup is asynchronous. Watch for a second visible window
		// and for a browser/rundll32 descendant for a short settling period.
		settle := time.Now().Add(3 * time.Second)
		for time.Now().Before(settle) {
			wins = visibleTopWindowsForPid(uint32(ra.cmd.Process.Pid))
			if len(wins) != 1 {
				return "", "", fmt.Errorf("default start opened a second window: count=%d", len(wins))
			}
			children, err := descendantProcessNames(uint32(ra.cmd.Process.Pid))
			if err != nil {
				return "", "", err
			}
			if name := browserProcessName(children); name != "" {
				return "", "", fmt.Errorf("default start launched browser helper %q; opening the page must be opt-in", name)
			}
			time.Sleep(40 * time.Millisecond)
		}
		ra.stop()
		if strings.Contains(ra.stderr.String(), ra.uploadToken) || strings.Contains(ra.stderr.String(), ra.sendToken) {
			return "", "", fmt.Errorf("default window-only start leaked a token on stderr")
		}
		return "real default start (no -no-window, no -no-open): AUTO_OPEN_PAGE=false, exactly one visible top-level VapraLanSendWindow throughout 3s settle; no browser/rundll32 descendant; real window path and stderr token-free; explicit -no-open remains accepted", "", nil
	})
}
