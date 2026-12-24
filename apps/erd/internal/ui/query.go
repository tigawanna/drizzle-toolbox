package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	"github.com/wailsapp/wails/v3/pkg/fluidui/syntax"

	"github.com/tigawanna/drizzle-toolbox/packages/database"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/grid"
)

const (
	sqlInput     = "sql-text"
	mostResults  = 1000
	mostHistory  = 30
	longestQuery = 5 * time.Minute
)

// queryState is the SQL page. History lasts as long as the window: a statement
// can hold data that should not end up in a file.
type queryState struct {
	grid    *grid.Grid
	last    *database.Result
	stop    context.CancelFunc
	history *fluidui.Property[[]string]

	text, note, problem *fluidui.Property[string]
	warning             *fluidui.Property[string]
	busy, hasRows, ask  *fluidui.Property[bool]
}

func newQueryState() queryState {
	return queryState{
		history: fluidui.NewProperty([]string{}), text: fluidui.NewProperty(""), note: fluidui.NewProperty(""),
		problem: fluidui.NewProperty(""), busy: fluidui.NewProperty(false), hasRows: fluidui.NewProperty(false),
		warning: fluidui.NewProperty(""), ask: fluidui.NewProperty(false),
	}
}

func (a *App) queryPage() fluidui.Element {
	q := &a.sql
	idle := fluidui.Computed(q.busy, func(b bool) bool { return !b })
	recent := fluidui.Computed(q.history, func(list []string) []fluidui.SelectOption {
		options := make([]fluidui.SelectOption, len(list))
		for i, sql := range list {
			label := strings.Join(strings.Fields(sql), " ")
			if runes := []rune(label); len(runes) > 70 {
				label = string(runes[:70]) + "…"
			}
			options[i] = fluidui.SelectOption{Value: fmt.Sprint(i), Label: label}
		}
		return options
	})
	head := fluidui.FlexRow(
		fluidui.NewButton("Run", fluidui.ButtonProps{Icons: fluidui.IconSlots{Leading: lucide.Play}, OnClick: a.runQuery}).
			ID("sql-run").WithTooltip("Ctrl+Enter").NoShrink().Then(compact).BindVisible(idle),
		fluidui.NewButton("Stop", fluidui.ButtonProps{Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: lucide.Square}, OnClick: a.stopQuery}).
			ID("sql-stop").NoShrink().Then(compact).BindVisible(q.busy),
		fluidui.NewDropdownMenu("Recent", fluidui.DropdownMenuProps{Variant: fluidui.Outline, OnAction: func(v string) {
			var i int
			if _, err := fmt.Sscan(v, &i); err == nil && i < len(q.history.Get()) {
				q.text.Set(q.history.Get()[i])
			}
		}}).ID("sql-recent").BindOptions(recent).NoShrink().Then(compact).
			BindVisible(fluidui.Computed(q.history, func(list []string) bool { return len(list) > 0 })),
		fluidui.NewDropdownMenu("Export", fluidui.DropdownMenuProps{Variant: fluidui.Outline, Options: []fluidui.SelectOption{
			{Value: "csv", Label: "These rows as CSV"}, {Value: "json", Label: "These rows as JSON"},
		}, OnAction: func(format string) {
			result := q.last
			a.export("query", format, func(context.Context) (*database.Result, error) { return result, nil })
		}}).ID("sql-export").NoShrink().Then(compact).BindVisible(q.hasRows),
		fluidui.Text("").ID("sql-rule").BindText(fluidui.Computed(a.canEdit, func(on bool) string {
			if on {
				return "Changes are made at once, with no undo"
			}
			return "Reading only"
		})).FontSize(12).Muted().Grow(1).MinWidth(fluidui.Px(0)).Truncate(),
	).Gap(6).Padding(8, 12).Align(fluidui.AlignCenter).NoShrink()

	page := fluidui.FlexColumn(
		head,
		fluidui.FlexColumn(
			fluidui.NewTextarea(fluidui.TextareaProps{Placeholder: "select * from users limit 10;", Resizable: true, LineNumbers: true}).ID(sqlInput).AccessibleName("SQL").
				BindValue(q.text).WithSyntax(syntax.SQL).WithFontFamily(fluidui.MonospaceFont).FontSize(13).Fluid().Height(fluidui.Px(200)),
		).Padding(0, 12, 10, 12).NoShrink(),
		fluidui.Text("").ID("sql-problem").BindText(q.problem).FontSize(13).Tone(fluidui.ToneWarning).Padding(0, 14, 10, 14).NoShrink().
			BindVisible(fluidui.Computed(q.problem, func(s string) bool { return s != "" })),
		rule(),
		q.grid.Element("sql-rows").Grow(1).Fluid().MinHeight(fluidui.Px(0)),
		rule(),
		fluidui.Text("").ID("sql-note").BindText(q.note).FontSize(12.5).Muted().Padding(8, 14).NoShrink(),
	).Gap(0).Fill().BindVisible(a.connected)
	return fluidui.FlexColumn(page, a.connectPane("connect-sql")).Gap(0).Grow(1).MinWidth(fluidui.Px(0))
}

// runQuery runs what is in the editor, after a question if that could lose a lot.
func (a *App) runQuery() {
	q := &a.sql
	data, err := a.session.Database()
	if err != nil || q.busy.Get() {
		return
	}
	if warning := data.DB.Warn(q.text.Get()); data.Edit && warning != "" {
		q.warning.Set("On " + data.DB.Label + ", this " + warning + ". It cannot be undone.")
		q.ask.Set(true)
		a.post(func() { a.ui.FocusWidget("sql-ask-cancel") })
		return
	}
	a.runNow()
}

func (a *App) runDialog() fluidui.Element {
	const id = "sql-ask"
	return fluidui.Dialog(
		fluidui.Text("").ID("sql-ask-text").BindText(a.sql.warning).FontSize(14),
		fluidui.FlexRow(
			fluidui.Button("Cancel").ID("sql-ask-cancel").Variant(fluidui.Outline).CloseTarget(id),
			fluidui.Button("Run it").ID("sql-ask-run").OnClick(func() { a.sql.ask.Set(false); a.runNow() }),
		),
	).ID(id).Title("Run this SQL?").Width(fluidui.Px(460)).MaxWidth(fluidui.Px(460)).BindOpen(a.sql.ask)
}

func (a *App) runNow() {
	q := &a.sql
	text := strings.TrimSpace(q.text.Get())
	data, err := a.session.Database()
	if err != nil || text == "" || q.busy.Get() {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), longestQuery)
	q.stop = stop
	q.busy.Set(true)
	q.problem.Set("")
	q.note.Set("Running…")
	history := slices.DeleteFunc(slices.Clone(q.history.Get()), func(s string) bool { return s == text })
	history = append([]string{text}, history...)
	q.history.Set(history[:min(len(history), mostHistory)])
	go func() {
		defer stop()
		var results []*database.Result
		var err error
		if data.Edit {
			results, err = data.DB.Run(ctx, mostResults, text)
		} else { // the database refuses to write on this path
			for _, statement := range database.Split(text, data.DB.Family) {
				var result *database.Result
				if result, err = data.DB.Query(ctx, mostResults, statement); err != nil {
					break
				}
				results = append(results, result)
			}
		}
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			err = errors.New("Stopped")
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			err = fmt.Errorf("Stopped after %v", longestQuery)
		}
		a.post(func() { a.showResults(results, err, data.Edit) })
	}()
}

func (a *App) stopQuery() {
	if a.sql.stop != nil {
		a.sql.stop()
	}
}

// showResults puts the last statement that returned rows in the grid, and adds
// up what the others did.
func (a *App) showResults(results []*database.Result, err error, edit bool) {
	q := &a.sql
	q.busy.Set(false)
	q.last = nil
	var took time.Duration
	var changed int64
	for _, r := range results {
		took += r.Took
		if len(r.Columns) > 0 {
			q.last = r
		} else if r.Affected > 0 {
			changed += r.Affected
		}
	}
	q.problem.Set("")
	if err != nil {
		q.problem.Set(err.Error())
	}
	var columns []grid.Column
	var rows []grid.Row
	parts := []string{}
	if q.last != nil {
		for i, c := range q.last.Columns {
			columns = append(columns, grid.Column{ID: fmt.Sprint(i), Title: c.Name, Type: c.Type, Right: database.IsNumber(c.Type)})
		}
		for _, values := range q.last.Rows {
			cells := make([]grid.Cell, len(values))
			for i, v := range values {
				cells[i] = grid.Cell{Text: v.Text, Null: v.Null}
			}
			rows = append(rows, grid.Row{Cells: cells})
		}
		text := plural(len(rows), "row")
		if q.last.More {
			text = fmt.Sprintf("The first %s rows", thousands(mostResults))
		}
		parts = append(parts, text)
	}
	if changed > 0 {
		parts = append(parts, plural(int(changed), "row")+" changed")
	}
	if len(results) > 1 {
		parts = append(parts, plural(len(results), "statement"))
	}
	if len(results) > 0 {
		parts = append(parts, brief(took))
	}
	q.grid.SetColumns(columns)
	q.grid.SetRows(rows)
	q.hasRows.Set(len(rows) > 0)
	q.note.Set(strings.Join(parts, "  ·  "))
	if edit && a.waiting() == 0 { // a statement may have changed the open table, or made a new one
		a.refreshTables()
	}
	a.view.Invalidate()
}

// insertTable starts a query on a table, for a double click in the side panel.
func (a *App) insertTable(id string) {
	t := a.project().Table(id)
	if t == nil {
		return
	}
	name := t.Name
	if t.Schema != "" {
		name = t.Schema + "." + name
	}
	text := "select * from " + name + " limit 50;"
	if old := strings.TrimSpace(a.sql.text.Get()); old != "" {
		text = old + "\n" + text
	}
	a.sql.text.Set(text)
	_ = a.ui.Focus(sqlInput)
}
