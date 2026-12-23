import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  // The web view of macOS 13, the oldest that Strongroom runs on.
  build: { target: "safari16" },
  plugins: [react()],
  // A long test takes more than Vitest's five seconds on a computer that is slow or busy. What a test waits for
  // has its own two seconds (src/test/setup.ts), so it still fails soon when the page does not show it.
  test: { environment: "jsdom", setupFiles: "src/test/setup.ts", testTimeout: 30_000 },
});
