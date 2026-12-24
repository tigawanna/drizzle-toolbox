package ui

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	"github.com/wailsapp/wails/v3/pkg/fluidui/syntax"

	"github.com/tigawanna/drizzle-toolbox/packages/database"
	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/grid"
	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
)

const editorID = "cell-editor"

// waiting counts the rows with unsaved changes.
func (a *App) waiting() int {
	d := &a.data
	rows := map[int]bool{}
	for cell := range d.edits {
		rows[cell.row] = true
	}
	for row := range d.removed {
		rows[row] = true
	}
	for i := range d.added {
		rows[len(d.rows)+i] = true
	}
	return len(rows)
}

// refuse says why something did not happen, where it cannot be missed.
func (a *App) refuse(why string) {
	a.run("edit rows", func() error { return errors.New(why) })
}

func (a *App) forgetEdits() {
	d := &a.data
	d.edits, d.added, d.removed = map[at]*string{}, 0, map[int]bool{}
	d.hasPending.Set(false)
}

// valueAt is a cell as it stands, unsaved changes included.
func (a *App) valueAt(row, field int) (text string, null bool) {
	d := &a.data
	if v, ok := d.edits[at{row, field}]; ok {
		if v == nil {
			return "", true
		}
		return *v, false
	}
	if row >= len(d.rows) {
		return "", true
	}
	return d.rows[row][field].Text, d.rows[row][field].Null
}

// drawRows gives the grid the rows with the unsaved changes on top.
func (a *App) drawRows() {
	d := &a.data
	rows := make([]grid.Row, len(d.rows)+d.added)
	for i := range rows {
		cells := make([]grid.Cell, len(d.fields))
		for j, f := range d.fields {
			text, null := a.valueAt(i, j)
			_, edited := d.edits[at{i, j}]
			if label := choiceLabel(text, f); label != "" && len(choicesFor(f)) > 0 {
				text = label // true rather than t or 1
			}
			cells[j] = grid.Cell{Text: text, Null: null, Edited: edited && i < len(d.rows)}
			if i >= len(d.rows) && !edited && f.Live.Default {
				cells[j].Hint = "default"
			}
		}
		rows[i].Cells = cells
		switch {
		case i >= len(d.rows):
			rows[i].State = grid.Added
		case d.removed[i]:
			rows[i].State = grid.Removed
		}
	}
	d.grid.First = d.offset
	d.grid.Sorted = map[string]grid.SortMark{}
	for i, s := range d.sort {
		d.grid.Sorted[s.Column] = grid.SortMark{Order: i + 1, Descending: s.Descending}
	}
	d.grid.SetRows(rows)
	n := a.waiting()
	d.hasPending.Set(n > 0)
	d.pending.Set(plural(n, "changed row"))
	a.showTicks()
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return thousands(int64(n)) + " " + what + "s"
}

func (a *App) showTicks() {
	label := "Delete row"
	if n := a.data.grid.Ticked(); n > 1 {
		label = fmt.Sprintf("Delete %d rows", n)
	}
	if a.data.removeText.Get() != label {
		a.data.removeText.Set(label)
	}
}

// fixed says why a cell cannot be changed, or returns "".
func (a *App) fixed(row, field int) string {
	d := &a.data
	switch {
	case !a.canEdit.Get():
		return "Editing is off. Turn on \"Edit rows\" in the side panel first"
	case row < len(d.rows) && len(d.key) == 0:
		return "This table has no primary key, so its rows cannot be changed here"
	case d.removed[row]:
		return "This row is about to be deleted"
	case row < len(d.rows) && d.rows[row][field].Binary:
		return "Binary data cannot be edited here"
	case d.fields[field].Column != nil && d.fields[field].Column.Generated != "":
		return "The database works this column out by itself"
	}
	return ""
}

// setCell records a change. nil is NULL. It does not reach the database until Save.
func (a *App) setCell(row, field int, value *string) {
	d := &a.data
	if row < 0 || row >= len(d.rows)+d.added || field >= len(d.fields) {
		return
	}
	if why := a.fixed(row, field); why != "" {
		a.refuse(why)
		return
	}
	data, err := a.session.Database()
	if err != nil {
		return
	}
	f := d.fields[field]
	if value != nil {
		checked, err := database.Check(data.DB.Family, f.Live.Type, *value)
		if err != nil {
			a.refuse(titleOf(f) + ": " + err.Error())
			return
		}
		value = &checked
	} else if f.Live.NotNull || slices.Contains(d.key, f.Name()) {
		a.refuse(titleOf(f) + " cannot be null")
		return
	}
	cell := at{row, field}
	same := false
	if row < len(d.rows) {
		was := d.rows[row][field]
		same = value == nil && was.Null || value != nil && !was.Null && *value == was.Text
	}
	if same {
		delete(d.edits, cell)
	} else {
		d.edits[cell] = value
	}
	a.drawRows()
	a.inspect()
	a.view.Invalidate()
}

// The editor that opens over a cell.

func choicesFor(f session.Field) []string {
	switch c := f.Column; {
	case c != nil && len(c.EnumValues) > 0:
		return c.EnumValues
	case strings.HasPrefix(f.Live.Type, "bool"):
		return []string{"t", "f"}
	case c != nil && c.Config["mode"] == "boolean", f.Live.Type == "tinyint(1)":
		return []string{"1", "0"}
	}
	return nil
}

// shortType uses the names people write for Postgres's long ones.
func shortType(kind string) string {
	return strings.NewReplacer("timestamp with time zone", "timestamptz", "timestamp without time zone", "timestamp",
		"character varying", "varchar", "double precision", "double", "time without time zone", "time").Replace(kind)
}

func choiceLabel(value string, f session.Field) string {
	if f.Column != nil && len(f.Column.EnumValues) > 0 {
		return value
	}
	return map[string]string{"t": "true", "f": "false", "1": "true", "0": "false"}[value]
}

func isJSON(f session.Field) bool {
	return strings.HasPrefix(f.Live.Type, "json") || f.Column != nil && f.Column.Config["mode"] == "json"
}

func (a *App) editCell(typed string) {
	d := &a.data
	row, col, ok := d.grid.Current()
	if !ok {
		return
	}
	if why := a.fixed(row, col); why != "" {
		a.refuse(why)
		return
	}
	f := d.fields[col]
	text, _ := a.valueAt(row, col)
	// A single line cannot show these, so they are edited in the panel.
	if len(choicesFor(f)) > 0 || typed == "" && (isJSON(f) || strings.Contains(text, "\n") || len(text) > 200) {
		a.detailsOpen.Set(true)
		a.inspect()
		a.post(func() { a.ui.FocusWidget(fmt.Sprintf("inspect-field-%d", col)) })
		return
	}
	a.post(func() { a.openEditor(row, col, cmp.Or(typed, text)) })
}

func (a *App) openEditor(row, col int, text string) {
	a.closeEditor()
	b, ok := a.data.grid.CellBounds()
	if !ok {
		return
	}
	done := false
	finish := func(keep bool, then func()) {
		if done { // removing the field makes it commit once more
			return
		}
		done = true
		field, open := a.ui.Lookup(editorID)
		value := ""
		if open {
			value = field.Text
		}
		a.post(func() {
			a.dropEditor()
			// Leaving an empty cell alone must not turn NULL into "".
			if was, null := a.valueAt(row, col); keep && open && !(value == was || null && value == "") {
				a.setCell(row, col, &value)
			}
			if then != nil {
				then()
			}
			a.view.Invalidate()
		})
	}
	back := func() { a.ui.FocusWidget("rows") }
	e := fluidui.Input().ID(editorID).AccessibleName(titleOf(a.data.fields[col])).Value(text).FontSize(12.5).
		Absolute(fluidui.Px(b.Y), fluidui.Length{}, fluidui.Length{}, fluidui.Px(b.X)).Size(b.W, b.H)
	e.Widget.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool {
		switch key {
		case fluidui.KeyEscape:
			finish(false, back)
		case fluidui.KeyEnter:
			finish(true, back)
		case fluidui.KeyTab:
			step := 1
			if mods.Shift {
				step = -1
			}
			finish(true, func() { a.data.grid.SetCurrent(row, col+step); back() })
		default:
			return false
		}
		return true
	}
	e.Widget.OnEvent = func(event fluidui.Event) {
		if event.Type == fluidui.Blur {
			finish(true, nil)
		}
	}
	a.data.commitEditor = func() { finish(true, nil) }
	if err := a.ui.AddChildTree(gridBox, e); err != nil {
		a.status.Set(err.Error())
		return
	}
	a.ui.FocusWidget(editorID)
	_ = a.ui.SetSelection(editorID, len([]rune(text)), len([]rune(text)))
}

// closeEditor keeps what was typed, when the grid scrolls or something else opens.
func (a *App) closeEditor() {
	if a.data.commitEditor != nil {
		a.data.commitEditor()
		a.data.commitEditor = nil
	}
}

func (a *App) dropEditor() {
	a.data.commitEditor = nil
	if _, ok := a.ui.Lookup(editorID); ok {
		_ = a.ui.Remove(editorID)
	}
}

func (a *App) gridKey(key fluidui.Key, mods fluidui.Modifiers) bool {
	command := mods.Control || mods.Meta
	row, col, ok := a.data.grid.Current()
	switch {
	case key == fluidui.KeyDelete && !command:
		a.removeRows()
	case ok && key == fluidui.KeyBackspace:
		a.setCell(row, col, nil)
	case command && key == fluidui.KeyEnter:
		a.follow()
	default:
		return a.copyKey(a.data.grid, key, mods)
	}
	return true
}

func (a *App) copyKey(g *grid.Grid, key fluidui.Key, mods fluidui.Modifiers) bool {
	row, col, ok := g.Current()
	if !ok || key != fluidui.KeyC || !(mods.Control || mods.Meta) {
		return false
	}
	a.wails.Clipboard.SetText(g.Rows[row].Cells[col].Text)
	a.status.Set("Copied " + g.Columns[col].Title)
	return true
}

func (a *App) addRow() {
	d := &a.data
	if len(d.fields) == 0 || !a.canEdit.Get() {
		return
	}
	row := len(d.rows) + d.added
	d.added++
	for i, f := range d.fields {
		// A default such as $defaultFn(() => createId()) exists only in the
		// project's code, so the database will not fill it in.
		if f.Column == nil || f.Live.Default {
			continue
		}
		if value, ok := codeDefault(f); ok {
			d.edits[at{row, i}] = &value
		}
	}
	a.drawRows()
	// Start at the first column that nothing else fills in.
	first := max(0, slices.IndexFunc(d.fields, func(f session.Field) bool {
		_, filled := d.edits[at{row, slices.IndexFunc(d.fields, func(g session.Field) bool { return g.Name() == f.Name() })}]
		return !f.Live.Default && !filled
	}))
	d.grid.SetCurrent(row, first)
	a.ui.FocusWidget("rows")
}

// codeDefault makes a value for a default that lives in the project's code. The
// function itself is not run: a key gets a UUID and a time gets now, which show in
// the row before it is saved.
func codeDefault(f session.Field) (string, bool) {
	c := f.Column
	kind, number := strings.ToLower(f.Live.Type), database.IsNumber(f.Live.Type)
	mode, _ := c.Config["mode"].(string)
	isTime := strings.HasPrefix(mode, "timestamp") || strings.HasPrefix(kind, "timestamp") || strings.HasPrefix(kind, "datetime")
	runtime := c.DefaultKind == "runtime"
	switch now := time.Now(); {
	case c.DefaultKind == "now", runtime && isTime:
		switch {
		case mode == "timestamp_ms":
			return strconv.FormatInt(now.UnixMilli(), 10), true
		case number:
			return strconv.FormatInt(now.Unix(), 10), true
		}
		return now.UTC().Format("2006-01-02 15:04:05"), true
	case c.DefaultKind == "random", runtime && c.PrimaryKey && !number:
		var b [16]byte
		_, _ = rand.Read(b[:]) // documented to never fail
		b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), true
	}
	return "", false
}

// removeRows marks the ticked rows for deletion, or takes the mark off again.
func (a *App) removeRows() {
	d := &a.data
	marked := d.grid.Marked()
	if len(marked) == 0 {
		return
	}
	if !a.canEdit.Get() || len(d.key) == 0 {
		a.refuse(cmp.Or(a.fixed(marked[0], 0), "These rows cannot be deleted here"))
		return
	}
	undo := !slices.ContainsFunc(marked, func(i int) bool { return !d.removed[i] })
	for _, i := range slices.Backward(marked) {
		switch {
		case i >= len(d.rows):
			a.dropAdded(i) // it was never saved, so it just goes
		case undo:
			delete(d.removed, i)
		default:
			d.removed[i] = true
		}
	}
	d.grid.ClearMarks()
	a.drawRows()
	a.inspect()
}

// dropAdded removes a new row and moves the ones after it up.
func (a *App) dropAdded(row int) {
	d := &a.data
	next := map[at]*string{}
	for cell, value := range d.edits {
		switch {
		case cell.row < row:
			next[cell] = value
		case cell.row > row:
			next[at{cell.row - 1, cell.field}] = value
		}
	}
	d.edits = next
	d.added--
}

func (a *App) discardRows() {
	a.dropEditor()
	a.forgetEdits()
	a.data.problem.Set("")
	a.status.Set("Changes discarded")
	a.drawRows()
	a.inspect()
}

// changes turns the unsaved edits into statements: deletes first, so that a key
// they free can be used again.
func (a *App) changes(table *schema.Table) ([]database.Change, error) {
	d := &a.data
	name := session.TableOf(table)
	var deletes, updates, inserts []database.Change
	for row := range len(d.rows) + d.added {
		var set, key []database.Cell
		for i, f := range d.fields {
			if value, ok := d.edits[at{row, i}]; ok {
				set = append(set, database.Cell{Column: f.Name(), Value: value})
			}
			if row < len(d.rows) && slices.Contains(d.key, f.Name()) {
				v := d.rows[row][i]
				if v.Binary || v.Null {
					return nil, fmt.Errorf("a row's key, %s, is not text, so the row cannot be found again", titleOf(f))
				}
				key = append(key, database.Cell{Column: f.Name(), Value: &v.Text})
			}
			if _, filled := d.edits[at{row, i}]; row >= len(d.rows) && !filled && f.Live.NotNull && !f.Live.Default &&
				(f.Column == nil || f.Column.Generated == "") {
				d.grid.SetCurrent(row, i) // bring the empty cell into view
				return nil, fmt.Errorf("a new row needs a value for %s", titleOf(f))
			}
		}
		switch {
		case row >= len(d.rows):
			inserts = append(inserts, database.Change{Kind: database.Insert, Table: name, Set: set})
		case d.removed[row]:
			deletes = append(deletes, database.Change{Kind: database.Delete, Table: name, Key: key})
		case len(set) > 0:
			updates = append(updates, database.Change{Kind: database.Update, Table: name, Key: key, Set: set})
		}
	}
	return slices.Concat(deletes, updates, inserts), nil
}

// askToSaveRows saves edits to a database on this machine at once. Deleting, or
// touching a database elsewhere, is confirmed first.
func (a *App) askToSaveRows() {
	a.finishTyping()
	a.closeEditor()
	a.post(func() { // after the editor has handed over its value
		d := &a.data
		data, err := a.session.Database()
		if err != nil || a.waiting() == 0 {
			return
		}
		if data.DB.Local && len(d.removed) == 0 {
			a.saveRows()
			return
		}
		var parts []string
		if n := len(d.removed); n > 0 {
			parts = append(parts, "delete "+plural(n, "row"))
		}
		if d.added > 0 {
			parts = append(parts, "add "+plural(d.added, "row"))
		}
		if n := a.waiting() - len(d.removed) - d.added; n > 0 {
			parts = append(parts, "change "+plural(n, "row"))
		}
		text := "This will " + strings.Join(parts, " and ") + " in " + d.table + " on " + data.DB.Label + ". It cannot be undone."
		d.saveLabel.Set("Save")
		if n := len(d.removed); n > 0 {
			d.saveLabel.Set("Delete " + plural(n, "row"))
			if n < a.waiting() {
				d.saveLabel.Set("Delete and save")
			}
			var also []string
			for _, l := range a.links {
				if l.To == d.table && strings.EqualFold(l.OnDelete, "cascade") && !slices.Contains(also, l.From) {
					also = append(also, l.From)
				}
			}
			if len(also) > 0 {
				text += " Rows that belong to them in " + strings.Join(also, " and ") + " go too."
			}
		}
		d.saveText.Set(text)
		d.askSave.Set(true)
		a.post(func() { a.ui.FocusWidget("save-rows-cancel") }) // Enter must not delete by accident
	})
}

func (a *App) saveRowsDialog() fluidui.Element {
	const id = "save-rows-dialog"
	return fluidui.Dialog(
		fluidui.Text("").ID("save-rows-text").BindText(a.data.saveText).FontSize(14),
		fluidui.FlexRow(
			fluidui.Button("Cancel").ID("save-rows-cancel").Variant(fluidui.Outline).CloseTarget(id),
			fluidui.Button("Save").ID("save-rows-confirm").BindText(a.data.saveLabel).OnClick(func() { a.data.askSave.Set(false); a.saveRows() }),
		),
	).ID(id).Title("Save these rows?").Width(fluidui.Px(480)).MaxWidth(fluidui.Px(480)).BindOpen(a.data.askSave)
}

func (a *App) saveRows() {
	data, err := a.session.Database()
	table := a.project().Table(a.data.table)
	if err != nil || table == nil {
		return
	}
	changes, err := a.changes(table)
	if err != nil {
		a.data.problem.Set(err.Error())
		return
	}
	a.data.problem.Set("")
	a.run("save rows", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if !data.Edit {
			return errors.New("editing is switched off")
		}
		if err := data.DB.Apply(ctx, changes); err != nil {
			a.post(func() { a.data.problem.Set(err.Error()); a.status.Set("Nothing was saved") })
			return nil // shown above the rows until it is dealt with, so not as a toast too
		}
		a.post(func() {
			a.forgetEdits()
			a.status.Set("Saved " + plural(len(changes), "row"))
			a.reload()
		})
		return nil
	})
}

// Export.

const mostExported = 100_000

func (a *App) exportTable(format string) {
	d := &a.data
	data, err := a.session.Database()
	table := a.project().Table(d.table)
	if err != nil || table == nil {
		return
	}
	columns := make([]database.Column, len(d.fields))
	for i, f := range d.fields {
		columns[i] = f.Live
	}
	if format == "copy" {
		result := &database.Result{Columns: columns}
		for _, row := range d.grid.Marked() {
			values := make([]database.Value, len(columns))
			for i := range values {
				values[i].Text, values[i].Null = a.valueAt(row, i)
			}
			result.Rows = append(result.Rows, values)
		}
		var b bytes.Buffer
		if err := database.WriteJSON(&b, result); err == nil {
			a.wails.Clipboard.SetText(b.String())
			a.status.Set("Copied " + plural(len(result.Rows), "row") + " as JSON")
		}
		return
	}
	view := database.View{Table: session.TableOf(table), Key: d.key, Filters: slices.Clone(d.filters), Sort: slices.Clone(d.sort), Limit: mostExported}
	for _, c := range columns {
		view.Columns = append(view.Columns, c.Name)
	}
	a.export(table.Name, format, func(ctx context.Context) (*database.Result, error) {
		result, err := data.DB.Rows(ctx, view)
		if err == nil {
			result.Columns = columns // the table's own types say more than the result's
		}
		return result, err
	})
}

// export asks for a file, then reads the rows and writes them to it.
func (a *App) export(name, format string, read func(context.Context) (*database.Result, error)) {
	a.run("export", func() error {
		path, err := a.wails.Dialog.SaveFile().SetFilename(name + "." + format).AttachToWindow(a.wails.Window.Current()).PromptForSingleSelection()
		if err != nil || path == "" {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		result, err := read(ctx)
		if err != nil {
			return err
		}
		n, err := writeExport(path, format, result)
		if err != nil {
			return err
		}
		text := "Exported " + plural(n, "row") + " to " + path
		if result.More {
			text += ", which is as many as one export takes"
		}
		a.status.Set(text)
		return nil
	})
}

func writeExport(path, format string, result *database.Result) (int, error) {
	file, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	write := database.WriteCSV
	if format == "json" {
		write = database.WriteJSON
	}
	if err := write(file, result); err != nil {
		file.Close()
		return 0, err
	}
	return len(result.Rows), file.Close() // closing is where a full disk shows up
}

// inspectRow is the panel beside the grid: every value in full, and the rows
// this one is linked to.
func (a *App) inspectRow() fluidui.Element {
	d := &a.data
	row, col, ok := d.grid.Current()
	table := a.project().Table(d.table)
	if !ok || table == nil || row >= len(d.rows)+d.added {
		return fluidui.FlexColumn(heading("Row"), note("Pick a row to see all of it here."), rule(), caption("Shortcuts"), shortcuts([][2]string{
			{"Enter, or just type", "Edit a cell"}, {"Backspace", "Set it to null"}, {"Space", "Tick a row"}, {"Delete", "Mark rows for deletion"},
			{"Ctrl+click a link", "Go to that row"}, {"Shift+click a heading", "Sort by several"}, {"Ctrl+S", "Save rows"}, {"Ctrl+R", "Read again"},
		})).Gap(10)
	}
	title := "New row"
	if row < len(d.rows) {
		title = "Row " + thousands(int64(d.offset+row+1))
	}
	items := []fluidui.Element{heading(title)}

	var related []fluidui.Element
	for i, l := range a.links {
		add := func(label string, from []string, to string, targets []string) {
			related = append(related, fluidui.NewButton(label, fluidui.ButtonProps{
				Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: lucide.Link2}, OnClick: func() { a.jump(row, from, to, targets) },
			}).ID(fmt.Sprintf("inspect-related-%d-%d", i, len(related))).Fluid().Then(compact))
		}
		if l.From == table.ID {
			add(strings.Join(l.Columns, ", ")+" → "+l.To, l.Columns, l.To, l.Targets)
		}
		if l.To == table.ID && row < len(d.rows) {
			add(l.From+" with this "+strings.Join(l.Columns, ", "), l.Targets, l.From, l.Columns)
		}
	}
	if len(related) > 0 {
		items = append(items, fluidui.FlexColumn(append([]fluidui.Element{caption("Linked rows")}, related...)...).Gap(4), rule())
	}
	for i := range d.fields {
		items = append(items, a.fieldEditor(row, i, i == col))
	}
	return fluidui.FlexColumn(items...).Gap(12)
}

func (a *App) fieldEditor(row, i int, current bool) fluidui.Element {
	d := &a.data
	f := d.fields[i]
	text, null := a.valueAt(row, i)
	why := a.fixed(row, i)
	id := fmt.Sprintf("inspect-field-%d", i)

	name := fluidui.Text(titleOf(f)).FontSize(12).Weight(600).NoShrink()
	if current {
		name = name.Tone(fluidui.ToneInfo)
	}
	head := []fluidui.Element{name, fluidui.Text(shortType(f.Live.Type)).FontSize(11.5).Muted().Truncate().Grow(1).MinWidth(fluidui.Px(0))}
	if hint := moment(f, text); hint != "" {
		head = append(head, fluidui.Text(hint).FontSize(11.5).Muted().NoShrink())
	}
	if why == "" && !null && !f.Live.NotNull && !slices.Contains(d.key, f.Name()) {
		head = append(head, fluidui.Button("Null").ID(id+"-null").Variant(fluidui.Ghost).Height(fluidui.Px(20)).Padding(0, 6).FontSize(11).
			OnClick(func() { a.setCell(row, i, nil) }).NoShrink())
	}

	empty := "null"
	if _, set := d.edits[at{row, i}]; row >= len(d.rows) && !set && f.Live.Default {
		empty = "filled in by the database"
	}
	commit := func(next string) {
		if next == text || null && next == "" {
			return
		}
		if isJSON(f) {
			if sameJSON(next, text) {
				return
			}
			if !json.Valid([]byte(next)) {
				a.refuse(titleOf(f) + " is not valid JSON")
				return
			}
		}
		a.setCell(row, i, &next)
	}
	var control fluidui.Element
	choices := choicesFor(f)
	shown := text
	if label := choiceLabel(text, f); label != "" && len(choices) > 0 {
		shown = label
	}
	if isJSON(f) {
		var b bytes.Buffer
		if json.Indent(&b, []byte(text), "", "  ") == nil && len(text) < 100_000 {
			shown = b.String()
		}
	}
	lines := strings.Count(shown, "\n") + 1 + len(shown)/38
	switch {
	case len(choices) > 0 && why == "":
		var options []fluidui.SelectOption
		if !slices.Contains(choices, text) && !null {
			options = append(options, fluidui.SelectOption{Value: text, Label: text})
		}
		for _, v := range choices {
			options = append(options, fluidui.SelectOption{Value: v, Label: choiceLabel(v, f)})
		}
		value := text
		if null {
			value = ""
		}
		control = fluidui.NewSelect(fluidui.SelectProps{Value: value, Placeholder: empty, Options: options, OnChange: func(v string) {
			if v != text || null {
				a.setCell(row, i, &v)
			}
		}}).ID(id).Fluid().Then(compact)
	case lines > 1:
		control = fluidui.NewTextarea(fluidui.TextareaProps{Value: shown, Placeholder: empty}).ID(id).Fluid().
			FontSize(12.5).Height(fluidui.Px(min(float64(lines)*19+18, 260)))
		if isJSON(f) {
			control = control.WithSyntax(syntax.JSON).WithFontFamily(fluidui.MonospaceFont)
		}
	default:
		control = fluidui.Input().ID(id).Value(shown).Placeholder(empty).Fluid().Then(compact)
	}
	if len(choices) == 0 {
		control = a.keep(control, commit)
	}
	control.Widget.ReadOnly = why != "" // it can still be selected and copied
	return fluidui.FlexColumn(fluidui.FlexRow(head...).Gap(6).Align(fluidui.AlignCenter), control.AccessibleName(titleOf(f))).Gap(4)
}

func sameJSON(x, y string) bool {
	var p, q bytes.Buffer
	return json.Compact(&p, []byte(x)) == nil && json.Compact(&q, []byte(y)) == nil && p.String() == q.String()
}

// moment reads a number that Drizzle treats as a time.
func moment(f session.Field, text string) string {
	if f.Column == nil {
		return ""
	}
	mode, _ := f.Column.Config["mode"].(string)
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || !strings.HasPrefix(mode, "timestamp") {
		return ""
	}
	if mode == "timestamp_ms" {
		return time.UnixMilli(n).Format("2 Jan 2006 15:04")
	}
	return time.Unix(n, 0).Format("2 Jan 2006 15:04")
}
