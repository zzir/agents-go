/// <reference types="vitest/config" />
import { defineConfig, Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'path'

function katexWoff2Only(): Plugin {
  return {
    name: 'katex-woff2-only',
    enforce: 'pre',
    transform(code, id) {
      if (!id.includes('katex') || !id.split('?')[0].endsWith('.css')) return
      return code
        .replace(/,\s*url\([^)]+\.woff\)\s*format\("woff"\)/g, '')
        .replace(/,\s*url\([^)]+\.ttf\)\s*format\("truetype"\)/g, '')
    },
  }
}

export default defineConfig({
  plugins: [react(), katexWoff2Only()],
  test: {
    // Keep stylesheet URLs and raw fixtures while stubbing ordinary style imports.
    css: { include: [/\.css\?(raw|url)$/] },
    // Node 25+ defines its own localStorage global, which hides jsdom's.
    execArgv: ['--no-experimental-webstorage'],
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, 'src'),
    },
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:9527',
      '/ws': {
        target: 'http://127.0.0.1:9527',
        ws: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 1000,
    rollupOptions: {
      output: {
        // Only libraries that land in the main bundle: highlight.js lives in
        // the worker's own bundle, where manualChunks does not apply.
        manualChunks: {
          'octicons': ['@primer/octicons-react'],
          'primer': ['@primer/react'],
          'katex': ['katex'],
          'marked': ['marked'],
        },
      },
    },
  },
})
