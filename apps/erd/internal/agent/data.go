package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tigawanna/drizzle-toolbox/packages/database"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
)

type filterInput struct {
	Column string `json:"column" jsonschema:"the column's TypeScript key"`
	Op     string `json:"op" jsonschema:"one of: = != < <= > >= contains, starts with, one of, is null, is not null"`
	Value  string `json:"value,omitempty" jsonschema:"for one of, values separated by commas"`
}

type rowsInput struct {
	Table      string        `json:"table" jsonschema:"the table, as get_schema names it"`
	Filters    []filterInput `json:"filters,omitempty" jsonschema:"a row has to match all of them"`
	Sort       string        `json:"sort,omitempty" jsonschema:"a column's TypeScript key"`
	Descending bool          `json:"descending,omitempty"`
	Limit      int           `json:"limit,omitempty" jsonschema:"at most 200; left out, 20"`
	Offset     int           `json:"offset,omitempty"`
}

type queryInput struct {
	SQL string `json:"sql" jsonschema:"one statement that only reads, in the project's SQL dialect and with database names"`
}

const mostRows = 200

func (h *server) data() (session.Data, error) {
	data, err := h.session.Database()
	if err != nil || !data.Agents {
		return data, session.ErrAgentsMayNot
	}
	return data, nil
}

func (h *server) rows(in rowsInput) (string, error) {
	data, err := h.data()
	if err != nil {
		return "", err
	}
	workspace, err := h.session.Workspace()
	if err != nil {
		return "", err
	}
	table := workspace.Project().Table(in.Table)
	if table == nil {
		return "", fmt.Errorf("there is no table called %s", in.Table)
	}
	fields, missing, ok := data.Fields(table)
	if !ok {
		return "", fmt.Errorf("the database has no table %s yet: a migration has not run", in.Table)
	}
	name := func(key string) (string, error) {
		for _, f := range fields {
			if f.Column != nil && f.Column.Key == key || f.Live.Name == key {
				return f.Live.Name, nil
			}
		}
		return "", fmt.Errorf("%s has no column %s in the database", in.Table, key)
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	view := database.View{Table: session.TableOf(table), Key: session.KeyOf(table, fields), Limit: min(in.Limit, mostRows), Offset: max(in.Offset, 0)}
	for _, f := range fields {
		view.Columns = append(view.Columns, f.Live.Name)
	}
	signs := map[string]database.Op{"!=": database.NotEquals, "<=": database.AtMost, ">=": database.AtLeast}
	for _, f := range in.Filters {
		column, err := name(f.Column)
		if err != nil {
			return "", err
		}
		op := database.Op(f.Op)
		if sign, ok := signs[f.Op]; ok {
			op = sign
		}
		if !slices.Contains(database.Ops, op) {
			return "", fmt.Errorf("%q is not a filter", f.Op)
		}
		view.Filters = append(view.Filters, database.Filter{Column: column, Op: op, Value: f.Value})
	}
	if in.Sort != "" {
		column, err := name(in.Sort)
		if err != nil {
			return "", err
		}
		view.Sort = []database.Sort{{Column: column, Descending: in.Descending}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := data.DB.Rows(ctx, view)
	if err != nil {
		return "", err
	}
	text := tabbed(result)
	if len(missing) > 0 {
		text += "\nNot in the database yet: " + strings.Join(missing, ", ")
	}
	return text, nil
}

func (h *server) query(in queryInput) (string, error) {
	data, err := h.data()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := data.DB.Query(ctx, mostRows, in.SQL)
	if err != nil {
		return "", err
	}
	return tabbed(result), nil
}

// tabbed writes rows as tab-separated lines, with long values cut short.
func tabbed(r *database.Result) string {
	const longest = 300
	var b strings.Builder
	for i, c := range r.Columns {
		if i > 0 {
			b.WriteByte('\t')
		}
		b.WriteString(c.Name)
	}
	clean := strings.NewReplacer("\t", `\t`, "\n", `\n`, "\r", `\r`)
	for _, row := range r.Rows {
		b.WriteByte('\n')
		for i, v := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			text := clean.Replace(v.Text)
			if v.Null {
				text = "NULL"
			} else if runes := []rune(text); len(runes) > longest {
				text = fmt.Sprintf("%s… (%d characters)", string(runes[:longest]), len(runes))
			}
			b.WriteString(text)
		}
	}
	fmt.Fprintf(&b, "\n(%d rows", len(r.Rows))
	if r.More {
		b.WriteString(", and there are more")
	}
	b.WriteString(")")
	return b.String()
}
