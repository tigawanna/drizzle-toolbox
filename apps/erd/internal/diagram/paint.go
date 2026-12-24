package diagram

import (
	"image/color"
	"math"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
)

// Painter draws tables on the canvas. It belongs to the UI thread, and its fields
// say what to emphasise in the next frame.
type Painter struct {
	Column   string // the selected column, in the selected table
	Link     string // the selected line
	Drop     string // the table a dragged type is over
	Search   func(table, column string) bool
	widths   map[string]float64
	measured *fluidui.Renderer
}

// width measures text once, at about the size it is read at. Text scales with the zoom, so one
// measurement serves every zoom level.
func (p *Painter) width(r *fluidui.Renderer, text string, weight int) float64 {
	if p.widths == nil || p.measured != r {
		p.widths, p.measured = map[string]float64{}, r
	}
	key := string(rune(weight)) + text
	w, ok := p.widths[key]
	if !ok {
		w, _ = r.Measure(text, 12, weight)
		w /= 12
		p.widths[key] = w
	}
	return w
}

// snap rounds a text size down to a half pixel. The toolkit keeps a picture of every
// letter at every size it has drawn, so following a zoom exactly would mean new
// pictures of everything on each frame.
func snap(size float64) float64 { return max(1, math.Floor(size*2)/2) }

// text draws a label at the given size, cut short with an ellipsis if it is too wide.
func (p *Painter) text(r *fluidui.Renderer, b fluidui.Rect, label string, size float64, weight int, ink color.Color) {
	size = snap(size)
	if room := b.W / size; p.width(r, label, weight) > room {
		runes := []rune(label)
		for len(runes) > 1 && p.width(r, string(runes)+"…", weight) > room {
			runes = runes[:len(runes)-1]
		}
		label = string(runes) + "…"
	}
	r.Text(b, label, size, weight, ink, false)
}

func fade(c color.NRGBA, amount float64) color.NRGBA {
	c.A = uint8(float64(c.A) * amount)
	return c
}

// readableBelow is the zoom under which rows would be too small to read, so only
// the table's name is drawn, at a size that still is.
const readableBelow = .42

// Paint draws one table. The canvas calls it for each table in view.
func (p *Painter) Paint(r *fluidui.Renderer, node flow.Node, b fluidui.Rect, view fluidui.FlowNodeView) {
	data, ok := node.Data.(*Node)
	if !ok {
		return
	}
	z := view.Zoom
	theme := r.Theme
	accent := theme.Chart[data.Color]
	radius := 9 * z

	if view.Dragging || view.Selected {
		r.Shadow(b, radius, 22*z, fade(color.NRGBA{A: 255}, .35))
	} else if z >= readableBelow {
		r.Shadow(b, radius, 9*z, fade(color.NRGBA{A: 255}, .16))
	}
	r.Fill(b, radius, theme.Card)

	header := fluidui.Rect{X: b.X, Y: b.Y, W: b.W, H: HeaderHeight * z}
	r.Clip(b, radius, func() {
		r.Fill(header, 0, fade(accent, .16))
		r.Fill(fluidui.Rect{X: b.X, Y: b.Y, W: b.W, H: 3 * z}, 0, accent)
	})

	if z < readableBelow {
		p.nameOnly(r, data.Table.Name, b, min(max(13*z, 10.5), b.H*.5), theme.CardForeground)
	} else {
		p.rows(r, data, b, header, view)
	}

	switch {
	case p.Drop == node.ID || view.Target:
		r.Border(b, radius, max(2, 2.5*z), theme.Primary)
	case view.Selected:
		r.Border(b, radius, max(1.5, 2*z), theme.Ring)
	case view.Hovered:
		r.Border(b, radius, 1, fade(theme.Foreground, .4))
	default:
		r.Border(b, radius, 1, theme.Border)
	}
	if z >= .22 {
		p.ends(r, data, b, z)
	}
}

// nameOnly fills a small table with its name, broken over lines at underscores.
func (p *Painter) nameOnly(r *fluidui.Renderer, name string, b fluidui.Rect, size float64, ink color.Color) {
	room, height := (b.W-10)/size, size*1.2
	lines := []string{""}
	for _, word := range strings.SplitAfter(name, "_") {
		last := &lines[len(lines)-1]
		if *last == "" || p.width(r, *last+word, 650) <= room {
			*last += word
		} else {
			lines = append(lines, word)
		}
	}
	if most := max(1, int((b.H-6)/height)); len(lines) > most { // the rest joins the last line, to be cut there
		lines = append(lines[:most-1:most-1], strings.Join(lines[most-1:], ""))
	}
	top := b.Y + (b.H-height*float64(len(lines)))/2
	for i, line := range lines {
		p.text(r, fluidui.Rect{X: b.X + 5, Y: top + float64(i)*height, W: b.W - 10, H: height}, line, size, 650, ink)
	}
}

func (p *Painter) rows(r *fluidui.Renderer, data *Node, b, header fluidui.Rect, view fluidui.FlowNodeView) {
	z, theme, t := view.Zoom, r.Theme, data.Table
	name := fluidui.Rect{X: header.X + 12*z, Y: header.Y + 3*z, W: header.W - 24*z, H: header.H - 3*z}
	if t.Schema != "" {
		prefix := t.Schema + "."
		p.text(r, name, prefix, 13.5*z, 500, theme.MutedForeground)
		shift := p.width(r, prefix, 500) * snap(13.5*z)
		name.X, name.W = name.X+shift, name.W-shift
	}
	p.text(r, name, t.Name, 13.5*z, 700, theme.CardForeground)

	for i, c := range t.Columns {
		row := fluidui.Rect{X: b.X, Y: b.Y + (HeaderHeight+float64(i)*RowHeight)*z, W: b.W, H: RowHeight * z}
		if view.Selected && p.Column == c.Key {
			r.Fill(fluidui.Rect{X: row.X + 4*z, Y: row.Y + z, W: row.W - 8*z, H: row.H - 2*z}, 5*z, fade(theme.Ring, .2))
		}
		if p.Search != nil && p.Search(t.ID, c.Key) {
			r.Fill(row, 0, fade(theme.Chart[2], .25))
		}
		marks := data.Keys[c.Key]
		icon, ink := lucide.Invalid, theme.MutedForeground
		switch {
		case marks == "pk" || marks == "pk fk":
			icon, ink = lucide.KeyRound, theme.Chart[3]
		case marks == "fk":
			icon, ink = lucide.Link2, theme.Primary
		}
		if icon != lucide.Invalid {
			spot := fluidui.Rect{X: row.X + 11*z, Y: row.Y + (row.H-12*z)/2, W: 12 * z, H: 12 * z}
			// A machine with no icon support still gets a mark, only a plainer one.
			if err := r.DrawIcon(spot, icon, fluidui.IconOptions{Color: ink}); err != nil {
				r.Fill(spot.Inset(3*z), 3*z, ink)
			}
		}

		kind := c.Type
		if !c.NotNull && marks != "pk" {
			kind += "?"
		}
		const typeSize, nameSize = 11.5, 12.5
		typeWidth := min(p.width(r, kind, 400)*snap(typeSize*z)+2*z, row.W*.5)
		p.text(r, fluidui.Rect{X: row.X + row.W - typeWidth - 11*z, Y: row.Y, W: typeWidth, H: row.H}, kind, typeSize*z, 400, theme.MutedForeground)
		weight := 450
		if marks == "pk" || marks == "pk fk" {
			weight = 650
		}
		p.text(r, fluidui.Rect{X: row.X + 30*z, Y: row.Y, W: row.W - typeWidth - 49*z, H: row.H}, c.Key, nameSize*z, weight, theme.CardForeground)

		if view.Hovered || view.Connecting {
			for _, x := range []float64{b.X, b.X + b.W} {
				dot := fluidui.Rect{X: x - 3.5*z, Y: row.Y + row.H/2 - 3.5*z, W: 7 * z, H: 7 * z}
				r.Fill(dot, 3.5*z, theme.Background)
				r.Border(dot, 3.5*z, max(1, 1.4*z), theme.Primary)
			}
		}
	}
}

// ends draws the crow's feet. The canvas can only end a line with an arrow, so
// each table draws the ends that touch it, just outside its edge:
//
//	three toes   many rows can hold this key
//	one bar      exactly one row
//	a circle     there may be none
func (p *Painter) ends(r *fluidui.Renderer, data *Node, b fluidui.Rect, z float64) {
	theme := r.Theme
	for _, e := range data.Ends {
		y := b.Y + rowCentre(e.Row)*z
		x, out := b.X+b.W, z
		if e.Left {
			x, out = b.X, -z
		}
		ink := LineColor(theme)
		if e.Link == p.Link {
			ink = theme.Ring
		}
		stroke := max(1, 1.5*z)
		line := func(x1, y1, x2, y2 float64) { r.Stroke([][2]float64{{x1, y1}, {x2, y2}}, stroke, ink) }
		next := 11.0
		if e.Many {
			line(x+out*11, y, x, y-6*z)
			line(x+out*11, y, x, y+6*z)
		} else {
			line(x+out*6, y-5.5*z, x+out*6, y+5.5*z)
			next = 8
		}
		if e.Optional {
			circle := fluidui.Rect{X: x + out*(next+4) - 3.5*z, Y: y - 3.5*z, W: 7 * z, H: 7 * z}
			r.Fill(circle, 3.5*z, theme.Background)
			r.Border(circle, 3.5*z, stroke, ink)
		} else {
			line(x+out*(next+3), y-5.5*z, x+out*(next+3), y+5.5*z)
		}
	}
}

// LineColor is the colour of the links.
func LineColor(theme fluidui.Theme) color.NRGBA {
	return theme.MutedForeground
}
