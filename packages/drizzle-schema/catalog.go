package schema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ColumnType is an entry of the type palette.
type ColumnType struct {
	Name    string `json:"name"`    // what people pick: timestamptz
	Builder string `json:"builder"` // the Drizzle function: timestamp
	Config  string `json:"config,omitempty"`
}

var catalogs = map[string][]ColumnType{
	"postgresql": {
		{"text", "text", ""}, {"varchar", "varchar", ""}, {"integer", "integer", ""}, {"bigint", "bigint", `{ mode: "number" }`},
		{"serial", "serial", ""}, {"boolean", "boolean", ""}, {"uuid", "uuid", ""},
		{"timestamptz", "timestamp", `{ withTimezone: true }`}, {"timestamp", "timestamp", ""}, {"date", "date", ""},
		{"numeric", "numeric", ""}, {"real", "real", ""}, {"doublePrecision", "doublePrecision", ""},
		{"jsonb", "jsonb", ""}, {"json", "json", ""}, {"smallint", "smallint", ""}, {"time", "time", ""},
	},
	"sqlite": {
		{"text", "text", ""}, {"integer", "integer", ""}, {"real", "real", ""},
		{"boolean", "integer", `{ mode: "boolean" }`}, {"timestamp", "integer", `{ mode: "timestamp" }`},
		{"json", "text", `{ mode: "json" }`}, {"numeric", "numeric", ""}, {"blob", "blob", ""},
	},
	"mysql": {
		{"varchar", "varchar", `{ length: 255 }`}, {"text", "text", ""}, {"int", "int", ""},
		{"bigint", "bigint", `{ mode: "number" }`}, {"serial", "serial", ""}, {"boolean", "boolean", ""},
		{"timestamp", "timestamp", ""}, {"datetime", "datetime", ""}, {"date", "date", ""},
		{"decimal", "decimal", ""}, {"double", "double", ""}, {"json", "json", ""},
		// MySQL's serial is an unsigned bigint, and a foreign key has to match exactly.
		{"ubigint", "bigint", `{ mode: "number", unsigned: true }`}, {"uint", "int", `{ unsigned: true }`},
	},
}

// dialectFamily groups dialects that share a set of builders.
func dialectFamily(dialect string) string {
	switch dialect {
	case "turso", "sqlite", "d1", "d1-http", "expo", "durable-sqlite":
		return "sqlite"
	case "mysql", "singlestore":
		return "mysql"
	}
	return "postgresql"
}

// core is the module a dialect's builders come from, and what its names start with.
func core(dialect string) (module, prefix string) {
	switch {
	case dialect == "singlestore":
		return "drizzle-orm/singlestore-core", "singlestore"
	case dialect == "cockroach" || dialect == "mssql" || dialect == "gel":
		return "drizzle-orm/" + dialect + "-core", dialect
	}
	switch dialectFamily(dialect) {
	case "sqlite":
		return "drizzle-orm/sqlite-core", "sqlite"
	case "mysql":
		return "drizzle-orm/mysql-core", "mysql"
	}
	return "drizzle-orm/pg-core", "pg"
}

// Types lists the column types to offer for a project's database.
func (p *Project) Types() []ColumnType { return slices.Clone(catalogs[dialectFamily(p.Dialect)]) }

var typePattern = regexp.MustCompile(`^([A-Za-z]\w*)(?:\(\s*(\d+)\s*(?:,\s*(\d+)\s*)?\))?$`)

// parseType turns "varchar(255)" into the function to call and its settings.
func parseType(name, dialect string) (builder, config string, err error) {
	m := typePattern.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil {
		return "", "", fmt.Errorf("%q is not a column type: write it like text or varchar(255)", name)
	}
	builder = m[1]
	for _, t := range catalogs[dialectFamily(dialect)] {
		if t.Name == builder {
			builder, config = t.Builder, t.Config
			break
		}
	}
	switch {
	case m[3] != "":
		config = fmt.Sprintf("{ precision: %s, scale: %s }", m[2], m[3])
	case m[2] != "" && (builder == "numeric" || builder == "decimal" || strings.HasPrefix(builder, "time")):
		config = fmt.Sprintf("{ precision: %s }", m[2])
	case m[2] != "" && slices.Contains([]string{"vector", "halfvec", "sparsevec", "bit"}, builder):
		config = fmt.Sprintf("{ dimensions: %s }", m[2])
	case m[2] != "":
		config = fmt.Sprintf("{ length: %s }", m[2])
	}
	return builder, config, nil
}

// defaultCall works out the call that gives a column a default. "now()" and
// "random()" mean the current time and a new UUID, however the database does it.
func defaultCall(value, builder, config, dialect string) (call chainCall, needsSQL bool, err error) {
	family := dialectFamily(dialect)
	switch value {
	case "now()":
		switch {
		case family != "sqlite" && builder != "text" && builder != "varchar":
			return chainCall{name: "defaultNow", args: ""}, false, nil
		case strings.Contains(config, "timestamp"):
			return chainCall{name: "$defaultFn", args: "() => new Date()"}, false, nil
		}
		return chainCall{name: "default", args: "sql`CURRENT_TIMESTAMP`"}, true, nil
	case "random()":
		if builder == "uuid" {
			return chainCall{name: "defaultRandom", args: ""}, false, nil
		}
		return chainCall{name: "$defaultFn", args: "() => crypto.randomUUID()"}, false, nil
	}
	if strings.HasPrefix(value, "sql`") {
		// Accept one template string and nothing after it.
		s, err := scan(value)
		if err != nil || len(s.tokens) != 2 || s.tokens[1].kind != tokenTemplate {
			return chainCall{}, false, fmt.Errorf("%s is not a single sql`...` expression", value)
		}
		return chainCall{name: "default", args: value}, true, nil
	}
	numeric := slices.Contains([]string{"integer", "int", "smallint", "bigint", "serial", "real", "double", "doublePrecision", "tinyint", "mediumint", "float"}, builder)
	switch {
	case value == "null":
		return chainCall{name: "default", args: "null"}, false, nil
	case builder == "boolean" || strings.Contains(config, `"boolean"`):
		if value != "true" && value != "false" {
			return chainCall{}, false, fmt.Errorf("the default of a boolean is true or false, not %q", value)
		}
		return chainCall{name: "default", args: value}, false, nil
	case numeric && !strings.Contains(config, "timestamp"):
		if !numberPattern.MatchString(value) {
			return chainCall{}, false, fmt.Errorf("the default of a number is a number, not %q", value)
		}
		return chainCall{name: "default", args: value}, false, nil
	case strings.HasPrefix(builder, "json") || strings.Contains(config, `"json"`):
		if s, err := scan(value); err != nil || !jsonLike(s) {
			return chainCall{}, false, fmt.Errorf("the default of a JSON column is JSON, such as {} or []")
		}
		return chainCall{name: "default", args: value}, false, nil
	}
	// Someone who types quotes means the text inside them.
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = unquote(value)
	}
	return chainCall{name: "default", args: jsString(value)}, false, nil
}

var numberPattern = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

// jsString writes a string as TypeScript would.
func jsString(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // keep < and & readable
	_ = enc.Encode(s)        // a string always encodes
	return strings.TrimSpace(b.String())
}

// jsonLike accepts only data: no names, calls or templates that would run as code.
func jsonLike(s *source) bool {
	for i, t := range s.tokens {
		switch t.kind {
		case tokenTemplate, tokenRegex:
			return false
		case tokenWord:
			if w := s.str(t); w != "true" && w != "false" && w != "null" {
				return false
			}
		case tokenPunct:
			if !strings.Contains("{}[],:-", s.str(t)) || i == 0 && s.str(t) == "," {
				return false
			}
		}
	}
	return len(s.tokens) > 0
}

// SnakeCase is Drizzle's own rule for turning a property into a column name.
func SnakeCase(s string) string {
	var out []string
	runes := []rune(s)
	start := 0
	isUpper := func(r rune) bool { return r >= 'A' && r <= 'Z' }
	isLower := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' }
	flush := func(end int) {
		if end > start {
			out = append(out, strings.ToLower(string(runes[start:end])))
		}
	}
	for i, r := range runes {
		switch {
		case !isUpper(r) && !isLower(r):
			flush(i)
			start = i + 1
		case i > start && isUpper(r) && isLower(runes[i-1]):
			flush(i)
			start = i
		case i > start && isUpper(r) && isUpper(runes[i-1]) && i+1 < len(runes) && isLower(runes[i+1]):
			flush(i)
			start = i
		}
	}
	flush(len(runes))
	return strings.Join(out, "_")
}

// CamelCase turns a database name into a TypeScript one: blog_posts to blogPosts.
func CamelCase(s string) string {
	parts := strings.Split(SnakeCase(s), "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

// singular is a rough guess, used only to name a new foreign key column.
func singular(s string) string {
	switch {
	case strings.HasSuffix(s, "ies") && len(s) > 4:
		return s[:len(s)-3] + "y"
	case strings.HasSuffix(s, "sses") || strings.HasSuffix(s, "xes") || strings.HasSuffix(s, "ches") || strings.HasSuffix(s, "shes"):
		return s[:len(s)-2]
	case strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "ss") && !strings.HasSuffix(s, "us") && !strings.HasSuffix(s, "is"):
		return s[:len(s)-1]
	}
	return s
}
