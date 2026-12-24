// Package grid is a table of data painted as one widget. FluidUI's own DataGrid
// sorts only the rows it holds and squeezes its columns to fit; here the database
// sorts, and a wide table scrolls sideways under a header that stays put.
package grid

import (
	"math"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// Column is one column's heading and look.
type Column struct {
	ID, Title, Type string
	Right           bool // numbers line up on the right
	Key, Link       bool // the primary key, or a foreign key
	Missing         bool // in the schema but not in the database
	Width           float64
}

// Cell is one value.
type Cell struct {
	Text   string
	Null   bool
	Hint   string // shown in place of an empty value, such as "default"
	Edited bool
}

// RowState marks rows with unsaved changes.
type RowState int

const (
	Clean RowState = iota
	Added
	Removed
)

// Row is one row.
type Row struct {
	Cells []Cell
	State RowState
}

// SortMark says how a column is sorted: its place among the sorted columns, from 1.
type SortMark struct {
	Order      int
	Descending bool
}

// Sizes at a text scale of 1.
const (
	rowHeight    = 27
	headerHeight = 32
	gutterWidth  = 46
	barWidth     = 10
	minWidth     = 56
	maxWidth     = 360
	padding      = 9
)

// Grid is the widget. All of it belongs to the UI thread.
type Grid struct {
	Columns []Column
	Rows    []Row
	Sorted  map[string]SortMark
	First   int    // the number of the first row, for pages after the first
	Empty   string // what to say with no rows
	Scale   func() float64

	OnSort     func(column string, add bool)
	OnMove     func()             // the current cell or the ticked rows changed
	OnActivate func(typed string) // edit the current cell, starting with typed if any
	OnKey      func(fluidui.Key, fluidui.Modifiers) bool
	OnFollow   func() // Ctrl-click on a foreign key
	OnScroll   func()

	row, col int // the current cell, or -1
	marked   map[int]bool
	anchor   int // where a shift-click range starts

	x, y          float64 // scroll offsets
	size          fluidui.ElementSize
	hover         int // the row under the pointer, or -1
	hoverHead     int
	drag          string // what the pointer holds: a column's edge or a scroll bar
	dragCol       int
	dragFrom      float64
	dragStart     float64
	fitted        map[fitKey]string
	clicks        int
	clickRow      int
	clickCol      int
	lastClickTime int64
	now           func() int64 // milliseconds, for telling a double click
}

type fitKey struct {
	text  string
	width float64
}

// New makes an empty grid.
func New(now func() int64) *Grid {
	return &Grid{row: -1, col: -1, hover: -1, hoverHead: -1, marked: map[int]bool{}, now: now, Scale: func() float64 { return 1 }}
}

// Element puts the grid in a widget tree.
func (g *Grid) Element(id string) fluidui.Element {
	label := "Rows"
	return fluidui.NewCustomElement(g, fluidui.CustomElementOptions{
		Focusable: true, KeepWheelAxis: true,
		Accessibility: &fluidui.AccessibilityOptions{
			Role: fluidui.AccessibilityTable, Label: &label,
			Description: "Arrow keys move between cells, Enter edits, Space ticks a row.",
		},
	}).ID(id)
}

// SetColumns replaces the columns and starts from the top left.
func (g *Grid) SetColumns(columns []Column) {
	g.Columns, g.Rows, g.x, g.y, g.row, g.col = columns, nil, 0, 0, -1, -1
	g.marked, g.fitted = map[int]bool{}, nil
}

// SetRows replaces the rows. Columns with no width yet are measured from them.
func (g *Grid) SetRows(rows []Row) {
	g.Rows, g.fitted = rows, nil
	for i := range g.Columns {
		c := &g.Columns[i]
		if c.Width > 0 {
			continue
		}
		longest := float64(len(c.Title)) + float64(len(c.Type))*.85 + 5
		for _, r := range rows[:min(len(rows), 60)] {
			longest = max(longest, float64(len([]rune(r.Cells[i].Text))))
		}
		c.Width = min(max(longest*7.2+2*padding, minWidth), maxWidth)
	}
	if g.row >= len(rows) {
		g.row = len(rows) - 1
	}
	if g.row < 0 && len(rows) > 0 && len(g.Columns) > 0 {
		g.row, g.col = 0, 0
	}
	for i := range g.marked {
		if i >= len(rows) {
			delete(g.marked, i)
		}
	}
	g.clamp()
}

// Current returns the current cell.
func (g *Grid) Current() (row, col int, ok bool) {
	return g.row, g.col, g.row >= 0 && g.row < len(g.Rows) && g.col >= 0 && g.col < len(g.Columns)
}

// SetCurrent moves to a cell and scrolls it into view.
func (g *Grid) SetCurrent(row, col int) {
	g.row = min(max(row, 0), len(g.Rows)-1)
	g.col = min(max(col, 0), len(g.Columns)-1)
	g.reveal()
	if g.OnMove != nil {
		g.OnMove()
	}
}

// Marked lists the ticked rows, or the current one if none are.
func (g *Grid) Marked() []int {
	var out []int
	for i := range g.Rows {
		if g.marked[i] {
			out = append(out, i)
		}
	}
	if len(out) == 0 && g.row >= 0 && g.row < len(g.Rows) {
		out = []int{g.row}
	}
	return out
}

// Ticked counts the ticked rows.
func (g *Grid) Ticked() int { return len(g.marked) }

// ClearMarks unticks every row.
func (g *Grid) ClearMarks() { g.marked = map[int]bool{} }

// Top goes back to the first row, for a new page.
func (g *Grid) Top() {
	g.y = 0
	if len(g.Rows) > 0 {
		g.row = 0
	}
	g.ClearMarks()
}

// CellBounds is where the current cell is, for placing an editor over it.
func (g *Grid) CellBounds() (fluidui.Rect, bool) {
	if _, _, ok := g.Current(); !ok {
		return fluidui.Rect{}, false
	}
	s := g.Scale()
	b := fluidui.Rect{X: g.gutter() + g.left(g.col) - g.x, Y: headerHeight*s + float64(g.row)*rowHeight*s - g.y, W: g.width(g.col), H: rowHeight * s}
	// Keep the editor inside a column that is only partly in view.
	if room := g.size.Width - b.X - 2; b.W > room && room > 60 {
		b.W = room
	}
	return b, true
}

// Geometry. Widths follow the text scale, as the text in them does.

func (g *Grid) gutter() float64        { return gutterWidth * g.Scale() }
func (g *Grid) width(col int) float64  { return g.Columns[col].Width * g.Scale() }
func (g *Grid) viewWidth() float64     { return max(0, g.size.Width-g.gutter()) }
func (g *Grid) viewHeight() float64    { return max(0, g.size.Height-headerHeight*g.Scale()) }
func (g *Grid) contentHeight() float64 { return float64(len(g.Rows)) * rowHeight * g.Scale() }
func (g *Grid) left(col int) (x float64) {
	for i := range min(col, len(g.Columns)) {
		x += g.width(i)
	}
	return x
}
func (g *Grid) contentWidth() float64 { return g.left(len(g.Columns)) }

// limits leaves room for a scroll bar after the last row and column.
func (g *Grid) limits() (x, y float64) {
	return max(0, g.contentWidth()+barWidth+4-g.viewWidth()), max(0, g.contentHeight()+barWidth+4-g.viewHeight())
}

func (g *Grid) clamp() {
	x, y := g.limits()
	g.x, g.y = min(max(g.x, 0), x), min(max(g.y, 0), y)
}

func (g *Grid) reveal() {
	if _, _, ok := g.Current(); !ok {
		return
	}
	h := rowHeight * g.Scale()
	top := float64(g.row) * h
	g.y = min(max(g.y, top+h-g.viewHeight()+barWidth), top)
	left := g.left(g.col)
	g.x = min(max(g.x, left+g.width(g.col)-g.viewWidth()+barWidth), left)
	g.clamp()
	g.scrolled()
}

func (g *Grid) scrolled() {
	if g.OnScroll != nil {
		g.OnScroll()
	}
}

func (g *Grid) rowAt(y float64) int {
	head := headerHeight * g.Scale()
	i := int(math.Floor((y - head + g.y) / (rowHeight * g.Scale())))
	if y < head || i < 0 || i >= len(g.Rows) {
		return -1
	}
	return i
}

func (g *Grid) colAt(x float64) int {
	at := x - g.gutter() + g.x
	if x < g.gutter() {
		return -1
	}
	for i := range g.Columns {
		if at -= g.width(i); at < 0 {
			return i
		}
	}
	return -1
}

// edgeAt finds the column whose right edge is under the pointer.
func (g *Grid) edgeAt(x float64) int {
	for i := range g.Columns {
		if at := g.gutter() + g.left(i+1) - g.x; math.Abs(x-at) < 5 && at > g.gutter() {
			return i
		}
	}
	return -1
}

// Measure, Layout, Paint and HandleEvent are what FluidUI asks of a widget.

func (g *Grid) Measure(fluidui.ElementConstraints) fluidui.ElementSize {
	return fluidui.ElementSize{Width: 200, Height: 120}
}

func (g *Grid) Layout(size fluidui.ElementSize) {
	g.size = size
	g.clamp()
}

func (g *Grid) HandleEvent(ui fluidui.CustomElementContext, e fluidui.CustomElementEvent) bool {
	switch e.Kind {
	case fluidui.CustomWheel:
		x, y := g.x, g.y
		if e.Modifiers.Shift && e.DeltaX == 0 {
			e.DeltaX, e.DeltaY = e.DeltaY, 0
		}
		g.x, g.y = g.x+e.DeltaX, g.y+e.DeltaY
		g.clamp()
		g.scrolled()
		return x != g.x || y != g.y
	case fluidui.CustomPointerLeave:
		g.hover, g.hoverHead = -1, -1
	case fluidui.CustomPointer:
		g.pointer(ui, e.Pointer)
	case fluidui.CustomKeyDown:
		return g.key(e.Key, e.Modifiers)
	case fluidui.CustomText:
		if text := strings.TrimSpace(e.Text); text != "" && !e.Modifiers.Control && !e.Modifiers.Meta && g.OnActivate != nil {
			g.OnActivate(e.Text) // typing on a cell replaces it, as in a spreadsheet
		}
	}
	return false
}

func (g *Grid) pointer(ui fluidui.CustomElementContext, p fluidui.PointerEvent) {
	s := g.Scale()
	switch p.Phase {
	case fluidui.PointerMove:
		if g.drag != "" {
			g.dragTo(p)
			return
		}
		g.hover, g.hoverHead = g.rowAt(p.Y), -1
		if p.Y < headerHeight*s {
			g.hoverHead = g.colAt(p.X)
		}
	case fluidui.PointerRelease, fluidui.PointerCancel:
		g.drag = ""
	case fluidui.PointerPress:
		ui.Focus()
		down, across := g.bars()
		switch {
		case down.W > 0 && p.X >= g.size.Width-barWidth && p.Y > headerHeight*s:
			g.hold("down", p.Y, g.y)
			return
		case across.W > 0 && p.Y >= g.size.Height-barWidth && p.X > g.gutter():
			g.hold("across", p.X, g.x)
			return
		}
		if p.Y < headerHeight*s {
			g.pressHeader(p)
			return
		}
		g.pressRow(p)
	}
}

func (g *Grid) hold(what string, from, start float64) {
	g.drag, g.dragFrom, g.dragStart = what, from, start
}

func (g *Grid) dragTo(p fluidui.PointerEvent) {
	switch g.drag {
	case "column":
		g.Columns[g.dragCol].Width = min(max(g.dragStart+(p.X-g.dragFrom)/g.Scale(), 36), 1200)
		g.fitted = nil
	case "down":
		g.y = g.dragStart + (p.Y-g.dragFrom)*(g.contentHeight()+barWidth+4)/g.viewHeight()
	case "across":
		g.x = g.dragStart + (p.X-g.dragFrom)*(g.contentWidth()+barWidth+4)/g.viewWidth()
	}
	g.clamp()
	g.scrolled()
}

func (g *Grid) pressHeader(p fluidui.PointerEvent) {
	if i := g.edgeAt(p.X); i >= 0 {
		g.dragCol = i
		g.hold("column", p.X, g.Columns[i].Width)
		return
	}
	if p.X < g.gutter() { // the corner ticks every row, or none
		all := len(g.marked) < len(g.Rows)
		g.ClearMarks()
		for i := range g.Rows {
			if all {
				g.marked[i] = true
			}
		}
		g.moved()
		return
	}
	if i := g.colAt(p.X); i >= 0 && g.OnSort != nil && !g.Columns[i].Missing {
		g.OnSort(g.Columns[i].ID, p.Modifiers.Shift)
	}
}

func (g *Grid) pressRow(p fluidui.PointerEvent) {
	row, col := g.rowAt(p.Y), g.colAt(p.X)
	if row < 0 {
		return
	}
	command := p.Modifiers.Control || p.Modifiers.Meta
	switch {
	case p.Modifiers.Shift:
		g.ClearMarks()
		for i := min(row, g.anchor); i <= max(row, g.anchor); i++ {
			g.marked[i] = true
		}
	case p.X < g.gutter():
		g.tick(row)
		g.anchor = row
	case command && col >= 0 && g.Columns[col].Link && g.OnFollow != nil:
		g.row, g.col = row, col
		g.OnFollow()
		return
	case command:
		g.tick(row)
	default:
		g.anchor = row
	}
	if col < 0 {
		col = max(g.col, 0)
	}
	now := g.now()
	double := g.clickRow == row && g.clickCol == col && now-g.lastClickTime < 400
	g.clickRow, g.clickCol, g.lastClickTime = row, col, now
	if p.X < g.gutter() { // ticking a row is not half of a double click on it
		g.lastClickTime = 0
	}
	g.row, g.col = row, col
	g.moved()
	if double && p.X >= g.gutter() && g.OnActivate != nil {
		g.lastClickTime = 0
		g.OnActivate("")
	}
}

func (g *Grid) tick(row int) {
	if g.marked[row] {
		delete(g.marked, row)
	} else {
		g.marked[row] = true
	}
}

func (g *Grid) moved() {
	if g.OnMove != nil {
		g.OnMove()
	}
}

func (g *Grid) key(key fluidui.Key, mods fluidui.Modifiers) bool {
	if g.OnKey != nil && g.OnKey(key, mods) {
		return true
	}
	if _, _, ok := g.Current(); !ok {
		return false
	}
	command := mods.Control || mods.Meta
	row, col := g.row, g.col
	page := max(1, int(g.viewHeight()/(rowHeight*g.Scale()))-1)
	switch key {
	case fluidui.KeyUp:
		row--
	case fluidui.KeyDown:
		row++
	case fluidui.KeyLeft:
		col--
	case fluidui.KeyRight:
		col++
	case fluidui.KeyPageUp:
		row -= page
	case fluidui.KeyPageDown:
		row += page
	case fluidui.KeyHome:
		col = 0
		if command {
			row = 0
		}
	case fluidui.KeyEnd:
		col = len(g.Columns) - 1
		if command {
			row = len(g.Rows) - 1
		}
	case fluidui.KeyEnter, fluidui.KeyF2:
		if g.OnActivate != nil {
			g.OnActivate("")
		}
		return true
	case fluidui.KeySpace:
		g.tick(g.row)
		g.moved()
		return true
	default:
		return false
	}
	g.SetCurrent(row, col)
	g.anchor = g.row
	return true
}
