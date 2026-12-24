package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
)

// The three things the window can show for a project.
const (
	modeDiagram = "diagram"
	modeData    = "data"
	modeSQL     = "sql"
)

const (
	searchID     = "search"
	panelID      = "panel"
	treeID       = "tables"
	panelWidth   = 264
	narrowest    = 200
	widest       = 520
	treeTable    = "table:"
	treeColumn   = "column:"
	treeGroup    = "group:"
	keySeparator = "\x00"
)

func (a *App) in(mode string) fluidui.Ref[bool] {
	return fluidui.Computed(a.mode, func(m string) bool { return m == mode })
}

func (a *App) notIn(mode string) fluidui.Ref[bool] {
	return fluidui.Computed(a.mode, func(m string) bool { return m != mode })
}

// rail is the strip of icons that switches between modes.
func (a *App) rail() fluidui.Element {
	button := func(mode, label string, icon lucide.Icon) fluidui.Element {
		return iconButton(label, icon, func() { a.show(mode) }).ID("mode-" + mode)
	}
	return fluidui.FlexRow(
		fluidui.FlexColumn(
			button(modeDiagram, "Diagram (Ctrl+1)", lucide.Workflow),
			button(modeData, "Data (Ctrl+2)", lucide.Rows3),
			button(modeSQL, "SQL (Ctrl+3)", lucide.SquareTerminal),
			fluidui.FlexRow().Grow(1),
			iconButton("Light or dark", lucide.SunMoon, a.toggleTheme).ID("theme"),
		).Gap(4).Padding(8, 6).Align(fluidui.AlignCenter),
		edge(),
	).Gap(0).NoShrink().Background(fluidui.Solid(fluidui.ColorCard))
}

func edge() fluidui.Element {
	return fluidui.FlexRow().Width(fluidui.Px(1)).NoShrink().Background(fluidui.Solid(fluidui.ColorBorder))
}

// show switches modes. The data modes look for the database the first time.
func (a *App) show(mode string) {
	if a.project() == nil {
		return
	}
	a.finishTyping()
	a.mode.Set(mode)
	for _, m := range []string{modeDiagram, modeData, modeSQL} {
		if w, ok := a.ui.Lookup("mode-" + m); ok {
			w.Variant = fluidui.Ghost
			if m == mode {
				w.Variant = fluidui.Secondary
			}
		}
	}
	if mode != modeDiagram {
		a.lookForDatabase()
	}
	if mode == modeData && a.data.table == "" && a.table != "" {
		a.openTable(a.table, nil) // carry the selection over from the diagram
	}
	a.fillTree()
	a.inspect()
	a.view.Invalidate()
}

func (a *App) sidePanel() fluidui.Element {
	tree := fluidui.NewTreeView(fluidui.TreeViewOptions{
		RowHeight: 26, Indent: 14, TextSize: 13,
		OnSelect: a.chooseNode,
		OnActivate: func(id string) {
			if table, ok := strings.CutPrefix(id, treeTable); ok && a.mode.Get() == modeSQL {
				a.insertTable(table)
			}
		},
		OnExpand: func(e fluidui.TreeExpansion) { a.expanded[e.ID] = e.Expanded },
	}).ID(treeID).Into(&a.tree)
	return fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.FlexRow(
				fluidui.Input().ID(searchID).AccessibleName("Search tables and columns").Placeholder("Search").BindValue(a.query).
					OnChange(func(string) { a.post(a.filter) }).Then(compact).Grow(1).MinWidth(fluidui.Px(0)),
				iconButton("New table", lucide.Plus, func() { a.askForTable(nil) }).ID("add-table").BindVisible(a.in(modeDiagram)),
				iconButton("Look at the database's tables again", lucide.RefreshCw, a.refreshTables).ID("refresh-tables").
					BindVisible(a.notIn(modeDiagram)).BindEnabled(a.connected),
			).Gap(4).Align(fluidui.AlignCenter).Padding(10, 8, 6, 10).NoShrink(),
			fluidui.FlexColumn(tree.Grow(1).MinHeight(fluidui.Px(0))).Padding(0, 4).Grow(1).MinHeight(fluidui.Px(0)),
			rule(),
			a.palette().BindVisible(a.in(modeDiagram)),
			a.connectionCard().BindVisible(a.notIn(modeDiagram)),
		).Gap(0).Grow(1).MinWidth(fluidui.Px(0)),
		a.splitter(),
	).ID(panelID).Gap(0).Width(fluidui.Px(panelWidth)).NoShrink().Background(fluidui.Solid(fluidui.ColorCard))
}

// splitter is the panel's right edge, which drags to resize it.
func (a *App) splitter() fluidui.Element {
	held := false
	grip := fluidui.NewCustom(func(r *fluidui.Renderer, b fluidui.Rect) {
		ink := r.Theme.Border
		width := 1.0
		if held {
			ink, width = r.Theme.Ring, 2
		}
		r.Fill(fluidui.Rect{X: b.X + b.W - width, Y: b.Y, W: width, H: b.H}, 0, ink)
	}).ID("panel-edge").Width(fluidui.Px(5)).NoShrink()
	grip.Widget.OnPointer = func(p fluidui.PointerEvent) bool {
		panel, ok := a.ui.Lookup(panelID)
		if !ok {
			return false
		}
		held = p.Phase == fluidui.PointerPress || p.Phase == fluidui.PointerMove
		if p.Phase == fluidui.PointerMove {
			// The handle moves with the panel, so its own position says how far to go.
			panel.Flex.Width = fluidui.Px(min(max(panel.Bounds.W+p.X-2, narrowest), widest))
		}
		a.view.Invalidate()
		return true
	}
	return grip
}

func (a *App) togglePanel() { a.panelOpen.Set(!a.panelOpen.Get()) }

// chooseNode does what a click on a line of the tree means in this mode.
func (a *App) chooseNode(id string) {
	kind, rest, _ := strings.Cut(id, ":")
	table, column, _ := strings.Cut(rest, keySeparator)
	if kind == strings.TrimSuffix(treeGroup, ":") {
		return
	}
	a.post(func() {
		switch a.mode.Get() {
		case modeDiagram:
			a.focusTable(table)
			if column != "" {
				a.selectColumn(table, column)
			}
		case modeData:
			a.openTable(table, nil)
			a.moveToColumn(column)
		}
	})
}

// fillTree lists the tables that match the search, with their columns inside.
func (a *App) fillTree() {
	p := a.project()
	if p == nil || a.tree == nil {
		return
	}
	query := strings.ToLower(strings.TrimSpace(a.query.Get()))
	matches := func(texts ...string) bool {
		return slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(strings.ToLower(t), query) })
	}
	data, err := a.session.Database()
	live := err == nil && a.mode.Get() != modeDiagram

	// One group for each database schema; most projects have a single one.
	var groups []string
	members := map[string][]fluidui.TreeNode{}
	expanded := []string{}
	for _, t := range p.Tables {
		// A search for a column shows that column, not the whole table around it.
		named, hit := matches(t.ID, t.Export), false
		var columns []fluidui.TreeNode
		for _, c := range t.Columns {
			found := query != "" && matches(c.Key, c.Name)
			hit = hit || found && !named
			if named || found {
				columns = append(columns, columnNode(t, c, a.links))
			}
		}
		if !hit && !named {
			continue
		}
		group := treeGroup + t.Schema
		if !slices.Contains(groups, group) {
			groups = append(groups, group)
		}
		node := fluidui.TreeNode{ID: treeTable + t.ID, Parent: group, Text: t.Name, Icon: lucide.Table2, Detail: fmt.Sprint(len(t.Columns))}
		if live {
			node.Detail = ""
			if n, ok := a.counts[t.ID]; ok {
				node.Detail = thousands(n)
			}
			if _, _, ok := data.Fields(t); !ok {
				node.Detail, node.Muted, node.Badges = "missing", true, []lucide.Icon{lucide.TriangleAlert}
			}
		}
		members[group] = append(append(members[group], node), columns...)
		if a.expanded[node.ID] || hit {
			expanded = append(expanded, node.ID)
		}
	}
	var nodes []fluidui.TreeNode
	for _, group := range groups {
		name := strings.TrimPrefix(group, treeGroup)
		if name == "" {
			name = "Tables"
		}
		count := 0
		for _, n := range members[group] {
			if n.Parent == group {
				count++
			}
		}
		nodes = append(append(nodes, fluidui.TreeNode{ID: group, Text: name, Detail: fmt.Sprint(count), Branch: true}), members[group]...)
		if open, set := a.expanded[group]; open || !set || query != "" {
			expanded = append(expanded, group)
		}
	}
	if len(p.Enums) > 0 && query == "" {
		group := treeGroup + "enums!"
		nodes = append(nodes, fluidui.TreeNode{ID: group, Text: "Enums", Detail: fmt.Sprint(len(p.Enums)), Branch: true})
		for _, e := range p.Enums {
			nodes = append(nodes, fluidui.TreeNode{ID: treeGroup + "enum!" + e.Export, Parent: group, Text: e.Export, Icon: lucide.List, Detail: strings.Join(e.Values, ", ")})
		}
		if a.expanded[group] {
			expanded = append(expanded, group)
		}
	}
	if err := a.tree.SetTree(nodes, expanded); err != nil {
		a.status.Set(err.Error())
	}
	a.selectNode()
}

func columnNode(t *schema.Table, c *schema.Column, links []*schema.Link) fluidui.TreeNode {
	node := fluidui.TreeNode{ID: treeColumn + t.ID + keySeparator + c.Key, Parent: treeTable + t.ID, Text: c.Key, Detail: c.Type, Icon: lucide.Minus}
	if slices.ContainsFunc(links, func(l *schema.Link) bool { return l.From == t.ID && slices.Contains(l.Columns, c.Key) }) {
		node.Icon = lucide.Link2
	}
	if t.IsPrimary(c) {
		node.Icon = lucide.KeyRound
	}
	return node
}

// selectNode marks what the page shows. Selecting from code does not call OnSelect.
func (a *App) selectNode() {
	if a.tree == nil {
		return
	}
	id := ""
	switch {
	case a.mode.Get() == modeData && a.data.table != "":
		id = treeTable + a.data.table
	case a.mode.Get() == modeDiagram && a.table != "":
		id = treeTable + a.table
		if a.column != "" && a.expanded[id] {
			id = treeColumn + a.table + keySeparator + a.column
		}
	}
	if a.tree.State().Selected != id {
		_ = a.tree.Select(id) // it fails when a search has hidden the line, which is fine
	}
}

// thousands writes a count the way people read it: 12,480.
func thousands(n int64) string {
	text := fmt.Sprint(n)
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

// connectionCard shows the open database and what is allowed on it.
func (a *App) connectionCard() fluidui.Element {
	allow := func(id, label string, value *fluidui.Property[bool], set func(*session.Data, bool)) fluidui.Element {
		return fluidui.FlexRow(
			fluidui.Text(label).FontSize(13).Grow(1),
			fluidui.Switch().ID(id).AccessibleName(label).BindChecked(value).OnChange(func(on bool) {
				a.session.Allow(func(d *session.Data) { set(d, on) })
			}),
		).Gap(8).Align(fluidui.AlignCenter)
	}
	return fluidui.FlexColumn(
		fluidui.FlexColumn(
			fluidui.FlexRow(
				fluidui.NewIcon(lucide.Database, fluidui.IconOptions{}).Size(14, 14).NoShrink(),
				fluidui.Text("").ID("database-label").BindText(a.databaseLabel).FontSize(13).Weight(600).Truncate().Grow(1).MinWidth(fluidui.Px(0)),
				iconButton("Disconnect", lucide.Unplug, a.disconnect).ID("disconnect"),
			).Gap(8).Align(fluidui.AlignCenter),
			fluidui.Text("").ID("database-note").BindText(a.databaseNote).FontSize(12).Muted(),
			allow("allow-edit", "Edit rows", a.canEdit, func(d *session.Data, on bool) { d.Edit = on }),
			allow("allow-agents", "Agents can read rows", a.agentsRead, func(d *session.Data, on bool) { d.Agents = on }),
		).Gap(8).BindVisible(a.connected),
		fluidui.Text("No database connected.").FontSize(12.5).Muted().BindVisible(fluidui.Computed(a.connected, func(on bool) bool { return !on })),
	).Gap(0).Padding(10, 12, 12, 12).NoShrink()
}
