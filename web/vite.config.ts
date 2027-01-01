/// <reference types="vitest/config" />
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { type Plugin, defineConfig } from "vite";

const LEADING_SLASHES_RE = /^\/+/;
const DIGITS_RE = /^\d+$/;

function enforceLocalhostOrigin(): Plugin {
  return {
    name: "enforce-localhost-origin",
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const host = req.headers.host ?? "";
        const isLoopbackIPv4 = host === "127.0.0.1" || host.startsWith("127.0.0.1:");
        if (!isLoopbackIPv4) {
          next();
          return;
        }

        const method = req.method?.toUpperCase();
        if (method !== "GET" && method !== "HEAD") {
          next();
          return;
        }

        const rawUrl = req.url ?? "/";
        const safeUrl = `/${rawUrl.replace(LEADING_SLASHES_RE, "")}`;
        const queryIndex = safeUrl.indexOf("?");
        const pathname = queryIndex >= 0 ? safeUrl.slice(0, queryIndex) : safeUrl;
        if (pathname === "/api" || pathname.startsWith("/api/")) {
          next();
          return;
        }

        const rawPort = host.startsWith("127.0.0.1:") ? host.slice("127.0.0.1:".length) : "";
        const port = DIGITS_RE.test(rawPort) ? rawPort : String(server.config.server.port ?? 5173);

        res.writeHead(308, { Location: `http://localhost:${port}${safeUrl}` });
        res.end();
      });
    },
  };
}

export default defineConfig({
  plugins: [enforceLocalhostOrigin(), react(), tailwindcss()],
  build: {
    outDir: "../internal/web/dist",
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: "http://127.0.0.1:7777",
        changeOrigin: false,
      },
    },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    globals: false,
    css: false,
    coverage: {
      provider: "v8",
      reporter: ["text", "lcov"],
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/main.tsx", "src/test/**", "src/**/*.test.{ts,tsx}"],
    },
  },
});
