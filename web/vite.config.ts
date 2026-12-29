import preact from '@preact/preset-vite'
import { defineConfig } from 'vitest/config'

// The development server forwards /api, the WebSocket included, to a running
// server. That server checks Origin, so start it with FW_PUBLIC_URL set to the
// address of this development server (http://localhost:5173).
// The variable has no FW_ prefix because the server rejects unknown FW_ ones.
const backend = process.env.FLEETWORK_BACKEND ?? 'http://localhost:8080'

export default defineConfig({
  plugins: [preact()],
  resolve: {
    // zustand's React binding runs on Preact.
    alias: { react: 'preact/compat', 'react-dom': 'preact/compat' }
  },
  server: {
    proxy: {
      '/api': { target: backend, ws: true }
    }
  },
  build: {
    outDir: '../internal/frontend/dist',
    emptyOutDir: true,
    // The Content-Security-Policy is default-src 'self': no data: URIs and no
    // inline scripts.
    assetsInlineLimit: 0,
    modulePreload: { polyfill: false }
  },
  test: {
    environment: 'jsdom',
    server: { deps: { inline: ['zustand'] } },
    setupFiles: './src/test/setup.ts'
  }
})
