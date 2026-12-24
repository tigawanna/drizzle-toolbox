# Plan and findings

Written 24 December 2026, against Wails 3.2.0.

## Can FluidUI do this?

Yes, all of it. There is no webview in the app. FluidUI is Wails' experimental toolkit that draws on the GPU, and since
3.2.0 it has a `Flow` widget modelled on React Flow: nodes you drag, handles you connect, zoom, a minimap and box select.

| Needed | How it went |
| --- | --- |
| Draw tables with a row per column | A custom node painter |
| Drag tables, pan, zoom | Built in |
| Drag from column to column to link them | Built in, with two handles per side of each row |
| Lines that switch sides as tables move | Our code, run on every step of a drag |
| Crow's feet | Our code: FluidUI's lines can only end in arrows |
| Drag new tables and columns in | Built in |
| Text fields, selects, dialogs, diffs | Built in |

## What it costs

The same 49 tables and 54 links, drawn by FluidUI and by React Flow in a Wails webview, on an Intel UHD 620 laptop in its
balanced power mode. Run it yourself with the commands in `apps/erd/bench/canvas/README.md`.

| | FluidUI | Webview |
| --- | --- | --- |
| Start to first frame | **0.35 to 0.45 s** | 0.75 s |
| Memory at rest | **about 185 MB** | 340 MB |
| Memory after moving around | about 400 MB | about 395 MB |
| Graphics memory after moving around | **160 MB** | 650 to 685 MB |
| Dragging a table | 36 frames a second | **60** |
| Panning while zooming | 18 frames a second | **56** |
| Processor use while dragging | **0.5 cores** | 1.8 cores |

So FluidUI is lighter and starts faster, and the webview is smoother. A browser slides a picture of the page it already
has, while FluidUI draws the whole canvas again for each frame. Even three tables only reach about 30 to 45 frames a
second on this laptop, so most of the limit is in the toolkit and not in how tables are drawn. A plain pan in the app
itself, without zooming, runs at about 35.

One fix came out of measuring. Text used to follow the zoom exactly, which meant new pictures of every letter on each
frame. Rounding text to half pixels took panning while zooming from 12.6 to about 18.5 frames a second.

These figures are for the canvas alone. The whole app settles at about 280 MB with those 49 tables and 320 MB with two
tables zoomed in, so it is only a little lighter than the webview's canvas. Most of that is FluidUI keeping its largest
batch of icon and letter shapes, which only a change to Wails can fix. An idle window uses no processor time.

**Decision:** stay with FluidUI. It is usable at this size and what the app is for is editing, not animation. If it ever
gets in the way, `internal/session` and `internal/diagram` do not depend on the window, so a webview canvas could replace
`internal/ui` alone.

## How it fits together

```
drizzle.config.ts ──> drizzle-schema ──> session ──> ui     (the window)
   schema files  <──   load and edit      │     └──> agent  (MCP)
                                          └── positions, saved outside the project
```

**Loading.** esbuild bundles the project's own files and goja, a JavaScript engine written in Go, runs them. Imports of
`drizzle-orm` go to a stand-in that records what was called. Compared with the real `drizzle-orm` on the 11 local configs
that had it installed, all 1,913 facts matched.

**Editing.** A small tokenizer finds the text of a table or column, and the edit replaces only that. The result is loaded
before it is accepted. Other tables have to come out identical, and so do the table's other columns, indexes and checks.

**Sharing.** The window and the MCP server hold the same session, so each sees the other's edits, and undo covers both.

**Data.** `drizzle-schema` works out the connection by running the config with the environment and `.env` files, which a
normal load does not get. `database` then talks to it with drivers written in Go. Values stay text from the database to the
screen and back, so a long number or a precise time is never rounded on the way.

The rows are drawn by our own grid (`internal/grid`), because FluidUI's cannot scroll sideways or leave sorting to the
database. Only the page on screen is read, so a table of 200,000 rows opens as fast as a small one. Rows are counted
separately, after they show.

## What comes next

In the order I would do it:

1. Edit indexes, checks and composite keys, and create enums.
2. Show the migration an edit would lead to, by running the project's own `drizzle-kit`.
3. Export the diagram as an image.
4. Show every difference between the schema and the live database. Missing tables and columns are marked already.
5. Try macOS and Windows.
6. Drop WebKitGTK on Linux. Built with `CGO_ENABLED=0 -tags fluidui`, the program links to neither it nor GTK. Wails does
   not document that tag yet, and the app has not been run that way.
