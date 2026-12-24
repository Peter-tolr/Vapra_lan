//go:build windows

// Package sendui provides a pure-Go Win32 floating send window and notification
// tray icon. It accepts file drag/drop and offers a native file picker fallback.
package sendui

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"vapralan/internal/sendpc"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	comdlg32 = windows.NewLazySystemDLL("comdlg32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClassExW      = user32.NewProc("RegisterClassExW")
	pCreateWindowExW       = user32.NewProc("CreateWindowExW")
	pDefWindowProcW        = user32.NewProc("DefWindowProcW")
	pShowWindow            = user32.NewProc("ShowWindow")
	pUpdateWindow          = user32.NewProc("UpdateWindow")
	pGetMessageW           = user32.NewProc("GetMessageW")
	pTranslateMessage      = user32.NewProc("TranslateMessage")
	pDispatchMessageW      = user32.NewProc("DispatchMessageW")
	pPostQuitMessage       = user32.NewProc("PostQuitMessage")
	pDestroyWindow         = user32.NewProc("DestroyWindow")
	pLoadCursorW           = user32.NewProc("LoadCursorW")
	pLoadIconW             = user32.NewProc("LoadIconW")
	pSetTimer              = user32.NewProc("SetTimer")
	pKillTimer             = user32.NewProc("KillTimer")
	pInvalidateRect        = user32.NewProc("InvalidateRect")
	pBeginPaint            = user32.NewProc("BeginPaint")
	pEndPaint              = user32.NewProc("EndPaint")
	pGetClientRect         = user32.NewProc("GetClientRect")
	pFillRect              = user32.NewProc("FillRect")
	pDrawTextW             = user32.NewProc("DrawTextW")
	pSetBkMode             = gdi32.NewProc("SetBkMode")
	pSetTextColor          = gdi32.NewProc("SetTextColor")
	pCreateFontW           = gdi32.NewProc("CreateFontW")
	pSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	pSetFocus              = user32.NewProc("SetFocus")
	pGetCursorPos          = user32.NewProc("GetCursorPos")
	pCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	pAppendMenuW           = user32.NewProc("AppendMenuW")
	pTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	pDestroyMenu           = user32.NewProc("DestroyMenu")
	pSetProcessDPIAware    = user32.NewProc("SetProcessDPIAware")
	pGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	pGetDpiForWindow       = user32.NewProc("GetDpiForWindow")
	pGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	pSetDpiAwarenessCtx    = user32.NewProc("SetProcessDpiAwarenessContext")
	pMessageBoxW           = user32.NewProc("MessageBoxW")
	pGetWindowRect         = user32.NewProc("GetWindowRect")
	pGetWindowPlacement    = user32.NewProc("GetWindowPlacement")
	pSetWindowPos          = user32.NewProc("SetWindowPos")
	pScreenToClient        = user32.NewProc("ScreenToClient")
	pPostMessageW          = user32.NewProc("PostMessageW")
	pSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	pIsWindowVisible       = user32.NewProc("IsWindowVisible")
	pOpenClipboard         = user32.NewProc("OpenClipboard")
	pEmptyClipboard        = user32.NewProc("EmptyClipboard")
	pSetClipboardData      = user32.NewProc("SetClipboardData")
	pCloseClipboard        = user32.NewProc("CloseClipboard")
	pGlobalAlloc           = kernel32.NewProc("GlobalAlloc")
	pGlobalFree            = kernel32.NewProc("GlobalFree")
	pGlobalLock            = kernel32.NewProc("GlobalLock")
	pGlobalUnlock          = kernel32.NewProc("GlobalUnlock")

	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
	pCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pSaveDC                 = gdi32.NewProc("SaveDC")
	pRestoreDC              = gdi32.NewProc("RestoreDC")
	pIntersectClipRect      = gdi32.NewProc("IntersectClipRect")

	pDragAcceptFiles      = shell32.NewProc("DragAcceptFiles")
	pDragQueryFileW       = shell32.NewProc("DragQueryFileW")
	pDragFinish           = shell32.NewProc("DragFinish")
	pShellNotifyIcon      = shell32.NewProc("Shell_NotifyIconW")
	pGetOpenFileName      = comdlg32.NewProc("GetOpenFileNameW")
	pCommDlgExtError      = comdlg32.NewProc("CommDlgExtendedError")
	pShellExecuteW        = shell32.NewProc("ShellExecuteW")
	pGetModuleHandle      = kernel32.NewProc("GetModuleHandleW")
	pSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
	pCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
)

const (
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmQueryEnd      = 0x0011
	wmEndSession    = 0x0016
	wmGetMinMaxInfo = 0x0024
	wmTimer         = 0x0113
	wmCommand       = 0x0111
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmMouseWheel    = 0x020A
	wmDropFiles     = 0x0233
	wmDPICHanged    = 0x02E0
	wmExitSizeMove  = 0x0232
	wmEraseBkgnd    = 0x0014
	wmApp           = 0x8000

	trayMessageID  = wmApp + 1
	wmStateChanged = wmApp + 2
	trayID         = 1

	swHide             = 0
	swShow             = 5
	swRestore          = 9
	sizeMin            = 1
	wsOverlappedWindow = 0x00CF0000
	wsThickFrame       = 0x00040000
	wsMaximizeBox      = 0x00010000
	csHRedraw          = 0x0002
	csVRedraw          = 0x0001
	csThemes           = 0
)

type winRect struct{ Left, Top, Right, Bottom int32 }
type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    winPoint
	PtMaxPosition    winPoint
	RcNormalPosition winRect
}
type minMaxInfo struct {
	Reserved     [3]winPoint
	MaxSize      winPoint
	MaxPosition  winPoint
	MinTrackSize winPoint
	MaxTrackSize winPoint
}
type winPoint struct{ X, Y int32 }
type wndMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}
type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}
type paintStruct struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     winRect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}
type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	Union            uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}
type openFileNameW struct {
	LStructSize       uint32
	_pad0             uint32
	HwndOwner         uintptr
	HInstance         uintptr
	LpstrFilter       *uint16
	LpstrCustomFilter *uint16
	NMaxCustFilter    uint32
	NFilterIndex      uint32
	LpstrFile         *uint16
	NMaxFile          uint32
	_pad1             uint32
	LpstrFileTitle    *uint16
	NMaxFileTitle     uint32
	_pad2             uint32
	LpstrInitialDir   *uint16
	LpstrTitle        *uint16
	Flags             uint32
	NFileOffset       uint16
	NFileExtension    uint16
	LpstrDefExt       *uint16
	LCustData         uintptr
	LpfnHook          uintptr
	LpTemplateName    *uintptr
	PvReserved        uintptr
	DwReserved        uint32
	FlagsEx           uint32
}

type browseInfoW struct {
	HwndOwner      uintptr
	PidlRoot       uintptr
	PszDisplayName *uint16
	LpszTitle      *uint16
	UlFlags        uint32
	Lpfn           uintptr
	LParam         uintptr
	IImage         int32
}

type hitArea struct {
	kind  string
	id    string
	r     winRect
	value string
}

type sendUI struct {
	srv              *sendpc.Server
	hwnd             uintptr
	clientW, clientH int32
	lastVersion      uint64
	hits             []hitArea
	visibleRows      int
	scroll           int
	upload           UploadSource
	uiScale          float64
	zoom             string
	notice           string

	visible          bool
	lastRefreshSig   string
	lastUploadSig    string
	lastInvalidated  time.Time
	lastStates       map[string]string
	lastConnKey      string
	cardsScroll      int
	queueScroll      int
	queueCollapsed   bool
	cardsView        winRect
	dropView         winRect
	queueView        winRect
	queueRowsView    winRect
	maxCardsScroll   int
	maxQueueScroll   int
	clipSet          bool
	clip             winRect
	dragActive       bool
	statePath        string
	drop             *winDropTarget
	dropRegistered   bool
	oleInitialized   bool
	stateUpdateCount uint64 // test-observable count; no per-frame timer repaint

	font, fontBold, fontSmall, fontMono, fontTitle                                        uintptr
	brushBg, brushRow, brushWhite, brushInk, brushGreen, brushRed, brushLine, brushButton uintptr
	trayAdded                                                                             bool
	nid                                                                                   notifyIconDataW
}

var activeUI *sendUI

func call(p *windows.LazyProc, args ...uintptr) uintptr {
	r, _, _ := p.Call(args...)
	return r
}

func rgb(r, g, b uint8) uintptr { return uintptr(uint32(r) | uint32(g)<<8 | uint32(b)<<16) }

func makeFont(height int32, weight uintptr) uintptr {
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	r := call(pCreateFontW, uintptr(height), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 0, 0, uintptr(unsafe.Pointer(face)))
	runtime.KeepAlive(face)
	return r
}

func (u *sendUI) createFonts() {
	px := func(v int32) int32 { return int32(float64(v)*u.uiScale + 0.5) }
	u.font = makeFont(px(16), 400)
	u.fontSmall = makeFont(px(13), 400)
	u.fontBold = makeFont(px(17), 700)
	u.fontMono = makeFont(px(14), 400)
	u.fontTitle = makeFont(px(24), 700)
}

func (u *sendUI) destroyFonts() {
	for _, f := range []uintptr{u.font, u.fontSmall, u.fontBold, u.fontMono, u.fontTitle} {
		if f != 0 {
			call(pDeleteObject, f)
		}
	}
	u.font, u.fontSmall, u.fontBold, u.fontMono, u.fontTitle = 0, 0, 0, 0, 0
}

func (u *sendUI) setUIScale(scale float64) {
	if scale < 1 {
		scale = 1
	}
	if u.uiScale == scale {
		return
	}
	u.destroyFonts()
	u.uiScale = scale
	u.createFonts()
	u.invalidate()
}

func copyUTF16(dst []uint16, s string) {
	u, _ := windows.UTF16FromString(s)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

func (u *sendUI) show() {
	call(pShowWindow, u.hwnd, uintptr(swRestore))
	call(pSetForegroundWindow, u.hwnd)
	call(pSetFocus, u.hwnd)
	u.visible = true
	u.refresh(true)
}

func (u *sendUI) hideToTray() {
	u.visible = false
	if u.trayAdded {
		call(pShowWindow, u.hwnd, uintptr(swHide))
	} else {
		call(pDestroyWindow, u.hwnd)
	}
}

func (u *sendUI) removeTray() {
	if u.trayAdded {
		call(pShellNotifyIcon, 2, uintptr(unsafe.Pointer(&u.nid)))
		u.trayAdded = false
	}
}

func (u *sendUI) showTrayMenu() {
	hmenu := call(pCreatePopupMenu)
	if hmenu == 0 {
		return
	}
	showText, _ := windows.UTF16PtrFromString("显示 Vapra 窗口")
	openText, _ := windows.UTF16PtrFromString("打开管理页")
	exitText, _ := windows.UTF16PtrFromString("退出 Vapra")
	call(pAppendMenuW, hmenu, 0, 101, uintptr(unsafe.Pointer(showText)))
	if u.upload != nil {
		call(pAppendMenuW, hmenu, 0, 103, uintptr(unsafe.Pointer(openText)))
	}
	call(pAppendMenuW, hmenu, 0x800, 0, 0)
	call(pAppendMenuW, hmenu, 0, 102, uintptr(unsafe.Pointer(exitText)))
	var pt winPoint
	call(pGetCursorPos, uintptr(unsafe.Pointer(&pt)))
	call(pSetForegroundWindow, u.hwnd)
	cmd := call(pTrackPopupMenu, hmenu, 0x0102, uintptr(pt.X), uintptr(pt.Y), 0, u.hwnd, 0)
	call(pDestroyMenu, hmenu)
	runtime.KeepAlive(showText)
	runtime.KeepAlive(openText)
	runtime.KeepAlive(exitText)
	switch cmd & 0xFFFF {
	case 101:
		u.show()
	case 102:
		call(pDestroyWindow, u.hwnd)
	case 103:
		u.openManagementPage()
	}
}

func (u *sendUI) invalidate() { _ = call(pInvalidateRect, u.hwnd, 0, 0) }

func (u *sendUI) timer() {
	u.refresh(false)
}

func (u *sendUI) chooseFiles() {
	const (
		ofnAllowMulti   = 0x00000200
		ofnExplorer     = 0x00080000
		ofnFileMust     = 0x00001000
		ofnPathMust     = 0x00000800
		ofnNoChangeDir  = 0x00000008
		ofnHideReadOnly = 0x00000004
	)
	buf := make([]uint16, 65536)
	filter := make([]uint16, 0, 64)
	for _, r := range "所有文件" {
		filter = append(filter, uint16(r))
	}
	filter = append(filter, 0, '*', '.', '*', 0, 0)
	title, _ := windows.UTF16PtrFromString("选择要发送的文件（可多选）")
	ofn := openFileNameW{
		LStructSize: uint32(unsafe.Sizeof(openFileNameW{})), HwndOwner: u.hwnd,
		LpstrFilter: &filter[0], NFilterIndex: 1, LpstrFile: &buf[0], NMaxFile: uint32(len(buf)),
		LpstrTitle: title, Flags: ofnExplorer | ofnFileMust | ofnPathMust | ofnAllowMulti | ofnNoChangeDir | ofnHideReadOnly,
	}
	ok := call(pGetOpenFileName, uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(title)
	runtime.KeepAlive(filter)
	runtime.KeepAlive(buf)
	if ok == 0 {
		if code := call(pCommDlgExtError); code != 0 {
			text, _ := windows.UTF16PtrFromString(fmt.Sprintf("文件选择对话框失败（0x%x）", code))
			caption, _ := windows.UTF16PtrFromString("Vapra LAN 发送")
			call(pMessageBoxW, u.hwnd, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(caption)), 0x10)
		}
		return
	}
	var parts []string
	start := 0
	for i, ch := range buf {
		if ch == 0 {
			if i == start {
				break
			}
			parts = append(parts, windows.UTF16ToString(buf[start:i]))
			start = i + 1
		}
	}
	if len(parts) == 0 {
		return
	}
	paths := parts
	if len(parts) > 1 {
		paths = make([]string, 0, len(parts)-1)
		for _, name := range parts[1:] {
			paths = append(paths, filepathJoin(parts[0], name))
		}
	}
	u.srv.EnqueuePaths(paths)
	u.invalidate()
}

func (u *sendUI) chooseFolder() {
	title, _ := windows.UTF16PtrFromString("选择要发送的文件夹（打包为 ZIP）")
	display := make([]uint16, 260)
	bi := browseInfoW{
		HwndOwner: u.hwnd, PszDisplayName: &display[0], LpszTitle: title,
		UlFlags: 0x0001 | 0x0040, // BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE
	}
	hr := call(pOleInitialize, 0)
	if hr == 0 || hr == 1 {
		defer call(pOleUninitialize)
	}
	pidl := call(pSHBrowseForFolderW, uintptr(unsafe.Pointer(&bi)))
	runtime.KeepAlive(title)
	runtime.KeepAlive(display)
	runtime.KeepAlive(bi)
	if pidl == 0 {
		return
	}
	buf := make([]uint16, 32768)
	ok := call(pSHGetPathFromIDListW, pidl, uintptr(unsafe.Pointer(&buf[0])))
	runtime.KeepAlive(buf)
	call(pCoTaskMemFree, pidl)
	if ok == 0 || buf[0] == 0 {
		return
	}
	u.srv.EnqueuePaths([]string{windows.UTF16ToString(buf)})
	u.invalidate()
}

func filepathJoin(dir, name string) string {
	if strings.HasSuffix(dir, "\\") || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "\\" + name
}

func (u *sendUI) handleDrop(hdrop uintptr) {
	defer call(pDragFinish, hdrop)
	count := int(call(pDragQueryFileW, hdrop, 0xFFFFFFFF, 0, 0))
	if count <= 0 {
		return
	}
	paths := make([]string, 0, count)
	buf := make([]uint16, 32768)
	for i := 0; i < count; i++ {
		n := call(pDragQueryFileW, hdrop, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n > 0 && int(n) < len(buf) {
			paths = append(paths, windows.UTF16ToString(buf[:n]))
		}
	}
	u.srv.EnqueuePaths(paths)
	u.invalidate()
}

func (u *sendUI) onClick(x, y int32) {
	for _, hit := range u.hits {
		if x >= hit.r.Left && x < hit.r.Right && y >= hit.r.Top && y < hit.r.Bottom {
			switch hit.kind {
			case "choose":
				u.chooseFiles()
			case "choosefolder":
				u.chooseFolder()
			case "cancel":
				u.srv.Cancel(hit.id)
				u.invalidate()
			case "retry":
				u.srv.Retry(hit.id)
				u.invalidate()
			case "zoomupload":
				u.zoom = "upload"
				u.invalidate()
			case "zoomsend":
				u.zoom = "send"
				u.invalidate()
			case "zoomclose":
				u.zoom = ""
				u.invalidate()
			case "copylink", "copy":
				if copyText(hit.value) {
					u.notice = "已复制到剪贴板"
				} else {
					u.notice = "复制失败，请选中文本或重试"
				}
				u.invalidate()
			case "openpage":
				u.openManagementPage()
			case "minimize":
				u.hideToTray()
			case "exit":
				call(pDestroyWindow, u.hwnd)
			case "togglequeue":
				u.queueCollapsed = !u.queueCollapsed
				u.queueScroll = 0
				u.invalidate()
			}
			return
		}
	}
}

func (u *sendUI) onWheel(delta int32, x, y int32) {
	if delta == 0 || u.zoom != "" {
		return
	}
	step := int32(-1)
	if delta < 0 {
		step = 1
	}
	if pointInRect(x, y, u.queueView) && !u.queueCollapsed {
		u.queueScroll = clampScroll(u.queueScroll+int(step), u.maxQueueScroll)
		u.invalidate()
		return
	}
	if pointInRect(x, y, u.cardsView) {
		u.cardsScroll = clampScroll(u.cardsScroll+int(step), u.maxCardsScroll)
		u.invalidate()
	}
}

func pointInRect(x, y int32, r winRect) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func clampScroll(v, max int) int {
	if v < 0 {
		return 0
	}
	if v > max {
		return max
	}
	return v
}

func wndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	u := activeUI
	if u == nil || u.hwnd != hwnd {
		return call(pDefWindowProcW, hwnd, msg, wparam, lparam)
	}
	switch msg {
	case wmPaint:
		u.paint()
		return 0
	case wmEraseBkgnd:
		return 1
	case wmClose:
		u.hideToTray()
		return 0
	case wmSize:
		if wparam&0xFFFF == sizeMin && u.trayAdded {
			u.visible = false
			call(pShowWindow, hwnd, uintptr(swHide))
			return 0
		}
		u.invalidate()
		return 0
	case wmExitSizeMove:
		u.persistWindowGeometry()
		return 0
	case wmGetMinMaxInfo:
		if u.upload != nil && lparam != 0 {
			var info minMaxInfo
			if readWinMemory(lparam, &info) {
				info.MinTrackSize = winPoint{u.px(760), u.px(630)}
				_ = writeWinMemory(lparam, &info)
			}
			return 0
		}
		return 0
	case wmDPICHanged:
		u.onDPIChanged(wparam, lparam)
		return 0
	case wmTimer:
		if wparam == 1 {
			u.timer()
		}
		return 0
	case wmStateChanged:
		u.refresh(false)
		return 0
	case wmLButtonUp:
		x := int32(int16(lparam & 0xFFFF))
		y := int32(int16((lparam >> 16) & 0xFFFF))
		u.onClick(x, y)
		return 0
	case wmMouseWheel:
		delta := int32(int16((wparam >> 16) & 0xFFFF))
		pt := winPoint{X: int32(int16(lparam & 0xFFFF)), Y: int32(int16((lparam >> 16) & 0xFFFF))}
		call(pScreenToClient, u.hwnd, uintptr(unsafe.Pointer(&pt)))
		u.onWheel(delta, pt.X, pt.Y)
		return 0
	case wmDropFiles:
		u.handleDrop(lparam)
		return 0
	case trayMessageID:
		ev := int(lparam & 0xFFFF)
		if ev == 0 {
			ev = int(wparam & 0xFFFF)
		}
		switch ev {
		case wmLButtonDblClk:
			if u.visible {
				u.hideToTray()
			} else {
				u.show()
			}
		case wmRButtonUp, 0x007B:
			u.showTrayMenu()
		}
		return 0
	case wmCommand:
		switch wparam & 0xFFFF {
		case 101:
			u.show()
		case 102:
			call(pDestroyWindow, hwnd)
		case 103:
			u.openManagementPage()
		}
		return 0
	case wmDestroy:
		u.visible = false
		u.persistWindowGeometry()
		u.removeTray()
		if u.dropRegistered {
			u.revokeDropTarget()
		}
		call(pPostQuitMessage, 0)
		return 0
	case wmQueryEnd:
		return 1
	case wmEndSession:
		if wparam != 0 {
			u.removeTray()
		}
		return 0
	}
	return call(pDefWindowProcW, hwnd, msg, wparam, lparam)
}

func (u *sendUI) onDPIChanged(wparam, lparam uintptr) {
	dpi := int32(wparam >> 16)
	if dpi < 96 || dpi > 480 {
		return
	}
	if lparam != 0 {
		var suggested winRect
		if readWinMemory(lparam, &suggested) {
			call(pSetWindowPos, u.hwnd, 0, uintptr(suggested.Left), uintptr(suggested.Top), uintptr(suggested.Right-suggested.Left), uintptr(suggested.Bottom-suggested.Top), 0x0004|0x0010)
		}
	}
	u.setUIScale(float64(dpi) / 96.0)
}

func (u *sendUI) persistWindowGeometry() {
	if u.upload == nil || u.statePath == "" || u.hwnd == 0 {
		return
	}
	var wp windowPlacement
	wp.Length = uint32(unsafe.Sizeof(windowPlacement{}))
	if call(pGetWindowPlacement, u.hwnd, uintptr(unsafe.Pointer(&wp))) == 0 {
		return
	}
	r := wp.RcNormalPosition
	if r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	_ = saveWindowState(u.statePath, windowState{X: r.Left, Y: r.Top, Width: r.Right - r.Left, Height: r.Bottom - r.Top})
}

func (u *sendUI) openManagementPage() bool {
	if u.upload == nil {
		return false
	}
	info := u.upload()
	link := strings.TrimSpace(info.LocalURL)
	if !strings.HasPrefix(link, "http://127.0.0.1:") && !strings.HasPrefix(link, "http://localhost:") {
		u.notice = "管理页地址无效，未打开浏览器"
		u.invalidate()
		return false
	}
	if openDesktopURL(u.hwnd, link) {
		u.notice = "已用系统浏览器打开管理页"
		u.invalidate()
		return true
	}
	u.notice = "无法打开管理页；请检查系统默认浏览器，或从终端复制 LOCAL_URL"
	u.invalidate()
	return false
}

func openDesktopURL(owner uintptr, link string) bool {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return false
	}
	target, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return false
	}
	r := call(pShellExecuteW, owner, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
	runtime.KeepAlive(verb)
	runtime.KeepAlive(target)
	return r > 32
}

func currentWorkArea() winRect {
	var r winRect
	const spiGetWorkArea = 0x0030
	if call(pSystemParametersInfoW, spiGetWorkArea, 0, uintptr(unsafe.Pointer(&r)), 0) != 0 && r.Right > r.Left && r.Bottom > r.Top {
		return r
	}
	w, h := int32(call(pGetSystemMetrics, 0)), int32(call(pGetSystemMetrics, 1))
	if w <= 0 || h <= 0 {
		w, h = 1280, 800
	}
	return winRect{0, 0, w, h}
}

var wndProcCallback = syscall.NewCallback(wndProc)

// Run creates the native send window on a locked OS thread and runs the
// message loop until the tray's explicit Exit item is chosen. Closing the
// window (or minimizing it) hides to tray while the send service keeps running.
func Run(srv *sendpc.Server) error {
	return runWindow(srv, nil)
}

// RunIntegrated creates one native window showing both QR purposes, the
// upload and send service state, and the existing send queue.
func RunIntegrated(srv *sendpc.Server, upload UploadSource) error {
	if upload == nil {
		return errors.New("integrated window has no upload panel")
	}
	return runWindow(srv, upload)
}

func runWindow(srv *sendpc.Server, upload UploadSource) error {
	if srv == nil {
		return errors.New("send window has no service")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	scale := 1.0
	if upload != nil {
		// Per-monitor V2 keeps the raster QR module size an integer number of
		// device pixels. Fall back to the older API on systems without it.
		if call(pSetDpiAwarenessCtx, ^uintptr(3)) == 0 {
			call(pSetProcessDPIAware)
		}
		if dpi := int32(call(pGetDpiForSystem)); dpi >= 96 && dpi <= 480 {
			scale = float64(dpi) / 96.0
		}
	} else {
		call(pSetProcessDPIAware)
	}
	inst := call(pGetModuleHandle, 0)
	className, _ := windows.UTF16PtrFromString("VapraLanSendWindow")
	title := "Vapra LAN 发送 · 局域网 PC → 手机"
	if upload != nil {
		title = "Vapra LAN 一键启动 · 上传与发送"
	}
	windowTitle, _ := windows.UTF16PtrFromString(title)
	icon := call(pLoadIconW, 0, 32512)
	cursor := call(pLoadCursorW, 0, 32512)
	wc := wndClassExW{CbSize: uint32(unsafe.Sizeof(wndClassExW{})), Style: csHRedraw | csVRedraw,
		LpfnWndProc: wndProcCallback, HInstance: inst, HIcon: icon, HCursor: cursor, HbrBackground: 5,
		LpszClassName: className}
	if atom := call(pRegisterClassExW, uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return errors.New("注册 Win32 窗口类失败")
	}
	width, height := int32(860), int32(760)
	style := uintptr(wsOverlappedWindow &^ (wsThickFrame | wsMaximizeBox))
	var geometry windowState
	work := currentWorkArea()
	statePath := ""
	if upload != nil {
		width = int32(float64(1120)*scale + 0.5)
		height = int32(float64(880)*scale + 0.5)
		// The integrated window is resizable and its layout adapts to a stacked
		// arrangement. The older send-only window keeps its original fixed form.
		style = uintptr(wsOverlappedWindow)
		if p, err := windowStatePath(); err == nil {
			statePath = p
			if saved, ok := loadWindowState(p); ok {
				geometry = normalizeWindowState(saved, int32(760*scale+0.5), int32(630*scale+0.5), work)
			}
		}
	}
	if geometry.Width == 0 {
		geometry = centeredWindowState(width, height, work)
	}
	x, y, w, h := geometry.X, geometry.Y, geometry.Width, geometry.Height
	hwnd := call(pCreateWindowExW, 0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(windowTitle)), style,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, inst, 0)
	if hwnd == 0 {
		return errors.New("创建发送窗口失败")
	}
	u := &sendUI{srv: srv, hwnd: hwnd, upload: upload, uiScale: scale, statePath: statePath}
	if upload == nil {
		u.uiScale = 1
	} else if dpi := int32(call(pGetDpiForWindow, hwnd)); dpi >= 96 && dpi <= 480 {
		u.uiScale = float64(dpi) / 96.0
	}
	u.createFonts()
	u.brushBg = call(pCreateSolidBrush, rgb(246, 249, 247))
	u.brushRow = call(pCreateSolidBrush, rgb(252, 254, 253))
	u.brushWhite = call(pCreateSolidBrush, rgb(255, 255, 255))
	u.brushInk = call(pCreateSolidBrush, rgb(23, 35, 28))
	u.brushGreen = call(pCreateSolidBrush, rgb(20, 107, 70))
	u.brushRed = call(pCreateSolidBrush, rgb(165, 42, 42))
	u.brushLine = call(pCreateSolidBrush, rgb(215, 226, 218))
	u.brushButton = call(pCreateSolidBrush, rgb(232, 243, 236))
	activeUI = u
	defer func() {
		u.removeTray()
		for _, b := range []uintptr{u.brushBg, u.brushRow, u.brushWhite, u.brushInk, u.brushGreen, u.brushRed, u.brushLine, u.brushButton} {
			if b != 0 {
				call(pDeleteObject, b)
			}
		}
		u.destroyFonts()
		activeUI = nil
	}()
	call(pDragAcceptFiles, hwnd, 1)
	if upload != nil {
		u.installDropTarget(hwnd)
	}

	nid := notifyIconDataW{CbSize: uint32(unsafe.Sizeof(notifyIconDataW{})), HWnd: hwnd, UID: trayID,
		UFlags: 0x1 | 0x2 | 0x4, UCallbackMessage: trayMessageID, HIcon: icon}
	copyUTF16(nid.SzTip[:], "Vapra LAN 发送 · 右键显示/退出")
	u.nid = nid
	if r := call(pShellNotifyIcon, 0, uintptr(unsafe.Pointer(&nid))); r != 0 {
		u.trayAdded = true
	}
	u.visible = true
	call(pShowWindow, hwnd, uintptr(swShow))
	call(pUpdateWindow, hwnd)
	// A second ShowWindow overrides STARTUPINFO SW_HIDE (seen with redirected test launches).
	call(pShowWindow, hwnd, uintptr(swShow))
	call(pSetTimer, hwnd, 1, 100, 0)
	defer call(pKillTimer, hwnd, 1)
	u.refresh(true)
	updatesStop := make(chan struct{})
	defer close(updatesStop)
	go func() {
		for {
			select {
			case <-srv.Updates():
				_ = call(pPostMessageW, hwnd, wmStateChanged, 0, 0)
			case <-updatesStop:
				return
			}
		}
	}()
	runtime.KeepAlive(className)
	runtime.KeepAlive(windowTitle)

	var msg wndMsg
	for {
		r := int32(call(pGetMessageW, uintptr(unsafe.Pointer(&msg)), 0, 0, 0))
		if r == -1 {
			return errors.New("Win32 消息循环出错")
		}
		if r == 0 {
			break
		}
		call(pTranslateMessage, uintptr(unsafe.Pointer(&msg)))
		call(pDispatchMessageW, uintptr(unsafe.Pointer(&msg)))
	}
	return nil
}
