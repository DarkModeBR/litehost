import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

// The dev panel (`litehost-panel serve --dev`) listens here; its Origin check only accepts
// this exact origin, so the proxy rewrites Origin on HTTP and WebSocket requests (R22).
const PANEL = 'http://127.0.0.1:8080'

export default defineConfig({
  plugins: [svelte()],
  server: {
    proxy: {
      '/api': {
        target: PANEL,
        ws: true,
        changeOrigin: true,
        configure(proxy) {
          proxy.on('proxyReq', (proxyReq) => proxyReq.setHeader('Origin', PANEL))
          proxy.on('proxyReqWs', (proxyReq) => proxyReq.setHeader('Origin', PANEL))
        },
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
  test: {
    include: ['src/**/*.test.js'],
  },
})
