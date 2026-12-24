// Loads a schema with the project's own drizzle-orm and compares it with the sandbox.
import { createRequire } from "node:module";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { dirname } from "node:path";
const [,, esbuildPath, inspect, config, tmp] = process.argv;
const esbuild = createRequire(import.meta.url)(esbuildPath);
const mine = JSON.parse(execFileSync(inspect, [config], { maxBuffer: 1e9 }));
const core = { postgresql: "pg", sqlite: "sqlite", turso: "sqlite", mysql: "mysql" }[mine.dialect];
const files = mine.__files ?? mine.tables.map(t => t.file).filter((f, i, a) => a.indexOf(f) === i);
const entry = files.map((f, i) => `import * as m${i} from ${JSON.stringify(f)};`).join("\n") +
 `\nimport { getTableConfig } from "drizzle-orm/${core}-core"; import { is, Table, SQL, getTableColumns } from "drizzle-orm"; import { CasingCache } from "drizzle-orm/casing";
 export const mods=[${files.map((_, i) => "m" + i)}]; export { getTableConfig, is, Table, SQL, getTableColumns, CasingCache };`;
const r = await esbuild.build({ stdin: { contents: entry, resolveDir: dirname(files[0]), loader: "ts" }, bundle: true, platform: "node", format: "esm", outfile: tmp, logLevel: "silent",
 banner: { js: "import { createRequire as __cr } from 'node:module'; const require = __cr(import.meta.url);" } });
const m = await import(tmp);
const casing = mine.casing ? new m.CasingCache(mine.casing) : null;
const nm = c => casing && c.keyAsName ? casing.getColumnCasing(c) : c.name;
const truth = new Map();
for (const mod of m.mods) for (const v of Object.values(mod)) if (v && typeof v === "object" && m.is(v, m.Table)) {
  const c = m.getTableConfig(v), id = c.schema ? `${c.schema}.${c.name}` : c.name, cols = m.getTableColumns(v);
  const L = [];
  for (const [key, col] of Object.entries(cols)) L.push(`col ${key} ${nm(col)} nn=${col.notNull} pk=${col.primary} def=${col.hasDefault || !!col.defaultFn || !!col.onUpdateFn} uq=${col.isUnique}`);
  for (const fk of c.foreignKeys) { const r = fk.reference(); const fc = r.foreignColumns[0].table; const fcfg = m.getTableConfig(fc); L.push(`fk ${r.columns.map(nm)} -> ${fcfg.schema ? fcfg.schema + "." : ""}${fcfg.name}(${r.foreignColumns.map(nm)}) d=${(fk.onDelete ?? "").replace("no action","")} u=${(fk.onUpdate ?? "").replace("no action","")}`); }
  for (const p of c.primaryKeys) L.push(`cpk ${p.columns.map(nm)}`);
  for (const i of c.indexes) L.push(`idx ${i.config.name ?? ""} u=${!!i.config.unique} n=${i.config.columns.length}`);
  for (const u of c.uniqueConstraints ?? []) L.push(`uq ${u.name ?? ""} n=${u.columns.length}`);
  for (const k of c.checks) L.push(`chk ${k.name}`);
  truth.set(id, L.sort());
}
let bad = 0, facts = 0; const T = Object.fromEntries(mine.tables.map(t => [t.id, t]));
const cn = (t, keys) => keys.map(k => T[t]?.columns.find(c => c.key === k)?.name ?? k);
for (const t of mine.tables) {
  const L = [];
  for (const c of t.columns) { L.push(`col ${c.key} ${c.name} nn=${c.notNull} pk=${c.primaryKey} def=${c.hasDefault} uq=${c.unique}`);
    for (const r of c.references ?? []) L.push(`fk ${c.name} -> ${r.table}(${cn(r.table, [r.column])}) d=${r.onDelete ?? ""} u=${r.onUpdate ?? ""}`); }
  for (const k of t.foreignKeys) L.push(`fk ${cn(t.id, k.columns)} -> ${k.table}(${cn(k.table, k.references)}) d=${k.onDelete ?? ""} u=${k.onUpdate ?? ""}`);
  if (t.primaryKey?.length) L.push(`cpk ${cn(t.id, t.primaryKey)}`);
  for (const i of t.indexes) L.push(i.constraint ? `uq ${i.name ?? ""} n=${i.columns.length}` : `idx ${i.name ?? ""} u=${i.unique} n=${i.columns.length}`);
  for (const k of t.checks) L.push(`chk ${k.name}`);
  L.sort(); const want = truth.get(t.id) ?? []; facts += want.length;
  for (const x of L) if (!want.includes(x)) { bad++; if (bad < 6) console.log("  extra  ", t.id, x); }
  for (const x of want) if (!L.includes(x)) { bad++; if (bad < 6) console.log("  missing", t.id, x); }
  truth.delete(t.id);
}
for (const id of truth.keys()) { bad++; console.log("  missing table", id); }
console.log(`${bad ? "DIFF" : "OK  "} ${mine.tables.length} tables, ${facts} facts, ${bad} differences`);
