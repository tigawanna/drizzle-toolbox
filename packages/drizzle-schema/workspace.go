package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Workspace is an open project with unsaved edits. Edits change file text held
// in memory, and nothing reaches the disk until Save. Every edit is checked by
// loading the edited schema, so one that breaks the project, or that changes
// anything besides what was asked for, is refused.
//
// Its methods are safe to call from several goroutines: the window and the MCP
// server share one.
type Workspace struct {
	mu      sync.Mutex
	path    string
	project *Project
	disk    map[string]string // each edited file as it was when first edited
	overlay Overlay
	undo    []step
	redo    []step
}

type step struct {
	label  string
	before Overlay
}

// Change is an unsaved file.
type Change struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Open loads a project for editing.
func Open(path string) (*Workspace, error) {
	project, err := Load(path, nil)
	if err != nil {
		return nil, err
	}
	target := project.ConfigPath
	if target == "" {
		target = project.schemaFiles[0]
	}
	return &Workspace{path: target, project: project, disk: map[string]string{}, overlay: Overlay{}}, nil
}

// Path is the config or schema file that was opened.
func (w *Workspace) Path() string { return w.path }

// Project returns the schema with the unsaved edits applied. Treat it as
// read-only: an edit makes a new one.
func (w *Workspace) Project() *Project {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.project
}

// Changes lists the unsaved files, by path.
func (w *Workspace) Changes() []Change {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.changes()
}

func (w *Workspace) changes() []Change {
	var out []Change
	for _, path := range slices.Sorted(maps.Keys(w.overlay)) {
		if before := w.disk[path]; before != w.overlay[path] {
			out = append(out, Change{path, before, w.overlay[path]})
		}
	}
	return out
}

// CanUndo and CanRedo return the label of the edit each would act on.
func (w *Workspace) CanUndo() (string, bool) { return w.top(&w.undo) }

// CanRedo returns the label of the edit Redo would bring back.
func (w *Workspace) CanRedo() (string, bool) { return w.top(&w.redo) }

func (w *Workspace) top(steps *[]step) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(*steps) == 0 {
		return "", false
	}
	return (*steps)[len(*steps)-1].label, true
}

// Undo takes back the last edit, and Redo brings it back.
func (w *Workspace) Undo() error { return w.move(&w.undo, &w.redo) }

// Redo applies the last undone edit again.
func (w *Workspace) Redo() error { return w.move(&w.redo, &w.undo) }

func (w *Workspace) move(from, to *[]step) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(*from) == 0 {
		return errors.New("there is nothing to undo or redo")
	}
	last := (*from)[len(*from)-1]
	project, err := Load(w.path, last.before)
	if err != nil {
		return err
	}
	*from = (*from)[:len(*from)-1]
	*to = append(*to, step{last.label, w.overlay})
	w.overlay, w.project = last.before, project
	return nil
}

// Group runs several edits as one: they undo together, and if one of them fails
// none of them stays.
func (w *Workspace) Group(label string, edits func() error) error {
	w.mu.Lock()
	start, redo, overlay, project := len(w.undo), w.redo, w.overlay, w.project
	w.mu.Unlock()
	err := edits()

	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.undo) <= start {
		return err
	}
	w.undo = w.undo[:start]
	if err != nil {
		w.redo, w.overlay, w.project = redo, overlay, project
		return err
	}
	w.undo = append(w.undo, step{label, overlay})
	return nil
}

// ErrDiskChanged means a file was changed by something else since it was read.
var ErrDiskChanged = errors.New("changed on disk since it was opened")

// Save writes the unsaved files. It writes nothing if any of them was changed on
// disk in the meantime.
func (w *Workspace) Save() ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	changes := w.changes()
	for _, c := range changes {
		now, err := os.ReadFile(c.Path)
		if err != nil {
			return nil, err
		}
		if string(now) != c.Before {
			return nil, fmt.Errorf("%s %w", filepath.Base(c.Path), ErrDiskChanged)
		}
	}
	var saved []string
	for _, c := range changes {
		if err := replaceFile(c.Path, c.After); err != nil {
			return saved, err
		}
		w.disk[c.Path] = c.After
		saved = append(saved, c.Path)
	}
	return saved, nil
}

// replaceFile writes beside the file and renames over it, so a crash halfway
// leaves the old file whole rather than a cut-off one.
func replaceFile(path, text string) error {
	// Renaming over a link would replace the link, so write to what it points at.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".drizzle-erd-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name()) // does nothing once the rename has happened
	if _, err := temp.WriteString(text); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temp.Name(), info.Mode()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// Reload reads the project from disk again. With unsaved edits it refuses, unless
// discard is set, because the edits were made to the old text.
func (w *Workspace) Reload(discard bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !discard && len(w.changes()) > 0 {
		return errors.New("there are unsaved changes")
	}
	project, err := Load(w.path, nil)
	if err != nil {
		return err
	}
	w.project, w.overlay, w.disk, w.undo, w.redo = project, Overlay{}, map[string]string{}, nil, nil
	return nil
}

// apply runs an edit against a copy of the unsaved text and keeps the result only
// if it checks out. touched names the tables the edit may change.
func (w *Workspace) apply(label string, touched []string, edit func(*editor) error, check func(*Project) error) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	e := &editor{project: w.project, files: maps.Clone(w.overlay)}
	if err := edit(e); err != nil {
		return err
	}
	next, err := Load(w.path, e.files)
	if err != nil {
		return fmt.Errorf("that change would break the schema: %w", err)
	}
	if err := unchangedExcept(w.project, next, touched); err != nil {
		return err
	}
	if check != nil {
		if err := check(next); err != nil {
			return err
		}
	}
	for path := range e.files {
		if _, known := w.disk[path]; !known {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			w.disk[path] = string(data)
			// Earlier states meant "as on disk" for this file. Spell the text out,
			// or undoing past a save would find the saved text there instead.
			w.overlay[path] = w.disk[path]
			for _, s := range w.undo {
				s.before[path] = w.disk[path]
			}
		}
	}
	w.undo = append(w.undo, step{label, w.overlay})
	w.redo = nil
	w.overlay, w.project = e.files, next
	return nil
}

// unchangedExcept is the safety net under every edit: apart from the tables it
// was meant to change, the schema must read exactly as it did before.
func unchangedExcept(before, after *Project, touched []string) error {
	for _, warning := range after.Warnings {
		if !slices.Contains(before.Warnings, warning) {
			return fmt.Errorf("that change would break the schema: %s", warning)
		}
	}
	index := func(p *Project) map[string]string {
		out := map[string]string{}
		for _, t := range p.Tables {
			data, _ := json.Marshal(t) // plain data, which always encodes
			out[t.ID] = string(data)
		}
		return out
	}
	was, is := index(before), index(after)
	for id := range was {
		if !slices.Contains(touched, id) && was[id] != is[id] {
			return fmt.Errorf("that change would also alter %s, so it was not made", id)
		}
	}
	for id := range is {
		if _, existed := was[id]; !existed && !slices.Contains(touched, id) {
			return fmt.Errorf("that change would also add %s, so it was not made", id)
		}
	}
	return nil
}

// editor is the set of files an edit is working on.
type editor struct {
	project *Project
	files   Overlay
}

func (e *editor) read(path string) (*source, error) {
	text, err := e.files.Read(path)
	if err != nil {
		return nil, err
	}
	s, err := scan(text)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return s, nil
}

func (e *editor) write(path string, changes ...change) error {
	text, err := e.files.Read(path)
	if err != nil {
		return err
	}
	text, err = applyChanges(text, changes)
	if err == nil {
		e.files[path] = text
	}
	return err
}

func (e *editor) table(id string) (*Table, *tableSource, error) {
	t := e.project.Table(id)
	if t == nil {
		return nil, nil, fmt.Errorf("there is no table called %q", id)
	}
	if strings.Contains(filepath.ToSlash(t.File), "/node_modules/") {
		return nil, nil, fmt.Errorf("%s comes from an installed package, so it cannot be edited here", t.ID)
	}
	s, err := e.read(t.File)
	if err != nil {
		return nil, nil, err
	}
	found, err := s.findTable(t)
	return t, found, err
}
