package database

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Table names a table. Schema is empty for the default one.
type Table struct{ Schema, Name string }

// Op compares a column with a filter's value.
type Op string

// The filters, in the order to offer them.
const (
	Equals     Op = "="
	NotEquals  Op = "≠"
	Contains   Op = "contains"
	StartsWith Op = "starts with"
	Less       Op = "<"
	AtMost     Op = "≤"
	Greater    Op = ">"
	AtLeast    Op = "≥"
	OneOf      Op = "one of" // values separated by commas
	IsNull     Op = "is null"
	NotNull    Op = "is not null"
)

// Ops lists every filter.
var Ops = []Op{Equals, NotEquals, Contains, StartsWith, Less, AtMost, Greater, AtLeast, OneOf, IsNull, NotNull}

// Filter keeps the rows that match. A row must match all of them.
type Filter struct {
	Column string
	Op     Op
	Value  string
}

// Sort orders rows by a column.
type Sort struct {
	Column     string
	Descending bool
}

// View is which rows of a table to read.
type View struct {
	Table   Table
	Columns []string
	Key     []string // the primary key, which breaks ties so that pages never overlap
	Filters []Filter
	Sort    []Sort
	Limit   int
	Offset  int
}

// Cell is a column and its value. A nil Value is NULL.
type Cell struct {
	Column string
	Value  *string
}

// ChangeKind is what a Change does.
type ChangeKind string

const (
	Insert ChangeKind = "insert"
	Update ChangeKind = "update"
	Delete ChangeKind = "delete"
)

// Change is a change to one row.
type Change struct {
	Kind  ChangeKind
	Table Table
	Key   []Cell // which row, for an update or a delete
	Set   []Cell // the new values. An insert leaves out what should get its default.
}

// statement builds SQL whose values are all parameters, never part of the text.
type statement struct {
	family string
	text   strings.Builder
	args   []any
}

func (s *statement) add(parts ...string) {
	for _, p := range parts {
		s.text.WriteString(p)
	}
}

// bind adds a value and returns the placeholder for it.
func (s *statement) bind(value any) string {
	s.args = append(s.args, value)
	if s.family == "postgres" {
		return "$" + strconv.Itoa(len(s.args))
	}
	return "?"
}

func (s *statement) name(name string) string {
	quote := `"`
	if s.family == "mysql" {
		quote = "`"
	}
	return quote + strings.ReplaceAll(name, quote, quote+quote) + quote
}

func (s *statement) table(t Table) string {
	if t.Schema != "" {
		return s.name(t.Schema) + "." + s.name(t.Name)
	}
	return s.name(t.Name)
}

func (s *statement) where(filters []Filter) error {
	for i, f := range filters {
		if i == 0 {
			s.add(" where ")
		} else {
			s.add(" and ")
		}
		column := s.name(f.Column)
		switch f.Op {
		case IsNull:
			s.add(column, " is null")
		case NotNull:
			s.add(column, " is not null")
		case Contains, StartsWith:
			like := " like "
			switch s.family {
			case "postgres":
				column, like = column+"::text", " ilike "
			case "mysql":
				column = "cast(" + column + " as char)"
			}
			// "!" escapes the wildcards; a backslash means different things in each database.
			pattern := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(f.Value) + "%"
			if f.Op == Contains {
				pattern = "%" + pattern
			}
			s.add(column, like, s.bind(pattern), " escape '!'")
		case OneOf:
			s.add(column, " in (")
			for i, value := range strings.Split(f.Value, ",") {
				if i > 0 {
					s.add(", ")
				}
				s.add(s.bind(strings.TrimSpace(value)))
			}
			s.add(")")
		default:
			sign := map[Op]string{Equals: "=", NotEquals: "<>", Less: "<", AtMost: "<=", Greater: ">", AtLeast: ">="}[f.Op]
			if sign == "" {
				return fmt.Errorf("%q is not a filter", f.Op)
			}
			s.add(column, " ", sign, " ", s.bind(f.Value))
		}
	}
	return nil
}

// Rows reads one page of a table.
func (db *DB) Rows(ctx context.Context, v View) (*Result, error) {
	s := &statement{family: db.Family}
	s.add("select ")
	for i, c := range v.Columns {
		if i > 0 {
			s.add(", ")
		}
		s.add(s.name(c))
	}
	s.add(" from ", s.table(v.Table))
	if err := s.where(v.Filters); err != nil {
		return nil, err
	}
	sorted := map[string]bool{}
	order := v.Sort
	for _, key := range v.Key {
		order = append(order[:len(order):len(order)], Sort{Column: key})
	}
	for _, o := range order {
		if sorted[o.Column] {
			continue
		}
		if len(sorted) == 0 {
			s.add(" order by ")
		} else {
			s.add(", ")
		}
		sorted[o.Column] = true
		s.add(s.name(o.Column))
		if o.Descending {
			s.add(" desc")
		}
	}
	// One more than asked for tells whether there is a next page.
	s.add(fmt.Sprintf(" limit %d offset %d", v.Limit+1, v.Offset))
	return db.engine.query(ctx, true, v.Limit, s.text.String(), s.args...)
}

// Count returns how many rows match.
func (db *DB) Count(ctx context.Context, table Table, filters []Filter) (int64, error) {
	s := &statement{family: db.Family}
	s.add("select count(*) from ", s.table(table))
	if err := s.where(filters); err != nil {
		return 0, err
	}
	result, err := db.engine.query(ctx, true, 1, s.text.String(), s.args...)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(result.Rows[0][0].Text, 10, 64)
}

// Tables describes the tables and views that really exist, which can differ
// from the schema when a migration has not run.
func (db *DB) Tables(ctx context.Context) (map[Table][]Column, error) {
	sql := map[string]string{
		"postgres": `select case when n.nspname = current_schema() then '' else n.nspname end, c.relname, a.attname, format_type(a.atttypid, a.atttypmod),
			a.attnotnull, a.atthasdef or a.attidentity <> ''
			from pg_attribute a join pg_class c on c.oid = a.attrelid join pg_namespace n on n.oid = c.relnamespace
			where c.relkind in ('r', 'p', 'v', 'm', 'f') and a.attnum > 0 and not a.attisdropped
			and n.nspname not in ('pg_catalog', 'information_schema', 'pg_toast') order by 1, 2, a.attnum`,
		"mysql": `select case when table_schema = database() then '' else table_schema end, table_name, column_name, column_type,
			is_nullable = 'NO', column_default is not null or extra like '%auto_increment%' or extra like '%DEFAULT_GENERATED%'
			from information_schema.columns where table_schema not in ('mysql', 'sys', 'information_schema', 'performance_schema')
			order by 1, 2, ordinal_position`,
		"sqlite": `select '', m.name, p.name, lower(p.type), p."notnull", p.dflt_value is not null or p.pk = 1 and lower(p.type) = 'integer'
			from sqlite_master m, pragma_table_info(m.name) p
			where m.type in ('table', 'view') and m.name not like 'sqlite!_%' escape '!' order by m.name, p.cid`,
	}[db.Family]
	result, err := db.engine.query(ctx, true, 100_000, sql)
	if err != nil {
		return nil, err
	}
	out := map[Table][]Column{}
	for _, r := range result.Rows {
		at := Table{r[0].Text, r[1].Text}
		yes := func(v Value) bool { return v.Text == "t" || v.Text == "1" } // Postgres says t, the others 1
		out[at] = append(out[at], Column{Name: r[2].Text, Type: r[3].Text, NotNull: yes(r[4]), Default: yes(r[5])})
	}
	return out, nil
}

// ErrRowGone means an update or delete did not find its row.
var ErrRowGone = errors.New("a row was changed or deleted by someone else since it was read, so nothing was saved. Refresh and try again")

// Apply makes every change in one transaction: all of them, or none.
func (db *DB) Apply(ctx context.Context, changes []Change) error {
	return db.engine.transact(ctx, func(exec func(string, ...any) (int64, error)) error {
		for _, c := range changes {
			sql, args, err := c.sql(db.Family)
			if err != nil {
				return err
			}
			n, err := exec(sql, args...)
			if err != nil {
				return fmt.Errorf("could not %s a row of %s: %w", c.Kind, c.Table.Name, err)
			}
			if n != 1 { // the key matched nothing, or was not really a key
				return ErrRowGone
			}
		}
		return nil
	})
}

func (c Change) sql(family string) (string, []any, error) {
	s := &statement{family: family}
	value := func(cell Cell) string {
		if cell.Value == nil {
			return "null"
		}
		return s.bind(*cell.Value)
	}
	if c.Kind != Insert && len(c.Key) == 0 {
		return "", nil, fmt.Errorf("%s has no primary key, so one row cannot be told from another", c.Table.Name)
	}
	switch c.Kind {
	case Insert:
		s.add("insert into ", s.table(c.Table))
		switch {
		case len(c.Set) == 0 && family == "mysql":
			s.add(" () values ()")
			return s.text.String(), nil, nil
		case len(c.Set) == 0:
			s.add(" default values")
			return s.text.String(), nil, nil
		}
		var names, values []string
		for _, cell := range c.Set {
			names, values = append(names, s.name(cell.Column)), append(values, value(cell))
		}
		s.add(" (", strings.Join(names, ", "), ") values (", strings.Join(values, ", "), ")")
		return s.text.String(), s.args, nil
	case Update:
		var set []string
		for _, cell := range c.Set {
			set = append(set, s.name(cell.Column)+" = "+value(cell))
		}
		if len(set) == 0 {
			return "", nil, errors.New("there is nothing to update")
		}
		s.add("update ", s.table(c.Table), " set ", strings.Join(set, ", "))
	case Delete:
		s.add("delete from ", s.table(c.Table))
	default:
		return "", nil, fmt.Errorf("%q is not a change", c.Kind)
	}
	for i, cell := range c.Key {
		if cell.Value == nil {
			return "", nil, fmt.Errorf("a row of %s has no key", c.Table.Name)
		}
		s.add(map[bool]string{true: " where ", false: " and "}[i == 0], s.name(cell.Column), " = ", s.bind(*cell.Value))
	}
	return s.text.String(), s.args, nil
}

// Check says whether text can go in a column. It catches words in a number column
// as they are typed: Postgres would say so only on saving, and SQLite and MySQL
// can store the wrong thing without a word.
func Check(family, columnType, text string) (string, error) {
	kind := strings.ToLower(columnType)
	if !IsNumber(kind) {
		return text, nil
	}
	if family != "postgres" { // the others keep booleans in number columns
		switch strings.TrimSpace(text) {
		case "true":
			return "1", nil
		case "false":
			return "0", nil
		}
	}
	if _, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err != nil {
		return "", fmt.Errorf("%q is not a number, and this column is %s", text, kind)
	}
	return strings.TrimSpace(text), nil
}
