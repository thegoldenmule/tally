// Shared helpers of the real-daemon specs.
import { mkdirSync, rmSync, statSync } from 'node:fs'
import path from 'node:path'
import { expect, type Page, type TestInfo } from '@playwright/test'

/**
 * The day a test that edits a fixed day uses in this run: `base`, moved by whole weeks (so the
 * weekday, and the times written for it, stay valid away from DST changes) for each
 * `--repeat-each` copy and retry, forwards (`dir` 1) or backwards (-1, for days that must be in
 * the past). Copies running at the same time never share a day; tests that use different
 * weekdays never collide.
 */
export function runDate(info: TestInfo, base: string, dir: 1 | -1 = 1): string {
  const weeks = info.repeatEachIndex * 3 + info.retry
  const [y, m, d] = base.split('-').map(Number)
  return new Date(Date.UTC(y, m - 1, d + dir * 7 * weeks)).toISOString().slice(0, 10)
}

/**
 * Runs `fn` while holding the lock on the staged scenario day (2026-11-02), the one day with
 * suggestions, which several specs reopen, edit, approve and export. Workers (and the copies
 * `--repeat-each` makes) take turns through an atomic mkdir in the e2e data dir. A lock older
 * than two minutes is left over from a killed worker and is broken.
 */
export async function withSharedDay<T>(fn: () => Promise<T>): Promise<T> {
  const lock = path.join(process.env.E2E_DATA_DIR!, 'e2e-shared-day.lock')
  for (;;) {
    try {
      mkdirSync(lock)
      break
    } catch {
      try {
        if (Date.now() - statSync(lock).mtimeMs > 120_000) rmSync(lock, { recursive: true, force: true })
      } catch {
        // released meanwhile
      }
      await new Promise((r) => setTimeout(r, 100))
    }
  }
  try {
    return await fn()
  } finally {
    rmSync(lock, { recursive: true, force: true })
  }
}

/**
 * Empties `date` through the API so a spec that uses a fixed day can run again on the same
 * daemon (`--repeat-each`, retries): reopens it if approved, deletes its entries (one batched
 * delete) and removes its gap marks.
 */
export async function freshDay(page: Page, date: string): Promise<void> {
  const get = async () => {
    const r = await page.request.get(`/api/days/${date}`)
    expect(r.ok(), await r.text()).toBeTruthy()
    return (await r.json()) as { status: string; entries: { id: string; date: string; version: number }[]; gap_marks: { gap_id: string }[] }
  }
  let d = await get()
  if (d.status === 'approved') {
    const r = await page.request.post(`/api/days/${date}/reopen`)
    expect(r.ok(), await r.text()).toBeTruthy()
    d = await get()
  }
  const mine = d.entries.filter((e) => e.date === date)
  if (mine.length) {
    const r = await page.request.post('/api/entries/delete', {
      data: { entry_ids: mine.map((e) => e.id), expected_versions: Object.fromEntries(mine.map((e) => [e.id, e.version])) },
    })
    expect(r.ok(), await r.text()).toBeTruthy()
  }
  for (const g of d.gap_marks) {
    const r = await page.request.delete(`/api/gaps/${g.gap_id}`)
    expect(r.ok(), await r.text()).toBeTruthy()
  }
}
