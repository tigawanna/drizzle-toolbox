// Package schema reads and edits Drizzle ORM schemas.
//
// Load runs a project's schema files in a sandbox and returns its tables,
// columns and relations. Edit changes the TypeScript source itself, touching
// only the characters that need to change, and checks the result by loading it
// again before anyone saves it.
package schema

// Project is one drizzle.config and everything it points at.
type Project struct {
	ConfigPath string      `json:"configPath,omitempty"`
	Dir        string      `json:"dir"`
	Dialect    string      `json:"dialect"`
	Casing     string      `json:"casing,omitempty"`
	Files      []string    `json:"files"` // every project file the schema is built from
	Tables     []*Table    `json:"tables"`
	Enums      []*Enum     `json:"enums"`
	Relations  []*Relation `json:"relations"`
	Views      []string    `json:"views,omitempty"`
	Warnings   []string    `json:"warnings,omitempty"`

	schemaFiles []string // the files the config lists, which is where new tables go
}

// SchemaFiles returns the files the config lists.
func (p *Project) SchemaFiles() []string { return append([]string(nil), p.schemaFiles...) }

// Table is one database table.
type Table struct {
	ID          string        `json:"id"`     // "schema.name", or the name alone
	Name        string        `json:"name"`   // the name in the database
	Schema      string        `json:"schema"` // the database schema, when it is not the default
	Export      string        `json:"export"` // the TypeScript constant
	File        string        `json:"file"`
	Dialect     string        `json:"dialect"`
	RLS         bool          `json:"rls,omitempty"`
	Columns     []*Column     `json:"columns"`
	Indexes     []*Index      `json:"indexes"`
	Checks      []*Check      `json:"checks"`
	PrimaryKey  []string      `json:"primaryKey"` // column keys of a composite primary key
	ForeignKeys []*ForeignKey `json:"foreignKeys"`
}

// Column finds a column by its TypeScript key.
func (t *Table) Column(key string) *Column {
	for _, c := range t.Columns {
		if c.Key == key {
			return c
		}
	}
	return nil
}

// IsPrimary reports whether a column is the primary key or part of it.
func (t *Table) IsPrimary(c *Column) bool {
	if c.PrimaryKey {
		return true
	}
	for _, key := range t.PrimaryKey {
		if key == c.Key {
			return true
		}
	}
	return false
}

// Column is one column of a table.
type Column struct {
	Key           string         `json:"key"`     // the TypeScript property
	Name          string         `json:"name"`    // the name in the database
	Builder       string         `json:"builder"` // the Drizzle function: text, integer, uuid...
	Type          string         `json:"type"`    // how the type is shown: varchar(255)
	Config        map[string]any `json:"config,omitempty"`
	SQLType       string         `json:"sqlType,omitempty"` // what a customType() says it is
	EnumName      string         `json:"enumName,omitempty"`
	EnumValues    []string       `json:"enumValues,omitempty"`
	NotNull       bool           `json:"notNull"`
	PrimaryKey    bool           `json:"primaryKey"`
	Unique        bool           `json:"unique"`
	HasDefault    bool           `json:"hasDefault"`
	Default       string         `json:"default,omitempty"`
	DefaultKind   string         `json:"defaultKind,omitempty"` // value, now, random or runtime
	OnUpdate      bool           `json:"onUpdate,omitempty"`
	Generated     string         `json:"generated,omitempty"`
	Identity      string         `json:"identity,omitempty"`
	AutoIncrement bool           `json:"autoIncrement,omitempty"`
	Dimensions    int            `json:"dimensions,omitempty"`
	References    []*Reference   `json:"references,omitempty"`
}

// Reference is a column's own .references() foreign key.
type Reference struct {
	Table    string `json:"table"`
	Column   string `json:"column"`
	OnDelete string `json:"onDelete,omitempty"`
	OnUpdate string `json:"onUpdate,omitempty"`
}

// ForeignKey is a foreignKey() in a table's third argument.
type ForeignKey struct {
	Name       string   `json:"name,omitempty"`
	Columns    []string `json:"columns"`
	Table      string   `json:"table"`
	References []string `json:"references"`
	OnDelete   string   `json:"onDelete,omitempty"`
	OnUpdate   string   `json:"onUpdate,omitempty"`
}

// Index is an index or a unique constraint.
type Index struct {
	Name       string   `json:"name,omitempty"`
	Unique     bool     `json:"unique"`
	Constraint bool     `json:"constraint,omitempty"` // unique() rather than uniqueIndex()
	Method     string   `json:"method,omitempty"`
	Columns    []string `json:"columns"`
	Where      string   `json:"where,omitempty"`
}

// Check is a check constraint.
type Check struct {
	Name       string `json:"name"`
	Expression string `json:"expression"`
}

// Enum is a database enum.
type Enum struct {
	Name   string   `json:"name"`
	Schema string   `json:"schema,omitempty"`
	Export string   `json:"export"`
	File   string   `json:"file"`
	Values []string `json:"values"`
}

// Relation is one entry of a relations() or defineRelations() block. It is
// Drizzle's own idea of a link, and the database knows nothing about it.
type Relation struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"` // one or many
	From       string   `json:"from"`
	To         string   `json:"to"`
	Alias      string   `json:"alias,omitempty"`
	Fields     []string `json:"fields,omitempty"`
	References []string `json:"references,omitempty"`
}

// Link is a line on the diagram: a foreign key, or a relation with no key behind it.
type Link struct {
	ID       string   `json:"id"`
	From     string   `json:"from"` // the table that holds the key
	Columns  []string `json:"columns"`
	To       string   `json:"to"`
	Targets  []string `json:"targets"`
	OnDelete string   `json:"onDelete,omitempty"`
	OnUpdate string   `json:"onUpdate,omitempty"`
	Soft     bool     `json:"soft,omitempty"`     // only in relations(): the database does not enforce it
	OneToOne bool     `json:"oneToOne,omitempty"` // the key is unique, so at most one row points back
	Optional bool     `json:"optional,omitempty"` // the key may be null
	Inline   bool     `json:"inline,omitempty"`   // a column's own .references()
}

// Table finds a table by ID, by database name or by its TypeScript constant.
func (p *Project) Table(name string) *Table {
	for _, match := range []func(*Table) bool{
		func(t *Table) bool { return t.ID == name },
		func(t *Table) bool { return t.Export == name },
		func(t *Table) bool { return t.Name == name },
	} {
		for _, t := range p.Tables {
			if match(t) {
				return t
			}
		}
	}
	return nil
}
