// Package qr builds a QR matrix and renders it for the terminal and the local page.
package qr

import (
	"fmt"
	"io"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// Matrix is row-major; true is a black module. The encoder includes a four-module quiet zone.
type Matrix [][]bool

type Code struct {
	Content string
	Matrix  Matrix
}

func Generate(content string) (Code, error) {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return Code{}, fmt.Errorf("生成二维码: %w", err)
	}
	bitmap := q.Bitmap()
	if len(bitmap) == 0 || len(bitmap[0]) == 0 {
		return Code{}, fmt.Errorf("二维码矩阵为空")
	}
	m := make(Matrix, len(bitmap))
	for y := range bitmap {
		m[y] = append([]bool(nil), bitmap[y]...)
	}
	return Code{Content: content, Matrix: m}, nil
}

func (m Matrix) width() int {
	if len(m) == 0 {
		return 0
	}
	return len(m[0])
}

func (m Matrix) dimensionsOK() bool {
	if len(m) == 0 {
		return false
	}
	w := len(m[0])
	if w == 0 {
		return false
	}
	for _, row := range m {
		if len(row) != w {
			return false
		}
	}
	return true
}

// SVG renders the already-built matrix as an inline, style-free SVG of simple rects.
func (m Matrix) SVG() string {
	if !m.dimensionsOK() {
		return ""
	}
	w, h := m.width(), len(m)
	var b strings.Builder
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 %d %d\" role=\"img\" aria-label=\"上传二维码\" shape-rendering=\"crispEdges\">", w, h)
	fmt.Fprintf(&b, "<rect x=\"0\" y=\"0\" width=\"%d\" height=\"%d\" fill=\"#fff\"/>", w, h)
	for y, row := range m {
		for x, dark := range row {
			if dark {
				fmt.Fprintf(&b, "<rect x=\"%d\" y=\"%d\" width=\"1\" height=\"1\" fill=\"#000\"/>", x, y)
			}
		}
	}
	b.WriteString("</svg>")
	return b.String()
}

func terminalRunes(top, bottom bool) string {
	switch {
	case top && bottom:
		return "█"
	case top:
		return "▀"
	case bottom:
		return "▄"
	default:
		return " "
	}
}

// RenderTerminal renders pairs of rows with half-block characters. It does not print the URL or token.
func RenderTerminal(w io.Writer, m Matrix) error {
	if !m.dimensionsOK() {
		return fmt.Errorf("二维码矩阵无效")
	}
	wid := m.width()
	var b strings.Builder
	b.WriteString("\x1b[30;107m")
	for y := 0; y < len(m); y += 2 {
		for x := 0; x < wid; x++ {
			top := m[y][x]
			bottom := false
			if y+1 < len(m) {
				bottom = m[y+1][x]
			}
			b.WriteString(terminalRunes(top, bottom))
		}
		b.WriteString("\x1b[0m\r\n")
		if y+1 < len(m) {
			b.WriteString("\x1b[30;107m")
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	return nil
}
