import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "");
  const outDir = env.OUT_DIR?.trim() || "dist";

  return {
    base: "./",
    plugins: [react(), tailwindcss()],
    server: {
      port: 5174,
    },
    build: {
      outDir,
      emptyOutDir: true,
    },
  };
});
