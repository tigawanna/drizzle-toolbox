package ui

import (
	"math"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
)

// What can be dragged from the palette.
const (
	dragColumn = "column-type"
	dragTable  = "table"
)

func (a *App) canvas() fluidui.Element {
	interaction := fluidui.DefaultFlowInteraction()
	interaction.DeleteKey = false // deleting edits source files, so App.key does it
	a.flow = fluidui.NewFlow(canvasID, fluidui.FlowProps{
		FitView: true, FitPadding: .05, FitMaxZoom: 1.1, MinZoom: .08, MaxZoom: 2.5,
		Interaction: &interaction, NodePainter: a.painter.Paint,
		HideHandles: true, // the painter draws them, and only under the pointer
		Background:  fluidui.FlowBackgroundDots, BackgroundGap: 24,
		Label:             "Entity relationship diagram",
		Description:       "Drag tables to arrange them. Drag from a column to another table's column to link them.",
		IsValidConnection: func(c flow.Connection, _ []flow.Node, _ []flow.Edge) bool { return c.Source != "" && c.Target != "" },
		OnConnect:         a.connect,
		OnNodesChange:     func([]flow.NodeChange) { a.rerouteEdges() },
		OnNodeDragStop:    func(flow.Node) { a.storePositions() },
		OnNodeClick:       a.clickNode,
		OnNodeDoubleClick: func(n flow.Node) { a.focusTable(n.ID) },
		OnSelectionChange: a.selected,
	})
	root := a.flow.Root()
	root.DropTypes = []string{dragColumn, dragTable}
	root.CanDrop = func(e fluidui.DragEvent) bool {
		return a.project() != nil && (e.DataType == dragTable || a.tableAt(e.X, e.Y) != "")
	}
	root.OnEvent = a.dropped
	return a.flow.Element.Grow(1).Fill()
}

// rerouteEdges moves the lines to whichever sides now face each other.
func (a *App) rerouteEdges() {
	nodes := a.flow.Nodes()
	edges := diagram.Edges(a.links, nodes)
	for i := range edges {
		edges[i].Selected = edges[i].ID == a.link
	}
	if err := a.flow.SetEdges(edges); err != nil {
		a.status.Set(err.Error())
	}
}

func (a *App) storePositions() {
	moved := map[string]diagram.Point{}
	for _, n := range a.flow.Nodes() {
		moved[n.ID] = diagram.Point{X: math.Round(n.Position.X), Y: math.Round(n.Position.Y)}
	}
	a.run("save layout", func() error { return a.session.Move(moved, true) })
}

// connect links two columns. People drag in either direction, so the column that
// is a primary or unique key is taken as the one being pointed at.
func (a *App) connect(c flow.Connection) {
	p := a.project()
	from, to := p.Table(c.Source), p.Table(c.Target)
	if from == nil || to == nil {
		return
	}
	fromKey, toKey := diagram.ColumnOf(c.SourceHandle), diagram.ColumnOf(c.TargetHandle)
	a1, b1 := from.Column(fromKey), to.Column(toKey)
	if a1 == nil || b1 == nil || from == to && fromKey == toKey {
		return
	}
	identifies := func(t *schema.Table, col *schema.Column) bool { return t.IsPrimary(col) || col.Unique }
	if identifies(from, a1) && !identifies(to, b1) {
		from, to, fromKey, toKey = to, from, toKey, fromKey
	}
	a.edit("link", func(w *schema.Workspace) error {
		return w.AddReference(schema.ReferenceSpec{Table: from.ID, Column: fromKey, RefTable: to.ID, RefColumn: toKey})
	})
}

// clickNode picks out the column under the pointer.
func (a *App) clickNode(n flow.Node) {
	column := ""
	if _, y, ok := a.within(n.ID); ok {
		if t := a.project().Table(n.ID); t != nil {
			if c := diagram.RowAt(t, y); c != nil {
				column = c.Key
			}
		}
	}
	a.selectColumn(n.ID, column)
}

// within gives the pointer's position inside a table, in canvas units.
func (a *App) within(id string) (x, y float64, ok bool) {
	b, ok := a.ui.Bounds(canvasID)
	if !ok {
		return 0, 0, false
	}
	r, ok := a.flow.NodeScreenRect(id)
	px, py := a.ui.PointerPosition()
	zoom := a.flow.Viewport().Zoom
	return (px - b.X - r.X) / zoom, (py - b.Y - r.Y) / zoom, ok
}

func (a *App) selectColumn(table, column string) {
	a.table, a.column, a.link = table, column, ""
	a.painter.Column, a.painter.Link = column, ""
	a.flow.SelectNodes([]string{table})
	a.flow.SelectEdges(nil)
	a.inspect()
}

// selected hears every change of selection on the canvas.
func (a *App) selected(nodes []flow.Node, edges []flow.Edge) {
	table, link := "", ""
	for _, n := range nodes {
		if n.Selected {
			table = n.ID
		}
	}
	for _, e := range edges {
		if e.Selected {
			link = e.ID
		}
	}
	if link != "" {
		table = ""
	}
	if table == a.table && link == a.link {
		return
	}
	a.table, a.link, a.column = table, link, ""
	a.painter.Column, a.painter.Link = "", link
	a.inspect()
}

// tableAt returns the table under a point of the window.
func (a *App) tableAt(x, y float64) string {
	b, ok := a.ui.Bounds(canvasID)
	if !ok {
		return ""
	}
	at := a.flow.ScreenToFlowPosition(flow.XYPosition{X: x - b.X, Y: y - b.Y})
	nodes := a.flow.Nodes()
	for i := len(nodes) - 1; i >= 0; i-- { // the last drawn is on top
		n := nodes[i]
		if at.X >= n.Position.X && at.X <= n.Position.X+n.Width && at.Y >= n.Position.Y && at.Y <= n.Position.Y+n.Height {
			return n.ID
		}
	}
	return ""
}

// dropped handles a palette item being dragged over the canvas and let go.
func (a *App) dropped(e fluidui.Event) {
	drag, ok := e.Value.(fluidui.DragEvent)
	if !ok {
		return
	}
	switch e.Type {
	case fluidui.DragOver, fluidui.DragEnter:
		a.painter.Drop = ""
		if drag.DataType == dragColumn {
			a.painter.Drop = a.tableAt(drag.X, drag.Y)
		}
	case fluidui.DragLeave:
		a.painter.Drop = ""
	case fluidui.Drop:
		a.painter.Drop = ""
		if drag.DataType == dragTable {
			b, _ := a.ui.Bounds(canvasID)
			at := a.flow.ScreenToFlowPosition(flow.XYPosition{X: drag.X - b.X, Y: drag.Y - b.Y})
			a.askForTable(&diagram.Point{X: at.X, Y: at.Y})
		} else if table := a.tableAt(drag.X, drag.Y); table != "" {
			kind, _ := drag.Data.(string)
			a.askForColumn(table, kind)
		}
	}
}
