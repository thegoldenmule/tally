// Picks the Chromium that Vitest browser mode launches. `task check` runs before
// `playwright install` in CI, so the bundled Chromium is often missing there; the hosted ubuntu
// and windows runners do ship Google Chrome, which Playwright drives through `channel: 'chrome'`.
import { existsSync } from 'node:fs'
import { chromium } from '@playwright/test'

const CHROME_PATHS = [
  '/usr/bin/google-chrome',
  '/usr/bin/google-chrome-stable',
  '/opt/google/chrome/chrome',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  `${process.env.LOCALAPPDATA ?? ''}\\Google\\Chrome\\Application\\chrome.exe`,
]

/** Launch options for the browser project, or null when no Chromium is available (it is then skipped). */
export function browserLaunch(): { channel?: string } | null {
  if (process.env.VITEST_BROWSER === 'off') return null
  try {
    if (existsSync(chromium.executablePath())) return {}
  } catch {
    // Playwright could not resolve its browser path; fall through to system Chrome.
  }
  if (CHROME_PATHS.some((p) => p && existsSync(p))) return { channel: 'chrome' }
  if (process.env.CI) return { channel: 'chrome' } // fail loudly rather than skip in CI
  console.warn('vitest: no Chromium found; skipping the browser test project (run `pnpm exec playwright install chromium`).')
  return null
}
