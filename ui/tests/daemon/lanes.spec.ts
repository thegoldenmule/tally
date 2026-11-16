// End-to-end smoke (PLAN.md §15.3 Phase 3 step 6): the real daemon ingested the single-repo C5
// scenario's hook records (staged by playwright.config.ts) and the day view renders its lanes and
// suggestions from GET /api/days/{date}, with no mocks.
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from '@playwright/test'

test('the day view renders lanes from the real daemon', async ({ page }) => {
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signIn } = (await res.json()) as { path: string }
  await page.goto(signIn)

  // The API answers with the engine's day model once the spool is ingested.
  await expect
    .poll(async () => {
      const r = await page.request.get('/api/days/2026-11-02')
      if (!r.ok()) return 0
      const day = (await r.json()) as { proposals: unknown[] }
      return day.proposals.length
    }, { timeout: 20_000 })
    .toBeGreaterThan(0)

  await page.goto('/#/day/2026-11-02')
  for (const name of ['Claude activity in acme-api', 'Suggested', 'Timesheet']) {
    await expect(page.getByRole('group', { name, exact: true })).toBeVisible()
  }
  const suggestion = page.getByRole('group', { name: 'Suggested', exact: true }).getByRole('button', { name: /^Suggested: / })
  await expect(suggestion.first()).toBeVisible()
  await expect(page.getByRole('group', { name: 'Claude activity in acme-api', exact: true }).getByRole('button').first()).toBeVisible()
})
