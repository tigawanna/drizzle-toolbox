package windowstate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type fakeWindow struct {
	width, height                    int
	minimised, maximised, fullscreen bool
}

func (w fakeWindow) IsMinimised() bool  { return w.minimised }
func (w fakeWindow) IsMaximised() bool  { return w.maximised }
func (w fakeWindow) IsFullscreen() bool { return w.fullscreen }
func (w fakeWindow) Size() (int, int)   { return w.width, w.height }

func TestObserveKeepsTheNormalSizeWhileLarge(t *testing.T) {
	state := State{Width: 1240, Height: 860}
	steps := []struct {
		name   string
		window fakeWindow
		want   State
		save   bool
	}{
		{"unchanged", fakeWindow{width: 1240, height: 860}, State{1240, 860, false, false}, false},
		{"resized", fakeWindow{width: 1500, height: 950}, State{1500, 950, false, false}, true},
		{"maximised", fakeWindow{width: 2560, height: 1400, maximised: true}, State{1500, 950, true, false}, true},
		{"full screen", fakeWindow{width: 2560, height: 1440, fullscreen: true}, State{1500, 950, false, true}, true},
		{"minimised", fakeWindow{width: 1500, height: 950, minimised: true}, State{1500, 950, false, true}, false},
		{"closed", fakeWindow{}, State{1500, 950, false, true}, false},
		{"normal again", fakeWindow{width: 1500, height: 950}, State{1500, 950, false, false}, true},
	}
	for _, step := range steps {
		next, save := observe(state, step.window)
		if next != step.want || save != step.save {
			t.Fatalf("%s: got %+v, save %v; want %+v, save %v", step.name, next, save, step.want, step.save)
		}
		state = next
	}
}

func TestAWindowOpenedLargeGetsItsSizeBackOnce(t *testing.T) {
	normal := State{Width: 1500, Height: 950}
	maximised := State{Width: 1500, Height: 950, Maximised: true}
	full := State{Width: 1500, Height: 950, Fullscreen: true}
	opened := &openedLarge{waiting: true}
	if opened.shrunk(maximised, full) {
		t.Fatal("still large")
	}
	if !opened.shrunk(full, normal) {
		t.Fatal("left full screen without its size")
	}
	if opened.shrunk(maximised, normal) || (&openedLarge{}).shrunk(maximised, normal) {
		t.Fatal("the system knows the size by now")
	}
}

func TestRestore(t *testing.T) {
	defaults := application.FluidUIWindowOptions{Width: 1240, Height: 860}
	for name, test := range map[string]struct {
		file          string
		width, height int
		start         application.WindowState
	}{
		"no file":        {"", 1240, 860, application.WindowStateNormal},
		"damaged":        {"{", 1240, 860, application.WindowStateNormal},
		"size":           {`{"width":1600,"height":1000}`, 1600, 1000, application.WindowStateNormal},
		"maximised":      {`{"width":1600,"height":1000,"maximised":true}`, 1600, 1000, application.WindowStateMaximised},
		"full screen":    {`{"width":1600,"height":1000,"maximised":true,"fullscreen":true}`, 1600, 1000, application.WindowStateFullscreen},
		"no size":        {`{"maximised":true}`, 1240, 860, application.WindowStateMaximised},
		"unusable sizes": {`{"width":3,"height":99999,"maximised":true}`, 1240, 860, application.WindowStateMaximised},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "window.json")
			if test.file != "" {
				if err := os.WriteFile(path, []byte(test.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			options := defaults // a copy, so the cases cannot affect each other
			Restore(path, &options)
			if options.Width != test.width || options.Height != test.height || options.StartState != test.start {
				t.Fatalf("got %dx%d state %v", options.Width, options.Height, options.StartState)
			}
		})
	}
}

func TestWriteCreatesTheDataFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not", "there", "yet", "window.json")
	if err := write(path, State{Width: 1500, Height: 950, Fullscreen: true}); err != nil {
		t.Fatal(err)
	}
	var options application.FluidUIWindowOptions
	Restore(path, &options)
	if options.Width != 1500 || options.Height != 950 || options.StartState != application.WindowStateFullscreen {
		t.Fatalf("got %dx%d state %v", options.Width, options.Height, options.StartState)
	}
}
