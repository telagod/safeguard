import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  base: "/",
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:27897",
    },
  },
  build: {
    target: "es2020",
    outDir: "dist",
    cssCodeSplit: true,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return undefined;
          if (
            id.includes("/node_modules/react-dom/") ||
            id.includes("/node_modules/react/") ||
            id.includes("/node_modules/scheduler/")
          ) {
            return "react-vendor";
          }
          if (
            id.includes("/@tanstack/react-query") ||
            id.includes("/@tanstack/query-core") ||
            id.includes("/node_modules/zustand/")
          ) {
            return "state-vendor";
          }
          if (
            id.includes("/@radix-ui/") ||
            id.includes("/@floating-ui/") ||
            id.includes("/node_modules/sonner/") ||
            id.includes("/node_modules/clsx/") ||
            id.includes("/node_modules/tailwind-merge/") ||
            id.includes("/node_modules/react-remove-scroll") ||
            id.includes("/node_modules/aria-hidden/") ||
            id.includes("/node_modules/use-sidecar")
          ) {
            return "ui-vendor";
          }
          if (id.includes("/node_modules/lucide-react/")) {
            return "icons";
          }
          return undefined;
        },
      },
    },
  },
});
