import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  base: "/assets/",
  root: ".",
  build: {
    outDir: "../internal/web/dist",
    emptyOutDir: true,
    manifest: false,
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
