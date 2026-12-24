package qr

import (
	"bytes"
	"image"
	"image/color"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

const testURL = "http://192.168.1.50:43210/u/abcdefghijklmnopqrstuvwxyzABCDEFGH12345"

func decodeMatrix(t *testing.T, m Matrix) string {
	t.Helper()
	h := len(m)
	w := len(m[0])
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})
	for y, row := range m {
		for x, dark := range row {
			if dark {
				img.SetColorIndex(x, y, 0)
			} else {
				img.SetColorIndex(x, y, 1)
			}
		}
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	res, err := qrcode.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.GetText()
}

func TestGenerateDecodesToContent(t *testing.T) {
	c, err := Generate(testURL)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeMatrix(t, c.Matrix); got != testURL {
		t.Fatalf("decoded %q", got)
	}
	// The encoder guarantees a quiet zone; verify the outer ring is all white.
	for i := 0; i < 4; i++ {
		for j := range c.Matrix[i] {
			if c.Matrix[i][j] || c.Matrix[len(c.Matrix)-1-i][j] || c.Matrix[j][i] || c.Matrix[j][len(c.Matrix)-1-i] {
				t.Fatalf("quiet zone not white at %d,%d", i, j)
			}
		}
	}
}

var blackRect = regexp.MustCompile("<rect x=\"([0-9]+)\" y=\"([0-9]+)\" width=\"1\" height=\"1\" fill=\"#000\"/>")

func matrixFromSVG(t *testing.T, svg string, n int) Matrix {
	t.Helper()
	m := make(Matrix, n)
	for i := range m {
		m[i] = make([]bool, n)
	}
	for _, match := range blackRect.FindAllStringSubmatch(svg, -1) {
		x, _ := strconv.Atoi(match[1])
		y, _ := strconv.Atoi(match[2])
		if x < 0 || y < 0 || x >= n || y >= n {
			t.Fatalf("rect outside matrix: %v", match)
		}
		m[y][x] = true
	}
	return m
}

func matricesEqual(a, b Matrix) bool {
	if len(a) != len(b) {
		return false
	}
	for y := range a {
		if len(a[y]) != len(b[y]) {
			return false
		}
		for x := range a[y] {
			if a[y][x] != b[y][x] {
				return false
			}
		}
	}
	return true
}

func TestSVGIsSameMatrixAndDecodes(t *testing.T) {
	c, err := Generate(testURL)
	if err != nil {
		t.Fatal(err)
	}
	svg := c.Matrix.SVG()
	if strings.Contains(svg, "style=") || strings.Contains(svg, "<style") {
		t.Fatal("inline style is forbidden")
	}
	fromSVG := matrixFromSVG(t, svg, len(c.Matrix))
	if !matricesEqual(fromSVG, c.Matrix) {
		t.Fatal("SVG rects do not reproduce the generated matrix")
	}
	if got := decodeMatrix(t, fromSVG); got != testURL {
		t.Fatalf("decoded %q", got)
	}
}

func TestTerminalUsesSameMatrix(t *testing.T) {
	c, err := Generate(testURL)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := RenderTerminal(&buf, c.Matrix); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(buf.String(), "\r\n"), "\r\n")
	got := make(Matrix, len(c.Matrix))
	for i := range got {
		got[i] = make([]bool, len(c.Matrix[0]))
	}
	for lineIdx, line := range lines {
		line = strings.ReplaceAll(line, "\x1b[30;107m", "")
		line = strings.ReplaceAll(line, "\x1b[0m", "")
		runes := []rune(line)
		if len(runes) != len(c.Matrix[0]) {
			t.Fatalf("line %d width %d", lineIdx, len(runes))
		}
		for x, rn := range runes {
			y := lineIdx * 2
			switch string(rn) {
			case "█":
				got[y][x] = true
				if y+1 < len(got) {
					got[y+1][x] = true
				}
			case "▀":
				got[y][x] = true
			case "▄":
				if y+1 < len(got) {
					got[y+1][x] = true
				}
			case " ":
			default:
				t.Fatalf("unexpected rune %q", rn)
			}
		}
	}
	if !matricesEqual(got, c.Matrix) {
		t.Fatal("terminal render and SVG do not use the same matrix")
	}
}
