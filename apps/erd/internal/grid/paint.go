package grid

import (
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
)

const (
	cellSize = 12.5
	headSize = 12
	typeSize = 11
)

// Paint draws the rows in view, then the header and the row numbers over them.
func (g *Grid) Paint(r *fluidui.Renderer, ctx fluidui.CustomPaintContext) {
	t, b, s := r.Theme, ctx.Bounds, g.Scale()
	r.Fill(b, 0, t.Background)
	head, h := headerHeight*s, rowHeight*s
	body := fluidui.Rect{X: b.X + g.gutter(), Y: b.Y + head, W: b.W - g.gutter(), H: b.H - head}

	first := max(0, int(g.y/h))
	last := min(len(g.Rows), int(math.Ceil((g.y+body.H)/h)))
	line := fade(t.Border, .55)
	r.Clip(fluidui.Rect{X: b.X, Y: body.Y, W: b.W, H: body.H}, 0, func() {
		for i := first; i < last; i++ {
			row := fluidui.Rect{X: b.X, Y: body.Y + float64(i)*h - g.y, W: b.W, H: h}
			if tint := g.rowTint(t, i); tint.A > 0 {
				r.Fill(row, 0, tint)
			}
			r.Fill(fluidui.Rect{X: b.X, Y: row.Y + h - 1, W: b.W, H: 1}, 0, line)
		}
	})
	r.Clip(body, 0, func() {
		x := body.X - g.x
		for c := range g.Columns {
			w := g.width(c)
			if x+w > body.X && x < body.X+body.W {
				for i := first; i < last; i++ {
					g.cell(r, i, c, fluidui.Rect{X: x, Y: body.Y + float64(i)*h - g.y, W: w, H: h}, ctx.State.Focused)
				}
				r.Fill(fluidui.Rect{X: x + w - 1, Y: body.Y, W: 1, H: min(body.H, g.contentHeight()-g.y)}, 0, line)
			}
			x += w
		}
	})
	if len(g.Rows) == 0 && g.Empty != "" {
		r.Text(body, g.Empty, 13, 400, t.MutedForeground, true)
	}
	g.numbers(r, b, first, last)
	g.header(r, b)
	down, across := g.bars()
	for name, bar := range map[string]fluidui.Rect{"down": down, "across": across} {
		if bar.W > 0 {
			strength := .28
			if g.drag == name {
				strength = .5
			}
			bar.X, bar.Y = bar.X+b.X, bar.Y+b.Y
			r.Fill(bar, 3, fade(t.Foreground, strength))
		}
	}
}

func (g *Grid) rowTint(t fluidui.Theme, i int) color.NRGBA {
	switch {
	case g.Rows[i].State == Removed:
		return fade(t.Destructive, .16)
	case g.marked[i]:
		return fade(t.Ring, .16)
	case g.Rows[i].State == Added:
		return fade(t.Chart[1], .16)
	case i == g.row:
		return fade(t.Foreground, .06)
	case i == g.hover:
		return fade(t.Foreground, .035)
	}
	return color.NRGBA{}
}

func (g *Grid) cell(r *fluidui.Renderer, i, c int, b fluidui.Rect, _ bool) {
	t, cell, column := r.Theme, g.Rows[i].Cells[c], g.Columns[c]
	if cell.Edited {
		r.Fill(b, 0, fade(t.Chart[2], .2))
	}
	text, ink := cell.Text, t.Foreground
	switch {
	case cell.Hint != "":
		text, ink = cell.Hint, fade(t.MutedForeground, .8)
	case cell.Null:
		text, ink = "null", fade(t.MutedForeground, .65)
	case column.Link:
		ink = t.Chart[0]
	}
	room := b.W - 2*padding
	text = g.fit(r, text, cellSize, room)
	x := b.X + padding
	if column.Right && !cell.Null {
		w, _ := r.Measure(text, cellSize, 400)
		x = b.X + b.W - padding - w
	}
	r.Text(fluidui.Rect{X: x, Y: b.Y, W: room + 4, H: b.H}, text, cellSize, 400, ink, false)
	if g.Rows[i].State == Removed {
		r.Fill(fluidui.Rect{X: b.X, Y: b.Y + b.H/2, W: b.W, H: 1}, 0, fade(t.Destructive, .7))
	}
	if i == g.row && c == g.col {
		r.Border(fluidui.Rect{X: b.X, Y: b.Y, W: b.W - 1, H: b.H - 1}, 2, 1.5, t.Ring)
	}
}

func (g *Grid) header(r *fluidui.Renderer, b fluidui.Rect) {
	t, s := r.Theme, g.Scale()
	h := headerHeight * s
	bar := fluidui.Rect{X: b.X, Y: b.Y, W: b.W, H: h}
	r.Fill(bar, 0, t.Card)
	r.Clip(fluidui.Rect{X: b.X + g.gutter(), Y: b.Y, W: b.W - g.gutter(), H: h}, 0, func() {
		x := b.X + g.gutter() - g.x
		for i, c := range g.Columns {
			w := g.width(i)
			box := fluidui.Rect{X: x, Y: b.Y, W: w, H: h}
			x += w
			if box.X > b.X+b.W || box.X+w < b.X {
				continue
			}
			if i == g.hoverHead && g.drag == "" {
				r.Fill(box, 0, fade(t.Foreground, .05))
			}
			left, room := box.X+padding, w-2*padding
			icon, ink := lucide.Invalid, t.MutedForeground
			switch {
			case c.Missing:
				icon, ink = lucide.TriangleAlert, t.Chart[2]
			case c.Key:
				icon, ink = lucide.KeyRound, t.Chart[3]
			case c.Link:
				icon, ink = lucide.Link2, t.Chart[0]
			}
			if icon != lucide.Invalid {
				// The error means icons cannot be drawn here, and the name still can.
				_ = r.DrawIcon(fluidui.Rect{X: left, Y: b.Y + (h-12*s)/2, W: 12 * s, H: 12 * s}, icon, fluidui.IconOptions{Color: ink})
				left, room = left+17*s, room-17*s
			}
			if mark, ok := g.Sorted[c.ID]; ok {
				arrow := lucide.ArrowUp
				if mark.Descending {
					arrow = lucide.ArrowDown
				}
				_ = r.DrawIcon(fluidui.Rect{X: box.X + w - padding - 12*s, Y: b.Y + (h-12*s)/2, W: 12 * s, H: 12 * s}, arrow, fluidui.IconOptions{Color: t.Primary})
				room -= 16 * s
				if len(g.Sorted) > 1 {
					r.Text(fluidui.Rect{X: box.X + w - padding - 19*s, Y: b.Y, W: 9 * s, H: h}, strconv.Itoa(mark.Order), 9.5, 600, t.Primary, false)
					room -= 8 * s
				}
			}
			title := g.fit(r, c.Title, headSize, room)
			r.Text(fluidui.Rect{X: left, Y: b.Y, W: room + 4, H: h}, title, headSize, 600, t.Foreground, false)
			used, _ := r.Measure(title, headSize, 600)
			if rest := room - used - 7*s; rest > 24*s {
				r.Text(fluidui.Rect{X: left + used + 7*s, Y: b.Y, W: rest + 4, H: h}, g.fit(r, c.Type, typeSize, rest), typeSize, 400, t.MutedForeground, false)
			}
			r.Fill(fluidui.Rect{X: box.X + w - 1, Y: b.Y + 7*s, W: 1, H: h - 14*s}, 0, t.Border)
		}
	})
	r.Fill(fluidui.Rect{X: b.X, Y: b.Y + h - 1, W: b.W, H: 1}, 0, t.Border)
}

// numbers draws the strip on the left: a row's number, or its tick.
func (g *Grid) numbers(r *fluidui.Renderer, b fluidui.Rect, first, last int) {
	t, s := r.Theme, g.Scale()
	h, w := rowHeight*s, g.gutter()
	top := b.Y + headerHeight*s
	r.Clip(fluidui.Rect{X: b.X, Y: top, W: w, H: b.H - headerHeight*s}, 0, func() {
		r.Fill(fluidui.Rect{X: b.X, Y: top, W: w, H: b.H}, 0, t.Card)
		for i := first; i < last; i++ {
			box := fluidui.Rect{X: b.X, Y: top + float64(i)*h - g.y, W: w, H: h}
			if tint := g.rowTint(t, i); tint.A > 0 {
				r.Fill(box, 0, tint)
			}
			if g.marked[i] || i == g.hover {
				side := 14 * s
				r.Checkbox(fluidui.Rect{X: box.X + (w-side)/2, Y: box.Y + (h-side)/2, W: side, H: side}, fluidui.State{Checked: g.marked[i]})
				continue
			}
			label := strconv.Itoa(g.First + i + 1)
			if g.Rows[i].State == Added {
				label = "new"
			}
			width, _ := r.Measure(label, 11, 400)
			r.Text(fluidui.Rect{X: box.X + w - width - 10, Y: box.Y, W: width + 4, H: h}, label, 11, 400, t.MutedForeground, false)
		}
	})
	r.Fill(fluidui.Rect{X: b.X + w - 1, Y: b.Y, W: 1, H: b.H}, 0, t.Border)
}

// bars returns the scroll bars' handles, empty when everything fits.
func (g *Grid) bars() (down, across fluidui.Rect) {
	limitX, limitY := g.limits()
	head := headerHeight * g.Scale()
	if view := g.viewHeight(); limitY > 0 && view > 0 {
		size := max(28, view*view/(view+limitY))
		down = fluidui.Rect{X: g.size.Width - barWidth + 2, Y: head + (view-size)*g.y/limitY, W: 6, H: size}
	}
	if view := g.viewWidth(); limitX > 0 && view > 0 {
		size := max(28, view*view/(view+limitX))
		across = fluidui.Rect{X: g.gutter() + (view-size)*g.x/limitX, Y: g.size.Height - barWidth + 2, W: size, H: 6}
	}
	return down, across
}

// fit cuts text to a width. Measuring is slow enough to be worth remembering.
func (g *Grid) fit(r *fluidui.Renderer, text string, size, width float64) string {
	key := fitKey{text, width + size*10_000}
	if cut, ok := g.fitted[key]; ok {
		return cut
	}
	runes := []rune(strings.Map(func(c rune) rune {
		if c == '\n' || c == '\r' || c == '\t' {
			return ' '
		}
		return c
	}, text[:min(len(text), 1200)]))
	cut := string(runes)
	if w, _ := r.Measure(cut, size, 400); w > width {
		low, high := 0, len(runes) // the longest cut that fits is somewhere between
		for low < high {
			middle := (low + high + 1) / 2
			if w, _ := r.Measure(string(runes[:middle])+"…", size, 400); w <= width {
				low = middle
			} else {
				high = middle - 1
			}
		}
		cut = string(runes[:low]) + "…"
	}
	if g.fitted == nil {
		g.fitted = map[fitKey]string{}
	}
	g.fitted[key] = cut
	return cut
}

func fade(c color.Color, alpha float64) color.NRGBA {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	n.A = uint8(float64(n.A) * alpha)
	return n
}
