import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import path from 'node:path'
import { defineConfig } from 'vite'

export default defineConfig({
  // Absolute base: the SPA is served from the root of the loopback web server.
  base: '/',
  plugins: [react(), tailwindcss()],
  // web/assets.go embeds dist/ (`all:dist`); the committed .keep there must survive a build.
  build: { outDir: 'dist', emptyOutDir: false },
  resolve: { alias: { '@': path.resolve(import.meta.dirname, 'src') } },
})
