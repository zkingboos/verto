import path from "node:path";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  base: "/assets/",
  root: ".",
  resolve: {
    alias: {
      "@": path.resolve(import.meta.dirname, "src"),
    },
  },
  build: {
    outDir: "../internal/web/dist",
    emptyOutDir: true,
    manifest: false,
    // The Go binary embeds only app.js and app.css, so inline fonts and
    // other small assets into the stylesheet instead of emitting extra files.
    assetsInlineLimit: 100_000_000,
    rollupOptions: {
      input: "src/app.jsx",
      output: {
        entryFileNames: "app.js",
        chunkFileNames: "chunks/[name]-[hash].js",
        assetFileNames: "app.[ext]",
      },
    },
  },
});
