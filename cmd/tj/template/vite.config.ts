import { constants } from "node:zlib";
import solid from "@solidjs/vite-plugin";
import tailwindcss from "@tailwindcss/vite";
import { defineConfig } from "vite";
import { compression, defineAlgorithm } from "vite-plugin-compression2";

export default defineConfig({
  root: "web",
  plugins: [
    solid(),
    tailwindcss(),
    // Precompressed siblings (.gz, .br) are served by the Go binary.
    compression({
      algorithms: [
        defineAlgorithm("gzip", { level: 9 }),
        defineAlgorithm("brotliCompress", {
          params: { [constants.BROTLI_PARAM_QUALITY]: 11 },
        }),
      ],
      threshold: 1024,
      deleteOriginalAssets: false,
    }),
  ],
  build: {
    outDir: "dist",
    emptyOutDir: true,
  },
  server: {
    port: 5173,
    strictPort: true,
    // Go serves the API (PORT from .env, loaded by tj dev). Keep the Host
    // header so its host and origin checks pass.
    proxy: {
      "/api": { target: `http://localhost:${process.env.PORT ?? 8080}`, changeOrigin: false },
    },
  },
});
