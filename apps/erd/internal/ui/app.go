// Package ui is the window: a side panel, then the diagram, a table's rows or an
// SQL editor, and an inspector.
//
// FluidUI builds the widget tree once. After that nothing here redraws by hand:
// bound properties update their widgets, the canvas gets new nodes, and only the
// inspector is rebuilt, because its fields depend on what is selected.
//
// Two rules about goroutines shape the code. Widgets may only be touched on the
// UI thread, which post gets back to. Work that takes time, such as an edit that
// reloads the schema, runs in an action, off that thread, through run.
package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/buildinfo"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/updater"
)

// Widget IDs that code refers to.
const (
	canvasID         = "canvas"
	inspectorBody    = "inspector-body"
	inspectorContent = "inspector-content"
	reviewBody       = "review-body"
	reviewContent    = "review-content"
	tableDialog      = "new-table"
	columnDialog     = "new-column"
	configDialog     = "choose-config"
	reviewDialog     = "review"
	tableNameInput   = "new-table-name"
	columnNameInput  = "new-column-name"
)

// App is one window onto a session.
type App struct {
	wails   *application.App
	session *session.Session
	updates *updater.Updater
	mcpURL  string

	ui      *fluidui.UI
	view    *window.View
	flow    *fluidui.Flow
	painter *diagram.Painter
	nodes   []flow.Node
	links   []*schema.Link

	// The selection. Only one kind is active: a table, maybe with a column, or a link.
	table, column, link string
	fitNext             bool

	open       *fluidui.Property[bool]
	title      *fluidui.Property[string]
	status     *fluidui.Property[string]
	problem    *fluidui.Property[string] // why the project named at launch did not open
	summary    *fluidui.Property[string]
	unsaved    *fluidui.Property[string]
	hasUnsaved *fluidui.Property[bool]
	canUndo    *fluidui.Property[bool]
	canRedo    *fluidui.Property[bool]
	query      *fluidui.Property[string]
	recent     *fluidui.Property[[]string]
	configs    *fluidui.Property[[]string]

	askTable, askColumn, askConfig, askReview *fluidui.Property[bool]
	newTableName, newColumnName, newColumnFor *fluidui.Property[string]
	newColumnType                             *fluidui.Property[string]
	newColumnTypes                            *fluidui.Property[[]fluidui.SelectOption]
	newColumnNotNull                          *fluidui.Property[bool]
	dropAt                                    *diagram.Point // where a new table was dropped

	mode                   *fluidui.Property[string]
	panelOpen, detailsOpen *fluidui.Property[bool]
	tree                   *fluidui.TreeView
	expanded               map[string]bool  // which lines of the tree are open
	counts                 map[string]int64 // rows in each table, where known
	inspecting             bool             // a rebuild of the inspector is queued
	inspected              string           // what the details panel shows
	typing                 func()           // commits the field that is being typed in

	connected, canEdit, agentsRead *fluidui.Property[bool]
	databaseLabel, databaseNote    *fluidui.Property[string]
	update                         *fluidui.Property[string] // the status bar's update button
	connection                     connecting
	data                           dataState
	sql                            queryState
}

// New prepares the window's state. mcpURL is where agents connect, or empty.
func New(wails *application.App, s *session.Session, updates *updater.Updater, mcpURL string) *App {
	a := &App{
		wails: wails, session: s, updates: updates, mcpURL: mcpURL, update: fluidui.NewProperty(""), painter: &diagram.Painter{},
		open: fluidui.NewProperty(false), title: fluidui.NewProperty(buildinfo.Name()),
		status: fluidui.NewProperty("Ready"), problem: fluidui.NewProperty(""), summary: fluidui.NewProperty(""),
		unsaved: fluidui.NewProperty("Save"), hasUnsaved: fluidui.NewProperty(false),
		canUndo: fluidui.NewProperty(false), canRedo: fluidui.NewProperty(false),
		query:  fluidui.NewProperty(""),
		recent: fluidui.NewProperty(s.Recent()), configs: fluidui.NewProperty([]string{}),
		askTable: fluidui.NewProperty(false), askColumn: fluidui.NewProperty(false),
		askConfig: fluidui.NewProperty(false), askReview: fluidui.NewProperty(false),
		newTableName: fluidui.NewProperty(""), newColumnName: fluidui.NewProperty(""),
		newColumnFor: fluidui.NewProperty(""), newColumnType: fluidui.NewProperty("text"),
		newColumnTypes:   fluidui.NewProperty([]fluidui.SelectOption{}),
		newColumnNotNull: fluidui.NewProperty(true),
		mode:             fluidui.NewProperty(modeDiagram),
		panelOpen:        fluidui.NewProperty(true), detailsOpen: fluidui.NewProperty(true),
		expanded: map[string]bool{}, counts: map[string]int64{},
		connected: fluidui.NewProperty(false), canEdit: fluidui.NewProperty(false), agentsRead: fluidui.NewProperty(false),
		databaseLabel: fluidui.NewProperty(""), databaseNote: fluidui.NewProperty(""),
		connection: newConnecting(), data: newDataState(), sql: newQueryState(),
	}
	a.wireGrids()
	return a
}

// Window returns the options for the application's window.
func (a *App) Window() application.FluidUIWindowOptions {
	return application.FluidUIWindowOptions{
		Name: "main", Title: buildinfo.Name(), Width: 1440, Height: 900, MinWidth: 900, MinHeight: 560,
		EnableFileDrop: true,
		Content: window.Content(a.content, window.WithView(func(v *window.View) {
			a.view, a.ui = v, v.UI
			v.FollowSystemTheme(lightTheme(), darkTheme())
			v.UI.OnKey = a.key
			// Listening starts here, once there is a UI to post to.
			a.session.Listen(func(e session.Event) { a.post(func() { a.on(e) }) })
			a.post(func() { a.on(session.Event{Kind: session.Opened}) })
			go a.updates.Watch(func(s updater.Status) { a.post(func() { a.updateChanged(s) }) })
		})),
	}
}

// Problem shows why nothing is open, on the start screen.
func (a *App) Problem(err error) { a.problem.Set(err.Error()) }

func (a *App) post(fn func()) { a.ui.Post(fn) }

// run does work off the UI thread. FluidUI shows an error it returns as a toast.
func (a *App) run(name string, work func() error) {
	a.ui.Enqueue(fluidui.Action{Name: name, Run: work, Done: func(err error) {
		if err != nil {
			a.status.Set(err.Error())
			a.inspect() // put back the value the schema still has
		}
	}})
}

func (a *App) edit(name string, change func(*schema.Workspace) error) {
	a.run(name, func() error { return a.session.Edit(change) })
}

// on reacts to the session, whoever changed it.
func (a *App) on(e session.Event) {
	switch e.Kind {
	case session.Opened:
		a.table, a.column, a.link = "", "", ""
		a.fitNext = true
		a.recent.Set(a.session.Recent())
		a.connection.looked = false
		a.closeTable()
		a.refresh()
		a.show(modeDiagram)
	case session.Changed, session.Moved:
		a.refresh()
		if e.Kind == session.Moved {
			a.flow.FitView()
		} else if w, err := a.session.Workspace(); err == nil && len(w.Changes()) > 0 {
			label, _ := w.CanUndo()
			a.status.Set("Last edit: " + label)
		}
	case session.Connected:
		a.databaseChanged()
	case session.Reveal:
		a.show(modeDiagram)
		a.focusTable(e.Table)
	case session.Notice:
		a.status.Set(e.Text)
	}
	if e.Text != "" {
		a.status.Set(e.Text)
	}
	a.view.Invalidate()
}

func (a *App) project() *schema.Project {
	w, err := a.session.Workspace()
	if err != nil {
		return nil
	}
	return w.Project()
}

// refresh brings everything on screen in line with the session.
func (a *App) refresh() {
	w, err := a.session.Workspace()
	if err != nil {
		a.open.Set(false)
		return
	}
	p := w.Project()
	a.links = p.Links()
	stored := a.session.Positions()
	nodes, edges := diagram.Build(p, stored)

	// Keep every position as it is now. Without this, moving one table would make
	// it the only one with a place, and the others would be laid out around it.
	missing := map[string]diagram.Point{}
	for i := range nodes {
		if _, ok := stored[nodes[i].ID]; !ok {
			missing[nodes[i].ID] = diagram.Point{X: nodes[i].Position.X, Y: nodes[i].Position.Y}
		}
		nodes[i].Selected = nodes[i].ID == a.table
	}
	if len(missing) > 0 {
		if err := a.session.Move(missing, true); err != nil {
			a.status.Set("Could not save the layout: " + err.Error())
		}
	}
	for i := range edges {
		edges[i].Selected = edges[i].ID == a.link
	}
	a.nodes = nodes
	if err := a.flow.SetData(nodes, edges); err != nil {
		a.status.Set(err.Error())
	}
	if a.fitNext {
		a.flow.FitView()
		a.fitNext = false
	}

	a.open.Set(true)
	name := filepath.Base(filepath.Dir(w.Path()))
	if parent := filepath.Base(filepath.Dir(filepath.Dir(w.Path()))); name == "db" || name == "src" {
		name = parent + "/" + name
	}
	a.title.Set(name + "  ·  " + filepath.Base(w.Path()))
	a.summary.Set(fmt.Sprintf("%s  ·  %s  ·  %s", p.Dialect, plural(len(p.Tables), "table"), plural(len(a.links), "link")))
	changes := len(w.Changes())
	a.hasUnsaved.Set(changes > 0)
	switch changes {
	case 0:
		a.unsaved.Set("Saved")
	case 1:
		a.unsaved.Set("Save 1 file")
	default:
		a.unsaved.Set(fmt.Sprintf("Save %d files", changes))
	}
	_, undo := w.CanUndo()
	_, redo := w.CanRedo()
	a.canUndo.Set(undo)
	a.canRedo.Set(redo)
	options := make([]fluidui.SelectOption, 0, 24)
	for _, name := range typeNames(p) {
		options = append(options, fluidui.SelectOption{Value: name, Label: name})
	}
	a.newColumnTypes.Set(options)
	for i := range min(paletteSlots, len(options)) { // what each palette chip carries
		if chip, ok := a.ui.Lookup(fmt.Sprintf("palette-%d", i)); ok {
			chip.DragData = options[i].Value
		}
	}
	a.filter()
	a.schemaChanged()
	a.inspect()
}

// typeNames lists the types to offer: the database's own, then the project's enums.
func typeNames(p *schema.Project) []string {
	var out []string
	for _, t := range p.Types() {
		out = append(out, t.Name)
	}
	for _, e := range p.Enums {
		out = append(out, e.Export)
	}
	return out
}

// filter applies the search box to the tree and marks matching columns on the canvas.
func (a *App) filter() {
	p := a.project()
	if p == nil {
		return
	}
	query := strings.ToLower(strings.TrimSpace(a.query.Get()))
	matches := func(texts ...string) bool {
		for _, t := range texts {
			if strings.Contains(strings.ToLower(t), query) {
				return true
			}
		}
		return false
	}
	hits := map[string]bool{}
	for _, t := range p.Tables {
		for _, c := range t.Columns {
			if query != "" && matches(c.Key, c.Name) {
				hits[t.ID+"\x00"+c.Key] = true
			}
		}
	}
	a.fillTree()
	a.painter.Search = nil
	if query != "" {
		a.painter.Search = func(table, column string) bool { return hits[table+"\x00"+column] }
	}
}

// focusTable selects a table and brings it to the middle of the canvas.
func (a *App) focusTable(id string) {
	for i := range a.nodes {
		n := &a.nodes[i]
		if n.ID != id {
			continue
		}
		a.flow.SelectNodes([]string{id})
		b := a.flow.Root().Bounds
		zoom := max(a.flow.Viewport().Zoom, .85)
		current := a.currentPosition(id, n.Position)
		a.flow.SetViewport(flow.Viewport{
			X: b.W/2 - (current.X+n.Width/2)*zoom, Y: b.H/2 - (current.Y+min(n.Height, b.H/zoom*.8)/2)*zoom, Zoom: zoom,
		})
		return
	}
}

func (a *App) currentPosition(id string, fallback flow.XYPosition) flow.XYPosition {
	if n, ok := flow.NodeByID(a.flow.Nodes(), id); ok {
		return n.Position
	}
	return fallback
}

// Actions the toolbar, the shortcuts and the menus share.

func (a *App) save() {
	a.run("save", func() error {
		saved, err := a.session.Save()
		if err != nil {
			return err
		}
		if len(saved) > 0 {
			a.status.Set("Saved " + baseNames(saved))
		}
		return nil
	})
}

func baseNames(paths []string) string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return strings.Join(names, ", ")
}

func (a *App) undo() { a.edit("undo", (*schema.Workspace).Undo) }
func (a *App) redo() { a.edit("redo", (*schema.Workspace).Redo) }

func (a *App) chooseFolder() {
	if a.heldUp() {
		return
	}
	a.run("open", func() error {
		// The system's folder picker waits for an answer, so it cannot run on the UI thread.
		path, err := a.wails.Dialog.OpenFile().SetTitle("Open a project folder").
			CanChooseDirectories(true).CanChooseFiles(false).
			AttachToWindow(a.wails.Window.Current()).PromptForSingleSelection()
		if err != nil || path == "" {
			return err
		}
		return a.openPath(path)
	})
}

// openPath opens a folder or a config. A folder with several asks which.
func (a *App) openPath(path string) error {
	configs, err := schema.FindConfigs(path)
	if err == nil && len(configs) > 1 {
		a.configs.Set(configs)
		a.askConfig.Set(true)
		return nil
	}
	return a.session.Open(path)
}

func (a *App) addTable() error {
	name := strings.TrimSpace(a.newTableName.Get())
	if name == "" {
		return errors.New("give the table a name")
	}
	if strings.ContainsRune(name, ' ') { // typed as words: "Product categories"
		name = schema.SnakeCase(schema.CamelCase(name))
	}
	at := a.dropAt
	var id string
	workspace, err := a.session.Workspace()
	if err != nil {
		return err
	}
	if id, err = workspace.AddTable(name, "", nil); err != nil {
		return err
	}
	if at != nil {
		if err := a.session.Move(map[string]diagram.Point{id: *at}, true); err != nil {
			return err
		}
	}
	a.askTable.Set(false)
	a.session.Emit(session.Event{Kind: session.Changed, Text: "Added " + id})
	a.post(func() {
		if at == nil {
			a.focusTable(id)
		} else {
			a.flow.SelectNodes([]string{id})
		}
	})
	return nil
}

func (a *App) addColumn() error {
	table := a.newColumnFor.Get()
	key := schema.CamelCase(strings.TrimSpace(a.newColumnName.Get()))
	if key == "" {
		return errors.New("give the column a name")
	}
	err := a.session.Edit(func(w *schema.Workspace) error {
		return w.AddColumn(table, schema.ColumnSpec{Key: key, Type: a.newColumnType.Get(), NotNull: a.newColumnNotNull.Get()})
	})
	if err != nil {
		return err
	}
	a.askColumn.Set(false)
	a.post(func() { a.selectColumn(table, key) })
	return nil
}

func (a *App) askForTable(at *diagram.Point) {
	if a.project() == nil {
		return
	}
	a.dropAt = at
	a.newTableName.Set("")
	a.askTable.Set(true)
}

func (a *App) askForColumn(table, kind string) {
	a.newColumnFor.Set(table)
	a.newColumnName.Set("")
	if kind != "" {
		a.newColumnType.Set(kind)
	}
	a.askColumn.Set(true)
}

// removeSelected deletes what is selected, from the smallest thing up.
func (a *App) removeSelected() bool {
	table, column := a.table, a.column
	switch {
	case a.link != "":
		a.unlink(a.link)
	case column != "":
		a.edit("remove column", func(w *schema.Workspace) error { return w.RemoveColumn(table, column) })
	case table != "":
		a.edit("remove table", func(w *schema.Workspace) error { return w.RemoveTable(table) })
	default:
		return false
	}
	return true
}

func (a *App) unlink(id string) {
	for _, l := range a.links {
		if l.ID == id {
			a.edit("remove link", func(w *schema.Workspace) error { return w.RemoveReference(l.From, l.Columns[0]) })
		}
	}
}

// key handles shortcuts. A text field with the focus gets its keys first.
func (a *App) key(key fluidui.Key, mods fluidui.Modifiers) bool {
	command := mods.Control || mods.Meta
	mode := a.mode.Get()
	if command {
		a.finishTyping() // so that Ctrl+S saves the last field too
	}
	switch {
	case command && key == fluidui.Key1:
		a.show(modeDiagram)
	case command && key == fluidui.Key2:
		a.show(modeData)
	case command && key == fluidui.Key3:
		a.show(modeSQL)
	case command && key == fluidui.KeyB:
		a.togglePanel()
	case command && key == fluidui.KeyO:
		a.chooseFolder()
	case command && key == fluidui.KeyF:
		a.panelOpen.Set(true)
		_ = a.ui.Focus(searchID) // fails only when nothing is open
	case mode == modeData && command && key == fluidui.KeyS:
		a.askToSaveRows()
	case mode == modeData && command && key == fluidui.KeyR:
		a.reload()
	case mode == modeSQL && command && key == fluidui.KeyEnter:
		a.runQuery()
	case mode != modeDiagram: // what follows edits the schema, which is out of sight here
		return false
	case command && key == fluidui.KeyS:
		a.save()
	case command && key == fluidui.KeyZ && mods.Shift, command && key == fluidui.KeyY:
		a.redo()
	case command && key == fluidui.KeyZ:
		a.undo()
	case key == fluidui.KeyDelete || key == fluidui.KeyBackspace:
		return a.removeSelected()
	default:
		return false
	}
	return true
}
