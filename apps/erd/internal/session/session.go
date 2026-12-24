// Package session holds the open project. The window and the MCP server both work
// through one Session, so an edit made by either shows up in the other.
package session

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
)

// Kind says what an Event is about.
type Kind string

const (
	Opened  Kind = "opened"  // another project is open
	Changed Kind = "changed" // the schema, or what is unsaved, changed
	Moved   Kind = "moved"   // tables moved without the user dragging them
	Reveal  Kind = "reveal"  // something asked for a table to be shown
	Notice  Kind = "notice"  // a message for the user
)

// Event tells listeners that something happened.
type Event struct {
	Kind  Kind
	Table string
	Text  string
}

// ErrNoProject means nothing is open yet.
var ErrNoProject = errors.New("no project is open: open a folder with a drizzle.config file first")

// Session is safe to use from any goroutine.
type Session struct {
	stateDir string

	mu        sync.Mutex
	workspace *schema.Workspace
	positions map[string]diagram.Point
	listeners []func(Event)
	stamps    map[string]time.Time // when each project file was last written
	stale     bool                 // the disk changed while there were unsaved edits
	data      *Data                // the open database, if any
}

// New makes a session that remembers layouts and recent projects in stateDir.
func New(stateDir string) *Session {
	return &Session{stateDir: stateDir, positions: map[string]diagram.Point{}}
}

// DefaultStateDir is a folder in the user's own configuration, so that opening a
// project never adds files to it.
func DefaultStateDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "drizzle-erd")
}

// Listen calls fn for every event, on whichever goroutine caused it.
func (s *Session) Listen(fn func(Event)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

// Emit sends an event to every listener.
func (s *Session) Emit(e Event) {
	s.mu.Lock()
	listeners := slices.Clone(s.listeners)
	s.mu.Unlock() // released first, because a listener may call back into the session
	for _, fn := range listeners {
		fn(e)
	}
}

// Workspace returns the open project.
func (s *Session) Workspace() (*schema.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil {
		return nil, ErrNoProject
	}
	return s.workspace, nil
}

// Open opens a project. It refuses to drop unsaved edits to the current one.
func (s *Session) Open(path string) error {
	if current, err := s.Workspace(); err == nil && len(current.Changes()) > 0 {
		return errors.New("save or undo the unsaved changes before opening another project")
	}
	workspace, err := schema.Open(path)
	if err != nil {
		return err
	}
	positions := map[string]diagram.Point{}
	if data, err := os.ReadFile(s.layoutFile(workspace.Path())); err == nil {
		// A layout that cannot be read is only lost positions: start afresh.
		_ = json.Unmarshal(data, &positions)
	}
	s.mu.Lock()
	s.workspace, s.positions, s.stale = workspace, positions, false
	s.stamps = stamps(workspace.Project())
	s.mu.Unlock()
	s.Disconnect() // the database belonged to the last project
	s.remember(workspace.Path())
	s.Emit(Event{Kind: Opened})
	tidyMemory()
	return nil
}

// tidyMemory hands back what bundling and running the schema left behind. Go would
// otherwise hold on to it for minutes, and an idle app has no use for it.
func tidyMemory() {
	time.AfterFunc(2*time.Second, debug.FreeOSMemory) // after the first frames are drawn
}

// Edit runs a change to the schema and tells everyone about it.
func (s *Session) Edit(change func(*schema.Workspace) error) error {
	workspace, err := s.Workspace()
	if err != nil {
		return err
	}
	if err := change(workspace); err != nil {
		return err
	}
	s.Emit(Event{Kind: Changed})
	return nil
}

// Save writes the unsaved files.
func (s *Session) Save() ([]string, error) {
	workspace, err := s.Workspace()
	if err != nil {
		return nil, err
	}
	saved, err := workspace.Save()
	s.mu.Lock()
	s.stamps = stamps(workspace.Project()) // our own writes are not outside changes
	if err == nil {
		s.stale = false
	}
	s.mu.Unlock()
	if len(saved) > 0 {
		s.Emit(Event{Kind: Changed})
	}
	return saved, err
}

// Positions returns where the tables are.
func (s *Session) Positions() map[string]diagram.Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]diagram.Point, len(s.positions))
	for id, at := range s.positions {
		out[id] = at
	}
	return out
}

// Move stores new table positions. The window calls it after a drag, and passes
// quiet because it already shows them.
func (s *Session) Move(moved map[string]diagram.Point, quiet bool) error {
	workspace, err := s.Workspace()
	if err != nil {
		return err
	}
	s.mu.Lock()
	for id, at := range moved {
		s.positions[id] = at
	}
	data, err := json.MarshalIndent(s.positions, "", "  ")
	s.mu.Unlock()
	if err == nil {
		err = write(s.layoutFile(workspace.Path()), data)
	}
	if !quiet {
		s.Emit(Event{Kind: Moved})
	}
	return err
}

// Arrange lays out every table again.
func (s *Session) Arrange() error {
	workspace, err := s.Workspace()
	if err != nil {
		return err
	}
	project := workspace.Project()
	return s.Move(diagram.Arrange(project, project.Links()), false)
}

// RenameTable renames a table and keeps its place on the canvas.
func (s *Session) RenameTable(table, name string) (string, error) {
	workspace, err := s.Workspace()
	if err != nil {
		return "", err
	}
	old := workspace.Project().Table(table)
	id, err := workspace.RenameTable(table, name)
	if err != nil {
		return "", err
	}
	if at, ok := s.Positions()[old.ID]; ok {
		if err := s.Move(map[string]diagram.Point{id: at}, true); err != nil {
			return id, err
		}
	}
	s.Emit(Event{Kind: Changed})
	return id, nil
}

// Watch checks the project's files every second and reloads when an editor saves
// one. It never returns, so give it a goroutine.
func (s *Session) Watch() {
	for range time.Tick(time.Second) {
		s.check()
	}
}

func (s *Session) check() {
	workspace, err := s.Workspace()
	if err != nil {
		return
	}
	now := stamps(workspace.Project())
	s.mu.Lock()
	same := len(now) == len(s.stamps)
	for path, at := range now {
		same = same && s.stamps[path].Equal(at)
	}
	s.stamps = now
	unsaved := len(workspace.Changes()) > 0
	warn := unsaved && !same && !s.stale
	// Remember a change that has to wait, so that it is loaded once nothing is unsaved.
	reload := !unsaved && (!same || s.stale)
	s.stale = unsaved && (!same || s.stale)
	s.mu.Unlock()
	if warn {
		s.Emit(Event{Kind: Notice, Text: "The schema files changed on disk. Undo your unsaved changes to load them."})
	}
	if !reload {
		return
	}
	if err := workspace.Reload(false); err != nil {
		// Usually a file saved halfway through being written. The next save fixes it.
		s.Emit(Event{Kind: Notice, Text: "Could not reload the schema: " + err.Error()})
		return
	}
	s.mu.Lock()
	s.stamps = stamps(workspace.Project())
	s.mu.Unlock()
	s.Emit(Event{Kind: Changed})
}

func stamps(p *schema.Project) map[string]time.Time {
	out := map[string]time.Time{}
	for _, path := range append(slices.Clone(p.Files), p.ConfigPath) {
		if info, err := os.Stat(path); err == nil {
			out[path] = info.ModTime()
		}
	}
	return out
}

// Recent lists the projects opened lately, newest first, leaving out any that
// have gone.
func (s *Session) Recent() []string {
	var paths []string
	if data, err := os.ReadFile(filepath.Join(s.stateDir, "recent.json")); err == nil {
		_ = json.Unmarshal(data, &paths) // a damaged list is an empty one
	}
	return slices.DeleteFunc(paths, func(path string) bool {
		_, err := os.Stat(path)
		return err != nil
	})
}

func (s *Session) remember(path string) {
	recent := slices.DeleteFunc(s.Recent(), func(p string) bool { return p == path })
	recent = append([]string{path}, recent...)
	if data, err := json.Marshal(recent[:min(len(recent), 8)]); err == nil {
		_ = write(filepath.Join(s.stateDir, "recent.json"), data) // a convenience, not worth an error
	}
}

func (s *Session) layoutFile(project string) string {
	sum := sha256.Sum256([]byte(project))
	return filepath.Join(s.stateDir, "layouts", hex.EncodeToString(sum[:8])+".json")
}

func write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
