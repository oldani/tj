import { fileURLToPath, URL } from "node:url";
import { constants } from "node:zlib";
import solid from "@solidjs/vite-plugin";
import tailwindcss from "@tailwindcss/vite";
import { fileRoutes } from "filesystem-routing/vite";
import { compression, defineAlgorithm } from "vite-plugin-compression2";
import { defineConfig } from "vitest/config";

export default defineConfig({
  root: "web",
  optimizeDeps: { exclude: ["@ui-sdk/core"] },
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./web/src", import.meta.url)),
    },
  },
  // Turnkey client mode: no index.html and no mount file — the plugin generates
  // the entries around src/App.tsx (wrapped in src/Document.tsx) and `vite build`
  // prerenders the shell into a purely static web/dist/client, which Go embeds.
  plugins: [
    solid({ start: true, extensions: [".jsx", ".tsx"], diagnostics: true }),
    fileRoutes({ types: true }),
    tailwindcss(),
    compression({
      algorithms: [
        defineAlgorithm("gzip", { level: 9 }),
        defineAlgorithm("brotliCompress", {
          params: { [constants.BROTLI_PARAM_QUALITY]: 11 },
        }),
      ],
      threshold: 1024,
      exclude: [/\.vite\//],
      deleteOriginalAssets: false,
    }),
  ],
  build: {
    target: "esnext",
    assetsInlineLimit: 0,
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      "/api": { target: `http://localhost:${process.env.PORT ?? 8080}`, changeOrigin: false },
      "/_tj": { target: `http://localhost:${process.env.PORT ?? 8080}`, changeOrigin: false },
    },
  },
  test: {
    environment: "jsdom",
    globals: false,
    setupFiles: ["./vitest-setup.ts"],
    isolate: false,
  },
});
