import { defineConfig } from "vitest/config";
export default defineConfig({
  resolve: { dedupe: ["react", "react-dom"] },
  // The gallery's samples read the Mermaid reference the model is given
  // (oss/tiles/view/mermaid-reference.md).
  server: { fs: { allow: [".", "../viewer", "../schema", "../tiles/view"] } },
  test: {
    environment: "jsdom",
    maxWorkers: 2,
    include: ["src/**/*.test.{ts,tsx}", "gallery/**/*.test.{ts,tsx}"],
    setupFiles: ["./vitest.setup.ts"],
  },
});
