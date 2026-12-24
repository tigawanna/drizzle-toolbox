//go:build linux

package main

import (
	"math"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/flow"
	"github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
)

// fluid shows the scene the way the app does, with the app's own painter.
func (s *scene) fluid(app *application.App, r *report) {
	painter := &diagram.Painter{}
	canvas := fluidui.NewFlow("canvas", fluidui.FlowProps{
		Nodes: s.nodes, Edges: s.edges, FitView: true, MinZoom: .05, MaxZoom: 2.5,
		HideHandles: true, NodePainter: painter.Paint, Background: fluidui.FlowBackgroundDots, BackgroundGap: 24,
	})
	links := s.project.Links()
	var phase int // 0 settling, 1 panning, 2 dragging
	var start time.Time
	var stamps []float64
	var cpu time.Duration
	begin := func(next int) { phase, start, stamps, cpu = next, time.Now(), nil, cpuTime() }

	app.Window.NewFluidUIWindow(application.FluidUIWindowOptions{
		Title: "Canvas benchmark: FluidUI", Width: width, Height: height,
		Content: window.Content(func() fluidui.Element { return canvas.Element.Fill() }, window.WithView(func(v *window.View) {
			first := true
			// While settling there is nothing to do, so let the window sleep.
			v.NextUpdate = func() time.Duration {
				if phase == 0 && !first {
					return max(time.Millisecond, settle-time.Since(start))
				}
				return 0
			}
			// Update runs once before each frame, as requestAnimationFrame does.
			v.Update = func() bool {
				if first {
					first, r.FirstMS, start = false, sinceLaunch(), time.Now()
					go idle(r)
				}
				t := time.Since(start).Seconds()
				if phase == 0 {
					if t > settle.Seconds() {
						begin(1)
					}
					return phase == 1
				}
				stamps = append(stamps, t*1000)
				b := canvas.Root().Bounds
				hub, _ := flow.NodeByID(s.nodes, s.hub)
				switch {
				case t < s.seconds && phase == 1:
					zoom := .7 + .35*math.Sin(t*.9)
					x, y := s.cx+s.rx*math.Cos(t*.7), s.cy+s.ry*math.Sin(t*1.1)
					canvas.SetViewport(flow.Viewport{X: b.W/2 - x*zoom, Y: b.H/2 - y*zoom, Zoom: zoom})
				case phase == 1:
					r.Pan = summarize(stamps, cpuTime()-cpu)
					const zoom = .7
					canvas.SetViewport(flow.Viewport{X: b.W/2 - hub.Position.X*zoom, Y: b.H/2 - hub.Position.Y*zoom, Zoom: zoom})
					begin(2)
				case t < s.seconds:
					// The app reroutes every line on each step of a drag, so this does too.
					nodes := canvas.Nodes()
					for i := range nodes {
						if nodes[i].ID == s.hub {
							nodes[i].Position = flow.XYPosition{X: hub.Position.X + 200*math.Sin(t*2), Y: hub.Position.Y + 150*math.Cos(t*1.5)}
						}
					}
					if err := canvas.SetData(nodes, diagram.Edges(links, nodes)); err != nil {
						panic(err) // the benchmark built this data, so it is a bug here
					}
				default:
					r.Drag, r.Finished = summarize(stamps, cpuTime()-cpu), true
					phase = 0
					start = time.Now().Add(time.Hour)
					go finish(r)
				}
				return true
			}
		})),
	})
}

// idle measures the window once it has nothing left to do.
func idle(r *report) {
	time.Sleep(settle - 1500*time.Millisecond)
	before := cpuTime()
	time.Sleep(time.Second)
	r.IdleCPU = round(float64((cpuTime() - before).Milliseconds()) / 10)
	r.Idle = measure()
}
