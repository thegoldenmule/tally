import { mkdtempSync } from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { defineConfig, devices } from '@playwright/test'

// Three servers, all on free ports so parallel worktrees and a developer's real daemon (47615)
// never collide:
//  - `daemon`: the real daemon (`go run .. daemon`) on a temp --data-dir staged from the
//    single-repo scenario, serving the UI built by `task build:ui` (smoke + CSP checks of the
//    production bundle, and the end-to-end lanes check);
//  - `app`: the Vite dev server with VITE_MSW=1, serving the C5 fixtures (timeline tests);
//  - `csp`: a production build with VITE_MSW=1 under `vite preview`, so the whole timeline runs
//    with the bundle's CSP meta (default-src 'self') in force.
// The config is evaluated in the runner and again in each worker; the ports and data dir are
// chosen once in the runner and handed to workers through the environment.

async function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer()
    srv.unref()
    srv.on('error', reject)
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address()
      const port = typeof addr === 'object' && addr ? addr.port : 0
      srv.close(() => resolve(port))
    })
  })
}

process.env.E2E_DAEMON_PORT ??= String(await freePort())
process.env.E2E_APP_PORT ??= String(await freePort())
process.env.E2E_CSP_PORT ??= String(await freePort())
process.env.E2E_DATA_DIR ??= mkdtempSync(path.join(os.tmpdir(), 'tally-e2e-'))

const daemonPort = process.env.E2E_DAEMON_PORT
const appPort = process.env.E2E_APP_PORT
const daemonURL = `http://127.0.0.1:${daemonPort}`
const appURL = `http://127.0.0.1:${appPort}`
const cspPort = process.env.E2E_CSP_PORT
const cspURL = `http://127.0.0.1:${cspPort}`
const cspDist = 'node_modules/.tmp/e2e-csp-dist'

export default defineConfig({
  testDir: './tests',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  // CI: three workers (the hosted runners have 2-4 cores). Locally: half the cores (the Vite dev
  // server and the daemon build share the machine). The `daemon` project caps itself at one.
  workers: process.env.CI ? 3 : Math.max(1, Math.floor(os.availableParallelism() / 2)),
  reporter: process.env.CI ? 'github' : 'list',
  use: { trace: 'on-first-retry' },
  projects: [
    {
      name: 'daemon',
      testMatch: /daemon\/.*\.spec\.ts/,
      // One daemon, one settings document: specs that change settings (Settings page, Sources
      // identity emails) must not run at the same time, so this project runs one test at a time.
      workers: 1,
      use: { ...devices['Desktop Chrome'], baseURL: daemonURL },
    },
    {
      name: 'app',
      testMatch: /app\/.*\.spec\.ts/,
      use: { ...devices['Desktop Chrome'], baseURL: appURL, viewport: { width: 1440, height: 900 } },
    },
    {
      name: 'csp',
      testMatch: /csp\/.*\.spec\.ts/,
      use: { ...devices['Desktop Chrome'], baseURL: cspURL, viewport: { width: 1440, height: 900 } },
    },
  ],
  webServer: [
    {
      // The data dir is first staged from the single-repo C5 scenario (its events, and its spool
      // records for the daemon to ingest; PLAN.md §15.3 Phase 3 step 6). `go run ..` then builds
      // the module root, embedding the UI built by `task build:ui`. Claude Code's config is a
      // scratch dir, so the daemon's plugin status check and transcript backfill never read the
      // developer's real one. The tally_e2e tag with TALLY_E2E_MOCK_KEYRING=1 keeps the Sources
      // tests' calendar secrets in memory instead of the OS keychain (WP K).
      command:
        `go run ../internal/app/scenario/stagecmd -scenario single-repo -data-dir "${process.env.E2E_DATA_DIR}"` +
        ` && go run -tags tally_e2e .. daemon --port ${daemonPort} --data-dir "${process.env.E2E_DATA_DIR}"`,
      url: `${daemonURL}/`,
      env: {
        CLAUDE_CONFIG_DIR: path.join(process.env.E2E_DATA_DIR, 'claude-config'),
        // The Codex reader reads a scratch Codex home, never the developer's ~/.codex sessions.
        CODEX_HOME: path.join(process.env.E2E_DATA_DIR, 'codex-home'),
        TALLY_E2E_MOCK_KEYRING: '1',
      },
      reuseExistingServer: false,
      timeout: 180_000,
    },
    {
      command: `pnpm exec vite --host 127.0.0.1 --port ${appPort} --strictPort`,
      url: `${appURL}/`,
      env: { VITE_MSW: '1' },
      reuseExistingServer: false,
      timeout: 120_000,
    },
    {
      command: `pnpm exec vite build --outDir ${cspDist} --emptyOutDir && pnpm exec vite preview --outDir ${cspDist} --host 127.0.0.1 --port ${cspPort} --strictPort`,
      url: `${cspURL}/`,
      env: { VITE_MSW: '1' },
      reuseExistingServer: false,
      timeout: 180_000,
    },
  ],
})
