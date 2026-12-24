package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindConnection(t *testing.T) {
	// Each case is a way a real project was seen to do it.
	cases := map[string]struct{ config, url, token, fail string }{
		"env file beside the config": {
			config: `export default { dialect: "postgresql", dbCredentials: { url: process.env.ERD_URL! } };`,
			url:    "postgres://u:p@localhost/one",
		},
		"dotenv with a path": {
			config: `import { config } from "dotenv"; import { resolve } from "node:path"; import { fileURLToPath } from "node:url";
				const root = fileURLToPath(new URL(".", import.meta.url));
				for (const p of [resolve(root, "nope/.env"), resolve(root, "../site/.env")]) config({ path: p, override: false });
				const url = process.env.SITE_URL ?? "file:x.db";
				export default { dialect: "turso", dbCredentials: { url, authToken: process.env.SITE_TOKEN } };`,
			url: "libsql://db.example", token: "a#b",
		},
		"a .env read by hand": {
			config: `import { readFileSync } from "node:fs"; import { resolve } from "node:path";
				const line = readFileSync(resolve(__dirname, "../site/.env"), "utf8").split("\n").find((l) => l.startsWith("SITE_URL="));
				export default { dialect: "postgresql", dbCredentials: { url: line!.slice(9).replace(/^["']|["']$/g, "") } };`,
			url: "libsql://db.example",
		},
		"the newest file in a folder": {
			config: `import fs from "node:fs"; import path from "node:path"; const dir = path.resolve("data");
				if (!fs.existsSync(dir)) throw new Error("no folder");
				const files = fs.readdirSync(dir).filter((f) => f.endsWith(".sqlite")).map((f) => path.join(dir, f))
					.sort((a, b) => fs.statSync(b).mtimeMs - fs.statSync(a).mtimeMs);
				export default { dialect: "sqlite", dbCredentials: { url: files[0] } };`,
			url: "DIR/data/app.sqlite",
		},
		"separate parts": {
			config: `export default { dialect: "mysql", dbCredentials: { host: "db", user: "me", password: "p@ss", database: "shop" } };`,
			url:    "mysql://me:p%40ss@db:3306/shop",
		},
		"missing variable": {
			config: `if (!process.env.ERD_NOT_SET) throw new Error("ERD_NOT_SET is required"); export default {};`,
			fail:   "ERD_NOT_SET is required",
		},
		"exit": {
			config: `if (!process.env.ERD_NOT_SET) { console.error("set it first"); process.exit(1); } export default {};`,
			fail:   "set it first",
		},
		"none": {config: `export default { dialect: "sqlite", schema: "./s.ts" };`, fail: "no dbCredentials"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "db")
			for path, body := range map[string]string{
				"db/drizzle.config.ts": c.config, "db/.env": "export ERD_URL=\"postgres://u:p@localhost/one\"\n",
				"site/.env": "# comment\nSITE_URL='libsql://db.example'\nSITE_TOKEN=a#b # note\n", "db/data/app.sqlite": "",
			} {
				path = filepath.Join(root, path)
				must(t, os.MkdirAll(filepath.Dir(path), 0o755))
				must(t, os.WriteFile(path, []byte(body), 0o644))
			}
			got, err := FindConnection(filepath.Join(dir, "drizzle.config.ts"))
			if c.fail != "" {
				if err == nil || !strings.Contains(err.Error(), c.fail) {
					t.Fatalf("error is %v, want %q", err, c.fail)
				}
				return
			}
			must(t, err)
			if want := strings.Replace(c.url, "DIR", dir, 1); got.URL != want || got.Token != c.token {
				t.Fatalf("got %q %q, want %q %q", got.URL, got.Token, want, c.token)
			}
		})
	}
}

// Loading a schema must never see the real environment or files.
func TestSchemaSeesNoSecrets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ERD_SECRET", "hunter2")
	must(t, os.WriteFile(filepath.Join(dir, "drizzle.config.ts"), []byte(`export default { dialect: "sqlite", schema: "./s.ts" };`), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "s.ts"), []byte(`import { readFileSync } from "node:fs"; import { sqliteTable, text } from "drizzle-orm/sqlite-core";
		export const a = sqliteTable("a", { b: text().default(process.env.ERD_SECRET + String(readFileSync("/etc/hostname"))) });`), 0o644))
	w, err := Open(dir)
	must(t, err)
	if d := w.Project().Tables[0].Columns[0].Default; strings.Contains(d, "hunter2") {
		t.Fatalf("the schema read the environment: %q", d)
	}
}
