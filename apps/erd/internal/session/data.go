package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tigawanna/drizzle-toolbox/packages/database"
	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"
)

// Connected is the event for a database opening, closing or changing its rules.
const Connected Kind = "connected"

// Data is an open database, and what is allowed on it.
type Data struct {
	DB *database.DB
	// Live is what the database really has, which differs from the schema when a
	// migration has not run.
	Live   map[database.Table][]database.Column
	Edit   bool // rows may be changed from the window
	Agents bool // agents may read rows
}

// ErrNotConnected means no database is open.
var ErrNotConnected = errors.New("no database is connected")

// ErrAgentsMayNot is what an agent is told until the person allows it.
var ErrAgentsMayNot = errors.New("reading rows is switched off. Ask the person to connect the database and turn on \"Agents can read rows\" in the side panel")

// Database returns the open database.
func (s *Session) Database() (Data, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		return Data{}, ErrNotConnected
	}
	return *s.data, nil
}

// FindDatabase works out which database the project uses. It reads .env files,
// so it runs only when someone asks for data.
func (s *Session) FindDatabase() (database.Target, error) {
	workspace, err := s.Workspace()
	if err != nil {
		return database.Target{}, err
	}
	return target(schema.FindConnection(workspace.Path()))
}

// TargetFor makes a target from a URL or path someone typed. It is not stored.
func (s *Session) TargetFor(url string) (database.Target, error) {
	workspace, err := s.Workspace()
	if err != nil {
		return database.Target{}, err
	}
	return target(workspace.Project().ConnectionFor(url))
}

func target(c schema.Connection, err error) (database.Target, error) {
	return database.Target{Dialect: c.Dialect, Driver: c.Driver, URL: c.URL, Token: c.Token, Dir: c.Dir}, err
}

// Connect opens a database in place of any other. Editing starts on only for one
// on this machine: elsewhere it may be production.
func (s *Session) Connect(ctx context.Context, t database.Target) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	db, err := database.Open(ctx, t)
	if err != nil {
		return fmt.Errorf("could not connect: %w", err)
	}
	live, err := db.Tables(ctx)
	if err != nil {
		db.Close()
		return fmt.Errorf("could not list the tables: %w", err)
	}
	s.replaceData(&Data{DB: db, Live: live, Edit: db.Local})
	return nil
}

// Disconnect closes the database.
func (s *Session) Disconnect() { s.replaceData(nil) }

func (s *Session) replaceData(next *Data) {
	s.mu.Lock()
	old := s.data
	s.data = next
	s.mu.Unlock()
	if old != nil {
		old.DB.Close()
	}
	if old != nil || next != nil {
		s.Emit(Event{Kind: Connected})
	}
}

// Allow changes what may be done with the open database.
func (s *Session) Allow(change func(*Data)) {
	s.mu.Lock()
	if s.data != nil {
		change(s.data)
	}
	s.mu.Unlock()
	s.Emit(Event{Kind: Connected})
}

// RefreshTables looks at the database's tables again, after a migration.
func (s *Session) RefreshTables(ctx context.Context) error {
	data, err := s.Database()
	if err != nil {
		return err
	}
	live, err := data.DB.Tables(ctx)
	if err != nil {
		return err
	}
	s.Allow(func(d *Data) {
		if d.DB == data.DB { // not another one, connected meanwhile
			d.Live = live
		}
	})
	return nil
}

// Field is a column as both sides see it.
type Field struct {
	Column *schema.Column // nil when only the database has it
	Live   database.Column
}

// Name is the column's name in the database.
func (f Field) Name() string { return f.Live.Name }

// TableOf names a schema's table for the database package.
func TableOf(t *schema.Table) database.Table { return database.Table{Schema: t.Schema, Name: t.Name} }

// Fields matches a table's columns with the database's. missing lists the ones
// the database does not have yet. ok is false when the whole table is missing.
func (d Data) Fields(t *schema.Table) (fields []Field, missing []string, ok bool) {
	live, ok := d.Live[TableOf(t)]
	if !ok {
		return nil, nil, false
	}
	used := map[string]bool{}
	for _, c := range t.Columns {
		found := false
		for _, l := range live {
			if l.Name == c.Name {
				fields, used[l.Name], found = append(fields, Field{c, l}), true, true
			}
		}
		if !found {
			missing = append(missing, c.Name)
		}
	}
	for _, l := range live {
		if !used[l.Name] {
			fields = append(fields, Field{Live: l})
		}
	}
	return fields, missing, true
}

// KeyOf lists the database names of a table's primary key, or nothing when the
// database lacks part of it.
func KeyOf(t *schema.Table, fields []Field) []string {
	var key []string
	want := 0
	for _, c := range t.Columns {
		if !t.IsPrimary(c) {
			continue
		}
		want++
		for _, f := range fields {
			if f.Column == c {
				key = append(key, f.Live.Name)
			}
		}
	}
	if len(key) != want {
		return nil
	}
	return key
}
