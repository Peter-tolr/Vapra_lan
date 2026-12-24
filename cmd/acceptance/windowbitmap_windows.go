//go:build windows

package main

import (
	"fmt"
	"image"
	"strings"

	"vapralan/internal/qr"
	"vapralan/internal/sendpc"
	"vapralan/internal/sendui"
	"vapralan/internal/token"
)

func checkIntegratedWindowQR(a *acceptanceRun) {
	a.check("all_mode_window_gdi_qr_bitmap", "实际 GDI 浮窗绘制位图（100/150/200% 整数模块）经 gozxing 解码为 UPLOAD_URL 与 SEND_PAIR_URI", func() (string, string, error) {
		tok, e := token.Generate()
		if e != nil {
			return "", "", e
		}
		a.secret = append(a.secret, tok)
		srv, e := sendpc.Start(sendpc.Config{Port: 0, Host: "192.0.2.1", PCName: "Window bitmap acceptance", MaxFileBytes: 1 << 30, Token: tok})
		if e != nil {
			return "", "", e
		}
		defer srv.Close()
		upURL := "http://192.0.2.1:18080/u/" + tok
		code, e := qr.Generate(upURL)
		if e != nil {
			return "", "", e
		}
		pair := srv.Pairing()
		if !strings.HasPrefix(pair.URI, "vapralan://pair?v=1&") {
			return "", "", fmt.Errorf("unexpected pair URI shape")
		}
		_ = a
		for _, scale := range []float64{1, 1.5, 2} {
			img, e := sendui.RenderIntegratedImage(srv, sendui.UploadInfo{Ready: true, URL: upURL, LocalURL: "http://127.0.0.1:18080/local/" + tok, QR: &code, Dir: "C:/VapraWindowAcceptance", Mode: "lan"}, scale)
			if e != nil {
				return "", "", e
			}
			b := img.Bounds()
			mid := b.Dx() / 2
			left := img.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Min.X+mid, b.Max.Y))
			right := img.SubImage(image.Rect(b.Min.X+mid, b.Min.Y, b.Max.X, b.Max.Y))
			l, e := decodeImageQR(left)
			if e != nil {
				return "", "", fmt.Errorf("left window QR at scale %v: %w", scale, e)
			}
			r, e := decodeImageQR(right)
			if e != nil {
				return "", "", fmt.Errorf("right window QR at scale %v: %w", scale, e)
			}
			if l != upURL || r != pair.URI {
				return "", "", fmt.Errorf("window QR payload mismatch at scale %v", scale)
			}
		}
		narrow, e := sendui.RenderIntegratedImageSize(srv, sendui.UploadInfo{Ready: true, URL: upURL, LocalURL: "http://127.0.0.1:18080/local/" + tok, QR: &code, Dir: "C:/VapraWindowAcceptance", Mode: "lan"}, 800, 1200, 1)
		if e != nil {
			return "", "", e
		}
		// At width 800 the two cards are stacked below the top bar and 44px
		// drop row (card 420 + gap 12). Crop each 300 px QR box from the buffer.
		for _, crop := range []image.Rectangle{image.Rect(28, 196, 336, 504), image.Rect(28, 628, 336, 936)} {
			if _, e := decodeImageQR(narrow.SubImage(crop)); e != nil {
				return "", "", fmt.Errorf("narrow stacked window QR: %w", e)
			}
		}
		return "GDI paint buffer at 100/150/200% (integer QR modules and four-module quiet zone) decoded both QRs to exact UPLOAD_URL and SEND_PAIR_URI; 800px wide 1200 high bitmap used the stacked two-card layout and both decoded; separate from local-page SVG check", "", nil
	})
}
