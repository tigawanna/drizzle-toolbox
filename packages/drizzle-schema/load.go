package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema/internal/sandbox"
)

// Overlay holds unsaved file contents by absolute path.
type Overlay = sandbox.Overlay

// ErrNoConfig means a folder has no drizzle.config file in it.
var ErrNoConfig = errors.New("no drizzle.config file found")

// configName matches drizzle.config.ts and the drizzle.pg.config.ts style that
// projects with more than one database use.
var configName = regexp.MustCompile(`^drizzle(\.[\w-]+|-[\w-]+)?\.config\.[cm]?[jt]s$`)

var scriptFile = regexp.MustCompile(`\.[cm]?[jt]sx?$`)

// FindConfigs lists the Drizzle configs in a folder and its subfolders, nearest
// first. It skips dependencies, build output and hidden folders.
func FindConfigs(root string) ([]string, error) {
	const maxDepth = 6
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil // an unreadable subfolder should not stop the search
		}
		rel, _ := filepath.Rel(root, path)
		if entry.IsDir() {
			name := entry.Name()
			skip := name == "node_modules" || name == "dist" || name == "build" || strings.HasPrefix(name, ".")
			if path != root && (skip || strings.Count(rel, string(filepath.Separator)) >= maxDepth) {
				return filepath.SkipDir
			}
			return nil
		}
		if configName.MatchString(entry.Name()) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(found, func(a, b string) int {
		return strings.Count(a, string(filepath.Separator)) - strings.Count(b, string(filepath.Separator))
	})
	return found, nil
}

// Load reads a project from a drizzle.config file, a folder holding one, or a
// schema file on its own. Files in the overlay are used in place of the disk.
func Load(path string, overlay Overlay) (*Project, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Symlinks are resolved up front so paths match the ones esbuild reports.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		configs, err := FindConfigs(path)
		if err != nil {
			return nil, err
		}
		if len(configs) == 0 {
			return nil, fmt.Errorf("%w in %s", ErrNoConfig, path)
		}
		path = configs[0]
	}

	project := &Project{Dir: filepath.Dir(path)}
	if configName.MatchString(filepath.Base(path)) {
		if err := project.readConfig(path, overlay); err != nil {
			return nil, err
		}
	} else {
		project.schemaFiles = []string{path}
	}
	if err := project.readSchema(overlay); err != nil {
		return nil, err
	}
	return project, nil
}

func (p *Project) readConfig(path string, overlay Overlay) error {
	p.ConfigPath = path
	result, err := sandbox.Config(path, overlay)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	var config struct {
		Schema               []string
		Dialect, Casing, Out string
	}
	if err := json.Unmarshal([]byte(result.JSON), &config); err != nil {
		return err
	}
	if len(config.Schema) == 0 {
		return fmt.Errorf("%s has no schema setting", filepath.Base(path))
	}
	p.Dialect, p.Casing = config.Dialect, config.Casing
	// drizzle-kit resolves these from the folder it is run in, which is the package
	// root even when the config sits deeper. Try the config's folder, then each
	// parent up to the package it belongs to.
	for dir := p.Dir; ; dir = filepath.Dir(dir) {
		if p.schemaFiles, err = expand(config.Schema, dir); err != nil {
			return err
		}
		_, noPackage := os.Stat(filepath.Join(dir, "package.json"))
		if len(p.schemaFiles) > 0 || noPackage == nil || dir == filepath.Dir(dir) {
			break
		}
	}
	if len(p.schemaFiles) == 0 {
		return fmt.Errorf("%s: no files match schema %q", filepath.Base(path), strings.Join(config.Schema, ", "))
	}
	return nil
}

// expand turns the config's schema setting into files, as drizzle-kit does:
// each entry is a glob, and a folder means the files directly inside it.
func expand(patterns []string, dir string) ([]string, error) {
	var files []string
	add := func(path string) {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
		if scriptFile.MatchString(path) && !strings.HasSuffix(path, ".d.ts") && !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	for _, pattern := range patterns {
		if !filepath.IsAbs(pattern) {
			pattern = filepath.Join(dir, pattern)
		}
		matches, err := doublestar.FilepathGlob(pattern)
		if err != nil {
			return nil, fmt.Errorf("schema pattern %q: %w", pattern, err)
		}
		slices.Sort(matches)
		for _, match := range matches {
			info, err := os.Stat(match)
			if err != nil {
				continue
			}
			if !info.IsDir() {
				add(match)
				continue
			}
			entries, err := os.ReadDir(match)
			if err != nil {
				return nil, err
			}
			for _, entry := range entries {
				if !entry.IsDir() {
					add(filepath.Join(match, entry.Name()))
				}
			}
		}
	}
	return files, nil
}

func (p *Project) readSchema(overlay Overlay) error {
	result, err := sandbox.Schema(p.schemaFiles, p.Dir, p.Casing, overlay)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(result.JSON), p); err != nil {
		return err
	}
	p.Files = result.Files
	p.Warnings = append(p.Warnings, result.Warnings...)
	for _, t := range p.Tables {
		if p.Dialect == "" {
			p.Dialect = t.Dialect
		}
		for _, c := range t.Columns {
			c.Type = displayType(c)
		}
	}
	return nil
}

// displayType is the short form of a type shown on the diagram.
func displayType(c *Column) string {
	number := func(key string) string {
		if n, ok := c.Config[key].(float64); ok {
			return fmt.Sprintf("%g", n)
		}
		return ""
	}
	name := c.Builder
	switch {
	case c.SQLType != "":
		name = c.SQLType
	case c.EnumName != "":
		name = c.EnumName
	case c.Builder == "mysqlEnum" || c.Builder == "singlestoreEnum":
		name = "enum"
	case number("length") != "":
		name += "(" + number("length") + ")"
	case number("dimensions") != "":
		name += "(" + number("dimensions") + ")"
	case number("precision") != "" && number("scale") != "":
		name += "(" + number("precision") + ", " + number("scale") + ")"
	case number("precision") != "":
		name += "(" + number("precision") + ")"
	}
	if c.Config["withTimezone"] == true {
		name += "tz"
	}
	// SQLite stores dates, booleans and JSON in plain columns: the mode says which.
	if mode, ok := c.Config["mode"].(string); ok && strings.HasPrefix(c.Builder, "int") || ok && mode == "json" {
		name += " " + mode
	}
	return name + strings.Repeat("[]", c.Dimensions)
}

// Links lists what the diagram draws between tables. A relations() entry that
// repeats a real foreign key is left out, so each link appears once.
func (p *Project) Links() []*Link {
	var links []*Link
	covered := map[string]bool{}
	pair := func(from string, columns []string, to string) string {
		return from + "|" + strings.Join(columns, ",") + "|" + to
	}
	add := func(l *Link) {
		from := p.Table(l.From)
		if from == nil || p.Table(l.To) == nil {
			return
		}
		l.OneToOne = from.uniqueTogether(l.Columns)
		for _, key := range l.Columns {
			if c := from.Column(key); c != nil && !c.NotNull && !from.IsPrimary(c) {
				l.Optional = true
			}
		}
		l.ID = fmt.Sprintf("%s.%s->%s.%s", l.From, strings.Join(l.Columns, "+"), l.To, strings.Join(l.Targets, "+"))
		key := pair(l.From, l.Columns, l.To)
		if covered[key+l.ID] {
			return
		}
		covered[key], covered[key+l.ID] = true, true
		links = append(links, l)
	}
	for _, t := range p.Tables {
		for _, c := range t.Columns {
			for _, r := range c.References {
				add(&Link{From: t.ID, Columns: []string{c.Key}, To: r.Table, Targets: []string{r.Column},
					OnDelete: r.OnDelete, OnUpdate: r.OnUpdate, Inline: true})
			}
		}
		for _, k := range t.ForeignKeys {
			add(&Link{From: t.ID, Columns: k.Columns, To: k.Table, Targets: k.References, OnDelete: k.OnDelete, OnUpdate: k.OnUpdate})
		}
	}
	for _, r := range p.Relations {
		if len(r.Fields) == 0 || len(r.References) == 0 || covered[pair(r.From, r.Fields, r.To)] {
			continue
		}
		// Both ends may name their fields. Skip the mirror image of a link already there.
		if covered[pair(r.To, r.References, r.From)] {
			continue
		}
		add(&Link{From: r.From, Columns: r.Fields, To: r.To, Targets: r.References, Soft: true})
	}
	return links
}

// uniqueTogether reports whether these columns can hold a given value only once.
func (t *Table) uniqueTogether(keys []string) bool {
	same := func(other []string) bool {
		a, b := slices.Clone(keys), slices.Clone(other)
		slices.Sort(a)
		slices.Sort(b)
		return len(a) > 0 && slices.Equal(a, b)
	}
	if len(keys) == 1 {
		if c := t.Column(keys[0]); c != nil && (c.Unique || c.PrimaryKey) {
			return true
		}
	}
	if same(t.PrimaryKey) {
		return true
	}
	for _, i := range t.Indexes {
		if i.Unique && i.Where == "" && same(i.Columns) {
			return true
		}
	}
	return false
}
