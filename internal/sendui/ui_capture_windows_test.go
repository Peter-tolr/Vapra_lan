//go:build windows

package sendui

import (
	"image"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"

	"vapralan/internal/qr"
	"vapralan/internal/sendpc"
	"vapralan/internal/token"
)

func tryDecodeImageQR(img image.Image) (string, error) {
	bm, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", err
	}
	r, err := qrcode.NewQRCodeReader().Decode(bm, nil)
	if err == nil {
		return r.GetText(), nil
	}
	// A dense version-10 QR at five screen pixels per module can confuse the
	// generic detector on an exact, axis-aligned GDI bitmap even though every
	// module is intact. Ask gozxing for its pure-barcode + try-harder path too;
	// this still decodes the actual painted pixels (including format/checksum).
	hints := map[gozxing.DecodeHintType]interface{}{
		gozxing.DecodeHintType_TRY_HARDER:   true,
		gozxing.DecodeHintType_PURE_BARCODE: true,
	}
	r, err = qrcode.NewQRCodeReader().Decode(bm, hints)
	if err != nil {
		return "", err
	}
	return r.GetText(), nil
}

func decodeImageQR(t *testing.T, img image.Image) string {
	t.Helper()
	text, err := tryDecodeImageQR(img)
	if err != nil {
		t.Fatalf("gozxing: %v", err)
	}
	return text
}

func TestIntegratedWindowBitmapQR(t *testing.T) {
	tok, _ := token.Generate()
	srv, err := sendpc.Start(sendpc.Config{Port: 0, Host: "192.0.2.1", PCName: "Bitmap Acceptance", MaxFileBytes: 1 << 30, Token: tok})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	uploadURL := "http://192.0.2.1:18080/u/" + tok
	code, err := qr.Generate(uploadURL)
	if err != nil {
		t.Fatal(err)
	}
	pair := srv.Pairing()
	for _, scale := range []float64{1, 1.5, 2} {
		img, err := RenderIntegratedImage(srv, UploadInfo{Ready: true, URL: uploadURL, QR: &code, Dir: "C:/VapraBench", Mode: "lan"}, scale)
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		mid := b.Dx() / 2
		left := img.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Min.X+mid, b.Max.Y))
		right := img.SubImage(image.Rect(b.Min.X+mid, b.Min.Y, b.Max.X, b.Max.Y))
		gotLeft, gotRight := decodeImageQR(t, left), decodeImageQR(t, right)
		if gotLeft != uploadURL {
			t.Fatalf("scale %v left QR mismatch", scale)
		}
		if gotRight != pair.URI {
			t.Fatalf("scale %v right QR mismatch", scale)
		}
		if !strings.Contains(pair.URI, "vapralan://pair?v=1&") {
			t.Fatalf("unexpected pair URI format")
		}
	}
}
