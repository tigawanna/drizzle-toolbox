# Drizzle toolbox

Tools for projects that use [Drizzle ORM](https://orm.drizzle.team). The first one is **Drizzle ERD**, a desktop app
that opens a project, draws its schema as a diagram, writes your edits back to the TypeScript, and lets you browse and
edit the rows in its database.

![A diagram in Drizzle ERD](docs/images/erd.png)

## Install

Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/tigawanna/drizzle-toolbox/main/scripts/install.sh | sh
```

Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/tigawanna/drizzle-toolbox/main/scripts/install.ps1 | iex
```

This installs the newest [release](https://github.com/tigawanna/drizzle-toolbox/releases) for you only, after checking its
checksum. Linux needs GTK 4 and WebKitGTK 6, so Ubuntu 24.04, Debian 13 or later. The app offers newer versions in its
status bar. To look for them, it contacts GitHub when it starts and every six hours.

## Run it from source

You need Go 1.27, Node 22 with pnpm, and on Linux the GTK 4 and WebKitGTK 6 development packages.

| Command | What you get |
| --- | --- |
| `pnpm erd:install` | This checkout installed as **Drizzle ERD (dev)** and `drizzle-erd-dev`, beside any released copy. Add `--remove` to undo it |
| `pnpm erd:dev path/to/project` | The app, rebuilt and reopened each time you save a Go file |
| `pnpm erd:build` | Only the program, in `apps/erd/bin/drizzle-erd` |

The Wails version is pinned in `apps/erd/go.mod`, so the `wails3` you have installed for other projects is neither used nor
changed. To publish a version, see [docs/releasing.md](docs/releasing.md).

## What it does

- **Reads the real schema.** It finds `drizzle.config`, follows `schema`, and runs those files with a stand-in for
  `drizzle-orm`. It needs no `node_modules`, database or environment variables. Postgres, MySQL and SQLite work.
- **Edits by hand.** Drag a table or a column type onto the canvas. Drag from the dot beside a column to another column
  to make a foreign key. Click a column or a line to change it on the right.
- **Keeps your code yours.** An edit changes only the characters it has to, so comments and formatting stay. Every edit is
  checked by loading the schema again, and refused if anything else would change.
- **Saves when you say so.** Edits wait in memory. **Review** shows them as a diff, and **Save** writes the files.
- **Works with agents.** See below.

![Reviewing unsaved changes](docs/images/review.png)

Table positions are kept in your own config folder (`~/.config/drizzle-erd` on Linux), so projects get no extra files.

## Look at the data

Press **Ctrl+2** for rows and **Ctrl+3** for SQL. The database comes from your `drizzle.config`, `.env` files included, or
you can paste a URL, which is not stored. Postgres, MySQL, SQLite files, Turso and local D1 are supported.

![Rows in Drizzle ERD](docs/images/data.png)

- **Rows:** filter, sort by several columns, page, edit cells, add and delete rows, and export as CSV or JSON. Changes wait
  until you press **Save**, which makes all of them or none.
- **Links:** Ctrl+click a foreign key to open the row it points at. The panel on the right lists links both ways.
- **SQL:** run one statement or several, stop a slow one, and go back to recent ones.
- **What has not been migrated:** tables and columns that are only in the schema are marked.

What keeps your data safe:

| | On this machine | Anywhere else |
| --- | --- | --- |
| Connects | By itself | When you press **Connect** |
| Editing starts | On | Off |
| Asks before | Deletes, and SQL that would drop, empty or change a whole table | Every change |

## Connect an agent

While the app is open it serves MCP on this computer only. **Copy MCP command** in the corner gives you the line to run:

```sh
claude mcp add --transport http drizzle-erd http://127.0.0.1:7433/mcp
```

The agent then works on the diagram you are looking at. Its edits appear as it makes them, and you can undo them, review
them and save them. To use the tools with no window:

```sh
claude mcp add drizzle-erd -- /path/to/drizzle-erd mcp /path/to/project
```

Agents cannot see rows until you turn on **Agents can read rows** in the side panel, or start the command above with
`mcp --data`. They can never change rows.

## What it cannot do yet

- Tables and columns made by your own helper functions or spread in from a shared object show up, but have to be edited in
  the source. The same goes for `foreignKey()`, indexes and checks.
- Renaming a column's TypeScript key updates the schema files, not the application code that uses it.
- It does not make migrations. Run `drizzle-kit` after saving.
- Rows of a table without a primary key can be added but not changed. Binary values are shown but not edited.
- A new row gets a UUID or the current time where your code has `$defaultFn`, because the function itself is not run.
- PGlite folders, the AWS Data API and hosted D1 cannot be opened. Turso has only been tried against a stand-in server.
- Only Linux has been tried. The Windows and macOS programs are built, but nobody has used them yet.

## Layout

| Folder | What it is |
| --- | --- |
| `apps/erd` | The desktop app and its MCP server |
| `apps/erd/bench/canvas` | FluidUI against React Flow in a webview |
| `packages/drizzle-schema` | The Go package that loads and edits schemas, for other tools to build on |
| `packages/database` | The Go package that reads and changes rows, for other tools to build on |
| `scripts` | Installing, packaging and the dev build |
| `docs/plan.md` | Why it is built this way, and what comes next |
| `docs/releasing.md` | How to publish a version, and how updates work |
