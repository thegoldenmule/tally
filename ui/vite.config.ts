import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

const tallyTarget = `http://127.0.0.1:${process.env.TALLY_PORT ?? '47615'}`

// https://vite.dev/config/
export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { '@': path.resolve(import.meta.dirname, 'src') },
  },
  build: {
    outDir: '../internal/web/dist/app',
    emptyOutDir: true,
  },
  test: {
    // Playwright specs live in tests/ and are run by `task e2e`, not Vitest.
    include: ['src/**/*.test.{ts,tsx}'],
  },
  server: {
    port: Number(process.env.VITE_PORT ?? 5173),
    proxy: {
      '/api': { target: tallyTarget, changeOrigin: true },
      '/auth': { target: tallyTarget, changeOrigin: true },
    },
  },
})
