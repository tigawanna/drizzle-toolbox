// Package sandbox runs a project's TypeScript inside this process, with no Node,
// no network and no file access beyond the source files it imports.
//
// esbuild turns the entry file and everything it imports into one script, and
// goja, a JavaScript engine written in Go, runs it. The drizzle-orm imports are
// swapped for shim.js, which records what the schema declares.
package sandbox

import (
	_ "embed" // lets the go:embed line below put shim.js inside the binary
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
)

//go:embed shim.js
var shimSource string

// shimProgram is compiled once and reused: every load starts with the same shim.
var shimProgram = sync.OnceValue(func() *goja.Program {
	return goja.MustCompile("drizzle-shim.js", shimSource, true)
})

// timeout stops a schema that never finishes, such as an endless loop.
const timeout = 10 * time.Second

// Overlay holds unsaved file contents by absolute path. A file in it is read
// from here instead of the disk, which is how an edit is checked before saving.
type Overlay map[string]string

// Read returns a file's contents, preferring the overlay.
func (o Overlay) Read(path string) (string, error) {
	if text, ok := o[path]; ok {
		return text, nil
	}
	data, err := os.ReadFile(path)
	return string(data), err
}

// Result is the JSON a run produced and the project files it read.
type Result struct {
	JSON     string
	Files    []string
	Warnings []string
}

// Config evaluates a drizzle.config file.
func Config(path string, overlay Overlay) (Result, error) {
	entry := fmt.Sprintf("import * as c from %s;\nglobalThis.__erdResult = globalThis.__erdConfig(c);", quote(path))
	return run(entry, filepath.Dir(path), "", overlay, nil)
}

// Host is what a config may use while it is asked for its database: environment
// variables and the reading of files. It still has no network and cannot write.
type Host struct {
	Env map[string]string
	// ReadEnv parses a .env file, or returns nil when there is none.
	ReadEnv func(path string) map[string]string
}

// Connection evaluates a drizzle.config file for its credentials. The result
// holds secrets, so it must not be logged or handed to an agent.
func Connection(path string, overlay Overlay, host Host) (Result, error) {
	entry := fmt.Sprintf("import * as c from %s;\nglobalThis.__erdResult = globalThis.__erdConnection(c);", quote(path))
	return run(entry, filepath.Dir(path), "", overlay, &host)
}

func (h *Host) install(vm *goja.Runtime) error {
	type stat struct {
		Modified int64 `json:"modified"`
		Size     int64 `json:"size"`
		Folder   bool  `json:"folder"`
	}
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	// goja turns these Go functions into JavaScript ones. Returning nil gives null.
	err := vm.Set("__erdHost", map[string]any{
		"read": func(path string) any {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			return string(data)
		},
		"list": func(path string) any {
			entries, err := os.ReadDir(path)
			if err != nil {
				return nil
			}
			names := make([]any, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			return vm.NewArray(names...)
		},
		"stat": func(path string) any {
			info, err := os.Stat(path)
			if err != nil {
				return nil
			}
			return stat{info.ModTime().UnixMilli(), info.Size(), info.IsDir()}
		},
		"env": func(path string) any {
			if vars := h.ReadEnv(path); vars != nil {
				return vars
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	env := vm.NewObject()
	for name, value := range h.Env {
		if err := env.Set(name, value); err != nil {
			return err
		}
	}
	connect, _ := goja.AssertFunction(vm.Get("__erdConnect"))
	_, err = connect(goja.Undefined(), env)
	return err
}

// Schema evaluates schema files and collects the tables they export.
func Schema(paths []string, dir, casing string, overlay Overlay) (Result, error) {
	var imports, list strings.Builder
	for i, p := range paths {
		fmt.Fprintf(&imports, "import * as m%d from %s;\n", i, quote(p))
		fmt.Fprintf(&list, "[%s, m%d],", quote(p), i)
	}
	entry := imports.String() + "globalThis.__erdResult = globalThis.__erdCollect([" + list.String() + "]);"
	return run(entry, dir, casing, overlay, nil)
}

func quote(s string) string {
	b, _ := json.Marshal(s) // a JSON string is also a valid JavaScript string
	return string(b)
}

func run(entry, dir, casing string, overlay Overlay, host *Host) (Result, error) {
	b := &bundler{overlay: overlay, files: map[string]bool{}, stubbed: map[string]bool{}}
	code, err := b.bundle(entry, dir)
	if err != nil {
		return Result{}, err
	}

	vm := goja.New()
	vm.SetMaxCallStackSize(2000)
	// The timer runs on its own goroutine; Interrupt is the one goja call that is
	// safe to make from outside the goroutine running the script.
	timer := time.AfterFunc(timeout, func() { vm.Interrupt("the schema took longer than " + timeout.String() + " to load") })
	defer timer.Stop()

	if _, err := vm.RunProgram(shimProgram()); err != nil {
		return Result{}, fmt.Errorf("start sandbox: %w", err)
	}
	if _, err := vm.RunString(fmt.Sprintf("__erdInit(%s, %s)", quote(dir), quote(casing))); err != nil {
		return Result{}, fmt.Errorf("start sandbox: %w", err)
	}
	if host != nil {
		if err := host.install(vm); err != nil {
			return Result{}, fmt.Errorf("start sandbox: %w", err)
		}
	}
	if _, err := vm.RunScript("schema.js", code); err != nil {
		return Result{}, friendlyError(err)
	}
	out := vm.Get("__erdResult")
	if out == nil || goja.IsUndefined(out) {
		return Result{}, errors.New("the schema loaded but returned nothing")
	}
	return Result{JSON: out.String(), Files: b.fileList(), Warnings: b.warnings()}, nil
}

// friendlyError keeps the message of a thrown error and drops goja's stack trace.
func friendlyError(err error) error {
	var thrown *goja.Exception
	if errors.As(err, &thrown) {
		return fmt.Errorf("the project's code threw an error: %s", thrown.Value().String())
	}
	return err
}

// bundler carries the state esbuild's plugin callbacks share. esbuild calls them
// from many goroutines at once, so the maps are guarded by a mutex.
type bundler struct {
	overlay Overlay
	mu      sync.Mutex
	files   map[string]bool
	stubbed map[string]bool
}

func (b *bundler) fileList() []string {
	out := make([]string, 0, len(b.files))
	for f := range b.files {
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}

func (b *bundler) warnings() []string {
	var out []string
	for name := range b.stubbed {
		out = append(out, fmt.Sprintf("Import %q was not found, so anything it provides was ignored.", name))
	}
	slices.Sort(out)
	return out
}

const shimNamespace = "erd-shim"

func (b *bundler) bundle(entry, dir string) (string, error) {
	result := api.Build(api.BuildOptions{
		Stdin:         &api.StdinOptions{Contents: entry, ResolveDir: dir, Sourcefile: "erd-entry.ts", Loader: api.LoaderTS},
		AbsWorkingDir: dir,
		Bundle:        true,
		Write:         false,
		Format:        api.FormatIIFE,
		Platform:      api.PlatformNeutral,
		MainFields:    []string{"module", "main"},
		Conditions:    []string{"import", "module", "node", "default"},
		Target:        api.ES2017,
		LogLevel:      api.LogLevelSilent,
		TreeShaking:   api.TreeShakingFalse,
		Loader: map[string]api.Loader{
			".sql": api.LoaderText, ".md": api.LoaderText, ".css": api.LoaderEmpty,
			".svg": api.LoaderEmpty, ".png": api.LoaderEmpty, ".wasm": api.LoaderEmpty, ".node": api.LoaderEmpty,
		},
		Plugins: []api.Plugin{{Name: "erd", Setup: b.setup}},
	})
	if len(result.Errors) > 0 {
		return "", bundleError(result.Errors, dir)
	}
	return string(result.OutputFiles[0].Contents), nil
}

func bundleError(messages []api.Message, dir string) error {
	var lines []string
	for i, m := range messages {
		if i == 3 {
			lines = append(lines, fmt.Sprintf("and %d more", len(messages)-i))
			break
		}
		line := m.Text
		if m.Location != nil {
			file := m.Location.File
			if rel, err := filepath.Rel(dir, file); err == nil && filepath.IsAbs(file) {
				file = rel
			}
			line = fmt.Sprintf("%s:%d: %s", file, m.Location.Line, m.Text)
		}
		lines = append(lines, line)
	}
	return errors.New(strings.Join(lines, "; "))
}

// nested marks a resolve this plugin started itself, so it is not caught twice.
type nested struct{}

func (b *bundler) setup(build api.PluginBuild) {
	build.OnResolve(api.OnResolveOptions{Filter: `.*`}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
		if _, ok := args.PluginData.(nested); ok || args.Kind == api.ResolveEntryPoint {
			return api.OnResolveResult{}, nil
		}
		shim := func(name string) (api.OnResolveResult, error) {
			return api.OnResolveResult{Path: name, Namespace: shimNamespace}, nil
		}
		name := strings.TrimPrefix(args.Path, "node:")
		if name != args.Path || isNodeBuiltin(name) {
			return shim(name)
		}
		if name == "drizzle-orm" || strings.HasPrefix(name, "drizzle-orm/") ||
			name == "drizzle-kit" || strings.HasPrefix(name, "drizzle-kit/") {
			return shim(name)
		}

		relative := strings.HasPrefix(name, ".") || filepath.IsAbs(name)
		// An unsaved new file exists only in the overlay, where esbuild cannot see it.
		if relative {
			if path, ok := b.overlayFile(name, args.ResolveDir); ok {
				return api.OnResolveResult{Path: path}, nil
			}
		}
		found := build.Resolve(args.Path, api.ResolveOptions{
			ResolveDir: args.ResolveDir, Importer: args.Importer, Kind: args.Kind, PluginData: nested{},
		})
		if len(found.Errors) > 0 {
			if relative {
				return api.OnResolveResult{}, nil // let esbuild report it, with the line number
			}
			b.mu.Lock()
			b.stubbed[args.Path] = true
			b.mu.Unlock()
			return shim(name)
		}
		// Workspace packages are symlinks to source, so their real path is outside
		// node_modules and they are bundled. An installed package is only worth
		// running when it builds Drizzle tables itself.
		if strings.Contains(filepath.ToSlash(found.Path), "/node_modules/") && !usesDrizzle(found.Path) {
			return shim(name)
		}
		return api.OnResolveResult{Path: found.Path, Namespace: found.Namespace, PluginData: nil}, nil
	})

	build.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: shimNamespace}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
		code := fmt.Sprintf("module.exports = globalThis.__erdModule(%s);", quote(args.Path))
		return api.OnLoadResult{Contents: &code, Loader: api.LoaderJS}, nil
	})

	build.OnLoad(api.OnLoadOptions{Filter: `\.[cm]?[jt]sx?$`, Namespace: "file"}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
		text, err := b.overlay.Read(args.Path)
		if err != nil {
			return api.OnLoadResult{}, err
		}
		b.mu.Lock()
		b.files[args.Path] = true
		b.mu.Unlock()
		// Imports are hoisted above this call, so it runs right before the file's own
		// code and tells the shim which file the next tables belong to. It stays on
		// line 1 so that line numbers in errors are still right.
		text = fmt.Sprintf("globalThis.__erdFile(%s);", quote(args.Path)) +
			strings.NewReplacer(
				"import.meta.url", quote("file://"+filepath.ToSlash(args.Path)),
				"__dirname", quote(filepath.ToSlash(filepath.Dir(args.Path))),
				"__filename", quote(filepath.ToSlash(args.Path)),
			).Replace(text)
		loader := api.LoaderTS
		if strings.HasSuffix(args.Path, "x") {
			loader = api.LoaderTSX
		}
		return api.OnLoadResult{Contents: &text, Loader: loader, ResolveDir: filepath.Dir(args.Path)}, nil
	})
}

func (b *bundler) overlayFile(name, dir string) (string, bool) {
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	stem := strings.TrimSuffix(path, ".js")
	for _, candidate := range []string{path, path + ".ts", stem + ".ts", filepath.Join(path, "index.ts")} {
		if _, ok := b.overlay[candidate]; ok {
			return candidate, true
		}
	}
	return "", false
}

// usesDrizzle reports whether an installed package lists drizzle-orm itself.
func usesDrizzle(path string) bool {
	for dir := filepath.Dir(path); filepath.Base(dir) != "node_modules" && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			continue
		}
		var pkg struct {
			Name                           string
			Dependencies, PeerDependencies map[string]string
		}
		if json.Unmarshal(data, &pkg) != nil || pkg.Name == "" {
			continue // a nested package.json that only sets "type"
		}
		return pkg.Dependencies["drizzle-orm"] != "" || pkg.PeerDependencies["drizzle-orm"] != ""
	}
	return false
}

func isNodeBuiltin(name string) bool {
	root, _, _ := strings.Cut(name, "/")
	return slices.Contains([]string{
		"assert", "async_hooks", "buffer", "child_process", "crypto", "events", "fs", "http", "https", "module",
		"net", "os", "path", "perf_hooks", "process", "stream", "string_decoder", "timers", "tls", "tty", "url",
		"util", "v8", "vm", "worker_threads", "zlib",
	}, root)
}
