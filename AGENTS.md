# Working in this repository

A pnpm and Turborepo monorepo of Go tools for Drizzle ORM. Read `docs/plan.md` for why things are as they are.

## Commands

- `pnpm test`, `pnpm vet`, `pnpm erd:build`, `pnpm erd:dev`, `pnpm erd:install`
- Releases: `docs/releasing.md`. A pushed `erd-v*` tag publishes to everyone, so only the owner decides on one.
- Use `go tool wails3` inside `apps/erd`, never a global `wails3`: other projects on this machine need another version.
- See one frame without a window, from `apps/erd`: `WAILS_SHOT=/tmp/shot.png go run . path/to/project`. A production build
  ignores this.
- Drive the running app: run `WAILS_FLUIDUI_MCP=127.0.0.1:8765 go run . path/to/project`, then use the MCP server at
  `/mcp` there (`inspect`, `input`, `screenshot`). Set `XDG_CONFIG_HOME` to a scratch folder to leave real layouts alone.
- `packages/database` tests always cover SQLite. Set `TEST_POSTGRES_URL` and `TEST_MYSQL_URL` to throwaway databases to
  cover those too.

## Rules

- The owner knows frontend work well and is learning Go and Wails. Where Go or the Wails boundary does something that would
  surprise a frontend developer, add a one or two line comment saying why.
- Every edit in `packages/drizzle-schema` goes through `Workspace.apply`, which reloads the schema and checks that nothing
  else changed. Never write a user's file any other way.
- Try changes to editing on copies. Never save to a real project while testing.
- Never connect to a project's own database while testing. Make a throwaway one.
- Secrets: `.env` files are read only when someone asks for data (`FindConnection`), and never while loading a schema. A URL
  is shown only through `database.Describe`. Nothing stores or logs one.
- Rows change only through `DB.Apply`: one transaction, bound values, and each change must hit exactly one row. Agents get
  `Rows` and `Query`, which cannot write.
- FluidUI fires `OnCommit` on Enter alone. Wrap text fields in `App.keep`, or a click elsewhere loses what was typed.
- `buildinfo.ID()` must equal the launcher names in `scripts/`, or the dock shows a generic icon.
- Asset names are shared by `erd-release.yml`, both installers and `internal/updater`. Change them together, and never in
  a way that installed copies cannot follow.
- To try the updater, build with `-X .../internal/updater.apiURL=http://127.0.0.1:PORT` and serve a list of releases there.
- Widgets may only be touched on the UI thread (`App.post`). Work that loads a schema runs off it (`App.run`).
- `internal/session` must not import `internal/ui` or `internal/agent`: both depend on it.
- FluidUI is experimental, so check its API with `go doc github.com/wailsapp/wails/v3/pkg/fluidui <Name>`.
