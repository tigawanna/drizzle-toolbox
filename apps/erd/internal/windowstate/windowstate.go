// Package windowstate reopens the window the way it was last left: its size, and
// whether it was maximised or full screen. Where it sits on the screen is left to
// the system, since Wayland does not let an app choose that.
package windowstate

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// A size outside these limits means a damaged file. It is ignored rather than
// opening a window nobody can use.
const (
	minSide = 200
	maxSide = 16384
)

// State is the window as it was last seen. Width and Height are its size when it is
// neither maximised nor full screen, so leaving either returns to that size.
//
// The text in backquotes is a struct tag: it tells encoding/json which name to use.
type State struct {
	Width      int  `json:"width"`
	Height     int  `json:"height"`
	Maximised  bool `json:"maximised"`
	Fullscreen bool `json:"fullscreen"`
}

func (s State) isLarge() bool { return s.Maximised || s.Fullscreen }

// Restore puts the saved state into the options of a window about to open. Without a
// usable file the options stay as they are, so the first start needs no special case.
//
// options is a pointer because Go passes structs by copy: changing a copy would do
// nothing for the caller.
func Restore(path string, options *application.FluidUIWindowOptions) {
	var saved State // starts as its zero value: no size, not maximised, not full screen
	content, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(content, &saved) != nil {
		return
	}
	if saved.Width >= max(options.MinWidth, minSide) && saved.Height >= max(options.MinHeight, minSide) &&
		saved.Width <= maxSide && saved.Height <= maxSide {
		options.Width, options.Height = saved.Width, saved.Height
	}
	// A switch without a value runs the first case that is true.
	switch {
	case saved.Fullscreen:
		options.StartState = application.WindowStateFullscreen
	case saved.Maximised:
		options.StartState = application.WindowStateMaximised
	}
}

func write(path string, state State) error {
	content, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	// The folder does not exist yet the first time the app runs.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Write a second file and rename it over the first. A rename is atomic, so a crash
	// halfway never leaves half a file.
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
