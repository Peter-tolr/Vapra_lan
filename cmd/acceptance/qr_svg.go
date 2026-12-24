package main

import (
	"encoding/json"
	"fmt"
	"image"
	"regexp"
	"strconv"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

var (
	inlineSVG = regexp.MustCompile("(?s)<svg[^>]*>.*?</svg>")
	viewBox   = regexp.MustCompile("(?s)viewBox=\"0 0 ([0-9]+) ([0-9]+)\"")
	blackRect = regexp.MustCompile("<rect x=\"([0-9]+)\" y=\"([0-9]+)\" width=\"1\" height=\"1\" fill=\"#000\"/>")
)

// decodeInlineSVGQr parses the server's fixed rect grid into a raster and decodes it with gozxing.
func decodeInlineSVGQr(page []byte) (string, error) {
	svg := inlineSVG.Find(page)
	if svg == nil {
		return "", fmt.Errorf("inline SVG not found")
	}
	dims := viewBox.FindSubmatch(svg)
	if len(dims) != 3 {
		return "", fmt.Errorf("SVG viewBox missing")
	}
	n, err := strconv.Atoi(string(dims[1]))
	if err != nil {
		return "", err
	}
	h, err := strconv.Atoi(string(dims[2]))
	if err != nil || n <= 0 || h != n || n > 4096 {
		return "", fmt.Errorf("SVG dimensions invalid")
	}
	img := image.NewGray(image.Rect(0, 0, n, n))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	rects := blackRect.FindAllSubmatch(svg, -1)
	if len(rects) == 0 {
		return "", fmt.Errorf("SVG has no black rects")
	}
	for _, r := range rects {
		x, _ := strconv.Atoi(string(r[1]))
		y, _ := strconv.Atoi(string(r[2]))
		if x < 0 || y < 0 || x >= n || y >= n {
			return "", fmt.Errorf("SVG rect outside viewBox")
		}
		img.Pix[y*n+x] = 0
	}
	return decodeImageQR(img)
}

func decodeImageQR(img image.Image) (string, error) {
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", err
	}
	result, err := qrcode.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		return "", fmt.Errorf("gozxing decode failed")
	}
	return result.GetText(), nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
