import { fileURLToPath, URL } from "node:url";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import wails from "@wailsio/runtime/plugins/vite";

// Everything the app loads ships with the binary (scripts, styles, fonts and
// images from the local build) and the Wails runtime talks to its own origin
// over HTTP long-polling, so `connect-src 'self'` is enough.
const CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data:",
  "font-src 'self'",
  "connect-src 'self'",
  "object-src 'none'",
  "base-uri 'none'",
  "form-action 'none'",
].join("; ");

/**
 * Injects the Content Security Policy only into production builds. Dev mode is
 * left untouched because Vite's HMR WebSocket and the React refresh preamble
 * (an inline script) would otherwise be blocked by the policy.
 */
function cspPlugin(): Plugin {
  return {
    name: "zelverra-csp",
    apply(config, { command, mode }) {
      return command === "build" && mode === "production";
    },
    transformIndexHtml(html) {
      return {
        html,
        tags: [
          {
            tag: "meta",
            attrs: { "http-equiv": "Content-Security-Policy", content: CSP },
            injectTo: "head-prepend",
          },
        ],
      };
    },
  };
}

// https://vitejs.dev/config/
export default defineConfig({
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  plugins: [react(), tailwindcss(), wails("./bindings"), cspPlugin()],
});
