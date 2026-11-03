// Starts the MSW service worker (dev and Playwright only; never part of a production build because
// main.tsx imports this module only when VITE_MSW=1). `?scenario=<name>` picks the C5 fixture.
import { setupWorker } from 'msw/browser'
import { MockDb } from './db'
import { DEFAULT_SCENARIO } from './fixtures'
import { makeHandlers } from './handlers'

declare global {
  interface Window {
    /** Test hooks for the mock backend (only present when MSW is on). */
    __tallyMock?: { db: MockDb }
  }
}

/** Starts the worker with a fresh in-memory database. */
export async function startMocks(): Promise<void> {
  const name = new URLSearchParams(location.search).get('scenario') ?? DEFAULT_SCENARIO
  const db = new MockDb(name)
  window.__tallyMock = { db }
  const worker = setupWorker(...makeHandlers(db))
  await worker.start({ onUnhandledFrame: 'bypass', quiet: true })
}
