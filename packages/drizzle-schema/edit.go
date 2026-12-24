package schema

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ColumnSpec describes a column to add.
type ColumnSpec struct {
	Key  string `json:"key"`            // the TypeScript property, such as createdAt
	Name string `json:"name,omitempty"` // the database name; empty follows the table's own style
	Type string `json:"type"`           // a catalog name, varchar(255), or an enum's constant
	// Default is a plain value, now(), random() or a sql`...` expression.
	Default    string `json:"default,omitempty"`
	NotNull    bool   `json:"notNull,omitempty"`
	PrimaryKey bool   `json:"primaryKey,omitempty"`
	Unique     bool   `json:"unique,omitempty"`
}

// ColumnPatch changes a column. A nil field is left as it is.
type ColumnPatch struct {
	Key        *string `json:"key,omitempty"`
	Name       *string `json:"name,omitempty"`
	Type       *string `json:"type,omitempty"`
	Default    *string `json:"default,omitempty"` // empty removes the default
	NotNull    *bool   `json:"notNull,omitempty"`
	PrimaryKey *bool   `json:"primaryKey,omitempty"`
	Unique     *bool   `json:"unique,omitempty"`
}

// ReferenceSpec describes a foreign key held by one column.
type ReferenceSpec struct {
	Table     string `json:"table"`
	Column    string `json:"column"`
	RefTable  string `json:"refTable"`
	RefColumn string `json:"refColumn"`
	OnDelete  string `json:"onDelete,omitempty"`
	OnUpdate  string `json:"onUpdate,omitempty"`
}

// Actions lists what a foreign key can do when the row it points at goes away.
var Actions = []string{"no action", "cascade", "set null", "set default", "restrict"}

var identifier = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// Words TypeScript keeps for itself, which cannot name a table's constant.
var reserved = strings.Fields(`break case catch class const continue debugger default delete do else enum export
	extends false finally for function if import in instanceof new null return super switch this throw true try
	typeof var void while with yield let static await implements interface package private protected public`)

func checkKey(key string) error {
	if !identifier.MatchString(key) {
		return fmt.Errorf("%q cannot be a TypeScript name: use letters, digits and _, not starting with a digit", key)
	}
	return nil
}

// AddTable adds a table to a schema file. With no file, it goes beside the last table.
func (w *Workspace) AddTable(name, file string, columns []ColumnSpec) (string, error) {
	name = strings.TrimSpace(name)
	export := CamelCase(name)
	if name == "" || checkKey(export) != nil || slices.Contains(reserved, export) {
		return "", fmt.Errorf("%q cannot name a table: use letters, digits and _, not starting with a digit", name)
	}
	project := w.Project()
	for _, t := range project.Tables {
		if t.Export == export || t.Name == name {
			return "", fmt.Errorf("there is already a table called %s", t.ID)
		}
	}
	if len(columns) == 0 {
		columns = []ColumnSpec{defaultKey(project.Dialect)}
	}
	if file == "" {
		file = project.defaultFile()
	} else if !slices.Contains(project.Files, file) {
		return "", fmt.Errorf("%s is not one of this project's schema files", file)
	}

	id := ""
	touched := []string{name}
	for _, t := range project.Tables { // a table beside auth.users becomes auth.<name>
		if t.Schema != "" {
			touched = append(touched, t.Schema+"."+name)
		}
	}
	err := w.apply("Add table "+name, touched, func(e *editor) error {
		return e.addTable(file, export, name, columns)
	}, func(next *Project) error {
		for _, t := range next.Tables {
			if t.Export == export {
				id = t.ID
				return nil
			}
		}
		return fmt.Errorf("%s is not loaded by the Drizzle config, so a table added there would not count", filepath.Base(file))
	})
	return id, err
}

func defaultKey(dialect string) ColumnSpec {
	switch dialectFamily(dialect) {
	case "sqlite":
		return ColumnSpec{Key: "id", Type: "text", PrimaryKey: true, Default: "random()"}
	case "mysql":
		return ColumnSpec{Key: "id", Type: "serial", PrimaryKey: true}
	}
	return ColumnSpec{Key: "id", Type: "uuid", PrimaryKey: true, Default: "random()"}
}

func (p *Project) defaultFile() string {
	for _, t := range slices.Backward(p.Tables) {
		if !strings.Contains(filepath.ToSlash(t.File), "/node_modules/") {
			return t.File
		}
	}
	return p.schemaFiles[0]
}

func (e *editor) addTable(file, export, name string, columns []ColumnSpec) error {
	s, err := e.read(file)
	if err != nil {
		return err
	}
	_, prefix := core(e.project.Dialect)
	style := style{call: prefix + "Table", indent: "  ", explicit: e.project.Casing == ""}
	// Follow the tables already in the file: their creator function, and whether
	// they write column names out.
	for _, t := range e.project.Tables {
		if t.File != file {
			continue
		}
		if existing, err := s.findTable(t); err == nil {
			style = existing.style(t)
		}
	}
	var imports []string
	if !strings.Contains(style.call, ".") {
		if style.call == prefix+"Table" {
			imports = append(imports, style.call)
		}
	} else if namespace, _, _ := strings.Cut(style.call, "."); style.param == "" && s.isCoreNamespace(namespace) {
		style.prefix = namespace + "."
	}
	var body strings.Builder
	var needs needs
	for _, column := range columns {
		text, n, err := e.columnText(column, style, file)
		if err != nil {
			return err
		}
		needs.merge(n)
		fmt.Fprintf(&body, "%s%s: %s,\n", style.indent, column.Key, text)
	}
	needs.core = append(needs.core, imports...)
	open, shut := "{", "}"
	if style.param != "" { // the file's tables take their types from a callback: (t) => ({ ... })
		open, shut = "("+style.param+") => ({", "})"
	}
	text := fmt.Sprintf("\nexport const %s = %s(%s, %s\n%s%s);\n", export, style.call, jsString(name), open, body.String(), shut)
	if !strings.HasSuffix(s.text, "\n") && s.text != "" {
		text = "\n" + text
	}
	changes := append(e.importChanges(s, file, needs), change{len(s.text), len(s.text), text})
	return e.write(file, changes...)
}

// style is how a file already writes its columns, for new ones to match.
type style struct {
	call     string // the function that makes a table
	prefix   string // "t." or "p." before a column function
	param    string // t, in a columns callback
	indent   string
	explicit bool // column names are written out rather than taken from the key
}

func (t *tableSource) style(table *Table) style {
	st := style{call: t.spanText(t.callee), indent: "  ", param: t.param}
	if t.param != "" {
		st.prefix = t.param + "."
	} else if namespace, _, dotted := strings.Cut(st.call, "."); dotted && t.isCoreNamespace(namespace) {
		st.prefix = namespace + "."
	}
	for _, p := range t.props {
		if indent, ok := t.indentOf(p.first); ok {
			st.indent = indent
		}
	}
	for _, p := range t.props {
		if p.spread {
			continue
		}
		if c, err := t.chain(p.value); err == nil && len(c.args) > 0 && strings.ContainsAny(c.args[0][:1], `"'`+"`") {
			st.explicit = true
		}
	}
	return st
}

func (s *source) isCoreNamespace(name string) bool {
	for _, im := range s.imports() {
		if im.namespace == name && strings.HasPrefix(im.module, "drizzle-orm/") {
			return true
		}
	}
	return false
}

// indentOf returns the white space before a token that starts its line.
func (s *source) indentOf(i int) (string, bool) {
	start := s.tokens[i].start
	lineStart := strings.LastIndexByte(s.text[:start], '\n') + 1
	indent := s.text[lineStart:start]
	return indent, strings.TrimSpace(indent) == "" && lineStart > 0
}

// needs is what a piece of new code has to import.
type needs struct {
	core   []string          // from drizzle-orm/pg-core and the like
	types  []string          // the same, as types
	sql    bool              // sql, from drizzle-orm
	tables map[string]string // a constant, and the project file it is in
}

func (n *needs) merge(other needs) {
	n.core = append(n.core, other.core...)
	n.types = append(n.types, other.types...)
	n.sql = n.sql || other.sql
	for name, file := range other.tables {
		n.table(name, file)
	}
}

func (n *needs) table(name, file string) {
	if n.tables == nil {
		n.tables = map[string]string{}
	}
	n.tables[name] = file
}

// typeCall is a type as a call without a name, such as varchar and { length: 255 }.
func (e *editor) typeCall(typeName string, st style) (callee, config string, n needs, err error) {
	for _, enum := range e.project.Enums {
		if enum.Export == typeName || enum.Name == typeName {
			n.table(enum.Export, enum.File)
			return enum.Export, "", n, nil
		}
	}
	builder, config, err := parseType(typeName, e.project.Dialect)
	if err != nil {
		return "", "", n, err
	}
	if st.prefix == "" {
		n.core = append(n.core, builder)
	}
	return st.prefix + builder, config, n, nil
}

func (e *editor) columnText(c ColumnSpec, st style, file string) (string, needs, error) {
	var none needs
	if err := checkKey(c.Key); err != nil {
		return "", none, err
	}
	callee, config, n, err := e.typeCall(c.Type, st)
	if err != nil {
		return "", none, err
	}
	built := chain{base: callee}
	name := c.Name
	if name == "" && st.explicit {
		name = SnakeCase(c.Key)
	}
	if name != "" {
		built.args = append(built.args, jsString(name))
	}
	if config != "" {
		built.args = append(built.args, config)
	}
	builder := strings.TrimPrefix(callee, st.prefix)
	if c.PrimaryKey {
		built.set("primaryKey", "")
	}
	if c.NotNull && !c.PrimaryKey { // a primary key is never null as it is
		built.set("notNull", "")
	}
	if c.Unique && !c.PrimaryKey {
		built.set("unique", "")
	}
	if c.Default != "" {
		call, needsSQL, err := defaultCall(c.Default, builder, config, e.project.Dialect)
		if err != nil {
			return "", none, err
		}
		built.set(call.name, call.args)
		n.sql = n.sql || needsSQL
	}
	return built.String(), n, nil
}

// AddColumn adds a column to a table, after the ones written out in it.
func (w *Workspace) AddColumn(table string, c ColumnSpec) error {
	return w.apply(fmt.Sprintf("Add column %s.%s", table, c.Key), []string{w.id(table)}, func(e *editor) error {
		return e.addColumn(table, c, "")
	}, hasColumn(table, c.Key))
}

func hasColumn(table, key string) func(*Project) error {
	return func(next *Project) error {
		if t := next.Table(table); t == nil || t.Column(key) == nil {
			return fmt.Errorf("the column %s did not come out as expected, so nothing was changed", key)
		}
		return nil
	}
}

// id turns any name for a table into its ID.
func (w *Workspace) id(name string) string {
	if t := w.Project().Table(name); t != nil {
		return t.ID
	}
	return name
}

func (e *editor) addColumn(table string, c ColumnSpec, extra string) error {
	t, src, err := e.table(table)
	if err != nil {
		return err
	}
	if t.Column(c.Key) != nil {
		return fmt.Errorf("%s already has a column called %s", t.ID, c.Key)
	}
	for _, existing := range t.Columns {
		if c.Name != "" && existing.Name == c.Name {
			return fmt.Errorf("%s already has a column named %s in the database", t.ID, c.Name)
		}
	}
	st := src.style(t)
	text, n, err := e.columnText(c, st, t.File)
	if err != nil {
		return err
	}
	line := c.Key + ": " + text + extra
	changes := e.importChanges(src.source, t.File, n)

	// Go after the last column written out here, which keeps a closing
	// `...timestamps` last.
	after := -1
	for i, p := range src.props {
		if !p.spread {
			after = i
		}
	}
	open := src.tokens[src.object]
	switch {
	case len(src.props) == 0:
		changes = append(changes, change{open.end, src.tokens[open.pair].start, "\n" + st.indent + line + ",\n"})
	case after < 0:
		at := src.tokens[src.props[0].first].start
		changes = append(changes, change{at, at, line + ",\n" + st.indent})
	default:
		last := src.props[after].last
		at, comma := src.tokens[last].end, ","
		if src.is(last+1, ",") {
			at, comma = src.tokens[last+1].end, ""
		}
		separator := " "
		if strings.Contains(src.text[open.start:src.tokens[open.pair].start], "\n") {
			separator = "\n" + st.indent
			// A comment at the end of the line belongs to the column before.
			if comma == "" {
				if n := strings.IndexByte(src.text[at:], '\n'); n >= 0 && strings.HasPrefix(strings.TrimSpace(src.text[at:at+n]), "//") {
					at += n
				}
			}
		}
		trailing := ","
		if separator == " " && after == len(src.props)-1 {
			trailing = ""
		}
		changes = append(changes, change{at, at, comma + separator + line + trailing})
	}
	return e.write(t.File, changes...)
}

// UpdateColumn changes parts of a column and leaves the rest of its line alone.
func (w *Workspace) UpdateColumn(table, key string, patch ColumnPatch) error {
	final := key
	if patch.Key != nil {
		final = *patch.Key
	}
	touched := []string{w.id(table)}
	if final != key {
		// Tables that point at this column follow its new name.
		for _, l := range w.Project().Links() {
			if l.To == touched[0] && slices.Contains(l.Targets, key) {
				touched = append(touched, l.From)
			}
		}
	}
	return w.apply(fmt.Sprintf("Change %s.%s", table, key), touched, func(e *editor) error {
		return e.updateColumn(table, key, patch)
	}, func(next *Project) error {
		if err := hasColumn(table, final)(next); err != nil {
			return err
		}
		if err := sameShape(w.project, next, touched[0], key, final); err != nil {
			return err
		}
		return sameLinks(w.project, next)
	})
}

// sameLinks makes sure a rename kept every link.
func sameLinks(before, after *Project) error {
	if a, b := len(before.Links()), len(after.Links()); a != b {
		return errors.New("that change would break a foreign key, so it was not made")
	}
	return nil
}

func (e *editor) updateColumn(table, key string, patch ColumnPatch) error {
	t, src, err := e.table(table)
	if err != nil {
		return err
	}
	column := t.Column(key)
	if column == nil {
		return fmt.Errorf("%s has no column called %s", t.ID, key)
	}
	p, ok := src.property(key)
	if !ok {
		return fmt.Errorf("%s.%s is shared with other tables through a spread, so it can only be changed in the source", t.ID, key)
	}
	c, err := src.chain(p.value)
	if err != nil {
		return err
	}
	st := src.style(t)
	var n needs

	named := len(c.args) > 0 && strings.ContainsAny(c.args[0][:1], `"'`+"`")
	if patch.Type != nil {
		callee, config, more, err := e.typeCall(*patch.Type, st)
		if err != nil {
			return err
		}
		n.merge(more)
		c.base = callee
		if named {
			c.args = c.args[:1]
		} else {
			c.args = nil
		}
		if config != "" {
			c.args = append(c.args, config)
		}
		// $type<...>() described the old type, and .array() belongs to it too.
		c.remove("$type", "array")
	}
	if patch.Name != nil && *patch.Name != column.Name {
		if strings.TrimSpace(*patch.Name) == "" {
			return errors.New("a column needs a name in the database")
		}
		if named {
			c.args[0] = jsString(*patch.Name)
		} else {
			c.args = append([]string{jsString(*patch.Name)}, c.args...)
		}
		named = true
	}
	flag := func(value *bool, call string, current bool) {
		switch {
		case value == nil || *value == current:
		case *value:
			c.set(call, "")
		default:
			c.remove(call)
		}
	}
	flag(patch.PrimaryKey, "primaryKey", column.PrimaryKey)
	flag(patch.NotNull, "notNull", column.NotNull)
	flag(patch.Unique, "unique", column.Unique)
	if patch.Default != nil {
		c.remove("default", "defaultNow", "defaultRandom", "$defaultFn", "$default")
		if *patch.Default != "" {
			config := ""
			if len(c.args) > 0 {
				config = c.args[len(c.args)-1]
			}
			builder := strings.TrimPrefix(c.base, st.prefix)
			call, needsSQL, err := defaultCall(*patch.Default, builder, config, e.project.Dialect)
			if err != nil {
				return err
			}
			c.set(call.name, call.args)
			n.sql = n.sql || needsSQL
		}
	}

	if patch.Key == nil || *patch.Key == key {
		changes := e.importChanges(src.source, t.File, n)
		changes = append(changes, change{src.tokens[p.value.first].start, src.tokens[p.value.last].end, c.String()})
		return e.write(t.File, changes...)
	}

	// Renaming the property. Without a written name the database name would follow
	// it, which is a different change, so pin the old one.
	next := *patch.Key
	if err := checkKey(next); err != nil {
		return err
	}
	if t.Column(next) != nil {
		return fmt.Errorf("%s already has a column called %s", t.ID, next)
	}
	if !named && e.project.Casing == "" || !named && SnakeCase(next) != SnakeCase(key) {
		c.args = append([]string{jsString(column.Name)}, c.args...)
	}
	changes := e.importChanges(src.source, t.File, n)
	changes = append(changes, change{src.tokens[p.first].start, src.tokens[p.last].end, next + ": " + c.String()})
	changes = append(changes, src.renames(src.name, key, next, span{p.first, p.last})...)
	for _, arg := range src.args[2:] { // indexes and keys: (t) => [index().on(t.key)]
		for i := arg.first; i <= arg.last && !src.is(i, "=>"); i++ {
			if param := src.tokens[i]; param.kind == tokenWord && src.str(param) != src.name {
				changes = append(changes, src.within(arg).renames(src.str(param), key, next, span{-1, -1})...)
			}
		}
	}
	if err := e.write(t.File, changes...); err != nil {
		return err
	}
	for _, file := range e.project.Files {
		if file == t.File || strings.Contains(filepath.ToSlash(file), "/node_modules/") {
			continue
		}
		other, err := e.read(file)
		if err != nil {
			return err
		}
		if found := other.renames(src.name, key, next, span{-1, -1}); len(found) > 0 {
			if err := e.write(file, found...); err != nil {
				return err
			}
		}
	}
	return nil
}

// within limits a search to part of a file, keeping offsets into the whole of it.
func (s *source) within(p span) *source {
	return &source{text: s.text, tokens: s.tokens[p.first : p.last+1]}
}

// renames finds object.key and changes the key, outside the tokens in skip. It
// looks inside templates too: sql`${t.key} > 0`.
func (s *source) renames(object, key, next string, skip span) []change {
	var out []change
	// Drizzle 1.0 relations reach tables through a parameter: r.users.id.
	throughParameter := slices.ContainsFunc(s.tokens, func(t token) bool { return s.str(t) == "defineRelations" || s.str(t) == "defineRelationsPart" })
	for i := 0; i+2 < len(s.tokens); i++ {
		if i >= skip.first && i <= skip.last || s.is(i-1, ".") && (!throughParameter || s.is(i-3, ".")) {
			continue
		}
		if s.is(i, object) && s.is(i+1, ".") && s.is(i+2, key) {
			out = append(out, change{s.tokens[i+2].start, s.tokens[i+2].end, next})
		}
	}
	for _, part := range s.embedded() {
		at := part.tokens
		if len(at) == 0 || skip.first >= 0 && at[0].start >= s.tokens[skip.first].start && at[0].end <= s.tokens[skip.last].end {
			continue
		}
		plain := &source{text: part.text, tokens: at}
		for i := 0; i+2 < len(at); i++ {
			if !plain.is(i-1, ".") && plain.is(i, object) && plain.is(i+1, ".") && plain.is(i+2, key) {
				out = append(out, change{at[i+2].start, at[i+2].end, next})
			}
		}
	}
	return out
}

// sameShape makes sure an edit to one column left everything around it as it was:
// the other columns, and the table's keys, indexes and checks. key is the column's
// old name and final its new one, or empty if the column went away.
func sameShape(before, after *Project, id, key, final string) error {
	was, is := before.Table(id), after.Table(id)
	if was == nil || is == nil {
		return errors.New("that change would lose the table, so it was not made")
	}
	oldName, newName := was.Column(key).Name, ""
	if c := is.Column(final); c != nil {
		newName = c.Name
	}
	follow := func(keys []string) []string {
		keys = slices.Clone(keys)
		for i := range keys {
			if keys[i] == key {
				keys[i] = final
			}
		}
		return keys
	}
	sql := func(text string) string {
		return strings.ReplaceAll(text, strconv.Quote(oldName), strconv.Quote(newName))
	}
	describe := func(t *Table, skip string, follow func([]string) []string, sql func(string) string) string {
		var out []any
		for _, c := range t.Columns {
			if c.Key != skip {
				other := *c
				other.References = nil // sameLinks looks after these
				out = append(out, other)
			}
		}
		for _, i := range t.Indexes {
			out = append(out, i.Unique, i.Method, follow(i.Columns), sql(i.Where))
		}
		for _, c := range t.Checks {
			out = append(out, c.Name, sql(c.Expression))
		}
		data, _ := json.Marshal(append(out, follow(t.PrimaryKey))) // plain data, which always encodes
		return string(data)
	}
	same := func(keys []string) []string { return slices.Clone(keys) }
	if describe(was, key, follow, sql) != describe(is, final, same, func(s string) string { return s }) {
		return errors.New("that change would also alter another column, index or check of " + id + ", so it was not made. Change it in the source")
	}
	return nil
}

// RemoveColumn deletes a column. Anything still using it makes the check fail.
func (w *Workspace) RemoveColumn(table, key string) error {
	id := w.id(table)
	for _, l := range w.Project().Links() {
		if l.To == id && slices.Contains(l.Targets, key) && !(l.From == id && slices.Contains(l.Columns, key)) {
			return fmt.Errorf("%s.%s points at this column: remove that link first", l.From, strings.Join(l.Columns, ", "))
		}
	}
	return w.apply(fmt.Sprintf("Remove column %s.%s", table, key), []string{id}, func(e *editor) error {
		t, src, err := e.table(table)
		if err != nil {
			return err
		}
		p, ok := src.property(key)
		if !ok {
			if t.Column(key) == nil {
				return fmt.Errorf("%s has no column called %s", t.ID, key)
			}
			return fmt.Errorf("%s.%s is shared with other tables through a spread, so it can only be removed in the source", t.ID, key)
		}
		if used := src.renames(src.name, key, key, p.span); len(used) > 0 {
			return fmt.Errorf("line %d still uses %s.%s", src.line(used[0].start), src.name, key)
		}
		for _, arg := range src.args[2:] {
			extra := src.within(arg)
			for _, part := range append(extra.embedded(), extra) {
				for i := range part.tokens {
					if part.is(i, ".") && part.is(i+1, key) {
						return fmt.Errorf("an index, key or check on line %d still uses %s", src.line(part.tokens[i].start), key)
					}
				}
			}
		}
		return e.write(t.File, src.removal(p.span))
	}, func(next *Project) error {
		if t := next.Table(table); t == nil || t.Column(key) != nil {
			return errors.New("the column could not be removed cleanly, so nothing was changed")
		}
		return sameShape(w.project, next, id, key, "")
	})
}

// removal deletes an item of a list with its comma, the comments above it and one
// at the end of its line.
func (s *source) removal(p span) change {
	start, end := s.tokens[p.first].start, s.tokens[p.last].end
	if s.is(p.last+1, ",") {
		end = s.tokens[p.last+1].end
	}
	before := s.tokens[p.first-1].end
	newline := strings.IndexByte(s.text[before:start], '\n')
	if newline < 0 { // everything on one line
		for end < len(s.text) && s.text[end] == ' ' {
			end++
		}
		return change{start, end, ""}
	}
	if n := strings.IndexByte(s.text[end:], '\n'); n >= 0 {
		if rest := strings.TrimSpace(s.text[end : end+n]); rest == "" || strings.HasPrefix(rest, "//") {
			end += n
		}
	}
	return change{before + newline, end, ""}
}

// RenameTable changes a table's name in the database. The TypeScript constant
// stays, because the rest of the application imports it.
func (w *Workspace) RenameTable(table, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("a table needs a name")
	}
	project := w.Project()
	t := project.Table(table)
	if t == nil {
		return "", fmt.Errorf("there is no table called %q", table)
	}
	next := name
	if t.Schema != "" {
		next = t.Schema + "." + name
	}
	if other := project.Table(next); other != nil && other != t && other.ID == next {
		return "", fmt.Errorf("there is already a table called %s", next)
	}
	touched := []string{t.ID, next}
	for _, l := range project.Links() {
		if l.To == t.ID {
			touched = append(touched, l.From)
		}
	}
	return next, w.apply("Rename table "+t.ID, touched, func(e *editor) error {
		_, src, err := e.table(t.ID)
		if err != nil {
			return err
		}
		first := src.tokens[src.args[0].first]
		if first.kind != tokenString || src.args[0].first != src.args[0].last || unquote(src.str(first)) != t.Name {
			return fmt.Errorf("the name of %s is worked out in code, so it can only be changed in the source", t.ID)
		}
		return e.write(t.File, change{first.start, first.end, jsString(name)})
	}, func(after *Project) error {
		if after.Table(next) == nil {
			return errors.New("the table could not be renamed cleanly, so nothing was changed")
		}
		return sameLinks(project, after)
	})
}

// RemoveTable deletes a table, along with its own relations() block and the types
// made from it in the same file.
func (w *Workspace) RemoveTable(table string) error {
	project := w.Project()
	t := project.Table(table)
	if t == nil {
		return fmt.Errorf("there is no table called %q", table)
	}
	for _, l := range project.Links() {
		if l.To == t.ID && l.From != t.ID {
			return fmt.Errorf("%s.%s points at this table: remove that link first", l.From, strings.Join(l.Columns, ", "))
		}
	}
	return w.apply("Remove table "+t.ID, []string{t.ID}, func(e *editor) error {
		_, src, err := e.table(t.ID)
		if err != nil {
			return err
		}
		doomed := []span{src.statement}
		for i := range src.tokens {
			switch {
			case src.is(i, "relations") && src.is(i+1, "(") && src.is(i+2, src.name):
				first := i
				for first > 0 && !src.is(first, "const") {
					first--
				}
				if src.is(first-1, "export") {
					first--
				}
				last := src.tokens[i+1].pair
				if src.is(last+1, ";") {
					last++
				}
				doomed = append(doomed, span{first, last})
			case src.is(i, "type") && i+2 < len(src.tokens) && src.is(i+2, "="):
				first, last, uses := i, src.statementEnd(i), false
				for j := i; j <= last; j++ {
					uses = uses || src.is(j, src.name) && src.is(j-1, "typeof")
				}
				if src.is(first-1, "export") {
					first--
				}
				if uses {
					doomed = append(doomed, span{first, last})
				}
			}
		}
		for _, file := range e.project.Files {
			other := src.source
			if file != t.File {
				if strings.Contains(filepath.ToSlash(file), "/node_modules/") {
					continue
				}
				if other, err = e.read(file); err != nil {
					return err
				}
			}
			for i := range other.tokens {
				inside := file == t.File && slices.ContainsFunc(doomed, func(d span) bool { return i >= d.first && i <= d.last })
				if !inside && other.is(i, src.name) && !other.is(i-1, ".") && !other.is(i+1, ":") {
					return fmt.Errorf("%s still uses %s on line %d", filepath.Base(file), src.name, other.line(other.tokens[i].start))
				}
			}
			for _, part := range other.embedded() {
				at := part.tokens
				inside := len(at) > 0 && file == t.File && slices.ContainsFunc(doomed, func(d span) bool {
					return at[0].start >= src.tokens[d.first].start && at[0].end <= src.tokens[d.last].end
				})
				for i := range at {
					if !inside && part.is(i, src.name) && !part.is(i-1, ".") {
						return fmt.Errorf("%s still uses %s on line %d", filepath.Base(file), src.name, other.line(at[i].start))
					}
				}
			}
		}
		var changes []change
		for _, d := range doomed {
			changes = append(changes, src.statementRemoval(d))
		}
		return e.write(t.File, changes...)
	}, func(next *Project) error {
		if len(next.Tables) != len(project.Tables)-1 {
			return errors.New("the table could not be removed cleanly, so nothing was changed")
		}
		return nil
	})
}

// Words that begin a statement, for files written without semicolons.
var starters = strings.Fields("export const let var type interface function async class abstract enum declare namespace import")

// statementEnd finds the last token of the statement that token i is in.
func (s *source) statementEnd(i int) int {
	for ; i+1 < len(s.tokens) && !s.is(i, ";"); i++ {
		if s.tokens[i].pair > i {
			i = s.tokens[i].pair
			if i+1 == len(s.tokens) || s.is(i, ";") {
				break
			}
		}
		next := s.tokens[i+1]
		newLine := strings.Contains(s.text[s.tokens[i].end:next.start], "\n")
		if newLine && slices.Contains(starters, s.str(next)) {
			break
		}
	}
	return i
}

// statementRemoval deletes a statement with the comment directly above it.
func (s *source) statementRemoval(d span) change {
	start, end := s.tokens[d.first].start, s.tokens[d.last].end
	before := 0
	if d.first > 0 {
		before = s.tokens[d.first-1].end
	}
	// What lies between is comments and blank lines. The last block without a
	// blank line in it is this statement's own comment.
	gap := s.text[before:start]
	blank := strings.LastIndex(gap, "\n\n")
	if blank >= 0 {
		start = before + blank + 1
	} else if newline := strings.IndexByte(gap, '\n'); newline >= 0 && d.first > 0 {
		start = before + newline + 1
	}
	if n := strings.IndexByte(s.text[end:], '\n'); n >= 0 && strings.TrimSpace(s.text[end:end+n]) == "" {
		end += n + 1
	}
	if rest := s.text[end:]; blank >= 0 && rest != "" && rest[0] != '\n' {
		start++ // the next statement follows directly, so leave it the blank line
	}
	return change{start, end, ""}
}

// AddReference makes a column a foreign key, or changes what its key does.
func (w *Workspace) AddReference(r ReferenceSpec) error {
	return w.apply(fmt.Sprintf("Link %s.%s to %s", r.Table, r.Column, r.RefTable), []string{w.id(r.Table)}, func(e *editor) error {
		return e.addReference(r)
	}, func(next *Project) error {
		t, to := next.Table(r.Table), next.Table(r.RefTable)
		if t != nil && to != nil {
			if c := t.Column(r.Column); c != nil {
				for _, ref := range c.References {
					if ref.Table == to.ID && ref.Column == r.RefColumn {
						return nil
					}
				}
			}
		}
		return errors.New("the link did not come out as expected, so nothing was changed")
	})
}

func (e *editor) addReference(r ReferenceSpec) error {
	t, src, err := e.table(r.Table)
	if err != nil {
		return err
	}
	p, ok := src.property(r.Column)
	if !ok {
		if t.Column(r.Column) == nil {
			return fmt.Errorf("%s has no column called %s", t.ID, r.Column)
		}
		return fmt.Errorf("%s.%s is shared with other tables through a spread, so it can only be linked in the source", t.ID, r.Column)
	}
	c, err := src.chain(p.value)
	if err != nil {
		return err
	}
	args, n, err := e.referenceArgs(t, r)
	if err != nil {
		return err
	}
	c.set("references", args)
	changes := e.importChanges(src.source, t.File, n)
	changes = append(changes, change{src.tokens[p.value.first].start, src.tokens[p.value.last].end, c.String()})
	return e.write(t.File, changes...)
}

func (e *editor) referenceArgs(t *Table, r ReferenceSpec) (string, needs, error) {
	var n needs
	to := e.project.Table(r.RefTable)
	if to == nil {
		return "", n, fmt.Errorf("there is no table called %q", r.RefTable)
	}
	if to.Column(r.RefColumn) == nil {
		return "", n, fmt.Errorf("%s has no column called %s", to.ID, r.RefColumn)
	}
	var actions []string
	for _, a := range [][2]string{{"onDelete", r.OnDelete}, {"onUpdate", r.OnUpdate}} {
		if a[1] == "" || a[1] == "no action" {
			continue
		}
		if !slices.Contains(Actions, a[1]) {
			return "", n, fmt.Errorf("%q is not something a foreign key can do: use one of %s", a[1], strings.Join(Actions, ", "))
		}
		actions = append(actions, fmt.Sprintf("%s: %q", a[0], a[1]))
	}
	arrow := "() => "
	if e.project.leadsTo(to.ID, t.ID) {
		// TypeScript cannot work out the type of a table that mentions itself, even
		// by way of other tables, unless one link in the circle says what it is.
		_, prefix := core(e.project.Dialect)
		typeName := "Any" + map[string]string{"pg": "Pg", "sqlite": "SQLite", "mysql": "MySql", "singlestore": "SingleStore"}[prefix] + "Column"
		arrow = "(): " + typeName + " => "
		n.types = append(n.types, typeName)
	}
	if to.ID != t.ID {
		n.table(to.Export, to.File)
	}
	args := arrow + to.Export + "." + r.RefColumn
	if len(actions) > 0 {
		args += ", { " + strings.Join(actions, ", ") + " }"
	}
	return args, n, nil
}

// RemoveReference takes the foreign key off a column and keeps the column.
func (w *Workspace) RemoveReference(table, column string) error {
	return w.apply(fmt.Sprintf("Unlink %s.%s", table, column), []string{w.id(table)}, func(e *editor) error {
		t, src, err := e.table(table)
		if err != nil {
			return err
		}
		p, ok := src.property(column)
		if !ok {
			return fmt.Errorf("%s.%s can only be unlinked in the source", t.ID, column)
		}
		c, err := src.chain(p.value)
		if err != nil {
			return err
		}
		if c.index("references") < 0 {
			return fmt.Errorf("this link is not written on %s.%s itself, so it can only be removed in the source", t.ID, column)
		}
		c.remove("references")
		return e.write(t.File, change{src.tokens[p.value.first].start, src.tokens[p.value.last].end, c.String()})
	}, nil)
}

// LinkTables adds a new column to one table that points at another's primary key,
// and returns the new column's key.
func (w *Workspace) LinkTables(from, to, onDelete string) (string, error) {
	project := w.Project()
	source, target := project.Table(from), project.Table(to)
	if source == nil || target == nil {
		return "", errors.New("both tables have to exist")
	}
	var primary *Column
	for _, c := range target.Columns {
		if target.IsPrimary(c) {
			if primary != nil {
				return "", fmt.Errorf("%s has a primary key of several columns, so the link has to be written in the source", target.ID)
			}
			primary = c
		}
	}
	if primary == nil {
		return "", fmt.Errorf("%s has no primary key to point at", target.ID)
	}
	base := CamelCase(singular(target.Name))
	if source == target {
		base = "parent"
	}
	key := base + strings.ToUpper(primary.Key[:1]) + primary.Key[1:]
	for n := 2; source.Column(key) != nil; n++ {
		key = fmt.Sprintf("%s%s%s%d", base, strings.ToUpper(primary.Key[:1]), primary.Key[1:], n)
	}
	spec := ColumnSpec{Key: key, Type: referencingType(primary, project.Dialect), NotNull: source != target && onDelete != "set null"}
	err := w.apply(fmt.Sprintf("Link %s to %s", source.ID, target.ID), []string{source.ID}, func(e *editor) error {
		if err := e.addColumn(from, spec, ""); err != nil {
			return err
		}
		// The new column is only in the text so far, and that is what this reads.
		return e.addReference(ReferenceSpec{Table: from, Column: key, RefTable: to, RefColumn: primary.Key, OnDelete: onDelete})
	}, hasColumn(from, key))
	return key, err
}

// leadsTo says whether following foreign keys from one table reaches another.
func (p *Project) leadsTo(from, to string) bool {
	seen := map[string]bool{}
	var visit func(string) bool
	visit = func(at string) bool {
		if at == to || seen[at] {
			return at == to
		}
		seen[at] = true
		return slices.ContainsFunc(p.Links(), func(l *Link) bool { return l.From == at && !l.Soft && visit(l.To) })
	}
	return visit(from)
}

// referencingType is the type a column needs to hold another's value: a serial
// counts by itself, so what points at it is a plain integer.
func referencingType(c *Column, dialect string) string {
	if dialectFamily(dialect) == "mysql" {
		switch unsigned := c.Config["unsigned"] == true; {
		case c.Builder == "serial", c.Builder == "bigint" && unsigned:
			return "ubigint"
		case c.Builder == "int" && unsigned:
			return "uint"
		}
	}
	switch c.Builder {
	case "serial":
		return "integer"
	case "bigserial":
		return "bigint"
	case "smallserial":
		return "smallint"
	case "customType", "enum":
		return "text"
	}
	if length, ok := c.Config["length"].(float64); ok {
		return fmt.Sprintf("%s(%g)", c.Builder, length)
	}
	return c.Builder
}

// importChanges adds what new code needs to a file's imports.
func (e *editor) importChanges(s *source, file string, n needs) []change {
	module, _ := core(e.project.Dialect)
	imports := s.imports()
	have := map[string]bool{}
	for _, im := range imports {
		for _, name := range im.names {
			have[s.localName(name)] = true
		}
	}
	for i := range s.tokens { // names the file declares itself
		if s.is(i, "const") && i+1 < len(s.tokens) {
			have[s.str(s.tokens[i+1])] = true
		}
	}
	wanted := map[string][]string{}
	want := func(module, name, specifier string) {
		if !have[name] {
			have[name] = true
			wanted[module] = append(wanted[module], specifier)
		}
	}
	for _, name := range n.core {
		want(module, name, name)
	}
	for _, name := range n.types {
		want(module, name, "type "+name)
	}
	if n.sql {
		want("drizzle-orm", "sql", "sql")
	}
	for name, from := range n.tables {
		if from != file {
			want(e.importPath(s, file, from), name, name)
		}
	}

	var changes []change
	var added []string
	for _, module := range slices.Sorted(func(yield func(string) bool) {
		for m := range wanted {
			if !yield(m) {
				return
			}
		}
	}) {
		names := wanted[module]
		if i := slices.IndexFunc(imports, func(im importSource) bool {
			return im.module == module && im.open >= 0 && !im.typeOnly && len(im.names) > 0
		}); i >= 0 {
			changes = append(changes, s.extendImport(imports[i], names)...)
			continue
		}
		added = append(added, fmt.Sprintf("import { %s } from %s;", strings.Join(names, ", "), jsString(module)))
	}
	if len(added) > 0 {
		text := strings.Join(added, "\n")
		if len(imports) > 0 {
			at := s.tokens[imports[len(imports)-1].statement.last].end
			changes = append(changes, change{at, at, "\n" + text})
		} else {
			changes = append(changes, change{0, 0, text + "\n"})
		}
	}
	return changes
}

// extendImport puts names into an import's braces, in order if the list is sorted.
func (s *source) extendImport(im importSource, names []string) []change {
	plain := func(name string) string { return strings.ToLower(strings.TrimPrefix(name, "type ")) }
	var current []string
	for _, p := range im.names {
		current = append(current, s.spanText(p))
	}
	sorted := slices.IsSortedFunc(current, func(a, b string) int { return cmp.Compare(plain(a), plain(b)) })
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(plain(a), plain(b)) })
	separator := " "
	if indent, ok := s.indentOf(im.names[0].first); ok {
		separator = "\n" + indent
	}
	var changes []change
	for _, name := range names {
		before := -1
		if sorted {
			before = slices.IndexFunc(current, func(c string) bool { return plain(c) > plain(name) })
		}
		if before >= 0 {
			at := s.tokens[im.names[before].first].start
			changes = append(changes, change{at, at, name + "," + separator})
			continue
		}
		at := s.tokens[im.names[len(im.names)-1].last].end
		changes = append(changes, change{at, at, "," + separator + name})
	}
	return changes
}

// importPath writes the path from one project file to another, with an extension
// only if the project uses one.
func (e *editor) importPath(s *source, from, to string) string {
	rel, err := filepath.Rel(filepath.Dir(from), to)
	if err != nil {
		rel = to
	}
	rel = filepath.ToSlash(rel)
	if !strings.HasPrefix(rel, ".") {
		rel = "./" + rel
	}
	stem := strings.TrimSuffix(rel, filepath.Ext(rel))
	extension := ""
	find := func(s *source) bool {
		for _, im := range s.imports() {
			if strings.HasPrefix(im.module, ".") {
				switch ext := filepath.Ext(im.module); ext {
				case ".ts", ".js", ".mts", ".mjs":
					extension = ext
				}
				return true
			}
		}
		return false
	}
	if !find(s) {
		for _, file := range e.project.Files {
			text, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			if other, err := scan(string(text)); err == nil && find(other) {
				break
			}
		}
	}
	return stem + extension
}
