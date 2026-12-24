//go:build windows

package sendui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// windowState is the only UI preference persisted between runs. It contains a
// geometry only: no URL, pairing data, file name, token or queue contents.
type windowState struct {
	Schema int   `json:"schema"`
	X      int32 `json:"x"`
	Y      int32 `json:"y"`
	Width  int32 `json:"width"`
	Height int32 `json:"height"`
}

const windowStateSchema = 1

// windowStatePath can be redirected by an acceptance process to keep its
// temporary geometry settings out of the user profile.
func windowStatePath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("VAPRALAN_WINDOW_STATE")); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "VapraLan", "window-state.json"), nil
}

func loadWindowState(path string) (windowState, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 16<<10 {
		return windowState{}, false
	}
	var s windowState
	if json.Unmarshal(b, &s) != nil || s.Schema != windowStateSchema || s.Width <= 0 || s.Height <= 0 {
		return windowState{}, false
	}
	return s, true
}

func saveWindowState(path string, s windowState) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("empty window state path")
	}
	s.Schema = windowStateSchema
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// normalizeWindowState keeps a restored window usable after a monitor is
// disconnected: clamp its size and position into the available work area.
func normalizeWindowState(s windowState, minW, minH int32, work winRect) windowState {
	availW, availH := work.Right-work.Left, work.Bottom-work.Top
	if availW <= 0 || availH <= 0 {
		return s
	}
	if minW > availW {
		minW = availW
	}
	if minH > availH {
		minH = availH
	}
	if s.Width < minW {
		s.Width = minW
	}
	if s.Height < minH {
		s.Height = minH
	}
	if s.Width > availW {
		s.Width = availW
	}
	if s.Height > availH {
		s.Height = availH
	}
	if s.X < work.Left {
		s.X = work.Left
	}
	if s.Y < work.Top {
		s.Y = work.Top
	}
	if s.X+s.Width > work.Right {
		s.X = work.Right - s.Width
	}
	if s.Y+s.Height > work.Bottom {
		s.Y = work.Bottom - s.Height
	}
	return s
}

func centeredWindowState(w, h int32, work winRect) windowState {
	if w > work.Right-work.Left {
		w = work.Right - work.Left
	}
	if h > work.Bottom-work.Top {
		h = work.Bottom - work.Top
	}
	return windowState{X: work.Left + (work.Right-work.Left-w)/2, Y: work.Top + (work.Bottom-work.Top-h)/2, Width: w, Height: h}
}
