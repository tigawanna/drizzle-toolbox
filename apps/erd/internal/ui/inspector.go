package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	"github.com/wailsapp/wails/v3/pkg/fluidui/syntax"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"
)

func (a *App) inspector() fluidui.Element {
	return fluidui.FlexRow(
		fluidui.FlexRow().Width(fluidui.Px(1)).NoShrink().Background(fluidui.Solid(fluidui.ColorBorder)),
		fluidui.ScrollArea(
			fluidui.FlexColumn(fluidui.FlexColumn().ID(inspectorContent)).ID(inspectorBody).Gap(0).Padding(14).Fluid(),
		).ID("inspector-scroll").Grow(1).MinWidth(fluidui.Px(0)),
	).Gap(0).Width(fluidui.Px(300)).NoShrink().Background(fluidui.Solid(fluidui.ColorCard))
}

// inspect rebuilds the inspector for the current selection. It is queued, because
// a widget cannot be removed while one of its own events is still being handled.
func (a *App) inspect() {
	if a.inspecting {
		return // holding an arrow key down asks many times over
	}
	a.inspecting = true
	a.post(func() {
		a.inspecting = false
		// Half-typed text stays put while the same thing is shown. When something
		// else is shown it is kept first.
		subject := a.subject()
		if a.typing != nil && subject == a.inspected {
			return
		}
		a.inspected = subject
		a.finishTyping()
		a.selectNode()
		p := a.project()
		if p == nil {
			return
		}
		var content fluidui.Element
		switch table, link := p.Table(a.table), a.findLink(); {
		case a.mode.Get() == modeData:
			content = a.inspectRow()
		case link != nil:
			content = a.inspectLink(link)
		case table != nil:
			content = a.inspectTable(table)
		default:
			content = a.inspectProject(p)
		}
		focused := a.ui.Focused()
		a.replace(inspectorBody, inspectorContent, content)
		if strings.HasPrefix(focused, "inspect-") {
			a.ui.RestoreFocus(focused)
		}
	})
}

func (a *App) replace(parent, id string, content fluidui.Element) {
	if _, ok := a.ui.Lookup(id); ok {
		if err := a.ui.RemoveTree(id); err != nil {
			a.status.Set(err.Error())
			return
		}
	}
	if err := a.ui.AddChildTree(parent, content.ID(id)); err != nil {
		a.status.Set(err.Error())
	}
}

func (a *App) findLink() *schema.Link {
	for _, l := range a.links {
		if l.ID == a.link {
			return l
		}
	}
	return nil
}

func heading(text string) fluidui.Element {
	return fluidui.Text(text).FontSize(17).Weight(650).Truncate()
}

func note(text string) fluidui.Element { return fluidui.Text(text).FontSize(12.5).Muted() }

func field(label string, control fluidui.Element) fluidui.Element {
	return fluidui.FlexColumn(caption(label), control).Gap(4)
}

func (a *App) inspectProject(p *schema.Project) fluidui.Element {
	items := []fluidui.Element{
		heading("Schema"),
		note(fmt.Sprintf("%d tables in %d files", len(p.Tables), len(p.Files))),
	}
	for _, e := range p.Enums {
		items = append(items, field("Enum "+e.Name, note(strings.Join(e.Values, ", "))))
	}
	for _, w := range p.Warnings {
		items = append(items, fluidui.Text(w).FontSize(12.5).Tone(fluidui.ToneWarning))
	}
	items = append(items, rule(), caption("Shortcuts"))
	items = append(items, shortcuts([][2]string{
		{"Drag from a dot", "Link columns"}, {"Double-click", "Zoom to a table"},
		{"Shift-drag", "Select several"}, {"Delete", "Remove the selection"},
		{"Ctrl+Z", "Undo"}, {"Ctrl+S", "Save to disk"}, {"Ctrl+F", "Search"}, {"Ctrl+2", "Data"}, {"Ctrl+3", "SQL"},
	}))
	return fluidui.FlexColumn(items...).Gap(10)
}

func shortcuts(list [][2]string) fluidui.Element {
	var lines []fluidui.Element
	for _, s := range list {
		lines = append(lines, fluidui.FlexRow(
			fluidui.Text(s[0]).FontSize(12.5).Grow(1), fluidui.Text(s[1]).FontSize(12.5).Muted(),
		).Gap(8))
	}
	return fluidui.FlexColumn(lines...).Gap(10)
}

func (a *App) inspectTable(t *schema.Table) fluidui.Element {
	file := t.File
	if rel, err := filepath.Rel(a.project().Dir, t.File); err == nil {
		file = rel
	}
	items := []fluidui.Element{
		heading(t.Name),
		note(t.Export + " in " + file),
		field("Database name", a.textField("inspect-table-name", t.Name, func(value string) {
			a.run("rename table", func() error {
				id, err := a.session.RenameTable(t.ID, value)
				if err == nil {
					a.post(func() { a.table = id; a.flow.SelectNodes([]string{id}) })
				}
				return err
			})
		})),
	}
	if c := t.Column(a.column); c != nil {
		items = append(items, rule())
		items = append(items, a.inspectColumn(t, c)...)
	} else {
		items = append(items, note("Click a column on the table to edit it."))
	}
	items = append(items, rule(),
		fluidui.NewButton("Show rows", fluidui.ButtonProps{
			Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: lucide.Rows3},
			OnClick: func() { a.showRows(t.ID) },
		}).ID("inspect-rows").Fluid().Then(compact),
		fluidui.NewButton("Add column", fluidui.ButtonProps{
			Variant: fluidui.Outline, Icons: fluidui.IconSlots{Leading: lucide.Plus},
			OnClick: func() { a.askForColumn(t.ID, "") },
		}).ID("inspect-add-column").Fluid().Then(compact),
	)
	for _, i := range t.Indexes {
		kind := "Index"
		if i.Unique {
			kind = "Unique"
		}
		items = append(items, field(strings.TrimSpace(kind+" "+i.Name), note(strings.Join(i.Columns, ", "))))
	}
	for _, c := range t.Checks {
		items = append(items, field("Check "+c.Name, note(c.Expression)))
	}
	items = append(items, fluidui.NewButton("Remove table", fluidui.ButtonProps{
		Variant: fluidui.Ghost, Icons: fluidui.IconSlots{Leading: lucide.Trash},
		OnClick: func() {
			a.edit("remove table", func(w *schema.Workspace) error { return w.RemoveTable(t.ID) })
		},
	}).ID("inspect-remove-table").Fluid().Then(compact))
	return fluidui.FlexColumn(items...).Gap(10)
}

// textField calls commit when editing ends with a different value.
func (a *App) textField(id, value string, commit func(string)) fluidui.Element {
	return a.keep(fluidui.Input().ID(id).Value(value).Fluid().Then(compact), func(next string) {
		if next = strings.TrimSpace(next); next != value {
			commit(next)
		}
	})
}

// keep calls commit with what was typed, however the person leaves the field.
// FluidUI's own OnCommit fires on Enter alone, so a click elsewhere would lose it.
func (a *App) keep(field fluidui.Element, commit func(string)) fluidui.Element {
	before := field.Widget.OnEvent
	field.Widget.OnEvent = func(e fluidui.Event) {
		if before != nil {
			before(e)
		}
		switch text, isText := e.Value.(string); {
		case e.Type == fluidui.Change && isText:
			a.typing = func() { commit(text) }
		case e.Type == fluidui.Blur, e.Type == fluidui.Commit:
			a.finishTyping()
		}
	}
	return field
}

// finishTyping hands over the text of the field being typed in, if there is one.
func (a *App) finishTyping() {
	if commit := a.typing; commit != nil {
		a.typing = nil // first, because commit can lead back here
		commit()
		a.inspect()
	}
}

// subject names what the details panel is about.
func (a *App) subject() string {
	if a.mode.Get() == modeData {
		row, _, _ := a.data.grid.Current()
		return fmt.Sprint("row ", a.data.table, a.data.offset, row)
	}
	return fmt.Sprint("schema ", a.table, " ", a.column, " ", a.link)
}

func (a *App) inspectColumn(t *schema.Table, c *schema.Column) []fluidui.Element {
	patch := func(p schema.ColumnPatch) {
		a.edit("change column", func(w *schema.Workspace) error { return w.UpdateColumn(t.ID, c.Key, p) })
	}
	current := currentType(a.project(), c)
	var options []fluidui.SelectOption
	names := typeNames(a.project())
	if !slices.Contains(names, current) {
		names = append([]string{current}, names...)
	}
	for _, name := range names {
		options = append(options, fluidui.SelectOption{Value: name, Label: name})
	}
	check := func(id, label string, on, enabled bool, set func(bool)) fluidui.Element {
		return labelled(fluidui.NewCheckbox(fluidui.CheckboxProps{Checked: on, Disabled: !enabled, OnChange: set}).ID(id).AccessibleName(label), label)
	}
	items := []fluidui.Element{
		field("Column", a.textField("inspect-key", c.Key, func(v string) {
			a.edit("rename column", func(w *schema.Workspace) error {
				if err := w.UpdateColumn(t.ID, c.Key, schema.ColumnPatch{Key: &v}); err != nil {
					return err
				}
				a.post(func() { a.column, a.painter.Column = v, v; a.inspect() })
				return nil
			})
		})),
		field("Database name", a.textField("inspect-name", c.Name, func(v string) { patch(schema.ColumnPatch{Name: &v}) })),
		field("Type", fluidui.NewSelect(fluidui.SelectProps{Value: current, Options: options, OnChange: func(v string) {
			if v != current {
				patch(schema.ColumnPatch{Type: &v})
			}
		}}).ID("inspect-type").Fluid().Then(compact)),
		field("Default", a.textField("inspect-default", defaultText(c), func(v string) { patch(schema.ColumnPatch{Default: &v}) }).
			Placeholder("None. Try now(), random() or a value")),
		check("inspect-pk", "Primary key", t.IsPrimary(c), len(t.PrimaryKey) == 0, func(v bool) { patch(schema.ColumnPatch{PrimaryKey: &v}) }),
		check("inspect-not-null", "Not null", c.NotNull, !c.PrimaryKey, func(v bool) { patch(schema.ColumnPatch{NotNull: &v}) }),
		check("inspect-unique", "Unique", c.Unique, !c.PrimaryKey, func(v bool) { patch(schema.ColumnPatch{Unique: &v}) }),
	}
	if len(c.EnumValues) > 0 {
		items = append(items, field("Values", note(strings.Join(c.EnumValues, ", "))))
	}
	for _, l := range a.links {
		if l.From == t.ID && slices.Contains(l.Columns, c.Key) {
			items = append(items, field("Points at", fluidui.Button(l.To+"."+strings.Join(l.Targets, ", ")).ID("inspect-link").
				Variant(fluidui.Outline).Fluid().Then(compact).OnClick(func() { a.flow.SelectNodes(nil); a.flow.SelectEdges([]string{l.ID}) })))
			break
		}
	}
	return append(items, fluidui.NewButton("Remove column", fluidui.ButtonProps{
		Variant: fluidui.Ghost, Icons: fluidui.IconSlots{Leading: lucide.Trash},
		OnClick: func() {
			a.edit("remove column", func(w *schema.Workspace) error { return w.RemoveColumn(t.ID, c.Key) })
		},
	}).ID("inspect-remove-column").Fluid().Then(compact))
}

// currentType names a column's type the way the type list does.
func currentType(p *schema.Project, c *schema.Column) string {
	for _, e := range p.Enums {
		if e.Name == c.EnumName {
			return e.Export
		}
	}
	mode, _ := c.Config["mode"].(string)
	for _, t := range p.Types() {
		if t.Name != c.Type && t.Builder == c.Builder && mode != "" && t.Name == strings.TrimSuffix(mode, "_ms") {
			return t.Name
		}
	}
	return c.Type
}

func defaultText(c *schema.Column) string {
	switch c.DefaultKind {
	case "now":
		return "now()"
	case "random":
		return "random()"
	case "runtime":
		return "(set by code)"
	}
	if strings.HasPrefix(c.Default, "'") && strings.HasSuffix(c.Default, "'") && len(c.Default) > 1 {
		return c.Default[1 : len(c.Default)-1]
	}
	return c.Default
}

func (a *App) inspectLink(l *schema.Link) fluidui.Element {
	kind := "Many " + l.From + " rows can point at one " + l.To + " row."
	if l.OneToOne {
		kind = "Each " + l.To + " row has at most one " + l.From + " row."
	}
	items := []fluidui.Element{
		heading(l.From + " → " + l.To),
		note(strings.Join(l.Columns, ", ") + " points at " + strings.Join(l.Targets, ", ")),
		note(kind),
	}
	switch {
	case l.Soft:
		items = append(items, note("This comes from relations() only. The database does not enforce it."),
			fluidui.Button("Make it a foreign key").ID("inspect-harden").Fluid().Then(compact).OnClick(func() {
				a.edit("link", func(w *schema.Workspace) error {
					return w.AddReference(schema.ReferenceSpec{Table: l.From, Column: l.Columns[0], RefTable: l.To, RefColumn: l.Targets[0]})
				})
			}))
	case !l.Inline:
		items = append(items, note("This is a foreignKey() in the table's extra settings, so change it in the source."))
	default:
		action := func(label, id, value string, set func(*schema.ReferenceSpec, string)) fluidui.Element {
			if value == "" {
				value = "no action"
			}
			var options []fluidui.SelectOption
			for _, name := range schema.Actions {
				options = append(options, fluidui.SelectOption{Value: name, Label: name})
			}
			return field(label, fluidui.NewSelect(fluidui.SelectProps{Value: value, Options: options, OnChange: func(v string) {
				spec := schema.ReferenceSpec{Table: l.From, Column: l.Columns[0], RefTable: l.To, RefColumn: l.Targets[0], OnDelete: l.OnDelete, OnUpdate: l.OnUpdate}
				set(&spec, v)
				a.edit("change link", func(w *schema.Workspace) error { return w.AddReference(spec) })
			}}).ID(id).Fluid().Then(compact))
		}
		items = append(items,
			action("When the "+l.To+" row is deleted", "inspect-on-delete", l.OnDelete, func(s *schema.ReferenceSpec, v string) { s.OnDelete = v }),
			action("When its key changes", "inspect-on-update", l.OnUpdate, func(s *schema.ReferenceSpec, v string) { s.OnUpdate = v }),
			fluidui.NewButton("Remove link", fluidui.ButtonProps{
				Variant: fluidui.Ghost, Icons: fluidui.IconSlots{Leading: lucide.Unlink}, OnClick: func() { a.unlink(l.ID) },
			}).ID("inspect-unlink").Fluid().Then(compact))
	}
	return fluidui.FlexColumn(items...).Gap(10)
}

// review shows the unsaved changes as diffs.
func (a *App) review() {
	w, err := a.session.Workspace()
	if err != nil {
		return
	}
	var files []fluidui.Element
	for _, c := range w.Changes() {
		diff, err := fluidui.CompareText(context.Background(), c.Before, c.After)
		if err != nil {
			a.status.Set(err.Error())
			return
		}
		diff.Lines = nearChanges(diff.Lines, 3)
		height := min(float64(len(diff.Lines))*23+20, 420)
		files = append(files,
			caption(filepath.Base(c.Path)),
			fluidui.NewDiffView(fluidui.DiffViewOptions{Diff: diff, Language: syntax.ForFilename(c.Path)}).Height(fluidui.Px(height)).Fluid(),
		)
	}
	a.replace(reviewBody, reviewContent, fluidui.FlexColumn(files...).Gap(8))
	a.askReview.Set(true)
}

// nearChanges keeps only the lines within a few of a change.
func nearChanges(lines []fluidui.DiffLine, around int) []fluidui.DiffLine {
	keep := make([]bool, len(lines))
	for i, line := range lines {
		if line.Before == 0 || line.After == 0 {
			for j := max(0, i-around); j <= min(len(lines)-1, i+around); j++ {
				keep[j] = true
			}
		}
	}
	var out []fluidui.DiffLine
	for i, line := range lines {
		if keep[i] {
			out = append(out, line)
		}
	}
	return out
}
