// End-to-end for WP I against the real daemon (no mocks): create a project on the Projects screen,
// teach the daemon a rule with "Remember this" on the day view, read the week, approve a day and
// export the week. Entry commands belong to WP H (not merged when this was written), so the days
// approved and exported here have no entries; the CSV/JSON contents are covered by Go golden tests.
import { readFileSync, readdirSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from '@playwright/test'

const DATE = '2026-11-02'
const WEEK = '2026-W45'

test('project, rule, week, approve and export on the real daemon', async ({ page }) => {
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signIn } = (await res.json()) as { path: string }
  await page.goto(signIn)

  // 1. Create a project in the catalog UI.
  await page.goto('/#/projects')
  await page.getByRole('button', { name: 'Add project' }).click()
  await page.getByLabel('Code').fill('E2E')
  await page.getByLabel('Name').fill('End to end')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByTestId('project-E2E')).toBeVisible()
  // A duplicate code is refused with the server's reason.
  await page.getByRole('button', { name: 'Add project' }).click()
  await page.getByLabel('Code').fill('e2e')
  await page.getByLabel('Name').fill('Again')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('dialog').getByRole('alert')).toContainText('already exists')
  await page.getByRole('button', { name: 'Cancel' }).click()

  // 2. The fixture already maps its repo (an identical rule at the same priority is refused), so
  // delete that rule on the Rules screen, then "Remember this" on a Claude turn re-teaches it.
  await page.goto('/#/rules')
  const fixtureRule = page.getByTestId('rule-row').filter({ hasText: 'Repository' })
  await expect(fixtureRule).toHaveCount(1)
  await fixtureRule.getByRole('button', { name: 'Delete rule' }).click()
  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page.getByTestId('rule-row').filter({ hasText: 'Repository' })).toHaveCount(0)
  await expect
    .poll(async () => {
      const r = await page.request.get(`/api/days/${DATE}`)
      return r.ok() ? ((await r.json()) as { proposals: unknown[] }).proposals.length : 0
    }, { timeout: 20_000 })
    .toBeGreaterThan(0)
  await page.goto(`/#/day/${DATE}`)
  // (A click on a suggestion accepts it, which is WP H's command; a Claude turn just selects.)
  await page.getByRole('group', { name: 'Claude: acme-api', exact: true }).getByRole('button').first().click()
  await page.getByTestId('project-picker').click()
  await page.getByRole('option', { name: /End to end/ }).click()
  await page.getByRole('button', { name: 'Remember this' }).click()
  await expect(page.getByText(/Rule created/)).toBeVisible()
  await expect
    .poll(async () => {
      const rules = (await (await page.request.get('/api/rules')).json()) as { priority: number; match: { kind: string } }[]
      return rules.filter((r) => r.match.kind === 'repo').map((r) => r.priority)
    })
    .toContain(100)

  // 3. The Rules screen lists it, mapped to the project, and can test it against the day.
  await page.goto('/#/rules')
  const row = page.getByTestId('rule-row').filter({ hasText: 'Repository' })
  await expect(row).toBeVisible()
  await expect(row).toContainText('→ End to end')
  await row.getByRole('button', { name: 'Test rule on a day' }).click()
  await page.getByLabel('Day', { exact: true }).fill(DATE)
  await page.getByRole('button', { name: 'Run test' }).click()
  await expect(page.getByTestId('rule-test-result')).toContainText(/Maps \d+ items?/)
  await page.keyboard.press('Escape')

  // 4. The week lists seven days; the fixture day has things left to resolve.
  await page.goto(`/#/week/${WEEK}`)
  await expect(page.getByTestId('week-table')).toBeVisible()
  await expect(page.getByTestId('day-chip')).toHaveCount(7)
  await expect(page.getByTestId(`week-day-${DATE}`).getByTestId('day-chip')).toHaveText('Open')

  // 5. Approve the day (the day header's button is WP H's; the endpoint is ours). The entries hash
  // comes from the day model, and a stale one is refused.
  const day = (await (await page.request.get(`/api/days/${DATE}`)).json()) as { entries_hash?: string }
  const stale = await page.request.post(`/api/days/${DATE}/approve`, { data: { entries_hash: 'stale' } })
  expect(stale.status()).toBe(409)
  const approved = await page.request.post(`/api/days/${DATE}/approve`, { data: { entries_hash: day.entries_hash ?? '' } })
  expect(approved.status()).toBe(200)
  // The open week page follows the change over SSE.
  await expect(page.getByTestId(`week-day-${DATE}`).getByTestId('day-chip')).toHaveText('Approved')

  // 6. Export the week from its page: one file in <data>/exports, and a second click reuses it.
  await page.getByRole('button', { name: 'Export' }).click()
  const written = page.getByTestId('export-path')
  await expect(written).toContainText(path.join(process.env.E2E_DATA_DIR!, 'exports'))
  const files = readdirSync(path.join(process.env.E2E_DATA_DIR!, 'exports'))
  expect(files).toHaveLength(1)
  expect(readFileSync(path.join(process.env.E2E_DATA_DIR!, 'exports', files[0]), 'utf8')).toContain('entry_id,date,start,end')
  await page.getByRole('button', { name: 'Export' }).click()
  await expect(page.getByText(/Already exported/)).toBeVisible()
  expect(readdirSync(path.join(process.env.E2E_DATA_DIR!, 'exports'))).toHaveLength(1)
})
