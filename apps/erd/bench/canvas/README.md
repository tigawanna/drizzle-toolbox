# Canvas benchmark

Draws one schema with FluidUI or with React Flow in a Wails webview, moves it by script, and prints what it cost as JSON.
Linux only, because it reads `/proc`.

```sh
pnpm install && pnpm --filter @drizzle-toolbox/erd-bench-web build   # the React Flow page, once
cd apps/erd
go build -o bin/canvas-bench ./bench/canvas
bin/canvas-bench -ui fluid   path/to/project
bin/canvas-bench -ui webview path/to/project
```

Keep the window in view while it runs: a covered window stops drawing.

- Both halves use the same tables, positions and camera path, and a window of the same size. Text scaling is cancelled out.
- `pan` moves and zooms the camera together, which is the hardest case. `drag` moves the table with the most links.
- `mb` is proportional memory over every process of the app, so shared libraries are not counted twice. `gpuMb` is what the
  graphics driver holds for it. `cpuPercent` is of one core.
- FluidUI does slightly more in `drag`: it works out again which side each line leaves from, as the app does.
- `startMs` for the webview stops when the page asks for its data, just before it draws, which flatters it a little.

`-cpuprofile file` writes a profile for `go tool pprof`.
