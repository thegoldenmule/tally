// End-to-end for WP I against the real daemon (no mocks): create a project on the Projects screen,
// teach the daemon a rule with "Remember this" on the day view, read the week, approve a day and
// export the week. Entry commands belong to WP H (not merged when this was written), so the days
// approved and exported here have no entries; the CSV/JSON contents are covered by Go golden tests.
import { readFileSync, readdirSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from '@playwright/test'

// The staged day is shared with editing.spec.ts's accept test. The daemon project runs one test at
// a time (workers: 1 in playwright.config.ts), and each --shard runs its own daemon on its own
// data dir, so the two never overlap.
const DATE = '2026-11-02'
const WEEK = '2026-W45'
const WEEK_FILES = 'tally-2026-11-02_2026-11-08-'
// The spec is repeatable on one daemon (--repeat-each, retries): its project gets a fresh code and
// name per run, and the shared day is reopened first if an earlier run left it approved.
const RUN = Date.now().toString(36).slice(-5).toUpperCase()
const CODE = `E2E${RUN}`
const NAME = `End to end ${RUN}`
const weekFiles = () => readdirSync(path.join(process.env.E2E_DATA_DIR!, 'exports')).filter((f) => f.startsWith(WEEK_FILES))

test('project, rule, week, approve and export on the real daemon', async ({ page }) => {
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signIn } = (await res.json()) as { path: string }
  await page.goto(signIn)
  const was = (await (await page.request.get(`/api/days/${DATE}`)).json()) as { status: string }
  if (was.status === 'approved') expect((await page.request.post(`/api/days/${DATE}/reopen`)).ok()).toBeTruthy()

  // 1. Create a project in the catalog UI.
  await page.goto('/#/projects')
  await page.getByRole('button', { name: 'Add project' }).click()
  await page.getByLabel('Code').fill(CODE)
  await page.getByLabel('Name').fill(NAME)
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByTestId(`project-${CODE}`)).toBeVisible()
  // A duplicate code is refused with the server's reason.
  await page.getByRole('button', { name: 'Add project' }).click()
  await page.getByLabel('Code').fill(CODE.toLowerCase())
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
  await page.getByRole('group', { name: 'Claude activity in acme-api', exact: true }).getByRole('button').first().click()
  const details = page.getByTestId('block-popover')
  await details.getByTestId('project-picker').click()
  await page.getByRole('option', { name: NAME }).click()
  await details.getByRole('button', { name: 'Remember this' }).click()
  // WP L: a dialog shows the rule (a repo match at the default priority) before creating it.
  const remember = page.getByTestId('remember-dialog')
  await expect(remember.getByLabel('When the evidence is')).toHaveValue('repo')
  await expect(remember.getByTestId('remember-target')).toContainText(NAME)
  await remember.getByRole('button', { name: 'Create rule' }).click()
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
  await expect(row).toContainText(`→ ${NAME}`)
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

  // 6. Export the week from its page: one new file in <data>/exports, and a second click reuses
  // it. (Other specs export their own days into the same directory, and earlier runs this week.)
  const before = weekFiles()
  await page.getByRole('button', { name: 'Export' }).click()
  const written = page.getByTestId('export-path')
  await expect(written).toContainText(path.join(process.env.E2E_DATA_DIR!, 'exports'))
  const files = weekFiles().filter((f) => !before.includes(f))
  expect(files).toHaveLength(1)
  expect(readFileSync(path.join(process.env.E2E_DATA_DIR!, 'exports', files[0]), 'utf8')).toContain('entry_id,date,start,end')
  await page.getByRole('button', { name: 'Export' }).click()
  await expect(page.getByText(/Already exported/).first()).toBeVisible()
  expect(weekFiles()).toHaveLength(before.length + 1)
})

// CCR MCP-2: archive is reversible. Archive a project on the Projects screen, find it under
// "Show archived" and unarchive it; it comes back active with its task.
test('archive and unarchive a project on the real daemon', async ({ page }) => {
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signIn } = (await res.json()) as { path: string }
  await page.goto(signIn)

  const code = `ARC${RUN}`
  const name = `Archived ${RUN}`
  const created = await page.request.post('/api/projects', { data: { code, name } })
  expect(created.ok(), await created.text()).toBeTruthy()
  const { id } = (await created.json()) as { id: string }
  const task = await page.request.post('/api/tasks', { data: { project_id: id, code: 'DEV', name: `Dev ${RUN}` } })
  expect(task.ok(), await task.text()).toBeTruthy()
  const archived = async () => ((await (await page.request.get(`/api/projects/${id}`)).json()) as { archived: boolean }).archived

  await page.goto('/#/projects')
  const row = page.getByTestId(`project-${code}`)
  await expect(row).toBeVisible()
  await page.getByRole('button', { name: `Archive project ${name}` }).click()
  await page.getByRole('button', { name: 'Archive', exact: true }).click()
  await expect(row).toHaveCount(0)
  expect(await archived()).toBe(true)

  await page.getByText('Show archived', { exact: true }).click()
  await expect(page.getByRole('switch', { name: 'Show archived' })).toBeChecked()
  await expect(row).toContainText('Archived')
  await expect(row.getByTestId('task-DEV')).toBeVisible()
  await page.getByRole('button', { name: `Unarchive project ${name}` }).click()
  await expect(page.getByRole('button', { name: `Archive project ${name}` })).toBeVisible()
  expect(await archived()).toBe(false)

  // Active again: listed without "Show archived", with its task.
  await page.getByText('Show archived', { exact: true }).click()
  await expect(row).toBeVisible()
  await expect(row.getByTestId('task-DEV')).toBeVisible()
  const projects = (await (await page.request.get('/api/projects')).json()) as { id: string }[]
  expect(projects.map((p) => p.id)).toContain(id)
})
