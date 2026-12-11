import path from 'node:path'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { defineConfig } from 'vitest/config'

// The control plane API listens on 127.0.0.1:8099 by default (HACO_LISTEN_ADDR).
// Override with HACO_API for a control plane on another port or host.
const api = process.env.HACO_API ?? 'http://127.0.0.1:8099'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': path.resolve(import.meta.dirname, 'src') } },
  server: {
    proxy: {
      '/v1': {
        target: api,
        changeOrigin: true,
        ws: true,
        // The control plane accepts a shell WebSocket or a forward start/stop
        // only when its Origin is its own host; in dev the page's origin is the
        // Vite server's, so say it is the API's, as the proxy does for Host.
        configure: (proxy) => {
          proxy.on('proxyReqWs', (req) => req.setHeader('origin', api))
          proxy.on('proxyReq', (req) => {
            if (req.getHeader('origin')) req.setHeader('origin', api)
          })
        },
      },
    },
  },
  test: { environment: 'node', include: ['src/**/*.test.ts'] },
})
