package schema

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file finds where things are in a TypeScript file, without parsing the
// whole language. A scanner splits the text into tokens and skips comments, and
// brackets are paired up, which is enough to find a table's columns and the
// calls chained onto each one.

type tokenKind uint8

const (
	tokenWord tokenKind = iota
	tokenNumber
	tokenString
	tokenTemplate
	tokenRegex
	tokenPunct
)

type token struct {
	kind       tokenKind
	start, end int
	pair       int // for a bracket, the index of its partner
}

type source struct {
	text   string
	tokens []token
}

func scan(text string) (*source, error) {
	s := &source{text: text}
	var open []int
	for i := 0; i < len(text); {
		c := text[i]
		start, kind := i, tokenPunct
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
			continue
		case strings.HasPrefix(text[i:], "//"):
			if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(text)
			}
			continue
		case strings.HasPrefix(text[i:], "/*"):
			n := strings.Index(text[i+2:], "*/")
			if n < 0 {
				return nil, fmt.Errorf("line %d: a comment is not closed", s.line(i))
			}
			i += n + 4
			continue
		case c == '"' || c == '\'':
			end, ok := skipString(text, i)
			if !ok {
				return nil, fmt.Errorf("line %d: a string is not closed", s.line(i))
			}
			i, kind = end, tokenString
		case c == '`':
			end, ok := skipTemplate(text, i)
			if !ok {
				return nil, fmt.Errorf("line %d: a template string is not closed", s.line(i))
			}
			i, kind = end, tokenTemplate
		case c == '/' && s.regexAllowed():
			end, ok := skipRegex(text, i)
			if !ok {
				i++
				break
			}
			i, kind = end, tokenRegex
		case c >= '0' && c <= '9':
			for i < len(text) && (isWordByte(text[i]) || text[i] == '.') {
				i++
			}
			kind = tokenNumber
		case isWordByte(c) || c >= utf8.RuneSelf:
			for i < len(text) {
				r, size := utf8.DecodeRuneInString(text[i:])
				if r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
					break
				}
				i += size
			}
			if i == start { // a character that belongs to no word, such as an emoji
				_, size := utf8.DecodeRuneInString(text[i:])
				i += size
			}
			kind = tokenWord
		case strings.HasPrefix(text[i:], "..."):
			i += 3
		case strings.HasPrefix(text[i:], "=>"):
			i += 2
		default:
			i++
		}
		t := token{kind: kind, start: start, end: i, pair: -1}
		if kind == tokenPunct {
			switch c {
			case '(', '[', '{':
				open = append(open, len(s.tokens))
			case ')', ']', '}':
				if len(open) == 0 {
					return nil, fmt.Errorf("line %d: unexpected %q", s.line(start), c)
				}
				from := open[len(open)-1]
				open = open[:len(open)-1]
				if want := map[byte]byte{'(': ')', '[': ']', '{': '}'}[text[s.tokens[from].start]]; want != c {
					return nil, fmt.Errorf("line %d: expected %q but found %q", s.line(start), want, c)
				}
				t.pair, s.tokens[from].pair = from, len(s.tokens)
			}
		}
		s.tokens = append(s.tokens, t)
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("line %d: a bracket is not closed", s.line(s.tokens[open[len(open)-1]].start))
	}
	return s, nil
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func skipString(text string, i int) (int, bool) {
	quote := text[i]
	for i++; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case quote:
			return i + 1, true
		case '\n':
			return 0, false
		}
	}
	return 0, false
}

// skipTemplate passes over a template string, including the ${} parts, which may
// hold strings and templates of their own.
func skipTemplate(text string, i int) (int, bool) {
	for i++; i < len(text); i++ {
		switch {
		case text[i] == '\\':
			i++
		case text[i] == '`':
			return i + 1, true
		case strings.HasPrefix(text[i:], "${"):
			var ok bool
			if i, ok = skipHole(text, i+2); !ok {
				return 0, false
			}
			i--
		}
	}
	return 0, false
}

// skipHole passes over the code of a ${} part, from just inside its opening brace
// to just after its closing one.
func skipHole(text string, i int) (int, bool) {
	for depth := 1; i < len(text); {
		ok := true
		switch text[i] {
		case '{':
			depth++
			i++
		case '}':
			depth--
			i++
			if depth == 0 {
				return i, true
			}
		case '"', '\'':
			i, ok = skipString(text, i)
		case '`':
			i, ok = skipTemplate(text, i)
		default:
			i++
		}
		if !ok {
			return 0, false
		}
	}
	return 0, false
}

// embedded returns the code inside the ${} parts of every template string, each
// part as a source of its own whose offsets still count from the start of the file.
func (s *source) embedded() []*source {
	var out []*source
	for _, t := range s.tokens {
		if t.kind != tokenTemplate {
			continue
		}
		for i := t.start + 1; i < t.end; i++ {
			if s.text[i] == '\\' {
				i++
				continue
			}
			if !strings.HasPrefix(s.text[i:t.end], "${") {
				continue
			}
			end, ok := skipHole(s.text, i+2)
			if !ok {
				break
			}
			if part, err := scan(s.text[i+2 : end-1]); err == nil {
				for j := range part.tokens {
					part.tokens[j].start += i + 2
					part.tokens[j].end += i + 2
				}
				part.text = s.text
				out = append(append(out, part), part.embedded()...)
			}
			i = end - 1
		}
	}
	return out
}

func skipRegex(text string, i int) (int, bool) {
	class := false
	for i++; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '\n':
			return 0, false
		case '/':
			if !class {
				for i++; i < len(text) && isWordByte(text[i]); i++ {
				}
				return i, true
			}
		}
	}
	return 0, false
}

// regexAllowed tells a regular expression from a division: a slash after a value
// divides it, and anywhere else it opens a pattern.
func (s *source) regexAllowed() bool {
	if len(s.tokens) == 0 {
		return true
	}
	last := s.tokens[len(s.tokens)-1]
	switch last.kind {
	case tokenWord:
		return s.str(last) == "return" || s.str(last) == "typeof"
	case tokenPunct:
		return !strings.Contains(")]}", s.str(last))
	}
	return false
}

func (s *source) str(t token) string { return s.text[t.start:t.end] }

func (s *source) is(i int, text string) bool {
	return i >= 0 && i < len(s.tokens) && s.tokens[i].kind != tokenString && s.str(s.tokens[i]) == text
}

func (s *source) line(offset int) int { return strings.Count(s.text[:offset], "\n") + 1 }

// span is a run of tokens, first to last inclusive.
type span struct{ first, last int }

func (s *source) spanText(p span) string { return s.text[s.tokens[p.first].start:s.tokens[p.last].end] }

// split divides what is between a bracket and its partner at the top-level commas.
func (s *source) split(open int) []span {
	var parts []span
	end := s.tokens[open].pair
	first := open + 1
	for i := open + 1; i <= end; i++ {
		if i == end || s.is(i, ",") {
			if i > first {
				parts = append(parts, span{first, i - 1})
			}
			first = i + 1
			continue
		}
		// The commas in .$type<Map<string, number>>() do not separate anything here.
		// A less-than sign is told apart by having no bracket after its closing half.
		if next := s.skipTypes(i); next > i && s.is(next, "(") {
			i = next - 1
			continue
		}
		if s.tokens[i].pair > i {
			i = s.tokens[i].pair
		}
	}
	return parts
}

// tableSource is where a table's definition sits in its file.
type tableSource struct {
	*source
	name      string // the constant it is assigned to
	statement span   // from "export" or "const" to the closing semicolon
	callee    span   // pgTable, p.pgTable, auth.table...
	call      int    // the opening bracket of the call
	args      []span
	object    int    // the opening brace of the columns
	param     string // t, in pgTable("x", (t) => ({...}))
	props     []property
}

type property struct {
	span
	key    string // empty for a spread
	value  span
	spread bool
}

func (s *source) findTable(t *Table) (*tableSource, error) {
	var fallback *tableSource
	for i := range s.tokens {
		if !s.is(i, "const") && !s.is(i, "let") && !s.is(i, "var") || i+3 >= len(s.tokens) {
			continue
		}
		table, ok := s.tableAt(i)
		if !ok {
			continue
		}
		if table.name == t.Export {
			return table.withColumns()
		}
		first := s.tokens[table.args[0].first]
		if first.kind == tokenString && unquote(s.str(first)) == t.Name {
			fallback = table
		}
	}
	if fallback != nil {
		return fallback.withColumns()
	}
	return nil, fmt.Errorf("could not find where %s is defined, so it can only be changed in the source", t.ID)
}

// tableAt reads `const name = callee("sql_name", columns, ...)` at a declaration.
func (s *source) tableAt(decl int) (*tableSource, bool) {
	if s.tokens[decl+1].kind != tokenWord {
		return nil, false
	}
	eq := decl + 2
	if s.is(eq, ":") { // a type annotation
		for eq < len(s.tokens) && !s.is(eq, "=") && !s.is(eq, ";") {
			eq++
		}
	}
	if !s.is(eq, "=") {
		return nil, false
	}
	i := eq + 1
	for i+1 < len(s.tokens) && s.tokens[i].kind == tokenWord && s.is(i+1, ".") {
		i += 2
	}
	call := s.skipTypes(i + 1)
	if i+1 >= len(s.tokens) || s.tokens[i].kind != tokenWord || !s.is(call, "(") {
		return nil, false
	}
	t := &tableSource{source: s, name: s.str(s.tokens[decl+1]), callee: span{eq + 1, i}, call: call, object: -1}
	if t.args = s.split(t.call); len(t.args) < 2 {
		return nil, false
	}
	first, last := decl, s.tokens[t.call].pair
	if s.is(first-1, "export") {
		first--
	}
	if s.is(last+1, ";") {
		last++
	}
	t.statement = span{first, last}
	return t, true
}

func (t *tableSource) withColumns() (*tableSource, error) {
	columns := t.args[1]
	i := columns.first
	if !t.is(i, "{") {
		// A callback: (t) => ({...}) or t => ({...}).
		arrow := i
		for arrow <= columns.last && !t.is(arrow, "=>") {
			if t.tokens[arrow].kind == tokenWord && t.param == "" {
				t.param = t.str(t.tokens[arrow])
			}
			arrow++
		}
		if !t.is(arrow+1, "(") || !t.is(arrow+2, "{") {
			return nil, fmt.Errorf("the columns of %s are not written as a plain object, so they can only be changed in the source", t.name)
		}
		i = arrow + 2
	}
	t.object = i
	for _, part := range t.split(i) {
		p := property{span: part}
		switch first := t.tokens[part.first]; {
		case t.is(part.first, "..."):
			p.spread = true
		case part.first+1 <= part.last && t.is(part.first+1, ":") && (first.kind == tokenWord || first.kind == tokenString):
			p.key = t.str(first)
			if first.kind == tokenString {
				p.key = unquote(p.key)
			}
			p.value = span{part.first + 2, part.last}
		case first.kind == tokenWord:
			p.key, p.value = t.str(first), part // shorthand: { id }
		}
		t.props = append(t.props, p)
	}
	return t, nil
}

func (t *tableSource) property(key string) (property, bool) {
	for _, p := range t.props {
		if p.key == key {
			return p, true
		}
	}
	return property{}, false
}

// chain is a column's value taken apart: varchar("name", {...}).notNull().unique()
type chain struct {
	base  string   // varchar
	args  []string // "name" and {...}
	calls []chainCall

	// The first call as it was written and as this file would write it. While
	// base and args are untouched, the original text is kept.
	original, rebuilt string
}

type chainCall struct {
	name, args string
	types      string // <"a" | "b">, in .$type<"a" | "b">()
	lead       string // the line break, indent or comment before the dot
}

func (s *source) chain(value span) (chain, error) {
	var c chain
	fail := fmt.Errorf("line %d: this column is not written as a chain of calls, so it can only be changed in the source", s.line(s.tokens[value.first].start))
	i := value.first
	for i < value.last && s.tokens[i].kind == tokenWord && s.is(i+1, ".") {
		i += 2
	}
	open := s.skipTypes(i + 1)
	if s.tokens[i].kind != tokenWord || !s.is(open, "(") {
		return c, fail
	}
	c.base = s.spanText(span{value.first, open - 1})
	for _, arg := range s.split(open) {
		c.args = append(c.args, s.spanText(arg))
	}
	c.original, c.rebuilt = s.spanText(span{value.first, s.tokens[open].pair}), c.head()
	for i = s.tokens[open].pair + 1; i <= value.last; {
		if !s.is(i, ".") || i+2 > value.last || s.tokens[i+1].kind != tokenWord {
			return c, fail
		}
		open := s.skipTypes(i + 2)
		if !s.is(open, "(") {
			return c, fail
		}
		end := s.tokens[open].pair
		c.calls = append(c.calls, chainCall{
			name:  s.str(s.tokens[i+1]),
			args:  s.text[s.tokens[open].end:s.tokens[end].start],
			types: s.text[s.tokens[i+1].end:s.tokens[open].start],
			lead:  s.text[s.tokens[i-1].end:s.tokens[i].start],
		})
		i = end + 1
	}
	return c, nil
}

// skipTypes steps over a list of type arguments, <A, B<C>>, if one starts here.
func (s *source) skipTypes(i int) int {
	if !s.is(i, "<") {
		return i
	}
	depth := 0
	for j := i; j < len(s.tokens); j++ {
		switch {
		case s.is(j, "<"):
			depth++
		case s.is(j, ">"):
			if depth--; depth == 0 {
				return j + 1
			}
		case s.tokens[j].pair > j:
			j = s.tokens[j].pair
		}
	}
	return i
}

func (c *chain) head() string { return c.base + "(" + strings.Join(c.args, ", ") + ")" }

func (c *chain) index(names ...string) int {
	for i, call := range c.calls {
		for _, name := range names {
			if call.name == name {
				return i
			}
		}
	}
	return -1
}

func (c *chain) remove(names ...string) {
	kept := c.calls[:0]
	for _, call := range c.calls {
		drop := false
		for _, name := range names {
			drop = drop || call.name == name
		}
		if !drop {
			kept = append(kept, call)
		}
	}
	c.calls = kept
}

func (c *chain) set(name, args string) {
	if i := c.index(name); i >= 0 {
		c.calls[i].args = args
		return
	}
	call := chainCall{name: name, args: args}
	// With one call to a line, a new one gets a line too.
	if n := len(c.calls); n > 0 {
		if lead := c.calls[n-1].lead; strings.TrimSpace(lead) == "" {
			call.lead = lead
		}
	}
	c.calls = append(c.calls, call)
}

func (c *chain) String() string {
	var b strings.Builder
	if head := c.head(); head == c.rebuilt {
		b.WriteString(c.original)
	} else {
		b.WriteString(head)
	}
	for _, call := range c.calls {
		b.WriteString(call.lead + "." + call.name + call.types + "(" + call.args + ")")
	}
	return b.String()
}

// importSource is one `import { a, b } from "module"`.
type importSource struct {
	statement span
	module    string
	namespace string // p, in import * as p from "..."
	open      int    // the opening brace, or -1
	typeOnly  bool
	names     []span
}

func (s *source) imports() []importSource {
	var out []importSource
	for i := 0; i < len(s.tokens); i++ {
		if !s.is(i, "import") || s.is(i+1, "(") || s.is(i+1, ".") || s.is(i-1, ".") {
			continue
		}
		im := importSource{open: -1, typeOnly: s.is(i+1, "type") && !s.is(i+2, "from") && !s.is(i+2, ",")}
		for j := i + 1; j < len(s.tokens); j++ {
			switch {
			case s.is(j, "{"):
				im.open = j
				im.names = s.split(j)
				j = s.tokens[j].pair
			case s.is(j, "as") && s.is(j-1, "*"):
				im.namespace = s.str(s.tokens[j+1])
			case s.tokens[j].kind == tokenString:
				im.module = unquote(s.str(s.tokens[j]))
				im.statement = span{i, j}
				if s.is(j+1, ";") {
					im.statement.last++
				}
			}
			if im.module != "" || s.is(j, ";") {
				i = j
				break
			}
		}
		if im.module != "" {
			out = append(out, im)
		}
	}
	return out
}

// localName is what an import specifier is called in the file: b, in `a as b`.
func (s *source) localName(p span) string { return s.str(s.tokens[p.last]) }

func unquote(s string) string {
	if len(s) < 2 {
		return s
	}
	return regexp.MustCompile(`\\(.)`).ReplaceAllString(s[1:len(s)-1], "$1")
}

// change replaces part of a file.
type change struct {
	start, end int
	text       string
}

func applyChanges(text string, changes []change) (string, error) {
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
	var b strings.Builder
	at := 0
	for _, c := range changes {
		if c.start < at {
			return "", errors.New("this part of the file is written in a way that cannot be edited here, so change it in the source")
		}
		b.WriteString(text[at:c.start] + c.text)
		at = c.end
	}
	b.WriteString(text[at:])
	return b.String(), nil
}
