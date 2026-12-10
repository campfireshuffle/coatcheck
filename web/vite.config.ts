import { readFileSync } from 'node:fs'
import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'

/** Files served as-is from their packages, so the page never fetches them from a CDN. */
const packaged: Record<string, string> = {
  'fonts/AlloVariableFriendly.woff2': 'allo-font/fonts/webfonts/AlloVariableFriendly.woff2',
  'fonts/OFL.txt': 'allo-font/OFL.txt',
  'emojibase/en/data.json': 'emojibase-data/en/data.json',
  'emojibase/en/messages.json': 'emojibase-data/en/messages.json',
}
const read = (file: string) => readFileSync(path.resolve(import.meta.dirname, 'node_modules', packaged[file]!))

function servePackaged(): Plugin {
  return {
    name: 'serve-packaged',
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const file = req.url?.slice(1).split('?')[0] ?? ''
        if (!(file in packaged)) return next()
        res.end(read(file))
      })
    },
    generateBundle() {
      for (const fileName of Object.keys(packaged)) this.emitFile({ type: 'asset', fileName, source: read(fileName) })
      // The build empties dist/; the Go embed and git both need this file back.
      this.emitFile({ type: 'asset', fileName: '.gitkeep', source: '' })
    },
  }
}

const daemon = {
  target: 'http://127.0.0.1:7777',
  changeOrigin: true,
  // The daemon rejects foreign origins; the dev server is a trusted stand-in.
  configure: (proxy: { on: (e: 'proxyReq', fn: (req: { removeHeader: (h: string) => void }) => void) => void }) => {
    proxy.on('proxyReq', (req) => req.removeHeader('origin'))
  },
}

export default defineConfig({
  plugins: [react(), tailwindcss(), servePackaged()],
  resolve: { alias: { '@': path.resolve(import.meta.dirname, './src') } },
  build: { outDir: 'dist', emptyOutDir: true },
  server: { proxy: { '/api': daemon, '/oauth': daemon } },
})
