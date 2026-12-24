// Package diagram turns a Drizzle schema into the boxes and lines on the canvas:
// how big each table is, where it goes, and which side of it a line leaves from.
package diagram

import (
	"hash/fnv"
	"math"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"
)

// Sizes of a table box, in canvas units.
const (
	HeaderHeight = 38.0
	RowHeight    = 25.0
	footHeight   = 7.0
	minWidth     = 210.0
	maxWidth     = 360.0
)

// Point is a table's top left corner on the canvas.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Node is what a box needs to draw itself. It travels in flow.Node's Data field.
type Node struct {
	Table *schema.Table
	Color int               // which of the theme's chart colours marks its file
	Keys  map[string]string // column key to "pk", "fk" or "pk fk"
	Ends  []End
}

// End is where a line meets a table, drawn as a crow's foot or a bar.
type End struct {
	Row      int
	Left     bool
	Many     bool
	Optional bool
	Soft     bool
	Link     string
}

// Size returns the box a table needs.
func Size(t *schema.Table) (width, height float64) {
	// Widths are estimated from character counts: the canvas has to know them
	// before there is a renderer to measure with.
	const letter, small = 7.9, 7.1
	width = float64(len(t.Name))*8.2 + 78
	for _, c := range t.Columns {
		width = max(width, 34+float64(len(c.Key))*letter+22+float64(len(c.Type)+1)*small+14)
	}
	return math.Round(min(max(width, minWidth), maxWidth)), HeaderHeight + float64(len(t.Columns))*RowHeight + footHeight
}

// RowAt returns the column under a point measured from a table's corner.
func RowAt(t *schema.Table, y float64) *schema.Column {
	row := int(math.Floor((y - HeaderHeight) / RowHeight))
	if y < HeaderHeight || row >= len(t.Columns) {
		return nil
	}
	return t.Columns[row]
}

// Handle names. Each column can be dragged from either side, and a line can end
// on either side of it. The receiving handles cannot be dragged, which leaves one
// handle to grab at each spot.
func handleID(column string, left, target bool) string {
	side, role := "R", "s"
	if left {
		side = "L"
	}
	if target {
		role = "t"
	}
	return side + role + ":" + column
}

// ColumnOf returns the column a handle belongs to.
func ColumnOf(handle string) string {
	_, column, _ := strings.Cut(handle, ":")
	return column
}

func handles(t *schema.Table, height float64) []flow.Handle {
	out := make([]flow.Handle, 0, len(t.Columns)*4)
	for i, c := range t.Columns {
		y := rowCentre(i) / height
		for _, left := range []bool{true, false} {
			x, side := 1.0, flow.PositionRight
			if left {
				x, side = 0, flow.PositionLeft
			}
			out = append(out,
				flow.Handle{ID: handleID(c.Key, left, false), Type: flow.HandleSource, Position: side, X: x, Y: y},
				flow.Handle{ID: handleID(c.Key, left, true), Type: flow.HandleTarget, Position: side, X: x, Y: y, Connectable: flow.Enabled(false)})
		}
	}
	return out
}

func rowCentre(i int) float64 { return HeaderHeight + (float64(i)+.5)*RowHeight }

// Build makes the canvas for a project. Tables with no stored position are placed
// by Arrange when none has one, and beside the rest otherwise.
func Build(p *schema.Project, positions map[string]Point) ([]flow.Node, []flow.Edge) {
	links := p.Links()
	foreign := map[string]bool{}
	for _, l := range links {
		for _, c := range l.Columns {
			foreign[l.From+"\x00"+c] = true
		}
	}
	placed := place(p, links, positions)
	nodes := make([]flow.Node, 0, len(p.Tables))
	for _, t := range p.Tables {
		width, height := Size(t)
		data := &Node{Table: t, Color: colorOf(t.File), Keys: map[string]string{}}
		for _, c := range t.Columns {
			var marks []string
			if t.IsPrimary(c) {
				marks = append(marks, "pk")
			}
			if foreign[t.ID+"\x00"+c.Key] {
				marks = append(marks, "fk")
			}
			data.Keys[c.Key] = strings.Join(marks, " ")
		}
		at := placed[t.ID]
		nodes = append(nodes, flow.Node{
			ID: t.ID, Type: "table", Position: flow.XYPosition{X: at.X, Y: at.Y},
			Width: width, Height: height, Data: data, Handles: handles(t, height),
			Deletable: flow.Enabled(false), // removing a table edits source, so it goes through the inspector
		})
	}
	return nodes, Edges(links, nodes)
}

// colorOf gives tables from the same file the same colour.
func colorOf(file string) int {
	h := fnv.New32a()
	h.Write([]byte(file))
	return int(h.Sum32() % 5)
}

// Edges draws the links, each leaving from the sides that face each other, and
// records on every node where lines arrive. It runs again as tables are dragged.
func Edges(links []*schema.Link, nodes []flow.Node) []flow.Edge {
	byID := make(map[string]*flow.Node, len(nodes))
	for i := range nodes {
		byID[nodes[i].ID] = &nodes[i]
		nodes[i].Data.(*Node).Ends = nil
	}
	edges := make([]flow.Edge, 0, len(links))
	for _, l := range links {
		from, to := byID[l.From], byID[l.To]
		if from == nil || to == nil {
			continue
		}
		fromLeft, toLeft := sides(from, to)
		a, b := from.Data.(*Node), to.Data.(*Node)
		column, target := l.Columns[0], l.Targets[0]
		a.Ends = append(a.Ends, End{Row: rowOf(a.Table, column), Left: fromLeft, Many: !l.OneToOne, Optional: true, Soft: l.Soft, Link: l.ID})
		b.Ends = append(b.Ends, End{Row: rowOf(b.Table, target), Left: toLeft, Optional: l.Optional, Soft: l.Soft, Link: l.ID})
		edge := flow.Edge{
			ID: l.ID, Source: l.From, Target: l.To, Type: flow.EdgeDefault, Data: l,
			SourceHandle: handleID(column, fromLeft, false), TargetHandle: handleID(target, toLeft, true),
			Deletable: flow.Enabled(false),
		}
		if l.Soft {
			edge.Style.Dash = []float64{5, 4}
		}
		edges = append(edges, edge)
	}
	return edges
}

// sides picks which side of each table a line uses.
func sides(from, to *flow.Node) (fromLeft, toLeft bool) {
	const gap = 40
	switch {
	case from.ID == to.ID:
		return false, false // loops out and back on the right
	case to.Position.X >= from.Position.X+from.Width+gap:
		return false, true
	case from.Position.X >= to.Position.X+to.Width+gap:
		return true, false
	}
	// They overlap from above, so go around whichever side is closer to level.
	left := math.Abs(from.Position.X - to.Position.X)
	right := math.Abs(from.Position.X + from.Width - to.Position.X - to.Width)
	return left <= right, left <= right
}

func rowOf(t *schema.Table, key string) int {
	return max(0, slices.IndexFunc(t.Columns, func(c *schema.Column) bool { return c.Key == key }))
}
