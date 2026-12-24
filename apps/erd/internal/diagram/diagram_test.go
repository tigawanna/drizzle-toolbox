package diagram

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"
)

func shop(t *testing.T) *schema.Project {
	t.Helper()
	p, err := schema.Load("../../../../packages/drizzle-schema/testdata/shop", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTablesDoNotOverlap(t *testing.T) {
	nodes, _ := Build(shop(t), nil)
	if len(nodes) == 0 {
		t.Fatal("no nodes")
	}
	for i, a := range nodes {
		for _, b := range nodes[i+1:] {
			if a.Position.X < b.Position.X+b.Width && b.Position.X < a.Position.X+a.Width &&
				a.Position.Y < b.Position.Y+b.Height && b.Position.Y < a.Position.Y+a.Height {
				t.Errorf("%s overlaps %s", a.ID, b.ID)
			}
		}
	}
}

func TestEdgesFaceEachOther(t *testing.T) {
	p := shop(t)
	nodes, edges := Build(p, map[string]Point{"users": {X: 1000}, "orders": {X: 0}, "order_items": {X: 2000}})
	side := func(id string) byte {
		for _, e := range edges {
			if e.Source == "orders" && e.Target == "users" {
				return map[string]string{"from": e.SourceHandle, "to": e.TargetHandle}[id][0]
			}
		}
		t.Fatal("no edge from orders to users")
		return 0
	}
	if side("from") != 'R' || side("to") != 'L' {
		t.Fatalf("orders is left of users, but the line runs %c to %c", side("from"), side("to"))
	}
	for i := range nodes {
		if nodes[i].ID == "users" {
			nodes[i].Position = flow.XYPosition{X: -1000}
		}
	}
	edges = Edges(p.Links(), nodes)
	if side("from") != 'L' || side("to") != 'R' {
		t.Fatalf("after the move, the line runs %c to %c", side("from"), side("to"))
	}
}

func TestRowAt(t *testing.T) {
	users := shop(t).Table("users")
	if RowAt(users, 2) != nil {
		t.Error("the header is not a column")
	}
	_, height := Size(users)
	if c := RowAt(users, height-8); c == nil || c.Key != users.Columns[len(users.Columns)-1].Key {
		t.Errorf("the bottom row gave %v", c)
	}
}
