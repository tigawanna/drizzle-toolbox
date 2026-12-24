//go:build linux

// Canvas draws one schema with one of two toolkits, moves it by script, and
// reports how smooth that was and what it cost. See README.md.
//
//	go run ./bench/canvas -ui fluid   path/to/project
//	go run ./bench/canvas -ui webview path/to/project
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
)

const width, height = 1440, 900

// settle is how long a window gets to finish starting before the clock runs.
const settle = 3 * time.Second

// scene is what both halves draw, and the path the camera takes over it.
type scene struct {
	project        *schema.Project
	nodes          []flow.Node
	edges          []flow.Edge
	hub            string // the table with the most links, which gets dragged
	seconds        float64
	cx, cy, rx, ry float64
}

// report is the result, printed as one line of JSON.
type report struct {
	UI       string  `json:"ui"`
	Tables   int     `json:"tables"`
	Links    int     `json:"links"`
	FirstMS  float64 `json:"startMs"` // launch to the first frame drawn
	Idle     usage   `json:"idle"`
	IdleCPU  float64 `json:"idleCpuPercent"`
	Pan      motion  `json:"pan"`
	Drag     motion  `json:"drag"`
	After    usage   `json:"after"`
	Finished bool    `json:"finished"`
}

// motion describes the frames of one scripted movement.
type motion struct {
	Frames int     `json:"frames"`
	FPS    float64 `json:"fps"`
	P50    float64 `json:"p50Ms"`
	P95    float64 `json:"p95Ms"`
	P99    float64 `json:"p99Ms"`
	Worst  float64 `json:"worstMs"`
	CPU    float64 `json:"cpuPercent"` // of one core, over every process of the app
}

func summarize(stamps []float64, cpu time.Duration) motion {
	if len(stamps) < 3 {
		return motion{Frames: len(stamps)}
	}
	gaps := make([]float64, 0, len(stamps))
	for i := 1; i < len(stamps); i++ {
		gaps = append(gaps, stamps[i]-stamps[i-1])
	}
	slices.Sort(gaps)
	at := func(share float64) float64 { return round(gaps[int(share*float64(len(gaps)-1))]) }
	total := stamps[len(stamps)-1] - stamps[0]
	return motion{
		Frames: len(stamps), FPS: round(float64(len(gaps)) / total * 1000),
		P50: at(.5), P95: at(.95), P99: at(.99), Worst: at(1),
		CPU: round(float64(cpu.Milliseconds()) / total * 100),
	}
}

func round(v float64) float64 { return math.Round(v*10) / 10 }

func main() {
	kind := flag.String("ui", "fluid", "fluid or webview")
	seconds := flag.Float64("seconds", 6, "length of each movement")
	profile := flag.String("cpuprofile", "", "write a CPU profile here, for go tool pprof")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("name a project folder or config")
	}
	if *profile != "" {
		file, err := os.Create(*profile)
		if err != nil {
			log.Fatal(err)
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			log.Fatal(err)
		}
	}
	path, err := filepath.Abs(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	project, err := schema.Load(path, nil)
	if err != nil {
		log.Fatal(err)
	}
	s := newScene(project, *seconds)
	r := &report{UI: *kind, Tables: len(s.nodes), Links: len(s.edges)}

	app := application.New(application.Options{Name: "canvas-bench", Assets: application.AssetOptions{Handler: s.handler(r), DisableLogging: true}})
	if *kind == "webview" {
		s.webview(app)
	} else {
		s.fluid(app, r)
	}
	time.AfterFunc(settle+time.Duration(2*s.seconds+25)*time.Second, func() { finish(r) }) // a hidden window draws nothing: do not wait for ever
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

func finish(r *report) {
	r.After = measure()
	out, _ := json.Marshal(r) // plain numbers, which always encode
	fmt.Println(string(out))
	pprof.StopCPUProfile() // does nothing unless one was started
	os.Exit(0)
}

func newScene(p *schema.Project, seconds float64) *scene {
	nodes, edges := diagram.Build(p, nil)
	s := &scene{project: p, nodes: nodes, edges: edges, seconds: seconds}
	links, most := map[string]int{}, 0
	for _, e := range edges {
		if links[e.Target]++; links[e.Target] > most {
			s.hub, most = e.Target, links[e.Target]
		}
	}
	right, bottom := 0., 0.
	for _, n := range nodes {
		right, bottom = max(right, n.Position.X+n.Width), max(bottom, n.Position.Y+n.Height)
	}
	s.cx, s.cy, s.rx, s.ry = right/2, bottom/2, right*.3, bottom*.25
	return s
}

// sinceLaunch is the time since the process began, which is before main.
func sinceLaunch() float64 { return round(float64(time.Since(launched).Microseconds()) / 1000) }
