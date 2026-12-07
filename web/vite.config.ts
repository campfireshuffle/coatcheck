import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

const daemon = {
  target: 'http://127.0.0.1:7777',
  changeOrigin: true,
  // The daemon rejects foreign origins; the dev server is a trusted stand-in.
  configure: (proxy: { on: (e: 'proxyReq', fn: (req: { removeHeader: (h: string) => void }) => void) => void }) => {
    proxy.on('proxyReq', (req) => req.removeHeader('origin'))
  },
}

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': path.resolve(import.meta.dirname, './src') } },
  build: { outDir: 'dist', emptyOutDir: true },
  server: { proxy: { '/api': daemon, '/oauth': daemon } },
})
