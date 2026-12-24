package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	"github.com/tigawanna/drizzle-toolbox/packages/database"
	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/grid"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
)

// connecting is what the page shows before a database is open.
type connecting struct {
	looked  bool            // the config has been asked for its database
	target  database.Target // holds secrets: only its description is shown
	found   *fluidui.Property[string]
	problem *fluidui.Property[string]
	busy    *fluidui.Property[bool]
	url     *fluidui.Property[string]
}

func newConnecting() connecting {
	url := fluidui.NewProperty("")
	url.MarkSecret() // keeps a password in it out of FluidUI's own inspector
	return connecting{found: fluidui.NewProperty(""), problem: fluidui.NewProperty(""), busy: fluidui.NewProperty(false), url: url}
}

// place is a table with its filters, to come back to.
type place struct {
	table   string
	filters []database.Filter
	sort    []database.Sort
	offset  int
}

// dataState is the open table. Rows stay as the database sent them; what has been
// changed is kept beside them until it is saved.
type dataState struct {
	place
	grid    *grid.Grid
	fields  []session.Field
	key     []string
	missing []string
	rows    [][]database.Value
	size    int
	total   int64 // -1 while it is not known
	more    bool
	took    time.Duration
	back    []place

	edits   map[at]*string // nil is NULL
	added   int            // new rows, which come after the ones that were read
	removed map[int]bool

	asked int // the number of the latest question, so that a late answer to an old one is dropped
	stop  context.CancelFunc

	commitEditor func() // closes the open cell editor, keeping its value

	name, note, problem, pages, pending *fluidui.Property[string]
	loaded, busy, canBack, canPrevious  *fluidui.Property[bool]
	canNext, hasPending, askSave        *fluidui.Property[bool]
	saveText, saveLabel, removeText     *fluidui.Property[string]
}

type at struct{ row, field int }

func newDataState() dataState {
	text := func() *fluidui.Property[string] { return fluidui.NewProperty("") }
	off := func() *fluidui.Property[bool] { return fluidui.NewProperty(false) }
	return dataState{
		size: 50, total: -1, edits: map[at]*string{}, removed: map[int]bool{},
		name: text(), note: text(), problem: text(), pages: text(), pending: text(), saveText: text(), saveLabel: text(), removeText: fluidui.NewProperty("Delete row"),
		loaded: off(), busy: off(), canBack: off(), canPrevious: off(), canNext: off(), hasPending: off(), askSave: off(),
	}
}

func (a *App) wireGrids() {
	now := func() int64 { return time.Now().UnixMilli() }
	scale := func() float64 {
		if a.ui == nil {
			return 1
		}
		return a.ui.TextScale()
	}
	g := grid.New(now)
	g.Scale, g.Empty = scale, "No rows"
	g.OnSort, g.OnActivate, g.OnFollow = a.sortBy, a.editCell, a.follow
	g.OnMove = func() { a.showTicks(); a.inspect() }
	g.OnScroll = a.closeEditor
	g.OnKey = a.gridKey
	a.data.grid = g
	r := grid.New(now)
	r.Scale, r.Empty = scale, "Results show up here"
	r.OnActivate = func(string) {}
	r.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool { return a.copyKey(r, key, mods) }
	a.sql.grid = r
}

// lookForDatabase asks the config where the database is. One on this machine is
// opened at once; for any other the person has to press Connect.
func (a *App) lookForDatabase() {
	c := &a.connection
	if c.looked || a.connected.Get() {
		return
	}
	c.looked = true
	c.found.Set("")
	c.problem.Set("")
	go func() {
		target, err := a.session.FindDatabase()
		a.post(func() {
			if err != nil {
				c.problem.Set("The Drizzle config did not give a database: " + err.Error())
				return
			}
			label, local := database.Describe(target)
			c.target = target
			c.found.Set(label)
			if local {
				a.connectTo(target)
			}
		})
	}()
}

func (a *App) connectTo(target database.Target) {
	c := &a.connection
	if c.busy.Get() {
		return
	}
	c.busy.Set(true)
	c.problem.Set("")
	go func() {
		err := a.session.Connect(context.Background(), target)
		a.post(func() {
			c.busy.Set(false)
			if err != nil {
				c.problem.Set(err.Error())
			}
			a.view.Invalidate()
		})
	}()
}

func (a *App) connectTyped() {
	target, err := a.session.TargetFor(a.connection.url.Get())
	if err != nil {
		a.connection.problem.Set(err.Error())
		return
	}
	a.connectTo(target)
}

func (a *App) disconnect() {
	if !a.heldUp() {
		a.run("disconnect", func() error { a.session.Disconnect(); return nil })
	}
}

// databaseChanged brings the window in line with the connection.
func (a *App) databaseChanged() {
	data, err := a.session.Database()
	was := a.connected.Get()
	a.connected.Set(err == nil)
	a.canEdit.Set(data.Edit)
	a.agentsRead.Set(data.Agents)
	if err != nil {
		a.closeTable()
		a.counts = map[string]int64{}
		a.connection.looked = true // it was closed on purpose, so do not open it again by itself
		a.fillTree()
		return
	}
	a.databaseLabel.Set(data.DB.Label)
	where := "on this machine"
	if !data.DB.Local {
		where = "on another machine"
	}
	a.databaseNote.Set(map[string]string{"postgres": "Postgres", "mysql": "MySQL", "sqlite": "SQLite"}[data.DB.Family] + ", " + where)
	if !was {
		a.connection.url.Set("")
		if a.mode.Get() == modeData && a.table != "" {
			a.openTable(a.table, nil)
		}
		if data.DB.Local { // a hosted database may charge for every row that is counted
			a.countAll(data)
		}
	}
	a.fillTree()
	a.inspect()
}

func (a *App) countAll(data session.Data) {
	p := a.project()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		counts := map[string]int64{}
		for _, t := range p.Tables {
			if _, ok := data.Live[session.TableOf(t)]; !ok {
				continue
			}
			n, err := data.DB.Count(ctx, session.TableOf(t), nil)
			if ctx.Err() != nil {
				break
			}
			if err == nil {
				counts[t.ID] = n
			}
		}
		a.post(func() { a.counts = counts; a.fillTree(); a.view.Invalidate() })
	}()
}

func (a *App) refreshTables() {
	a.run("refresh tables", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := a.session.RefreshTables(ctx); err != nil {
			return err
		}
		a.post(func() {
			if data, err := a.session.Database(); err == nil && data.DB.Local {
				a.countAll(data)
			}
			if a.data.table != "" && a.waiting() == 0 {
				a.openAt(a.data.place)
			}
		})
		return nil
	})
}

// schemaChanged follows an edit to the schema, which can rename or remove the
// table that is open.
func (a *App) schemaChanged() {
	d := &a.data
	if d.table == "" || a.waiting() > 0 {
		return
	}
	table := a.project().Table(d.table)
	if table == nil {
		a.closeTable()
		return
	}
	data, err := a.session.Database()
	if err != nil {
		return
	}
	if fields, _, _ := data.Fields(table); !slices.EqualFunc(fields, d.fields, func(x, y session.Field) bool {
		return x.Live == y.Live && titleOf(x) == titleOf(y)
	}) {
		a.openAt(d.place)
	}
}

// heldUp stops something that would lose unsaved rows, and says so.
func (a *App) heldUp() bool {
	if a.waiting() == 0 {
		return false
	}
	a.refuse("Save or discard the changed rows first")
	return true
}

func (a *App) showRows(table string) {
	a.show(modeData)
	a.openTable(table, nil)
}

// openTable shows a table from its first row.
func (a *App) openTable(table string, filters []database.Filter) {
	if a.heldUp() || !a.connected.Get() {
		if !a.connected.Get() {
			a.table = table // opened as soon as there is a connection
		}
		return
	}
	if a.data.table != "" && (a.data.table != table || filters != nil) {
		a.data.back = append(a.data.back, a.data.place)
		a.data.back = a.data.back[max(0, len(a.data.back)-30):]
	}
	a.openAt(place{table: table, filters: filters})
}

func (a *App) goBack() {
	if d := &a.data; len(d.back) > 0 && !a.heldUp() {
		last := d.back[len(d.back)-1]
		d.back = d.back[:len(d.back)-1]
		a.openAt(last)
	}
}

func (a *App) openAt(p place) {
	data, err := a.session.Database()
	project := a.project()
	if err != nil || project == nil {
		return
	}
	table := project.Table(p.table)
	if table == nil {
		a.status.Set("That table is not in the schema any more")
		return
	}
	d := &a.data
	fields, missing, ok := data.Fields(table)
	d.place, d.fields, d.missing, d.key, d.total = p, fields, missing, session.KeyOf(table, fields), -1
	d.rows = nil
	d.problem.Set("")
	d.name.Set(p.table)
	d.canBack.Set(len(d.back) > 0)
	d.loaded.Set(ok)
	columns := make([]grid.Column, len(fields))
	for i, f := range fields {
		columns[i] = grid.Column{ID: f.Name(), Title: titleOf(f), Type: shortType(f.Live.Type), Key: slices.Contains(d.key, f.Name()),
			Link: a.linkFrom(table, f) != nil, Right: database.IsNumber(f.Live.Type)}
	}
	d.grid.SetColumns(columns)
	a.drawFilters()
	a.selectNode()
	if !ok {
		d.note.Set("")
		d.problem.Set(fmt.Sprintf("The database has no table called %s yet. Generate and run the migration with drizzle-kit, then look at the tables again.", table.Name))
		a.stopLoading()
		a.inspect()
		return
	}
	switch {
	case len(missing) > 0:
		d.note.Set("Not in the database yet: " + strings.Join(missing, ", "))
	case len(d.key) == 0:
		d.note.Set("No primary key, so rows can be added but not changed")
	default:
		d.note.Set("")
	}
	a.reload()
}

// titleOf names a column as the diagram does, by its TypeScript key.
func titleOf(f session.Field) string {
	if f.Column != nil {
		return f.Column.Key
	}
	return f.Live.Name
}

func (a *App) closeTable() {
	a.stopLoading()
	d := &a.data
	d.place, d.back, d.rows, d.fields = place{}, nil, nil, nil
	a.forgetEdits()
	d.loaded.Set(false)
	d.problem.Set("")
	d.grid.SetColumns(nil)
}

func (a *App) stopLoading() {
	d := &a.data
	d.asked++
	if d.stop != nil {
		d.stop()
	}
	d.busy.Set(false)
}

// reload reads the page again. Answers come back on another goroutine, and only
// the answer to the latest question is shown.
func (a *App) reload() {
	data, err := a.session.Database()
	d := &a.data
	if err != nil || d.table == "" || a.heldUp() {
		return
	}
	table := a.project().Table(d.table)
	if table == nil || len(d.fields) == 0 {
		return
	}
	a.stopLoading()
	asked := d.asked
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	d.stop = stop
	d.busy.Set(true)
	view := database.View{Table: session.TableOf(table), Key: d.key, Filters: slices.Clone(d.filters), Sort: slices.Clone(d.sort), Limit: d.size, Offset: d.offset}
	for _, f := range d.fields {
		view.Columns = append(view.Columns, f.Name())
	}
	go func() {
		result, err := data.DB.Rows(ctx, view)
		a.post(func() {
			if asked != d.asked {
				return
			}
			d.busy.Set(false)
			if err != nil {
				d.problem.Set(err.Error())
			} else {
				d.problem.Set("")
				d.rows, d.more, d.took = result.Rows, result.More, result.Took
				d.grid.Empty = "No rows"
				if len(view.Filters) > 0 {
					d.grid.Empty = "No rows match these filters"
				}
				a.drawRows()
				a.drawPages()
			}
			a.inspect()
			a.view.Invalidate()
		})
		if err != nil {
			stop()
			return
		}
		// Counting can take far longer than reading a page, so the rows do not wait for it.
		total, err := data.DB.Count(ctx, view.Table, view.Filters)
		stop()
		a.post(func() {
			if err != nil || asked != d.asked {
				return
			}
			d.total = total
			if len(view.Filters) == 0 {
				a.counts[d.table] = total
				a.fillTree()
			}
			a.drawPages()
			a.view.Invalidate()
		})
	}()
}

func (a *App) drawPages() {
	d := &a.data
	text := "No rows"
	if n := len(d.rows); n > 0 {
		text = fmt.Sprintf("%s–%s", thousands(int64(d.offset+1)), thousands(int64(d.offset+n)))
		if d.total >= 0 {
			text += " of " + thousands(d.total)
		}
	}
	d.pages.Set(text + "  ·  " + brief(d.took))
	d.canPrevious.Set(d.offset > 0)
	d.canNext.Set(d.more)
}

func brief(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.3g ms", float64(d.Microseconds())/1000)
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}

func (a *App) turnPage(by int) {
	if d := &a.data; !a.heldUp() {
		d.offset = max(0, d.offset+by*d.size)
		d.grid.Top()
		a.reload()
	}
}

// sortBy goes from ascending to descending to unsorted. Shift adds a column.
func (a *App) sortBy(column string, add bool) {
	if a.heldUp() {
		return
	}
	d := &a.data
	i := slices.IndexFunc(d.sort, func(s database.Sort) bool { return s.Column == column })
	next := database.Sort{Column: column}
	if i >= 0 {
		next.Descending = !d.sort[i].Descending
	}
	switch {
	case i >= 0 && d.sort[i].Descending && add:
		d.sort = slices.Delete(slices.Clone(d.sort), i, i+1)
	case i >= 0 && d.sort[i].Descending:
		d.sort = nil
	case i >= 0 && add:
		d.sort = slices.Clone(d.sort)
		d.sort[i] = next
	case add:
		d.sort = append(slices.Clone(d.sort), next)
	default:
		d.sort = []database.Sort{next}
	}
	a.fromTheTop()
}

func (a *App) fromTheTop() {
	a.data.offset, a.data.total = 0, -1
	a.data.grid.Top()
	a.reload()
}

// linkFrom finds the foreign key a column belongs to.
func (a *App) linkFrom(table *schema.Table, f session.Field) *schema.Link {
	if f.Column == nil {
		return nil
	}
	for _, l := range a.links {
		if l.From == table.ID && slices.Contains(l.Columns, f.Column.Key) {
			return l
		}
	}
	return nil
}

// follow opens the row a foreign key points at.
func (a *App) follow() {
	row, col, ok := a.data.grid.Current()
	table := a.project().Table(a.data.table)
	if !ok || table == nil {
		return
	}
	if link := a.linkFrom(table, a.data.fields[col]); link != nil {
		a.jump(row, link.Columns, link.To, link.Targets)
	}
}

// jump opens the rows of another table that hold the same values as this row.
func (a *App) jump(row int, from []string, to string, targets []string) {
	target := a.project().Table(to)
	if target == nil {
		return
	}
	var filters []database.Filter
	for i, key := range from {
		field := slices.IndexFunc(a.data.fields, func(f session.Field) bool { return f.Column != nil && f.Column.Key == key })
		column := target.Column(targets[i])
		if field < 0 || column == nil {
			return
		}
		value, null := a.valueAt(row, field)
		if null {
			a.status.Set(key + " is empty, so it points at nothing")
			return
		}
		filters = append(filters, database.Filter{Column: column.Name, Op: database.Equals, Value: value})
	}
	a.post(func() { a.openTable(to, filters) })
}

// moveToColumn goes to a column that was picked in the side panel.
func (a *App) moveToColumn(key string) {
	d := &a.data
	if i := slices.IndexFunc(d.fields, func(f session.Field) bool { return f.Column != nil && f.Column.Key == key }); i >= 0 && key != "" {
		row, _, _ := d.grid.Current()
		d.grid.SetCurrent(row, i)
	}
}

// What the page looks like.

const (
	gridBox       = "grid-box"
	filterBar     = "filter-bar"
	filterContent = "filter-content"
)

func (a *App) dataPage() fluidui.Element {
	d := &a.data
	small := func(label, id string, icon lucide.Icon, click func()) fluidui.Element {
		return fluidui.NewButton(label, fluidui.ButtonProps{Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: icon}, OnClick: click}).
			ID(id).NoShrink().Then(compact)
	}
	canWrite := fluidui.Computed2(a.canEdit, d.loaded, func(edit, loaded bool) bool { return edit && loaded })
	head := fluidui.FlexRow(
		iconButton("Back", lucide.ArrowLeft, a.goBack).ID("data-back").BindVisible(d.canBack),
		fluidui.Text("").ID("data-table").BindText(d.name).FontSize(15).Weight(650).NoShrink(),
		fluidui.Text("").ID("data-note").BindText(d.note).FontSize(12).Tone(fluidui.ToneWarning).Truncate().Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.FlexRow(
			fluidui.Text("").ID("data-pending").BindText(d.pending).FontSize(12.5).Muted().NoShrink(),
			fluidui.Button("Discard").ID("discard-rows").Variant(fluidui.Outline).OnClick(a.discardRows).NoShrink().Then(compact),
			fluidui.NewButton("Save", fluidui.ButtonProps{Icons: fluidui.IconSlots{Leading: lucide.Save}, OnClick: a.askToSaveRows}).
				ID("save-rows").NoShrink().Then(compact),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink().BindVisible(d.hasPending),
		small("Add row", "add-row", lucide.Plus, a.addRow).BindVisible(canWrite),
		small("Delete row", "delete-rows", lucide.Trash, a.removeRows).BindText(d.removeText).BindVisible(canWrite),
		fluidui.NewDropdownMenu("Export", fluidui.DropdownMenuProps{Variant: fluidui.Outline, OnAction: a.exportTable, Options: []fluidui.SelectOption{
			{Value: "csv", Label: "All matching rows as CSV"}, {Value: "json", Label: "All matching rows as JSON"},
			{Value: "copy", Label: "Copy the ticked rows as JSON"},
		}}).ID("export").NoShrink().Then(compact).BindVisible(d.loaded),
	).Gap(6).Padding(8, 10, 8, 14).MinHeight(fluidui.Px(49)).Align(fluidui.AlignCenter).NoShrink()

	problem := fluidui.Text("").ID("data-problem").BindText(d.problem).FontSize(13).Tone(fluidui.ToneWarning).Padding(6, 14, 10, 14).NoShrink().
		BindVisible(fluidui.Computed(d.problem, func(s string) bool { return s != "" }))

	sizes := []fluidui.SelectOption{}
	for _, n := range []int{25, 50, 100, 250} {
		sizes = append(sizes, fluidui.SelectOption{Value: strconv.Itoa(n), Label: fmt.Sprintf("%d rows", n)})
	}
	foot := fluidui.FlexRow(
		fluidui.Text("").ID("data-pages").BindText(d.pages).FontSize(12.5).Muted().Grow(1),
		fluidui.NewSpinner().Size(14, 14).BindVisible(d.busy),
		fluidui.NewSelect(fluidui.SelectProps{Value: strconv.Itoa(d.size), Options: sizes, OnChange: func(v string) {
			if n, err := strconv.Atoi(v); err == nil && n != d.size && !a.heldUp() {
				d.size = n
				a.fromTheTop()
			}
		}}).ID("page-size").AccessibleName("Rows in a page").Width(fluidui.Px(110)).Then(compact),
		iconButton("Previous page", lucide.ChevronLeft, func() { a.turnPage(-1) }).ID("previous-page").BindEnabled(d.canPrevious),
		iconButton("Next page", lucide.ChevronRight, func() { a.turnPage(1) }).ID("next-page").BindEnabled(d.canNext),
	).Gap(6).Padding(4, 10, 4, 14).Align(fluidui.AlignCenter).NoShrink()

	table := fluidui.FlexColumn(
		head,
		fluidui.FlexColumn(fluidui.FlexRow().ID(filterContent)).ID(filterBar).Gap(0).Padding(0, 12, 8, 12).NoShrink().BindVisible(d.loaded),
		problem,
		rule(),
		// The box holds the cell editor too, which floats over the grid.
		fluidui.FlexColumn(d.grid.Element("rows").Grow(1).Fluid().MinHeight(fluidui.Px(0))).ID(gridBox).Gap(0).Grow(1).MinHeight(fluidui.Px(0)).BindVisible(d.loaded),
		rule(),
		foot.BindVisible(d.loaded),
	).Gap(0).Fill().BindVisible(fluidui.Computed2(a.connected, d.name, func(on bool, name string) bool { return on && name != "" }))

	pick := fluidui.FlexColumn(
		fluidui.Text("Pick a table to see its rows").FontSize(15).Muted(),
	).Fill().Align(fluidui.AlignCenter).Justify(fluidui.JustifyCenter).
		BindVisible(fluidui.Computed2(a.connected, d.name, func(on bool, name string) bool { return on && name == "" }))

	return fluidui.FlexColumn(table, pick, a.connectPane("connect-data")).Gap(0).Grow(1).MinWidth(fluidui.Px(0))
}

// connectPane is what the data and SQL pages show with no database.
func (a *App) connectPane(id string) fluidui.Element {
	c := &a.connection
	has := func(p *fluidui.Property[string]) fluidui.Ref[bool] {
		return fluidui.Computed(p, func(s string) bool { return s != "" })
	}
	typed := fluidui.Input().ID(id + "-url").AccessibleName("Database URL").Placeholder("postgresql://user:password@host:5432/database, or a file").
		BindValue(c.url).Grow(1).MinWidth(fluidui.Px(0)).Then(compact).Then(func(e fluidui.Element) fluidui.Element {
		e.Widget.OnKey = func(key fluidui.Key, _ fluidui.Modifiers) bool {
			if key == fluidui.KeyEnter {
				a.post(a.connectTyped)
			}
			return key == fluidui.KeyEnter
		}
		return e
	})
	return fluidui.FlexColumn(
		fluidui.FlexColumn(
			fluidui.NewIcon(lucide.Database, fluidui.IconOptions{}).Size(28, 28),
			fluidui.Text("Connect to the database").FontSize(20).Weight(650),
			fluidui.FlexColumn(
				fluidui.Text("").ID(id+"-found").BindText(fluidui.Computed(c.found, func(s string) string { return "Your Drizzle config points at " + s })).FontSize(13.5).Muted(),
				fluidui.NewButton("Connect", fluidui.ButtonProps{Icons: fluidui.IconSlots{Leading: lucide.Plug}, OnClick: func() { a.connectTo(c.target) }}).
					ID(id+"-found-go").BindEnabled(fluidui.Computed(c.busy, func(b bool) bool { return !b })),
			).Gap(12).Align(fluidui.AlignCenter).BindVisible(has(c.found)),
			fluidui.Text("").ID(id+"-problem").BindText(c.problem).FontSize(13).Tone(fluidui.ToneWarning).MaxWidth(fluidui.Px(560)).BindVisible(has(c.problem)),
			fluidui.FlexColumn(
				caption("Or use another one. The URL is not stored."),
				fluidui.FlexRow(typed, fluidui.Button("Connect").ID(id+"-typed-go").Variant(fluidui.Outline).OnClick(a.connectTyped).NoShrink().Then(compact)).Gap(6).Fluid(),
			).Gap(6).Width(fluidui.Px(520)).Margin(10, 0, 0, 0),
			fluidui.NewSpinner().Size(18, 18).BindVisible(c.busy),
		).Gap(12).Align(fluidui.AlignCenter),
	).Fill().Align(fluidui.AlignCenter).Justify(fluidui.JustifyCenter).
		BindVisible(fluidui.Computed(a.connected, func(on bool) bool { return !on }))
}

// drawFilters rebuilds the filters, which only a change to them does.
func (a *App) drawFilters() {
	d := &a.data
	var columns, ops []fluidui.SelectOption
	for _, f := range d.fields {
		columns = append(columns, fluidui.SelectOption{Value: f.Name(), Label: titleOf(f)})
	}
	for _, op := range database.Ops {
		ops = append(ops, fluidui.SelectOption{Value: string(op), Label: string(op)})
	}
	change := func(i int, fn func(*database.Filter)) {
		if i >= len(d.filters) || a.heldUp() {
			return
		}
		next := d.filters[i]
		fn(&next)
		if next == d.filters[i] {
			return
		}
		d.filters = slices.Clone(d.filters)
		d.filters[i] = next
		a.fromTheTop()
	}
	var parts []fluidui.Element
	for i, f := range d.filters {
		id := func(part string) string { return fmt.Sprintf("filter-%d-%s", i, part) }
		row := []fluidui.Element{
			fluidui.NewSelect(fluidui.SelectProps{Value: f.Column, Options: columns, OnChange: func(v string) {
				change(i, func(f *database.Filter) { f.Column = v })
			}}).ID(id("column")).AccessibleName("Column").Width(fluidui.Px(150)).Then(compact),
			fluidui.NewSelect(fluidui.SelectProps{Value: string(f.Op), Options: ops, OnChange: func(v string) {
				change(i, func(f *database.Filter) { f.Op = database.Op(v) })
				a.post(a.drawFilters) // some comparisons need no value
			}}).ID(id("op")).AccessibleName("Comparison").Width(fluidui.Px(118)).Then(compact),
		}
		if f.Op != database.IsNull && f.Op != database.NotNull {
			row = append(row, a.keep(fluidui.Input().ID(id("value")).AccessibleName("Value").Placeholder("value").Value(f.Value).Width(fluidui.Px(170)).
				Then(compact), func(v string) { change(i, func(f *database.Filter) { f.Value = v }) }))
		}
		row = append(row, iconButton("Remove filter", lucide.X, func() {
			if !a.heldUp() {
				d.filters = slices.Delete(slices.Clone(d.filters), i, i+1)
				a.post(a.drawFilters)
				a.fromTheTop()
			}
		}).ID(id("remove")))
		parts = append(parts, fluidui.FlexRow(row...).Gap(3).Align(fluidui.AlignCenter).NoShrink())
	}
	parts = append(parts, fluidui.NewButton("Filter", fluidui.ButtonProps{
		Variant: fluidui.Ghost, Icons: fluidui.IconSlots{Leading: lucide.ListFilter}, OnClick: a.addFilter,
	}).ID("add-filter").NoShrink().Then(compact))
	a.replace(filterBar, filterContent, fluidui.FlexRow(parts...).Wrap().Gap(8).Align(fluidui.AlignCenter))
}

// addFilter starts one on the current column. An empty "contains" matches
// everything but NULL, so nothing jumps until a value is typed.
func (a *App) addFilter() {
	d := &a.data
	if len(d.fields) == 0 || a.heldUp() {
		return
	}
	_, col, _ := d.grid.Current()
	column := d.fields[min(max(col, 0), len(d.fields)-1)].Name()
	d.filters = append(slices.Clone(d.filters), database.Filter{Column: column, Op: database.Contains})
	a.post(func() {
		a.drawFilters()
		_ = a.ui.Focus(fmt.Sprintf("filter-%d-value", len(d.filters)-1))
	})
}
