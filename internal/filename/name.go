// Package filename validates a single Windows-safe upload basename.
package filename

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"vapralan/internal/apperr"
)

var reserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// Sanitize strips control/format characters but rejects path syntax rather than repairing it.
func Sanitize(raw string) (string, *apperr.Error) {
	pathErr := apperr.New(400, "PATH_TRAVERSAL", "文件名包含不允许的路径内容")
	invalid := apperr.New(400, "INVALID_NAME", "文件名无效")
	if !utf8.ValidString(raw) || raw == "" {
		return "", invalid
	}
	if raw == ".." || strings.ContainsAny(raw, "/\\") {
		return "", pathErr
	}
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", pathErr
	}
	if filepath.IsAbs(raw) {
		return "", pathErr
	}
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsControl(r) || r == '\u200e' || r == '\u200f' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			continue
		}
		b.WriteRune(r)
	}
	clean := b.String()
	if clean == "" || strings.TrimSpace(clean) == "" || clean == "." || strings.HasSuffix(clean, ".") || strings.HasSuffix(clean, " ") {
		return "", invalid
	}
	if clean == ".." {
		return "", pathErr
	}
	if strings.ContainsAny(clean, "<>:\"|?*") {
		return "", invalid
	}
	stem := clean
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	if reserved[strings.ToUpper(strings.TrimRight(stem, " "))] {
		return "", invalid
	}
	if len(utf16.Encode([]rune(clean))) > 255 {
		return "", invalid
	}
	return clean, nil
}
