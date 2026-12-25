import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'

export default defineConfig({
  plugins: [svelte()],
  server: {
    proxy: {
      // dev server proxies API calls to the Go backend
      '/api': { target: 'http://localhost:8080', changeOrigin: true },
      '/healthz': { target: 'http://localhost:8080', changeOrigin: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // wie unter Vite 6: der neue Standard ließe ältere Handys und Tablets aus
    target: ['es2020', 'chrome87', 'edge88', 'firefox78', 'safari14'],
  },
})
