//go:build windows

package sendui

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"vapralan/internal/sendpc"
)

const (
	dtLeft        = 0x00000000
	dtCenter      = 0x00000001
	dtRight       = 0x00000002
	dtVCenter     = 0x00000004
	dtWordBreak   = 0x00000010
	dtSingleLine  = 0x00000020
	dtNOPrefix    = 0x00000800
	dtEndEllipsis = 0x00008000
	srcCopy       = 0x00CC0020
)

func rectXY(x, y, w, h int32) winRect { return winRect{x, y, x + w, y + h} }

func (u *sendUI) fill(hdc uintptr, r winRect, brush uintptr) {
	call(pFillRect, hdc, uintptr(unsafe.Pointer(&r)), brush)
}

func (u *sendUI) drawText(hdc uintptr, text string, r winRect, font, color, flags uintptr) {
	if text == "" || r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	u16, err := windows.UTF16FromString(text)
	if err != nil || len(u16) == 0 {
		return
	}
	call(pSetBkMode, hdc, 1) // TRANSPARENT
	call(pSetTextColor, hdc, color)
	old := call(pSelectObject, hdc, font)
	call(pDrawTextW, hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&r)), flags)
	call(pSelectObject, hdc, old)
	runtime.KeepAlive(u16)
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	if n < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
}

func (u *sendUI) paint() {
	var ps paintStruct
	hdc := call(pBeginPaint, u.hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer call(pEndPaint, u.hwnd, uintptr(unsafe.Pointer(&ps)))
	var rc winRect
	call(pGetClientRect, u.hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := rc.Right, rc.Bottom
	u.clientW, u.clientH = w, h
	mem := call(pCreateCompatibleDC, hdc)
	bmp := call(pCreateCompatibleBitmap, hdc, uintptr(w), uintptr(h))
	if mem == 0 || bmp == 0 {
		return
	}
	old := call(pSelectObject, mem, bmp)
	if u.upload != nil {
		u.paintIntegrated(mem, w, h)
	} else {
		u.paintContent(mem, w, h)
	}
	call(pBitBlt, hdc, 0, 0, uintptr(w), uintptr(h), mem, 0, 0, srcCopy)
	call(pSelectObject, mem, old)
	call(pDeleteObject, bmp)
	call(pDeleteDC, mem)
}

func (u *sendUI) paintContent(hdc uintptr, w, h int32) {
	u.hits = u.hits[:0]
	u.fill(hdc, winRect{0, 0, w, h}, u.brushBg)
	ink, muted := rgb(23, 35, 28), rgb(82, 100, 90)
	green, red, orange := rgb(20, 107, 70), rgb(165, 42, 42), rgb(154, 103, 0)
	white := rgb(255, 255, 255)
	base := uintptr(dtSingleLine | dtVCenter | dtNOPrefix)

	u.fill(hdc, winRect{20, 80, w - 20, 82}, u.brushLine)
	u.drawText(hdc, "Vapra LAN 发送", rectXY(22, 10, w-350, 36), u.fontTitle, green, base|dtLeft)
	chooseR := rectXY(w-162, 24, 136, 38)
	folderR := rectXY(chooseR.Left-8-124, 24, 124, 38)
	u.fill(hdc, chooseR, u.brushGreen)
	u.drawText(hdc, "选择文件", chooseR, u.fontBold, white, base|dtCenter|dtVCenter)
	u.hits = append(u.hits, hitArea{kind: "choose", r: chooseR})
	u.fill(hdc, folderR, u.brushButton)
	u.drawText(hdc, "选择文件夹", folderR, u.fontSmall, ink, base|dtCenter|dtVCenter)
	u.hits = append(u.hits, hitArea{kind: "choosefolder", r: folderR})
	u.paintDropArea(hdc, rectXY(24, 49, folderR.Left-24-12, 26), "拖拽区：拖入文件/文件夹（文件夹打成 ZIP）")

	snap := u.srv.Snapshot()
	qr := u.srv.QR()
	qrBox := rectXY(24, 90, 246, 246)
	u.fill(hdc, qrBox, u.brushWhite)
	if qr != nil && len(qr.Matrix) > 0 {
		n := len(qr.Matrix)
		cell := int32(238) / int32(n)
		if cell < 1 {
			cell = 1
		}
		drawn := cell * int32(n)
		qx := qrBox.Left + (246-drawn)/2
		qy := qrBox.Top + (246-drawn)/2
		for yy := 0; yy < n; yy++ {
			row := qr.Matrix[yy]
			for xx := 0; xx < len(row); xx++ {
				if row[xx] {
					u.fill(hdc, winRect{qx + int32(xx)*cell, qy + int32(yy)*cell, qx + int32(xx+1)*cell, qy + int32(yy+1)*cell}, u.brushInk)
				}
			}
		}
	}
	infoX := int32(292)
	infoW := w - infoX - 22
	if infoW < 100 {
		infoW = 100
	}
	pair := u.srv.Pairing()
	u.drawText(hdc, "手机扫码配对", rectXY(infoX, 88, infoW, 28), u.fontBold, green, base|dtLeft)
	u.drawText(hdc, "1. 打开 Vapra Receiver（Android）", rectXY(infoX, 120, infoW, 22), u.font, ink, base|dtLeft)
	u.drawText(hdc, "2. 扫描左侧二维码", rectXY(infoX, 144, infoW, 22), u.font, ink, base|dtLeft)
	u.drawText(hdc, "3. 或手动输入以下配对信息", rectXY(infoX, 168, infoW, 22), u.font, ink, base|dtLeft)
	u.drawText(hdc, "电脑："+pair.PCName, rectXY(infoX, 197, infoW, 22), u.font, muted, base|dtLeft)
	u.drawText(hdc, "host   "+pair.Host, rectXY(infoX, 220, infoW, 22), u.fontMono, ink, base|dtLeft)
	u.drawText(hdc, "port   "+strconv.Itoa(pair.Port), rectXY(infoX, 243, infoW, 22), u.fontMono, ink, base|dtLeft)
	u.drawText(hdc, "token  "+pair.Token, rectXY(infoX, 266, infoW, 22), u.fontMono, ink, base|dtLeft)
	u.drawText(hdc, "仅局域网明文 TCP · 仅 RFC1918/回环来源", rectXY(infoX, 299, infoW, 20), u.fontSmall, red, base|dtLeft)
	u.drawText(hdc, "同一 Wi-Fi · 非访客网络 · 手机无 VPN/代理", rectXY(infoX, 320, infoW, 20), u.fontSmall, orange, base|dtLeft)

	// Connection status bar
	statusY := int32(344)
	if snap.Connected {
		u.fill(hdc, rectXY(22, statusY, w-44, 28), u.brushButton)
		text := "手机已连接：" + snap.Device + "  （" + snap.Remote + "）"
		u.drawText(hdc, text, rectXY(32, statusY, w-64, 28), u.fontBold, green, base|dtLeft)
	} else {
		u.drawText(hdc, "手机未连接 — 等待扫码；同一时刻只连接一台手机", rectXY(24, statusY, w-48, 28), u.fontBold, orange, base|dtLeft)
	}

	rowsStart := int32(404)
	rowH := int32(56)
	if h < rowsStart+rowH {
		return
	}
	u.drawText(hdc, fmt.Sprintf("发送队列 · %d 个", len(snap.Items)), rectXY(24, 378, 300, 22), u.fontBold, ink, base|dtLeft)
	u.drawText(hdc, "关闭窗口 → 托盘；右键托盘图标可退出", rectXY(w-300, 379, 276, 20), u.fontSmall, muted, base|dtRight)
	maxVisible := int((h - rowsStart - 6) / rowH)
	if maxVisible < 1 {
		maxVisible = 1
	}
	u.visibleRows = maxVisible
	maxScroll := len(snap.Items) - maxVisible
	if maxScroll < 0 {
		maxScroll = 0
	}
	if u.scroll > maxScroll {
		u.scroll = maxScroll
	}
	if u.scroll < 0 {
		u.scroll = 0
	}
	if len(snap.Items) == 0 {
		u.drawText(hdc, "还没有文件。把文件或文件夹拖到窗口，或点“选择文件/选择文件夹”。", rectXY(24, rowsStart+14, w-48, 28), u.font, muted, base|dtCenter)
		return
	}
	end := u.scroll + maxVisible
	if end > len(snap.Items) {
		end = len(snap.Items)
	}
	for idx := u.scroll; idx < end; idx++ {
		it := snap.Items[idx]
		y0 := rowsStart + int32(idx-u.scroll)*rowH
		rowR := winRect{20, y0, w - 20, y0 + rowH - 4}
		u.fill(hdc, rowR, u.brushRow)
		u.drawText(hdc, it.Name, rectXY(30, y0+3, w-140, 22), u.fontBold, ink, base|dtLeft|dtEndEllipsis)

		stateText, stateColor := itemStateText(it, snap.Connected)
		stateText += metricText(it)
		if it.OriginalName != "" {
			stateText = "原名：" + it.OriginalName + " · " + stateText
		}
		u.drawText(hdc, stateText, rectXY(30, y0+27, w-160, 18), u.fontSmall, stateColor, base|dtLeft|dtEndEllipsis)
		pct := int64(0)
		if it.Size > 0 {
			pct = it.Sent * 100 / it.Size
			if pct > 100 {
				pct = 100
			}
		}
		if it.State == "packing" {
			pct = int64(it.ArchiveProgress)
		}
		if it.State == "done" {
			pct = 100
		}
		bar := rectXY(30, y0+47, w-60, 3)
		u.fill(hdc, bar, u.brushLine)
		if pct > 0 {
			bar.Right = bar.Left + int32(int64(w-60)*pct/100)
			if bar.Right > bar.Left {
				col := u.brushGreen
				if it.State == "failed" {
					col = u.brushRed
				}
				u.fill(hdc, bar, col)
			}
		}

		btnLabel, btnKind := "", ""
		switch it.State {
		case "queued", "waiting", "sending", "packing", "canceling":
			btnLabel, btnKind = "取消", "cancel"
		case "failed", "canceled":
			btnLabel, btnKind = "重试", "retry"
		}
		if btnLabel != "" {
			br := rectXY(w-100, y0+8, 68, 30)
			if btnKind == "retry" {
				u.fill(hdc, br, u.brushGreen)
				u.drawText(hdc, btnLabel, br, u.fontSmall, white, base|dtCenter|dtVCenter)
			} else {
				u.fill(hdc, br, u.brushButton)
				u.drawText(hdc, btnLabel, br, u.fontSmall, ink, base|dtCenter|dtVCenter)
			}
			u.hits = append(u.hits, hitArea{kind: btnKind, id: it.ID, r: br})
		}
	}
	if maxScroll > 0 {
		u.drawText(hdc, fmt.Sprintf("鼠标滚轮查看更多（%d / %d）", u.scroll+1, maxScroll+1), rectXY(w-260, 378, 236, 20), u.fontSmall, muted, base|dtRight)
	}
}

func itemStateText(it sendpc.Item, connected bool) (string, uintptr) {
	green, red, muted, orange := rgb(20, 107, 70), rgb(165, 42, 42), rgb(82, 100, 90), rgb(154, 103, 0)
	switch it.State {
	case "queued":
		if it.Kind == "folder" && it.ArchiveProgress < 100 {
			return "等待压缩", muted
		}
		if connected {
			return "排队中", muted
		}
		return "等待手机连接", muted
	case "waiting":
		return "手机已断开 · 等待重连后重发当前文件", orange
	case "packing":
		if it.ArchiveProgress > 0 {
			return fmt.Sprintf("打包中 %d%% · 临时 ZIP %s", it.ArchiveProgress, humanSize(it.ArchiveBytes)), orange
		}
		return "正在压缩 · 临时 ZIP " + humanSize(it.ArchiveBytes), orange
	case "sending":
		return fmt.Sprintf("发送中 %d%% · %s / %s", percent(it.Sent, it.Size), humanSize(it.Sent), humanSize(it.Size)), muted
	case "verifying":
		return "已发完，手机校验并发布中…", muted
	case "canceling":
		return "正在取消…", muted
	case "done":
		return "已保存：" + it.SavedName + " · " + it.SavedPath, green
	case "failed":
		return "失败：" + it.ErrorCode + " · " + it.ErrorMessage, red
	case "canceled":
		if strings.TrimSpace(it.ErrorMessage) != "" {
			return "已取消 · " + it.ErrorMessage, muted
		}
		return "已取消", muted
	default:
		return it.State, muted
	}
}

func percent(sent, size int64) int64 {
	if size <= 0 {
		return 0
	}
	p := sent * 100 / size
	if p > 100 {
		p = 100
	}
	return p
}
