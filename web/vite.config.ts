import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// The SPA is embedded in the Go binary, so it is always served from the same
// origin as the API. In development Vite serves it instead and proxies the API
// through to the Go process, which keeps cookies same-origin and means no CORS
// anywhere — in dev or in production.
export default defineConfig({
  // The app is mounted at /admin, both in dev and once embedded.
  base: "/admin/",
  plugins: [react(), tailwindcss()],
  build: { outDir: "dist", emptyOutDir: true },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      "/admin/api": { target: "http://127.0.0.1:9000", changeOrigin: false },
    },
  },
});
