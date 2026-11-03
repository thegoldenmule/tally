import { defineConfig, devices } from '@playwright/test'

// E2E runs against a fixture daemon on its own port so it never collides with a
// developer's real daemon (47615) or with parallel worktrees (see plan 10.2).
const port = Number(process.env.E2E_PORT ?? 47699)

export default defineConfig({
  testDir: './tests',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  workers: process.env.CI ? 1 : undefined,
  reporter: process.env.CI ? 'github' : 'list',
  use: {
    baseURL: `http://127.0.0.1:${port}`,
    trace: 'on-first-retry',
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
  webServer: {
    // `go run ..` builds the module root, embedding the UI built by `task build:ui`.
    command: `go run .. daemon --port ${port}`,
    url: `http://127.0.0.1:${port}/`,
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
  },
})
