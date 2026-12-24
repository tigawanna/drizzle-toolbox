package ui

import (
	"fmt"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
)

func (a *App) content() fluidui.Element {
	closed := fluidui.Computed(a.open, func(open bool) bool { return !open })
	return fluidui.FlexColumn(
		a.toolbar(),
		fluidui.FlexRow(
			a.rail(),
			a.sidePanel().BindVisible(a.panelOpen),
			a.canvas().BindVisible(a.in(modeDiagram)),
			a.dataPage().BindVisible(a.in(modeData)),
			a.queryPage().BindVisible(a.in(modeSQL)),
			a.inspector().BindVisible(fluidui.Computed2(a.mode, a.detailsOpen, func(mode string, open bool) bool { return open && mode != modeSQL })),
		).Gap(0).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(a.open),
		a.welcome().BindVisible(closed),
		a.statusBar(),
		a.tableDialog(), a.columnDialog(), a.configDialog(), a.reviewDialog(), a.saveRowsDialog(), a.runDialog(),
	).Gap(0).Fill().OnFileDrop(func(paths []string) error { return a.openPath(paths[0]) })
}

func iconButton(name string, icon lucide.Icon, click func()) fluidui.Element {
	return fluidui.NewButton(name, fluidui.ButtonProps{
		Variant: fluidui.Ghost, IconOnly: true, Icons: fluidui.IconSlots{Leading: icon}, OnClick: click,
	}).NoShrink()
}

// compact makes a control desktop sized. FluidUI's own sizes suit touch.
func compact(e fluidui.Element) fluidui.Element {
	return e.Height(fluidui.Px(30)).FontSize(13)
}

func rule() fluidui.Element {
	return fluidui.NewSeparator()
}

func (a *App) toolbar() fluidui.Element {
	divider := func() fluidui.Element {
		return fluidui.FlexRow().Size(1, 20).Background(fluidui.Solid(fluidui.ColorBorder)).NoShrink().Margin(0, 6)
	}
	diagram := a.in(modeDiagram)
	bar := fluidui.FlexRow(
		iconButton("Side panel (Ctrl+B)", lucide.PanelLeft, a.togglePanel).ID("toggle-panel").BindEnabled(a.open),
		iconButton("Open project (Ctrl+O)", lucide.FolderOpen, a.chooseFolder).ID("open"),
		fluidui.Text("").ID("title").BindText(a.title).Weight(600).Truncate().Grow(1),
		fluidui.FlexRow(
			iconButton("Undo (Ctrl+Z)", lucide.Undo2, a.undo).ID("undo").BindEnabled(a.canUndo),
			iconButton("Redo (Ctrl+Shift+Z)", lucide.Redo2, a.redo).ID("redo").BindEnabled(a.canRedo),
			divider(),
			iconButton("Arrange tables", lucide.LayoutDashboard, func() { a.run("arrange", a.session.Arrange) }).ID("arrange").BindEnabled(a.open),
			iconButton("Fit to window", lucide.Maximize, func() { a.flow.FitView(); a.view.Invalidate() }).ID("fit").BindEnabled(a.open),
			divider(),
			fluidui.NewButton("Review", fluidui.ButtonProps{
				Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: lucide.FileDiff}, OnClick: a.review,
			}).ID("review-open").BindEnabled(a.hasUnsaved).NoShrink().Then(compact),
			fluidui.NewButton("Save", fluidui.ButtonProps{
				Icons: fluidui.IconSlots{Leading: lucide.Save}, OnClick: a.save,
			}).ID("save").BindText(a.unsaved).BindEnabled(a.hasUnsaved).NoShrink().Then(compact),
		).Gap(4).Align(fluidui.AlignCenter).NoShrink().BindVisible(diagram),
		iconButton("Details panel", lucide.PanelRight, func() { a.detailsOpen.Set(!a.detailsOpen.Get()) }).ID("toggle-details").BindEnabled(a.open).BindVisible(a.notIn(modeSQL)),
	).ID("toolbar").Gap(4).Padding(8, 12).Align(fluidui.AlignCenter).NoShrink()
	return fluidui.FlexColumn(bar, rule()).Gap(0).NoShrink().Background(fluidui.Solid(fluidui.ColorCard))
}

func (a *App) toggleTheme() {
	if a.view.Theme.Dark {
		a.view.Theme = lightTheme()
	} else {
		a.view.Theme = darkTheme()
	}
	a.view.Invalidate()
}

const paletteSlots = 12

// palette holds the pieces to drag onto the canvas. Which types it shows depends
// on the database, so chips are named by slot and filled in when a project opens.
func (a *App) palette() fluidui.Element {
	chips := []fluidui.Element{a.chip("palette-table", "New table", lucide.Table2, dragTable, nil)}
	for i := range paletteSlots {
		name := fluidui.Computed(a.newColumnTypes, func(options []fluidui.SelectOption) string {
			if i < len(options) {
				return options[i].Value
			}
			return ""
		})
		chips = append(chips, a.chip(fmt.Sprintf("palette-%d", i), "", lucide.Invalid, dragColumn, name))
	}
	return fluidui.FlexColumn(
		caption("Drag onto the canvas"),
		fluidui.FlexRow(chips...).Wrap().Gap(5),
	).Gap(8).Padding(10, 10, 12, 10).NoShrink()
}

func (a *App) chip(id, label string, icon lucide.Icon, drag string, name fluidui.Ref[string]) fluidui.Element {
	e := fluidui.NewButton(label, fluidui.ButtonProps{
		Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: icon},
		OnClick: func() { // a click does the same as a drag, on the selected table
			if drag == dragTable {
				a.askForTable(nil)
			} else if a.table != "" {
				a.askForColumn(a.table, name.Get())
			} else {
				a.status.Set("Drag a type onto a table, or select a table first")
			}
		},
	}).ID(id).NoShrink().Height(fluidui.Px(26)).FontSize(12).Padding(0, 9)
	e.Widget.Draggable, e.Widget.DragType, e.Widget.DragData = true, drag, ""
	if name != nil {
		e = e.BindText(name).BindVisible(fluidui.Computed(name, func(s string) bool { return s != "" }))
	}
	return e
}

func caption(text string) fluidui.Element {
	return fluidui.Text(text).FontSize(11.5).Weight(600).Muted()
}

func (a *App) statusBar() fluidui.Element {
	items := []fluidui.Element{
		fluidui.Text("").ID("status").BindText(a.status).FontSize(12).Muted().Truncate().Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.Text("").ID("summary").BindText(a.summary).FontSize(12).Muted().NoShrink(),
	}
	items = append(items, fluidui.NewButton("Update", fluidui.ButtonProps{
		Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: lucide.Download}, OnClick: a.updateClicked,
	}).ID("update").BindText(a.update).BindVisible(fluidui.Computed(a.update, func(s string) bool { return s != "" })).
		NoShrink().Height(fluidui.Px(24)).FontSize(12))
	items = append(items, fluidui.NewButton("Connect database", fluidui.ButtonProps{
		Variant: fluidui.Ghost, Icons: fluidui.IconSlots{Leading: lucide.Database}, OnClick: func() { a.show(modeData) },
	}).ID("status-database").BindText(fluidui.Computed2(a.connected, a.databaseLabel, func(on bool, label string) string {
		if on {
			return label
		}
		return "No database"
	})).BindVisible(a.open).NoShrink().Height(fluidui.Px(24)).FontSize(12))
	if a.mcpURL != "" {
		items = append(items, fluidui.NewButton("Copy MCP command", fluidui.ButtonProps{
			Variant: fluidui.Ghost, Icons: fluidui.IconSlots{Leading: lucide.Plug},
			OnClick: func() {
				a.wails.Clipboard.SetText("claude mcp add --transport http drizzle-erd " + a.mcpURL)
				a.status.Set("Copied. Run it in a terminal to let Claude Code see and edit this diagram.")
			},
		}).ID("mcp").NoShrink().Height(fluidui.Px(24)).FontSize(12))
	}
	return fluidui.FlexColumn(rule(), fluidui.FlexRow(items...).Gap(16).Padding(3, 12).Align(fluidui.AlignCenter)).
		Gap(0).NoShrink().Background(fluidui.Solid(fluidui.ColorCard))
}

// welcome is what shows with no project open.
func (a *App) welcome() fluidui.Element {
	const slots = 6
	var recent []fluidui.Element
	for i := range slots {
		path := fluidui.Computed(a.recent, func(paths []string) string {
			if i < len(paths) {
				return paths[i]
			}
			return ""
		})
		recent = append(recent, fluidui.Button("").ID(fmt.Sprintf("recent-%d", i)).Variant(fluidui.Ghost).
			BindText(path).BindVisible(fluidui.Computed(path, func(s string) bool { return s != "" })).
			Do(func() error { return a.session.Open(path.Get()) }))
	}
	return fluidui.FlexColumn(
		fluidui.Text("Open a Drizzle project").FontSize(26).Weight(650),
		fluidui.Text("Pick a folder with a drizzle.config file in it, or drop one here.").Muted(),
		fluidui.Text("").ID("problem").BindText(a.problem).Tone(fluidui.ToneWarning).MaxWidth(fluidui.Px(640)).
			BindVisible(fluidui.Computed(a.problem, func(s string) bool { return s != "" })),
		fluidui.NewButton("Open folder", fluidui.ButtonProps{Icons: fluidui.IconSlots{Leading: lucide.FolderOpen}, OnClick: a.chooseFolder}).ID("welcome-open"),
		fluidui.FlexColumn(recent...).Gap(2).Align(fluidui.AlignCenter).Margin(16, 0, 0, 0),
	).Gap(12).Grow(1).Align(fluidui.AlignCenter).Justify(fluidui.JustifyCenter)
}

func (a *App) tableDialog() fluidui.Element {
	create := fluidui.Button("Create table").ID("new-table-create").Do(a.addTable)
	return fluidui.Dialog(
		fluidui.Input().ID(tableNameInput).AccessibleName("Table name").Placeholder("blog_posts").BindValue(a.newTableName).Fluid().
			Then(a.submitWith(a.addTable)),
		fluidui.FlexRow(
			fluidui.Button("Cancel").Variant(fluidui.Outline).CloseTarget(tableDialog),
			create,
		),
	).ID(tableDialog).Title("New table").
		Description("The name it has in the database. It starts with an id column.").BindOpen(a.askTable)
}

func (a *App) columnDialog() fluidui.Element {
	return fluidui.Dialog(
		fluidui.Input().ID(columnNameInput).AccessibleName("Column name").Placeholder("publishedAt").BindValue(a.newColumnName).Fluid().
			Then(a.submitWith(a.addColumn)),
		fluidui.Select().ID("new-column-type").AccessibleName("Type").BindOptions(a.newColumnTypes).BindValue(a.newColumnType).Fluid(),
		labelled(fluidui.Checkbox().ID("new-column-not-null").BindChecked(a.newColumnNotNull), "Every row must have a value"),
		fluidui.FlexRow(
			fluidui.Button("Cancel").Variant(fluidui.Outline).CloseTarget(columnDialog),
			fluidui.Button("Add column").ID("new-column-create").Do(a.addColumn),
		),
	).ID(columnDialog).BindTitle(fluidui.Computed(a.newColumnFor, func(t string) string { return "New column in " + t })).
		Description("The database name follows the style of the table's other columns.").BindOpen(a.askColumn)
}

// submitWith makes Enter in a field do what the dialog's main button does.
func (a *App) submitWith(submit func() error) func(fluidui.Element) fluidui.Element {
	return func(e fluidui.Element) fluidui.Element {
		e.Widget.OnKey = func(key fluidui.Key, _ fluidui.Modifiers) bool {
			if key != fluidui.KeyEnter {
				return false
			}
			a.run("submit", submit)
			return true
		}
		return e
	}
}

func (a *App) configDialog() fluidui.Element {
	const slots = 8
	var choices []fluidui.Element
	for i := range slots {
		path := fluidui.Computed(a.configs, func(paths []string) string {
			if i < len(paths) {
				return paths[i]
			}
			return ""
		})
		label := fluidui.Computed(path, func(p string) string {
			return filepath.Join(filepath.Base(filepath.Dir(p)), filepath.Base(p))
		})
		choices = append(choices, fluidui.Button("").ID(fmt.Sprintf("config-%d", i)).Variant(fluidui.Outline).
			BindText(label).BindVisible(fluidui.Computed(path, func(s string) bool { return s != "" })).
			Do(func() error {
				a.askConfig.Set(false)
				return a.session.Open(path.Get())
			}))
	}
	return fluidui.Dialog(
		fluidui.FlexColumn(choices...).Gap(8),
		fluidui.FlexRow(fluidui.Button("Cancel").Variant(fluidui.Ghost).CloseTarget(configDialog)),
	).ID(configDialog).Title("Which config?").
		Description("This folder has more than one Drizzle config.").BindOpen(a.askConfig)
}

func labelled(control fluidui.Element, text string) fluidui.Element {
	return fluidui.FlexRow(control, fluidui.Text(text).FontSize(13)).Gap(8).Align(fluidui.AlignCenter)
}

func (a *App) reviewDialog() fluidui.Element {
	return fluidui.Dialog(
		fluidui.FlexColumn().ID(reviewBody).Gap(12),
		fluidui.FlexRow(
			fluidui.Button("Close").Variant(fluidui.Outline).CloseTarget(reviewDialog),
			fluidui.Button("Save").ID("review-save").OnClick(func() { a.askReview.Set(false); a.save() }),
		),
	).ID(reviewDialog).Title("Unsaved changes").Description("What saving will write to your schema files.").
		Width(fluidui.Px(900)).MaxWidth(fluidui.Px(900)).BindOpen(a.askReview)
}
