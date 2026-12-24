//go:build windows

package sendui

import (
	"errors"
	"image"
	"runtime"
	"unsafe"

	"vapralan/internal/sendpc"
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

var (
	pCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	pGetDC            = user32.NewProc("GetDC")
	pReleaseDC        = user32.NewProc("ReleaseDC")
	pGdiFlush         = gdi32.NewProc("GdiFlush")
)

// RenderIntegratedImage paints the integrated window into a top-down DIB and
// returns its pixels. Acceptance uses this exact drawing function with gozxing
// so QR tests cover the GDI layout, quiet zone, and integer module raster, not
// only the SVG used by the local page. It does not create an OS window or tray.
func RenderIntegratedImage(srv *sendpc.Server, info UploadInfo, scale float64) (*image.RGBA, error) {
	return RenderIntegratedImageSize(srv, info, 1120, 880, scale)
}

// RenderIntegratedImageSize paints the same drawing code at an arbitrary client
// size. It lets acceptance decode the stacked/narrow responsive layout too.
func RenderIntegratedImageSize(srv *sendpc.Server, info UploadInfo, width, height int32, scale float64) (*image.RGBA, error) {
	if srv == nil {
		return nil, errors.New("no send server")
	}
	if scale < 1 {
		scale = 1
	}
	if width < 1 || height < 1 || width > 4096 || height > 4096 {
		return nil, errors.New("render logical dimensions invalid")
	}
	w, h := int32(float64(width)*scale+0.5), int32(float64(height)*scale+0.5)
	if w > 4096 || h > 4096 {
		return nil, errors.New("render dimensions invalid")
	}
	dc := call(pCreateCompatibleDC, 0)
	if dc == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer call(pDeleteDC, dc)
	bmi := bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: w, Height: -h, Planes: 1, BitCount: 32, Compression: 0}
	var bits uintptr
	pixels := make([]byte, int(w)*int(h)*4)
	bmp := call(pCreateDIBSection, dc, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == 0 {
		return nil, errors.New("CreateDIBSection failed")
	}
	defer call(pDeleteObject, bmp)
	old := call(pSelectObject, dc, bmp)
	defer call(pSelectObject, dc, old)
	u := &sendUI{srv: srv, upload: func() UploadInfo { return info }, uiScale: scale}
	u.createFonts()
	u.brushBg = call(pCreateSolidBrush, rgb(246, 246, 246))
	u.brushRow = call(pCreateSolidBrush, rgb(252, 252, 252))
	u.brushWhite = call(pCreateSolidBrush, rgb(255, 255, 255))
	u.brushInk = call(pCreateSolidBrush, rgb(20, 25, 22))
	u.brushGreen = call(pCreateSolidBrush, rgb(20, 107, 70))
	u.brushRed = call(pCreateSolidBrush, rgb(165, 42, 42))
	u.brushLine = call(pCreateSolidBrush, rgb(210, 220, 212))
	u.brushButton = call(pCreateSolidBrush, rgb(232, 243, 236))
	defer func() {
		for _, b := range []uintptr{u.brushBg, u.brushRow, u.brushWhite, u.brushInk, u.brushGreen, u.brushRed, u.brushLine, u.brushButton} {
			if b != 0 {
				call(pDeleteObject, b)
			}
		}
		u.destroyFonts()
	}()
	u.paintIntegrated(dc, w, h)
	// GDI may batch drawing operations. Reading a DIB section from the CPU without
	// GdiFlush can capture a partially painted QR and make gozxing flaky.
	call(pGdiFlush)
	call(pRtlMoveMemory, uintptr(unsafe.Pointer(&pixels[0])), bits, uintptr(len(pixels)))
	runtime.KeepAlive(pixels)
	out := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	for i := 0; i < int(w)*int(h); i++ {
		j := i * 4
		out.Pix[j] = pixels[j+2]
		out.Pix[j+1] = pixels[j+1]
		out.Pix[j+2] = pixels[j]
		out.Pix[j+3] = 255
	}
	return out, nil
}
