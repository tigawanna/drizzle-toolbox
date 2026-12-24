//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
)

func (s *scene) webview(app *application.App) {
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Canvas benchmark: webview", Width: width, Height: height, URL: "/",
		// The default is no GPU, which would be an unfair match.
		Linux: application.LinuxWindow{WebviewGpuPolicy: application.WebviewGpuPolicyAlways},
	})
}

// handler serves the page, the scene as JSON, and the page's reports.
func (s *scene) handler(r *report) http.Handler {
	_, here, _, _ := runtime.Caller(0)
	dist := filepath.Join(filepath.Dir(here), "web", "dist")
	files := http.FileServerFS(os.DirFS(dist))
	mux := http.NewServeMux()
	mux.Handle("/", files)
	mux.HandleFunc("/graph.json", func(w http.ResponseWriter, _ *http.Request) {
		r.FirstMS = sinceLaunch() // the page draws right after this, so it flatters the webview a little
		go idle(r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.json())
	})
	var cpu time.Duration
	var started atomic.Bool
	mux.HandleFunc("/phase", func(_ http.ResponseWriter, req *http.Request) {
		var stamps []float64
		if req.Method == http.MethodPost {
			if err := json.NewDecoder(req.Body).Decode(&stamps); err != nil {
				panic(err)
			}
		}
		used := cpuTime() - cpu
		if req.URL.Query().Get("name") == "start" && !started.CompareAndSwap(false, true) {
			panic("the page ran its script twice")
		}
		switch req.URL.Query().Get("name") {
		case "pan":
			r.Pan = summarize(stamps, used)
		case "drag":
			r.Drag, r.Finished = summarize(stamps, used), true
			go finish(r)
		}
		cpu = cpuTime()
	})
	return mux
}

func (s *scene) json() map[string]any {
	type column struct {
		Key  string `json:"key"`
		Type string `json:"type"`
	}
	var nodes []map[string]any
	for _, n := range s.nodes {
		var columns []column
		for _, c := range s.project.Table(n.ID).Columns {
			columns = append(columns, column{c.Key, c.Type})
		}
		nodes = append(nodes, map[string]any{
			"id": n.ID, "x": n.Position.X, "y": n.Position.Y, "width": n.Width, "height": n.Height, "columns": columns,
		})
	}
	var edges []map[string]any
	for _, e := range s.edges {
		edges = append(edges, map[string]any{
			"id": e.ID, "source": e.Source, "target": e.Target, "sourceHandle": e.SourceHandle, "targetHandle": e.TargetHandle,
		})
	}
	return map[string]any{
		"nodes": nodes, "edges": edges, "hub": s.hub, "seconds": s.seconds, "settle": settle.Seconds(),
		"cx": s.cx, "cy": s.cy, "rx": s.rx, "ry": s.ry, "header": diagram.HeaderHeight, "row": diagram.RowHeight,
	}
}
