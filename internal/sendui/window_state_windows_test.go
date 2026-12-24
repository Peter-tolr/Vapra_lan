//go:build windows

package sendui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowStateGeometryOnlyRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ui", "window-state.json")
	want := windowState{X: -1200, Y: 40, Width: 1300, Height: 900}
	if err := saveWindowState(p, want); err != nil {
		t.Fatal(err)
	}
	got, ok := loadWindowState(p)
	if !ok || got.X != want.X || got.Y != want.Y || got.Width != want.Width || got.Height != want.Height {
		t.Fatalf("round trip mismatch: %+v ok=%v", got, ok)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"token", "vapralan://", "http://", "upload", "UPLOAD"} {
		if strings.Contains(string(b), forbidden) {
			t.Fatalf("window preference contains forbidden field %q", forbidden)
		}
	}
	if err := os.WriteFile(p, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadWindowState(p); ok {
		t.Fatal("malformed state must be ignored")
	}
}

func TestWindowStateClampedToAvailableMonitor(t *testing.T) {
	work := winRect{0, 0, 1366, 728}
	got := normalizeWindowState(windowState{X: 5000, Y: -900, Width: 4000, Height: 3000}, 760, 620, work)
	if got.Width < 760 || got.Height < 620 || got.Width > 1366 || got.Height > 728 {
		t.Fatalf("size not normalized: %+v", got)
	}
	if got.X < 0 || got.Y < 0 || got.X+got.Width > 1366 || got.Y+got.Height > 728 {
		t.Fatalf("position outside work area: %+v", got)
	}
	c := centeredWindowState(1120, 880, work)
	if c.X < 0 || c.Y < 0 || c.X+c.Width > 1366 || c.Y+c.Height > 728 {
		t.Fatalf("centered state outside work area: %+v", c)
	}
}
