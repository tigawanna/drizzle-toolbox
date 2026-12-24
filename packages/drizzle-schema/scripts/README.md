# compare-with-drizzle.mjs

Checks the sandbox against the real thing: it loads a schema with the project's own
`drizzle-orm`, reads it back with `getTableConfig`, and compares every column, key, index and
check with what `drizzle-inspect` reports.

```bash
go build -o /tmp/drizzle-inspect ./cmd/drizzle-inspect
node scripts/compare-with-drizzle.mjs <path to esbuild's lib/main.js> /tmp/drizzle-inspect <drizzle.config.ts> /tmp/bundle.mjs
```
