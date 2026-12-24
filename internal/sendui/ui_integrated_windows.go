//go:build windows

package sendui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"vapralan/internal/qr"
	"vapralan/internal/sendpc"
)

var pRtlMoveMemory = windows.NewLazySystemDLL("ntdll.dll").NewProc("RtlMoveMemory")

func (u *sendUI) px(v int32) int32 { return int32(float64(v)*u.uiScale + 0.5) }

func drawButton(hdc uintptr, u *sendUI, label string, r winRect, primary bool, kind, id, value string) {
	fill := u.brushButton
	ink := uintptr(rgb(23, 35, 28))
	white := uintptr(rgb(255, 255, 255))
	if primary {
		fill, ink = u.brushGreen, white
	}
	u.fill(hdc, r, fill)
	u.drawText(hdc, label, r, u.fontSmall, ink, uintptr(dtCenter|dtVCenter|dtSingleLine|dtNOPrefix))
	if u.clipSet && !(r.Left >= u.clip.Left && r.Top >= u.clip.Top && r.Right <= u.clip.Right && r.Bottom <= u.clip.Bottom) {
		return
	}
	u.hits = append(u.hits, hitArea{kind: kind, id: id, r: r, value: value})
}

// drawQRCode renders an integer number of device pixels per module, without
// GDI stretching. qr.Generate's Matrix already includes the four-module white
// quiet zone (see internal/qr), so adding another border would shrink modules
// below the reliable scan size at the narrow breakpoint.
func (u *sendUI) drawQRCode(hdc uintptr, code *qr.Code, box winRect) {
	u.fill(hdc, box, u.brushWhite)
	if code == nil || len(code.Matrix) == 0 {
		return
	}
	n := len(code.Matrix)
	const quiet = 0
	modules := n
	side := box.Right - box.Left
	if h := box.Bottom - box.Top; h < side {
		side = h
	}
	cell := side / int32(modules)
	if cell < 1 {
		return
	}
	drawn := cell * int32(modules)
	x0 := box.Left + (box.Right-box.Left-drawn)/2
	y0 := box.Top + (box.Bottom-box.Top-drawn)/2
	for yy := 0; yy < n; yy++ {
		row := code.Matrix[yy]
		for xx := 0; xx < len(row); xx++ {
			if row[xx] {
				u.fill(hdc, winRect{x0 + int32(xx+quiet)*cell, y0 + int32(yy+quiet)*cell, x0 + int32(xx+quiet+1)*cell, y0 + int32(yy+quiet+1)*cell}, u.brushInk)
			}
		}
	}
}

func metricText(it sendpc.Item) string {
	if it.StartedUnixNano <= 0 {
		return ""
	}
	end := time.Now().UnixNano()
	if it.FinishedUnixNano > 0 {
		end = it.FinishedUnixNano
	}
	elapsed := float64(end-it.StartedUnixNano) / 1e9
	if elapsed < 0 {
		elapsed = 0
	}
	rate := it.RateBytesPerSec
	if it.State == "done" && elapsed > 0 && it.Size > 0 {
		rate = float64(it.Size) / elapsed
	}
	if it.State == "sending" && rate == 0 && elapsed > 0 {
		rate = float64(it.Sent) / elapsed
	}
	if rate <= 0 {
		return fmt.Sprintf(" · 耗时 %.2f 秒", elapsed)
	}
	return fmt.Sprintf(" · %.1f MB/s · 耗时 %.2f 秒", rate/1e6, elapsed)
}

func (u *sendUI) fillLine(hdc uintptr, r winRect, brush uintptr) { u.fill(hdc, r, brush) }

func (u *sendUI) drawFrame(hdc uintptr, r winRect, brush uintptr, thickness int32) {
	u.fill(hdc, winRect{r.Left, r.Top, r.Right, r.Top + thickness}, brush)
	u.fill(hdc, winRect{r.Left, r.Bottom - thickness, r.Right, r.Bottom}, brush)
	u.fill(hdc, winRect{r.Left, r.Top, r.Left + thickness, r.Bottom}, brush)
	u.fill(hdc, winRect{r.Right - thickness, r.Top, r.Right, r.Bottom}, brush)
}

func uploadDirSummary(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "上传目录：尚未就绪"
	}
	return "上传目录：" + dir
}

func (u *sendUI) paintIntegrated(hdc uintptr, w, h int32) {
	u.hits = u.hits[:0]
	u.visibleRows = 0
	u.clipSet = false
	u.fill(hdc, winRect{0, 0, w, h}, u.brushBg)
	info := u.upload()
	if u.zoom != "" {
		u.paintZoom(hdc, w, h, info)
		return
	}
	u.layoutIntegrated(w, h)
	u.paintTopBar(hdc, w, info)
	u.paintDropArea(hdc, u.dropView, "拖拽区：把文件或文件夹拖到这里（文件直接发；文件夹打成标准 ZIP，保留目录与空目录）")
	u.paintCardsView(hdc, w, h, info)
	u.paintQueueView(hdc, w, h)
	u.paintBottomBar(hdc, w, h)
	if u.dragActive {
		u.drawFrame(hdc, winRect{0, 0, w, h}, u.brushGreen, u.px(4))
	}
}

func (u *sendUI) layoutIntegrated(w, h int32) {
	margin := u.px(16)
	topH := u.px(100)
	bottomTop := h - u.px(64)
	dropTop := topH + u.px(6)
	u.dropView = winRect{margin, dropTop, w - margin, dropTop + u.px(44)}
	contentTop := u.dropView.Bottom + u.px(8)
	contentBottom := bottomTop - u.px(8)
	gap := u.px(12)
	cardH := u.px(420)
	wide := w >= u.px(1080)
	natural := cardH
	if !wide {
		natural = cardH*2 + gap
	}
	queueH := u.px(34)
	if !u.queueCollapsed {
		queueH = contentBottom - contentTop - gap - natural
		if queueH < u.px(120) {
			queueH = u.px(120)
		}
	}
	cardsH := contentBottom - contentTop - gap - queueH
	if cardsH < u.px(100) {
		cardsH = u.px(100)
	}
	u.maxCardsScroll = int(natural - cardsH)
	if u.maxCardsScroll < 0 {
		u.maxCardsScroll = 0
	}
	u.cardsScroll = clampScroll(u.cardsScroll, u.maxCardsScroll)
	u.cardsView = winRect{margin, contentTop, w - margin, contentTop + cardsH}
	u.queueView = winRect{margin, contentTop + cardsH + gap, w - margin, contentBottom}
	u.queueRowsView = winRect{margin, u.queueView.Top + u.px(34), w - margin, contentBottom}
	u.maxQueueScroll = 0
	u.visibleRows = 0
	if !u.queueCollapsed {
		listH := u.queueRowsView.Bottom - u.queueRowsView.Top
		rowH := u.px(72)
		u.visibleRows = int(listH / rowH)
		snap := u.srv.Snapshot()
		u.maxQueueScroll = len(snap.Items) - u.visibleRows
		if u.maxQueueScroll < 0 {
			u.maxQueueScroll = 0
		}
		u.queueScroll = clampScroll(u.queueScroll, u.maxQueueScroll)
	}
}

func (u *sendUI) paintDropArea(hdc uintptr, r winRect, text string) {
	if r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	u.fill(hdc, r, u.brushButton)
	border, thickness, color := u.brushGreen, u.px(1), rgb(23, 35, 28)
	if u.dragActive {
		border, thickness, color = u.brushGreen, u.px(2), rgb(20, 107, 70)
		text = "松开鼠标即可加入发送队列：文件直接发送，文件夹打包为 ZIP"
	}
	u.drawFrame(hdc, r, border, thickness)
	u.drawText(hdc, text, winRect{r.Left + u.px(12), r.Top, r.Right - u.px(12), r.Bottom}, u.fontSmall, color, uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix|dtEndEllipsis))
}

func (u *sendUI) paintTopBar(hdc uintptr, w int32, info UploadInfo) {
	topH := u.px(100)
	u.fill(hdc, winRect{0, 0, w, topH}, u.brushWhite)
	u.fill(hdc, winRect{0, topH - 1, w, topH}, u.brushLine)
	ink, muted := rgb(23, 35, 28), rgb(82, 100, 90)
	green, red, orange := rgb(20, 107, 70), rgb(165, 42, 42), rgb(154, 103, 0)
	base := uintptr(dtSingleLine | dtVCenter | dtNOPrefix)
	u.drawText(hdc, "Vapra LAN 一键启动", rectXY(u.px(18), u.px(10), u.px(230), u.px(32)), u.fontTitle, green, base|dtLeft)
	statusX := u.px(250)
	upLabel, upColor := "上传 未就绪", red
	if info.Ready {
		upLabel, upColor = "上传 就绪", green
	}
	u.drawText(hdc, upLabel, rectXY(statusX, u.px(13), u.px(115), u.px(28)), u.fontBold, upColor, base|dtLeft)
	sendLabel, sendColor := "发送 未就绪", red
	if u.srv != nil {
		sendLabel, sendColor = "发送 就绪", green
	}
	u.drawText(hdc, sendLabel, rectXY(statusX+u.px(115), u.px(13), u.px(115), u.px(28)), u.fontBold, sendColor, base|dtLeft)
	u.drawText(hdc, "仅局域网", rectXY(statusX+u.px(232), u.px(13), u.px(100), u.px(28)), u.fontBold, rgb(35, 79, 111), base|dtLeft)
	snap := u.srv.Snapshot()
	phone := "当前手机：未连接"
	phoneColor := orange
	if snap.Connected {
		phone = "当前手机：" + snap.Device
		if snap.Remote != "" {
			phone += "  ·  " + snap.Remote
		}
		phoneColor = green
	}
	u.drawText(hdc, phone, rectXY(u.px(18), u.px(45), w-u.px(36), u.px(24)), u.fontBold, phoneColor, base|dtLeft|dtEndEllipsis)
	dirW := w - u.px(36)
	if u.notice != "" {
		dirW -= u.px(350)
	}
	if dirW < u.px(160) {
		dirW = u.px(160)
	}
	u.drawText(hdc, uploadDirSummary(info.Dir), rectXY(u.px(18), u.px(71), dirW, u.px(21)), u.fontSmall, muted, base|dtLeft|dtEndEllipsis)
	if u.notice != "" {
		u.drawText(hdc, u.notice, rectXY(w-u.px(360), u.px(71), u.px(342), u.px(21)), u.fontSmall, green, base|dtRight|dtEndEllipsis)
	}
	_ = ink
}

func (u *sendUI) paintBottomBar(hdc uintptr, w, h int32) {
	top := h - u.px(64)
	u.fill(hdc, winRect{0, top, w, h}, u.brushWhite)
	u.fill(hdc, winRect{0, top, w, top + 1}, u.brushLine)
	ink, muted := rgb(23, 35, 28), rgb(82, 100, 90)
	base := uintptr(dtSingleLine | dtVCenter | dtNOPrefix)
	gap := u.px(8)
	topY := top + u.px(14)
	btnH := u.px(36)
	exitW := u.px(64)
	minW := u.px(112)
	manageW := u.px(112)
	folderW := u.px(104)
	chooseW := u.px(104)
	exitX := w - u.px(16) - exitW
	minX := exitX - gap - minW
	manageX := minX - gap - manageW
	folderX := manageX - gap - folderW
	chooseX := folderX - gap - chooseW
	drawButton(hdc, u, "选择文件", winRect{chooseX, topY, chooseX + chooseW, topY + btnH}, true, "choose", "", "")
	drawButton(hdc, u, "选择文件夹", winRect{folderX, topY, folderX + folderW, topY + btnH}, false, "choosefolder", "", "")
	drawButton(hdc, u, "打开管理页", winRect{manageX, topY, manageX + manageW, topY + btnH}, false, "openpage", "", u.upload().LocalURL)
	drawButton(hdc, u, "最小化到托盘", winRect{minX, topY, minX + minW, topY + btnH}, false, "minimize", "", "")
	drawButton(hdc, u, "退出", winRect{exitX, topY, exitX + exitW, topY + btnH}, false, "exit", "", "")
	hintW := chooseX - u.px(16) - u.px(8)
	if hintW > u.px(60) {
		hint := "拖拽区支持文件与文件夹"
		if u.dragActive {
			hint = "松开鼠标即可加入发送队列"
		}
		color := muted
		if u.dragActive {
			color = rgb(20, 107, 70)
		}
		u.drawText(hdc, hint, rectXY(u.px(18), top, hintW, u.px(64)), u.fontSmall, color, base|dtLeft|dtEndEllipsis)
	}
	_ = ink
}

func (u *sendUI) paintCardsView(hdc uintptr, w, h int32, info UploadInfo) {
	view := u.cardsView
	state := call(pSaveDC, hdc)
	call(pIntersectClipRect, hdc, uintptr(view.Left), uintptr(view.Top), uintptr(view.Right), uintptr(view.Bottom))
	u.clipSet = true
	u.clip = view
	gap := u.px(12)
	cardH := u.px(420)
	wide := w >= u.px(1080)
	if wide {
		cardW := (view.Right - view.Left - gap) / 2
		y := view.Top - int32(u.cardsScroll)
		u.paintUploadCard(hdc, winRect{view.Left, y, view.Left + cardW, y + cardH}, info)
		u.paintSendCard(hdc, winRect{view.Left + cardW + gap, y, view.Right, y + cardH})
	} else {
		y := view.Top - int32(u.cardsScroll)
		u.paintUploadCard(hdc, winRect{view.Left, y, view.Right, y + cardH}, info)
		y2 := y + cardH + gap
		u.paintSendCard(hdc, winRect{view.Left, y2, view.Right, y2 + cardH})
	}
	if u.maxCardsScroll > 0 {
		label := fmt.Sprintf("滚轮查看下方二维码区 · %d/%d", u.cardsScroll+1, u.maxCardsScroll+1)
		u.drawText(hdc, label, rectXY(view.Left+u.px(10), view.Bottom-u.px(22), view.Right-view.Left-u.px(20), u.px(20)), u.fontSmall, rgb(82, 100, 90), uintptr(dtRight|dtSingleLine|dtVCenter|dtNOPrefix))
	}
	call(pRestoreDC, hdc, state)
	u.clipSet = false
}

func (u *sendUI) paintCardFrame(hdc uintptr, r winRect, label string, accent uintptr) {
	u.fill(hdc, r, u.brushRow)
	u.drawFrame(hdc, r, u.brushLine, u.px(1))
	u.fill(hdc, winRect{r.Left, r.Top, r.Right, r.Top + u.px(4)}, accent)
	u.drawText(hdc, label, rectXY(r.Left+u.px(16), r.Top+u.px(10), r.Right-r.Left-u.px(32), u.px(32)), u.fontBold, rgb(23, 35, 28), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix))
}

func (u *sendUI) paintUploadCard(hdc uintptr, r winRect, info UploadInfo) {
	u.paintCardFrame(hdc, r, "手机 → 电脑（浏览器扫码上传）", u.brushGreen)
	u.paintCardQR(hdc, r, info.QR, true)
	infoX := r.Left + u.px(16) + u.px(300) + u.px(16)
	infoW := r.Right - u.px(16) - infoX
	if infoW < u.px(80) {
		return
	}
	u.drawText(hdc, "上传链接（仅本次有效）", rectXY(infoX, r.Top+u.px(48), infoW, u.px(24)), u.fontSmall, rgb(82, 100, 90), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix))
	u.drawText(hdc, info.URL, rectXY(infoX, r.Top+u.px(76), infoW, u.px(28)), u.fontMono, rgb(23, 35, 28), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix|dtEndEllipsis))
	u.drawText(hdc, "扫码后在手机浏览器选择文件并上传。", rectXY(infoX, r.Top+u.px(112), infoW, u.px(40)), u.fontSmall, rgb(23, 35, 28), uintptr(dtLeft|dtWordBreak|dtNOPrefix))
	u.drawText(hdc, "目录、状态与其他设置可用底部“打开管理页”。", rectXY(infoX, r.Top+u.px(156), infoW, u.px(42)), u.fontSmall, rgb(82, 100, 90), uintptr(dtLeft|dtWordBreak|dtNOPrefix))
}

func (u *sendUI) paintSendCard(hdc uintptr, r winRect) {
	u.paintCardFrame(hdc, r, "电脑 → 手机（在 Vapra Receiver APP 里扫码）", u.brushGreen)
	u.paintCardQR(hdc, r, u.srv.QR(), false)
	infoX := r.Left + u.px(16) + u.px(300) + u.px(16)
	infoW := r.Right - u.px(16) - infoX
	if infoW < u.px(80) {
		return
	}
	pair := u.srv.Pairing()
	u.drawText(hdc, "电脑："+pair.PCName, rectXY(infoX, r.Top+u.px(48), infoW, u.px(24)), u.fontSmall, rgb(23, 35, 28), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix|dtEndEllipsis))
	u.drawText(hdc, "host  "+pair.Host, rectXY(infoX, r.Top+u.px(74), infoW, u.px(22)), u.fontMono, rgb(23, 35, 28), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix))
	u.drawText(hdc, "port  "+strconv.Itoa(pair.Port), rectXY(infoX, r.Top+u.px(96), infoW, u.px(22)), u.fontMono, rgb(23, 35, 28), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix))
	u.drawText(hdc, "token "+pair.Token, rectXY(infoX, r.Top+u.px(118), infoW, u.px(22)), u.fontMono, rgb(23, 35, 28), uintptr(dtLeft|dtSingleLine|dtVCenter|dtNOPrefix|dtEndEllipsis))
	u.drawText(hdc, "或点“复制配对文本”后手动输入。", rectXY(infoX, r.Top+u.px(150), infoW, u.px(40)), u.fontSmall, rgb(82, 100, 90), uintptr(dtLeft|dtWordBreak|dtNOPrefix))
}

func (u *sendUI) paintCardQR(hdc uintptr, r winRect, code *qr.Code, upload bool) {
	// 300 px gives the denser v1 send QR (57 modules) five device pixels per
	// module at 100% DPI while staying well above the 220 logical-pixel minimum.
	side := u.px(300)
	x := r.Left + u.px(16)
	y := r.Top + u.px(42)
	u.drawQRCode(hdc, code, winRect{x, y, x + side, y + side})
	btnY := y + side + u.px(8)
	half := (side - u.px(6)) / 2
	drawButton(hdc, u, "放大二维码", winRect{x, btnY, x + half, btnY + u.px(28)}, false, map[bool]string{true: "zoomupload", false: "zoomsend"}[upload], "", "")
	if upload {
		drawButton(hdc, u, "复制链接", winRect{x + half + u.px(6), btnY, x + side, btnY + u.px(28)}, false, "copy", "", u.upload().URL)
	} else {
		drawButton(hdc, u, "复制配对文本", winRect{x + half + u.px(6), btnY, x + side, btnY + u.px(28)}, false, "copy", "", u.srv.Pairing().URI)
	}
}

func (u *sendUI) paintQueueView(hdc uintptr, w, h int32) {
	view := u.queueView
	if view.Bottom <= view.Top {
		return
	}
	u.fill(hdc, view, u.brushBg)
	u.fill(hdc, winRect{view.Left, view.Top, view.Right, view.Top + u.px(1)}, u.brushLine)
	ink, muted := rgb(23, 35, 28), rgb(82, 100, 90)
	base := uintptr(dtSingleLine | dtVCenter | dtNOPrefix)
	snap := u.srv.Snapshot()
	u.drawText(hdc, fmt.Sprintf("发送队列 · %d 个", len(snap.Items)), rectXY(view.Left, view.Top, u.px(300), u.px(34)), u.fontBold, ink, base|dtLeft)
	toggleLabel := "收起"
	if u.queueCollapsed {
		toggleLabel = "展开"
	}
	tw := u.px(70)
	drawButton(hdc, u, toggleLabel, winRect{view.Right - tw - u.px(6), view.Top + u.px(2), view.Right - u.px(6), view.Top + u.px(30)}, false, "togglequeue", "", "")
	if u.queueCollapsed {
		return
	}
	rows := u.queueRowsView
	if rows.Bottom <= rows.Top {
		return
	}
	if u.maxQueueScroll > 0 {
		u.drawText(hdc, fmt.Sprintf("滚轮查看更多 · %d / %d", u.queueScroll+1, u.maxQueueScroll+1), rectXY(view.Left+u.px(200), view.Top, view.Right-view.Left-u.px(200)-tw-u.px(18), u.px(34)), u.fontSmall, muted, base|dtRight)
	}
	if len(snap.Items) == 0 {
		u.drawText(hdc, "还没有发送任务。把文件或文件夹拖入上方拖拽区，或点“选择文件/选择文件夹”。", rectXY(rows.Left, rows.Top+u.px(8), rows.Right-rows.Left, u.px(30)), u.font, muted, base|dtCenter)
		return
	}
	state := call(pSaveDC, hdc)
	call(pIntersectClipRect, hdc, uintptr(rows.Left), uintptr(rows.Top), uintptr(rows.Right), uintptr(rows.Bottom))
	u.clipSet = true
	u.clip = rows
	rowH := u.px(72)
	end := u.queueScroll + u.visibleRows
	if end > len(snap.Items) {
		end = len(snap.Items)
	}
	for idx := u.queueScroll; idx < end; idx++ {
		it := snap.Items[idx]
		y0 := rows.Top + int32(idx-u.queueScroll)*rowH
		u.paintQueueRow(hdc, rows.Left, rows.Right, y0, it, snap.Connected)
	}
	call(pRestoreDC, hdc, state)
	u.clipSet = false
}

func (u *sendUI) paintQueueRow(hdc uintptr, left, right, y0 int32, it sendpc.Item, connected bool) {
	ink, muted := rgb(23, 35, 28), rgb(82, 100, 90)
	green, red := rgb(20, 107, 70), rgb(165, 42, 42)
	base := uintptr(dtSingleLine | dtVCenter | dtNOPrefix)
	rowH := u.px(72)
	row := winRect{left, y0, right, y0 + rowH - u.px(4)}
	u.fill(hdc, row, u.brushRow)
	u.drawFrame(hdc, row, u.brushLine, u.px(1))
	stateText, stateColor := itemStateText(it, connected)
	fullText := stateText + metricText(it)
	if it.State == "done" {
		fullText = "完成 · SHA-256 校验通过 · 已保存：" + it.SavedPath
	}
	if it.OriginalName != "" {
		fullText = "原名：" + it.OriginalName + " · " + fullText
	}
	actionKind, actionLabel := "", ""
	switch it.State {
	case "queued", "waiting", "sending", "canceling", "packing":
		actionKind, actionLabel = "cancel", "取消"
	case "failed", "canceled":
		actionKind, actionLabel = "retry", "重试"
	case "done":
		actionKind, actionLabel = "copy", "复制路径"
	}
	actionW := u.px(76)
	actionX := right - u.px(10) - actionW
	sizeW := u.px(92)
	sizeRight := right - u.px(10)
	if actionLabel != "" {
		sizeRight = actionX - u.px(8)
	}
	sizeX := sizeRight - sizeW
	titleRight := sizeX - u.px(8)
	u.drawText(hdc, it.Name, rectXY(left+u.px(10), y0+u.px(4), titleRight-left-u.px(10), u.px(24)), u.fontBold, ink, base|dtLeft|dtEndEllipsis)
	sizeLabel := humanSize(it.Size)
	if it.State == "packing" && it.ArchiveBytes > 0 {
		sizeLabel = humanSize(it.ArchiveBytes)
	}
	if it.Size == 0 && it.ArchiveBytes == 0 {
		sizeLabel = "0 B"
	}
	u.drawText(hdc, sizeLabel, rectXY(sizeX, y0+u.px(4), sizeW, u.px(24)), u.fontSmall, muted, base|dtRight)
	if actionLabel != "" {
		if it.State == "done" {
			// Saved path is already in the state line; keep the action isolated.
			drawButton(hdc, u, actionLabel, winRect{actionX, y0 + u.px(7), actionX + actionW, y0 + u.px(35)}, false, actionKind, "", it.SavedPath)
		} else {
			drawButton(hdc, u, actionLabel, winRect{actionX, y0 + u.px(7), actionX + actionW, y0 + u.px(35)}, actionKind == "retry", actionKind, it.ID, "")
		}
	}
	stateRight := right - u.px(10)
	if actionLabel != "" {
		stateRight = actionX - u.px(8)
	}
	color := stateColor
	if it.State == "done" {
		color = green
	}
	u.drawText(hdc, fullText, rectXY(left+u.px(10), y0+u.px(27), stateRight-left-u.px(10), u.px(20)), u.fontSmall, color, base|dtLeft|dtEndEllipsis)
	pct := int64(0)
	if it.Size > 0 {
		pct = it.Sent * 100 / it.Size
	}
	if it.State == "packing" {
		pct = int64(it.ArchiveProgress)
	}
	if it.State == "done" || it.State == "verifying" {
		pct = 100
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	bar := winRect{left + u.px(10), y0 + u.px(52), right - u.px(10), y0 + u.px(57)}
	u.fill(hdc, bar, u.brushLine)
	if pct > 0 {
		bar.Right = bar.Left + int32(int64(bar.Right-bar.Left)*pct/100)
		color = u.brushGreen
		if it.State == "failed" {
			color = u.brushRed
		}
		u.fill(hdc, bar, color)
	}
	_ = red
}

func (u *sendUI) paintZoom(hdc uintptr, w, h int32, info UploadInfo) {
	u.zoom = strings.TrimSpace(u.zoom)
	pair := u.srv.Pairing()
	label, value := "手机 → 电脑（浏览器扫码上传）", info.URL
	code := info.QR
	copyLabel := "复制链接"
	if u.zoom == "send" {
		label, value, code = "电脑 → 手机（在 Vapra Receiver APP 里扫码）", pair.URI, u.srv.QR()
		copyLabel = "复制配对文本"
	}
	green, muted := rgb(20, 107, 70), rgb(82, 100, 90)
	u.drawText(hdc, label, rectXY(u.px(24), u.px(16), w-u.px(300), u.px(36)), u.fontTitle, green, uintptr(dtLeft|dtVCenter|dtNOPrefix))
	u.drawText(hdc, value, rectXY(u.px(24), u.px(58), w-u.px(300), u.px(46)), u.fontSmall, muted, uintptr(dtLeft|dtWordBreak|dtNOPrefix))
	back := rectXY(w-u.px(300), u.px(18), u.px(95), u.px(34))
	drawButton(hdc, u, "返回", back, false, "zoomclose", "", "")
	copyR := rectXY(w-u.px(198), u.px(18), u.px(174), u.px(34))
	drawButton(hdc, u, copyLabel, copyR, true, "copy", "", value)
	side := w - u.px(48)
	if top := h - u.px(112); side > top {
		side = top
	}
	if side < u.px(120) {
		side = u.px(120)
	}
	box := rectXY((w-side)/2, u.px(112)+(h-u.px(112)-side)/2, side, side)
	u.drawQRCode(hdc, code, box)
}

func copyText(text string) bool {
	if text == "" {
		return false
	}
	u, err := windows.UTF16FromString(text)
	if err != nil {
		return false
	}
	if call(pOpenClipboard, 0) == 0 {
		return false
	}
	defer call(pCloseClipboard)
	_ = call(pEmptyClipboard)
	h := call(pGlobalAlloc, 0x0002, uintptr(len(u)*2)) // GMEM_MOVEABLE
	if h == 0 {
		return false
	}
	ptr := call(pGlobalLock, h)
	if ptr == 0 {
		call(pGlobalFree, h)
		return false
	}
	_, _, _ = pRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)*2))
	call(pGlobalUnlock, h)
	if call(pSetClipboardData, 13, h) == 0 {
		call(pGlobalFree, h)
		return false
	} // CF_UNICODETEXT
	return true
}
