package ui

import (
	"errors"
	"fmt"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/updater"
)

// updateChanged shows how far an update has got. With nothing to do there is no button.
func (a *App) updateChanged(s updater.Status) {
	switch s.Stage {
	case updater.None:
		a.update.Set("")
	case updater.Available, updater.Manual:
		a.update.Set("Get version " + s.Version)
	case updater.Downloading:
		a.update.Set(fmt.Sprintf("Downloading %d%%", s.Percent))
	case updater.Ready:
		a.update.Set("Restart to update")
	case updater.Failed:
		a.update.Set("Retry update")
	}
	a.view.Invalidate()
}

func (a *App) updateClicked() {
	s := a.updates.Status()
	switch s.Stage {
	case updater.Available, updater.Failed:
		a.run("download the update", a.updates.Download)
	case updater.Manual: // installed from a package, which the app may not replace
		if err := a.wails.Browser.OpenURL(updater.ReleasePage(s.Version)); err != nil {
			a.status.Set("Get it from " + updater.ReleasePage(s.Version))
		}
	case updater.Ready:
		if a.hasUnsaved.Get() || a.waiting() > 0 {
			a.run("update", func() error { return errors.New("Save or undo your changes first: restarting would lose them") })
			return
		}
		project := ""
		if w, err := a.session.Workspace(); err == nil {
			project = w.Path()
		}
		a.run("update", func() error { return a.updates.Restart(project) })
	}
}
