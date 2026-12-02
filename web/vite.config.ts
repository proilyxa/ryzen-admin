import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'

// Go embeds the output; the committed stub dist/index.html lets Go build without node.
const backend = process.env.BACKEND ?? 'http://localhost:3023'

// Preload Geist so the font is ready for first paint: the swap fallback shifted tab labels (CLS).
function preloadGeist(): Plugin {
  return {
    name: 'preload-geist',
    apply: 'build',
    transformIndexHtml: {
      order: 'post',
      handler(_html, ctx) {
        return Object.keys(ctx.bundle ?? {})
          .filter((f) => /(^|\/)geist-(latin|cyrillic)-wght-normal-[\w-]+\.woff2$/.test(f))
          .map((f) => ({
            tag: 'link',
            attrs: { rel: 'preload', href: '/' + f, as: 'font', type: 'font/woff2', crossorigin: '' },
            injectTo: 'head' as const,
          }))
      },
    },
  }
}

export default defineConfig({
  plugins: [react(), tailwindcss(), preloadGeist()],
  resolve: {
    alias: { '@': path.resolve(import.meta.dirname, './src') },
  },
  build: {
    outDir: path.resolve(import.meta.dirname, '../internal/web/dist/app'),
    emptyOutDir: true,
    assetsDir: 'assets',
    // Single bundle: the panel is served on the LAN, chunking isn't worth it.
    chunkSizeWarningLimit: 700,
  },
  server: {
    proxy: {
      '/api': backend,
      '/healthz': backend,
    },
  },
})
