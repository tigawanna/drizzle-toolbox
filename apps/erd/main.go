// Drizzle ERD shows a Drizzle schema as a diagram and edits it in place.
//
//	drizzle-erd [folder or config]       opens the window
//	drizzle-erd mcp [folder or config]   serves an agent over stdio, with no window
//	drizzle-erd mcp --data [folder]      also lets the agent read rows, never write them
//	drizzle-erd version                  prints the release this is
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/agent"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/buildinfo"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/ui"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/updater"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/windowstate"
)

func main() {
	// To install an update, the app starts itself once more to swap the files. That run
	// ends here, before it opens a port or reads a project.
	wailsupdater.HandleHelperMode()

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "version" {
		version := buildinfo.Version
		if buildinfo.Dev() {
			version = "dev"
		}
		fmt.Println(version)
		return
	}
	if project := updater.Reopen(); project != "" && len(args) == 0 {
		args = []string{project}
	}
	state := session.New(session.DefaultStateDir())
	if len(args) > 0 && args[0] == "mcp" {
		if err := headless(state, args[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := desktop(state, args); err != nil {
		log.Fatal(err)
	}
}

func headless(state *session.Session, args []string) error {
	flags := flag.NewFlagSet("mcp", flag.ExitOnError)
	data := flags.Bool("data", false, "connect to the project's database and let the agent read rows")
	_ = flags.Parse(args) // ExitOnError: it does not return one
	path := "."
	if flags.NArg() > 0 {
		path = flags.Arg(0)
	}
	// Failing to open is not fatal: the agent can call open_project. Standard
	// output belongs to the protocol, so messages go to standard error.
	if err := open(state, path); err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else if *data {
		if err := allowReading(state); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	go state.Watch()
	return agent.Stdio(context.Background(), state)
}

// allowReading opens the project's database for an agent. Opening another project
// closes it again, so the agent cannot use the flag to reach other databases.
func allowReading(state *session.Session) error {
	target, err := state.FindDatabase()
	if err != nil {
		return err
	}
	if err := state.Connect(context.Background(), target); err != nil {
		return err
	}
	state.Allow(func(d *session.Data) { d.Edit, d.Agents = false, true })
	return nil
}

func desktop(state *session.Session, args []string) error {
	address, err := agent.Serve(state)
	if err != nil {
		log.Println("agents cannot connect:", err) // the window is still useful without them
	}
	app := application.New(application.Options{
		Name: buildinfo.Name(), Description: "See and edit a Drizzle schema as a diagram",
		Linux: application.LinuxOptions{ApplicationID: buildinfo.ID()},
		Mac:   application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	updates, err := updater.New(app)
	if err != nil {
		log.Println("updates are off:", err)
	}
	window := ui.New(app, state, updates, address)
	if len(args) > 0 {
		if err := open(state, args[0]); err != nil {
			window.Problem(err)
		}
	}
	// Open the way the user left it: same size, and maximised or full screen if it was.
	options := window.Window()
	windowPath := filepath.Join(session.DefaultStateDir(), "window.json")
	windowstate.Restore(windowPath, &options)
	windowstate.Remember(app.Window.NewFluidUIWindow(options), windowPath, options, slog.Default())
	go state.Watch()
	return app.Run()
}

func open(state *session.Session, path string) error {
	full, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	return state.Open(full)
}
