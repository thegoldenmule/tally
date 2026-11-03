import { rmSync } from 'node:fs'
import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { playwright } from '@vitest/browser-playwright'
import type { Plugin } from 'vite'
import { defineConfig } from 'vitest/config'
import { browserLaunch } from './tests/browser-launch.ts'

const tallyTarget = `http://127.0.0.1:${process.env.TALLY_PORT ?? '47615'}`

/**
 * Adds `Content-Security-Policy: default-src 'self'` as a meta tag to the production index.html
 * (PLAN.md §8.4). The daemon sends the same policy as a header (WP D); the meta tag keeps the
 * built bundle honest on its own. Dev mode skips it because Vite's HMR injects inline scripts.
 */
function cspMeta(): Plugin {
  return {
    name: 'tally-csp-meta',
    apply: 'build',
    transformIndexHtml: () => [
      { tag: 'meta', attrs: { 'http-equiv': 'Content-Security-Policy', content: "default-src 'self'" }, injectTo: 'head-prepend' },
    ],
  }
}

/** Drops MSW's service worker from production output (it is only needed when VITE_MSW=1). */
function dropMockWorker(): Plugin {
  let outDir = ''
  return {
    name: 'tally-drop-mock-worker',
    apply: 'build',
    configResolved: (c) => {
      outDir = path.resolve(c.root, c.build.outDir)
    },
    writeBundle: () => {
      if (process.env.VITE_MSW !== '1') rmSync(path.join(outDir, 'mockServiceWorker.js'), { force: true })
    },
  }
}

const browser = browserLaunch()

// https://vite.dev/config/
export default defineConfig({
  plugins: [react(), tailwindcss(), cspMeta(), dropMockWorker()],
  resolve: {
    alias: { '@': path.resolve(import.meta.dirname, 'src') },
  },
  build: {
    outDir: '../internal/web/dist/app',
    emptyOutDir: true,
    // Never inline assets as data: URIs; CSP default-src 'self' would block them.
    assetsInlineLimit: 0,
    // One local bundle served from loopback; splitting buys nothing here.
    chunkSizeWarningLimit: 1024,
  },
  test: {
    projects: [
      {
        extends: true,
        test: {
          name: 'unit',
          environment: 'node',
          // Playwright specs live in tests/ and are run by `task e2e`, not Vitest.
          include: ['src/**/*.test.{ts,tsx}'],
          exclude: ['src/**/*.browser.test.{ts,tsx}'],
        },
      },
      ...(browser
        ? [
            {
              extends: true,
              test: {
                name: 'browser',
                include: ['src/**/*.browser.test.{ts,tsx}'],
                browser: {
                  enabled: true,
                  headless: true,
                  provider: playwright({ launchOptions: browser }),
                  instances: [{ browser: 'chromium' as const }],
                },
              },
            },
          ]
        : []),
    ],
  },
  server: {
    port: Number(process.env.VITE_PORT ?? 5173),
    // The MSW mocks import the C5 fixtures from ../testdata.
    fs: { allow: ['.', path.resolve(import.meta.dirname, '../testdata')] },
    proxy: {
      '/api': { target: tallyTarget, changeOrigin: true },
      '/auth': { target: tallyTarget, changeOrigin: true },
    },
  },
})
