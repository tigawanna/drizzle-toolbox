package ui

import (
	"strconv"
	"testing"
	"time"

	"github.com/tigawanna/drizzle-toolbox/packages/database"
	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
)

func TestCodeDefault(t *testing.T) {
	column := func(kind, mode, live string, key bool) session.Field {
		return session.Field{Column: &schema.Column{DefaultKind: kind, PrimaryKey: key, Config: map[string]any{"mode": mode}}, Live: database.Column{Type: live}}
	}
	if v, ok := codeDefault(column("runtime", "", "text", true)); !ok || len(v) != 36 || v[14] != '4' {
		t.Errorf("a text key got %q", v)
	}
	seconds, _ := codeDefault(column("runtime", "timestamp", "integer", false))
	if n, _ := strconv.ParseInt(seconds, 10, 64); time.Since(time.Unix(n, 0)).Abs() > time.Minute {
		t.Errorf("a time in seconds got %q", seconds)
	}
	millis, _ := codeDefault(column("runtime", "timestamp_ms", "integer", false))
	if n, _ := strconv.ParseInt(millis, 10, 64); time.Since(time.UnixMilli(n)).Abs() > time.Minute {
		t.Errorf("a time in milliseconds got %q", millis)
	}
	// Guessing any other default would put made-up data in the row.
	for _, f := range []session.Field{column("runtime", "", "text", false), column("runtime", "", "integer", true), column("", "", "text", true)} {
		if v, ok := codeDefault(f); ok {
			t.Errorf("%+v was filled with %q", f.Column, v)
		}
	}
}
