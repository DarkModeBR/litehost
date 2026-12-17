import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

// The dev panel (`litehost-panel serve --dev`) listens here; its Origin check only accepts
// this exact origin, so the proxy rewrites Origin on HTTP and WebSocket requests (R22).
const PANEL = 'http://127.0.0.1:8080'

// bootstrap-icons' stylesheet lists a .woff fallback after the .woff2. Every browser the panel
// targets reads woff2, so the fallback is dropped to keep ~180 KB out of the embedded bundle.
function woff2Only() {
  return {
    name: 'litehost-woff2-only',
    enforce: 'pre',
    transform(code, id) {
      if (!/bootstrap-icons[\\/]font[\\/]bootstrap-icons(\.min)?\.css/.test(id)) return null
      return code.replace(/,\s*url\("?fonts\/bootstrap-icons\.woff\?[^)]*\)\s*format\("woff"\)/, '')
    },
  }
}

export default defineConfig({
  plugins: [woff2Only(), svelte()],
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
