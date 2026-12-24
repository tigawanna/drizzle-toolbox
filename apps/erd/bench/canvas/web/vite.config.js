import { defineConfig } from "vite";

// esbuild compiles the JSX, so this needs no React plugin.
export default defineConfig({ esbuild: { jsx: "automatic" }, build: { chunkSizeWarningLimit: 1000 } });
