package grid

import (
	"slices"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

func sample(rows int) *Grid {
	clock := int64(1000)
	g := New(func() int64 { clock += 100; return clock })
	g.SetColumns([]Column{{ID: "a", Title: "a", Width: 100}, {ID: "b", Title: "b", Width: 100, Link: true}, {ID: "c", Title: "c", Width: 400}})
	data := make([]Row, rows)
	for i := range data {
		data[i].Cells = make([]Cell, 3)
	}
	g.Layout(fluidui.ElementSize{Width: 346, Height: 302}) // 300 of columns and 10 rows in view
	g.SetRows(data)
	return g
}

func press(g *Grid, x, y float64, mods fluidui.Modifiers) {
	g.HandleEvent(fluidui.CustomElementContext{}, fluidui.CustomElementEvent{Kind: fluidui.CustomPointer,
		Pointer: fluidui.PointerEvent{Phase: fluidui.PointerPress, X: x, Y: y, Modifiers: mods}})
	g.HandleEvent(fluidui.CustomElementContext{}, fluidui.CustomElementEvent{Kind: fluidui.CustomPointer,
		Pointer: fluidui.PointerEvent{Phase: fluidui.PointerRelease, X: x, Y: y}})
}

func TestMoveAndScroll(t *testing.T) {
	g := sample(50)
	g.SetCurrent(49, 2)
	if b, _ := g.CellBounds(); b.Y < headerHeight || b.Y+b.H > 302 {
		t.Errorf("the last row is at %v, out of view", b)
	}
	g.key(fluidui.KeyHome, fluidui.Modifiers{Control: true})
	if g.row != 0 || g.col != 0 || g.x != 0 || g.y != 0 {
		t.Errorf("Ctrl+Home is at %d,%d scrolled %v,%v", g.row, g.col, g.x, g.y)
	}
	g.HandleEvent(fluidui.CustomElementContext{}, fluidui.CustomElementEvent{Kind: fluidui.CustomWheel, DeltaY: 1e6})
	if _, most := g.limits(); g.y != most {
		t.Errorf("the wheel went to %v, past %v", g.y, most)
	}
}

func TestClicks(t *testing.T) {
	g := sample(50)
	var sorted, typed []string
	followed := 0
	g.OnSort = func(c string, add bool) { sorted = append(sorted, c) }
	g.OnActivate = func(s string) { typed = append(typed, s) }
	g.OnFollow = func() { followed++ }
	row := func(i int) float64 { return headerHeight + (float64(i)+.5)*rowHeight }

	press(g, gutterWidth+150, 10, fluidui.Modifiers{})
	press(g, gutterWidth+50, row(2), fluidui.Modifiers{})
	press(g, gutterWidth+50, row(2), fluidui.Modifiers{}) // the second makes a double click
	press(g, gutterWidth+150, row(3), fluidui.Modifiers{Control: true})
	if !slices.Equal(sorted, []string{"b"}) || len(typed) != 1 || followed != 1 || g.row != 3 {
		t.Errorf("sorted %v, edited %v, followed %d, at row %d", sorted, typed, followed, g.row)
	}
	press(g, 10, row(1), fluidui.Modifiers{}) // a tick, then a cell of that row: not a double click
	press(g, gutterWidth+50, row(1), fluidui.Modifiers{})
	if len(typed) != 1 {
		t.Error("ticking a row and clicking it opened the editor")
	}
	press(g, 100, row(4), fluidui.Modifiers{Shift: true})
	if got := g.Marked(); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Errorf("ticked %v", got)
	}
	g.SetRows(g.Rows[:3])
	if got := g.Marked(); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("after losing rows, ticked %v", got)
	}
}

func TestResize(t *testing.T) {
	g := sample(1)
	g.HandleEvent(fluidui.CustomElementContext{}, fluidui.CustomElementEvent{Kind: fluidui.CustomPointer,
		Pointer: fluidui.PointerEvent{Phase: fluidui.PointerPress, X: gutterWidth + 101, Y: 10}})
	g.HandleEvent(fluidui.CustomElementContext{}, fluidui.CustomElementEvent{Kind: fluidui.CustomPointer,
		Pointer: fluidui.PointerEvent{Phase: fluidui.PointerMove, X: gutterWidth + 151, Y: 10}})
	if g.Columns[0].Width != 150 {
		t.Errorf("width is %v", g.Columns[0].Width)
	}
}
