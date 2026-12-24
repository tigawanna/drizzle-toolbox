// Runs the app and rebuilds it as you edit:  pnpm erd:dev [project]
//
// Wails watches only the app's own folder, so a change in packages/ would go
// unnoticed. This writes a file that Wails does watch whenever one happens.
import { spawn } from "node:child_process";
import { watch, writeFileSync } from "node:fs";
import { resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const erd = resolve(root, "apps/erd");

let timer;
watch(resolve(root, "packages"), { recursive: true }, (_, file) => {
  if (!file?.endsWith(".go") || file.endsWith("_test.go")) return;
  clearTimeout(timer); // editors save in several steps
  timer = setTimeout(() => writeFileSync(resolve(erd, "packages-changed.txt"), `${file} ${Date.now()}\n`), 150);
});

const env = { ...process.env };
// The app opens this the way it reopens a project after an update.
if (process.argv[2]) env.DRIZZLE_ERD_REOPEN = resolve(process.env.INIT_CWD ?? ".", process.argv[2]);
const wails = spawn("go", ["tool", "wails3", "dev"], { cwd: erd, env, stdio: "inherit" });
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => wails.kill(signal));
wails.on("exit", (code) => process.exit(code ?? 0));
