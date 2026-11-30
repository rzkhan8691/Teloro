import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Clickable preview: the console with an in-browser simulated fleet, built
// with relative paths so the output folder can be opened or hosted anywhere.
export default defineConfig({
  plugins: [react()],
  base: "./",
  build: { outDir: "dist-preview", sourcemap: false, rollupOptions: { input: "preview.html" } },
});
