package windowstate

import (
	"log/slog"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// settle waits until the user stops dragging the window's edge. It also lets the
// system report "maximised" before the new size is taken for the user's own.
const settle = 400 * time.Millisecond

// window lists only what this package asks of a window. Interfaces in Go are
// implicit: Wails' window has these methods, so it fits without saying so, and so
// does the small fake in the tests.
type window interface {
	IsMinimised() bool
	IsMaximised() bool
	IsFullscreen() bool
	Size() (int, int)
}

// observe returns the state to save, or false when there is nothing new.
func observe(previous State, w window) (State, bool) {
	width, height := w.Size()
	if width <= 0 || height <= 0 || w.IsMinimised() { // closing, or out of sight
		return previous, false
	}
	next := previous
	next.Maximised, next.Fullscreen = w.IsMaximised(), w.IsFullscreen()
	if !next.isLarge() {
		next.Width, next.Height = width, height
	}
	return next, next != previous // structs of plain values can be compared with !=
}

// openedLarge is a window that started maximised or full screen. GTK does not know
// its normal size then, and keeps it large the first time the user leaves that state.
type openedLarge struct{ waiting bool }

// shrunk reports, once, that such a window now needs its saved size back.
func (o *openedLarge) shrunk(previous, next State) bool {
	if !o.waiting || !previous.isLarge() || next.isLarge() {
		return false
	}
	o.waiting = false
	return true
}

// Remember saves the window's state shortly after every change. It does not wait for
// the app to close, so a crash or a rebuild during development loses nothing.
func Remember(w *application.WebviewWindow, path string, start application.FluidUIWindowOptions, logger *slog.Logger) {
	// mu guards timer, last and opened. Wails runs every listener on a goroutine of
	// its own, and a timer runs its function on another, so two can arrive together.
	// save holds it while it asks the window and writes the file, which is fine: only
	// other calls of save and changed wait for it, never the thread that draws.
	var mu sync.Mutex
	var timer *time.Timer
	last := State{
		Width: start.Width, Height: start.Height,
		Maximised:  start.StartState == application.WindowStateMaximised,
		Fullscreen: start.StartState == application.WindowStateFullscreen,
	}
	opened := &openedLarge{waiting: last.isLarge()}

	// save and changed are closures: functions that keep using the variables above
	// after Remember has returned.
	save := func() {
		mu.Lock()
		defer mu.Unlock()
		next, isNew := observe(last, w)
		if !isNew {
			return
		}
		if opened.shrunk(last, next) {
			next.Width, next.Height = last.Width, last.Height
			w.SetSize(next.Width, next.Height)
		}
		if err := write(path, next); err != nil {
			// Not worth interrupting the user for. The next change tries again.
			logger.Warn("could not save the window state", "error", err)
			return
		}
		last = next
	}
	changed := func(*application.WindowEvent) {
		mu.Lock()
		defer mu.Unlock()
		if timer != nil {
			timer.Stop() // a newer change replaces the save that was waiting
		}
		// AfterFunc starts the goroutine that runs save. Nothing waits for it: when the
		// app quits first, that last change is simply not saved.
		timer = time.AfterFunc(settle, save)
	}
	for _, event := range []events.WindowEventType{
		events.Common.WindowDidResize,
		events.Common.WindowMaximise, events.Common.WindowUnMaximise,
		events.Common.WindowFullscreen, events.Common.WindowUnFullscreen,
	} {
		w.OnWindowEvent(event, changed)
	}
}
