package diagram

import (
	"cmp"
	"math"
	"slices"

	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"
)

const (
	columnGap = 110.0
	rowGap    = 36.0
	groupGap  = 120.0
)

type box struct {
	id            string
	x, y          float64
	width, height float64
}

// place gives every table a position. Stored ones win; new tables go to the right
// of what is already there, so nothing the user arranged moves.
func place(p *schema.Project, links []*schema.Link, stored map[string]Point) map[string]Point {
	out := make(map[string]Point, len(p.Tables))
	right, top := math.Inf(-1), math.Inf(1)
	for _, t := range p.Tables {
		if at, ok := stored[t.ID]; ok {
			width, _ := Size(t)
			out[t.ID] = at
			right, top = max(right, at.X+width), min(top, at.Y)
		}
	}
	if len(out) == 0 {
		return Arrange(p, links)
	}
	for _, t := range p.Tables {
		if _, ok := out[t.ID]; !ok {
			_, height := Size(t)
			out[t.ID] = Point{right + columnGap, top}
			top += height + rowGap
		}
	}
	return out
}

// Arrange lays out the whole schema. Tables that are linked are placed in layers,
// with the table holding a key to the left of the one it points at, and tall
// layers are folded so that a popular table does not make a column of forty.
// Tables with no links fill a block of their own underneath.
func Arrange(p *schema.Project, links []*schema.Link) map[string]Point {
	groups := connected(p, links)
	var clusters [][]box
	var loose []box
	for _, group := range groups {
		if len(group) == 1 {
			width, height := Size(group[0])
			loose = append(loose, box{id: group[0].ID, width: width, height: height})
			continue
		}
		clusters = append(clusters, layered(group, links))
	}
	if len(loose) > 0 {
		slices.SortStableFunc(loose, func(a, b box) int { return cmp.Compare(b.height, a.height) })
		clusters = append(clusters, fold(loose, rowTarget(loose)))
	}

	// Set the clusters out in rows, like words in a paragraph.
	area := 0.0
	for _, c := range clusters {
		w, h := bounds(c)
		area += (w + groupGap) * (h + groupGap)
	}
	limit := math.Sqrt(area * 1.7)
	out := make(map[string]Point, len(p.Tables))
	x, y, row := 0.0, 0.0, 0.0
	for _, c := range clusters {
		w, h := bounds(c)
		if x > 0 && x+w > limit {
			x, y, row = 0, y+row+groupGap, 0
		}
		for _, b := range c {
			out[b.id] = Point{math.Round(x + b.x), math.Round(y + b.y)}
		}
		x += w + groupGap
		row = max(row, h)
	}
	return out
}

// connected splits the tables into groups joined by links, biggest first.
func connected(p *schema.Project, links []*schema.Link) [][]*schema.Table {
	parent := map[string]string{}
	var find func(string) string
	find = func(id string) string {
		if up, ok := parent[id]; ok && up != id {
			parent[id] = find(up)
			return parent[id]
		}
		return id
	}
	for _, l := range links {
		if a, b := find(l.From), find(l.To); a != b {
			parent[a] = b
		}
	}
	index := map[string]int{}
	var groups [][]*schema.Table
	for _, t := range p.Tables {
		root := find(t.ID)
		i, ok := index[root]
		if !ok {
			i = len(groups)
			index[root] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], t)
	}
	slices.SortStableFunc(groups, func(a, b []*schema.Table) int { return cmp.Compare(len(b), len(a)) })
	return groups
}

// layered orders one group with the toolkit's layered layout, which works out the
// layers and an order with few crossings, then folds the tall layers.
func layered(tables []*schema.Table, links []*schema.Link) []box {
	size := map[string]box{}
	var nodes []flow.Node
	total := 0.0
	for _, t := range tables {
		width, height := Size(t)
		size[t.ID] = box{id: t.ID, width: width, height: height}
		nodes = append(nodes, flow.Node{ID: t.ID, Width: width, Height: height})
		total += (width + columnGap) * (height + rowGap)
	}
	var edges []flow.Edge
	for _, l := range links {
		_, a := size[l.From]
		_, b := size[l.To]
		if a && b && l.From != l.To {
			edges = append(edges, flow.Edge{ID: l.ID, Source: l.From, Target: l.To})
		}
	}
	result := flow.Layout(nodes, edges, flow.LayoutOptions{Direction: flow.LayoutLeftToRight})

	target := math.Sqrt(total / 1.7)
	var out []box
	x := 0.0
	tallest := 0.0
	var layers [][]box
	for _, layer := range result.Layers {
		var boxes []box
		for _, id := range layer {
			boxes = append(boxes, size[id])
		}
		boxes = fold(boxes, target)
		_, h := bounds(boxes)
		tallest = max(tallest, h)
		layers = append(layers, boxes)
	}
	for _, boxes := range layers {
		w, h := bounds(boxes)
		for _, b := range boxes {
			b.x += x
			b.y += (tallest - h) / 2
			out = append(out, b)
		}
		x += w + columnGap
	}
	return out
}

func rowTarget(boxes []box) float64 {
	area, tallest := 0.0, 0.0
	for _, b := range boxes {
		area += (b.width + rowGap) * (b.height + rowGap)
		tallest = max(tallest, b.height)
	}
	return max(tallest, math.Sqrt(area/2.2))
}

// fold stacks boxes into columns no taller than target.
func fold(boxes []box, target float64) []box {
	out := make([]box, 0, len(boxes))
	x, y, width := 0.0, 0.0, 0.0
	for _, b := range boxes {
		if y > 0 && y+b.height > target {
			x, y, width = x+width+columnGap*.6, 0, 0
		}
		b.x, b.y = x, y
		out = append(out, b)
		y += b.height + rowGap
		width = max(width, b.width)
	}
	return out
}

func bounds(boxes []box) (width, height float64) {
	for _, b := range boxes {
		width, height = max(width, b.x+b.width), max(height, b.y+b.height)
	}
	return width, height
}
