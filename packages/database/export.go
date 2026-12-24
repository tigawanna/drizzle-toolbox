package database

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"strconv"
	"strings"
)

// WriteCSV writes a result with a header line. NULL becomes an empty field.
func WriteCSV(w io.Writer, r *Result) error {
	out := csv.NewWriter(w)
	line := make([]string, len(r.Columns))
	for i, c := range r.Columns {
		line[i] = c.Name
	}
	if err := out.Write(line); err != nil {
		return err
	}
	for _, row := range r.Rows {
		for i, v := range row {
			line[i] = v.Text
		}
		if err := out.Write(line); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

// WriteJSON writes a result as an array of objects, keeping the columns' order,
// which encoding a Go map would lose.
func WriteJSON(w io.Writer, r *Result) error {
	var b strings.Builder
	b.WriteString("[")
	for n, row := range r.Rows {
		if n > 0 {
			b.WriteString(",")
		}
		b.WriteString("\n  {")
		for i, v := range row {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(jsonText(r.Columns[i].Name) + ": " + jsonValue(v, r.Columns[i].Type))
		}
		b.WriteString("}")
		if b.Len() > 1<<20 {
			if _, err := io.WriteString(w, b.String()); err != nil {
				return err
			}
			b.Reset()
		}
	}
	b.WriteString("\n]\n")
	_, err := io.WriteString(w, b.String())
	return err
}

func jsonText(s string) string {
	var b strings.Builder
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(s) // a string always encodes
	return strings.TrimSpace(b.String())
}

func jsonValue(v Value, kind string) string {
	if v.Null {
		return "null"
	}
	switch {
	case v.Binary:
	case (kind == "bool" || kind == "boolean") && (v.Text == "t" || v.Text == "f"):
		return strconv.FormatBool(v.Text == "t")
	case strings.HasPrefix(kind, "json") && json.Valid([]byte(v.Text)):
		return v.Text
	case IsNumber(kind) && json.Valid([]byte(v.Text)) && len(v.Text) < 16: // a longer number would lose digits in JavaScript
		return v.Text
	}
	return jsonText(v.Text)
}

// IsNumber says whether a column type holds numbers.
func IsNumber(kind string) bool {
	kind = strings.ToLower(kind)
	if strings.Contains(kind, "interval") || strings.Contains(kind, "point") || strings.HasSuffix(kind, "]") || strings.HasPrefix(kind, "_") {
		return false
	}
	for _, name := range []string{"int", "real", "float", "double", "numeric", "decimal", "serial"} {
		if strings.Contains(kind, name) {
			return true
		}
	}
	return false
}
