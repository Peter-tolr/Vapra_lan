package filename

import (
	"strings"
	"testing"
)

func TestSanitizeAllowsAndCleans(t *testing.T) {
	cases := map[string]string{
		"report.pdf":        "report.pdf",
		"report..final.txt": "report..final.txt",
		"archive.tar.gz":    "archive.tar.gz",
		".env":              ".env",
		"报告 2026.docx":      "报告 2026.docx",
		"photo😀.jpg":        "photo😀.jpg",
		"a\x00b\n.txt":      "ab.txt",
		"a\u202etxt.exe":    "atxt.exe",
	}
	for in, want := range cases {
		got, e := Sanitize(in)
		if e != nil || got != want {
			t.Errorf("Sanitize(%q)=%q,%v want %q", in, got, e, want)
		}
	}
}

func TestSanitizeRejectsTraversal(t *testing.T) {
	for _, in := range []string{"../evil.txt", "..", "a/b.txt", "a\\b.txt", "/etc/passwd", "C:\\temp\\x", "C:relative", "a:b", "\\\\server\\share\\x", "..\\x"} {
		if _, e := Sanitize(in); e == nil || e.Code != "PATH_TRAVERSAL" || e.Status != 400 {
			t.Errorf("Sanitize(%q): got %+v, want PATH_TRAVERSAL", in, e)
		}
	}
}

func TestSanitizeRejectsInvalidNames(t *testing.T) {
	for _, in := range []string{"", "   ", ".", "CON", "con.txt", "NUL.dat", "COM1", "LPT9.log", "name:stream", "x.", "x ", "a<b", "a|b", strings.Repeat("a", 256)} {
		if _, e := Sanitize(in); e == nil || e.Code != "INVALID_NAME" || e.Status != 400 {
			t.Errorf("Sanitize(%q): got %+v, want INVALID_NAME", in, e)
		}
	}
}
