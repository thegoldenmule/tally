// The Sources screen against the real daemon (WP K): add an ICS calendar served over loopback,
// including the redirect-host approval, sync it, remove it; and toggle a repository's ignore switch.
// The daemon runs with the tally_e2e tag and TALLY_E2E_MOCK_KEYRING=1 (playwright.config.ts), so the
// calendar URL goes to an in-memory keyring, never the developer's real keychain.
import { mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import path from 'node:path'
import { expect, test, type Page } from '@playwright/test'

const dataDir = () => process.env.E2E_DATA_DIR!

async function signIn(page: Page) {
  const token = readFileSync(path.join(dataDir(), 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signInPath } = (await res.json()) as { path: string }
  await page.goto(signInPath)
}

/** Serves google.ics at /cal.ics; /moved.ics redirects to the same server named "localhost". */
async function icsServer(): Promise<{ url: string; close: () => Promise<void> }> {
  const body = readFileSync(path.join(import.meta.dirname, '../../../internal/sources/calendar/testdata/google.ics'))
  const srv = http.createServer((req, res) => {
    const port = (srv.address() as AddressInfo).port
    if (req.url === '/cal.ics') {
      res.writeHead(200, { 'Content-Type': 'text/calendar' }).end(body)
    } else if (req.url === '/moved.ics') {
      res.writeHead(302, { Location: `http://localhost:${port}/cal.ics` }).end()
    } else {
      res.writeHead(404).end()
    }
  })
  await new Promise<void>((resolve) => srv.listen(0, '127.0.0.1', resolve))
  const port = (srv.address() as AddressInfo).port
  return { url: `http://127.0.0.1:${port}`, close: () => new Promise((resolve) => srv.close(() => resolve())) }
}

test('add an ICS calendar with a redirect host, sync and remove it', async ({ page }) => {
  const ics = await icsServer()
  try {
    await signIn(page)
    await page.goto('/#/sources')
    await expect(page.getByRole('heading', { name: 'Sources', level: 1 })).toBeVisible()

    const form = page.getByRole('form', { name: 'Add a calendar' })
    await form.getByLabel('Name').fill('E2E team calendar')
    await form.getByLabel('Calendar URL').fill(`${ics.url}/moved.ics`)
    await form.getByRole('button', { name: 'Test' }).click()

    // The redirect to "localhost" is refused until approved; Save waits for the approval.
    const approve = form.getByRole('checkbox', { name: 'Approve localhost' })
    await expect(approve).toBeVisible()
    await expect(form.getByRole('button', { name: 'Save' })).toBeDisabled()
    // React Aria's checkbox input is visually hidden; press its label like a user would.
    await form.getByText('Approve localhost').click()
    await expect(approve).toBeChecked()
    await form.getByRole('button', { name: 'Test' }).click()
    await expect(form.getByRole('status')).toContainText(/Test passed: \d+ meeting/)

    await form.getByRole('button', { name: 'Save' }).click()
    const row = page.getByRole('list', { name: 'Calendars' }).getByRole('listitem', { name: 'E2E team calendar' })
    await expect(row).toBeVisible()
    await expect(row).toContainText('localhost')

    await row.getByRole('button', { name: 'Sync now' }).click()
    await expect(row).toContainText(/Synced .* \d+ events?/)

    // The URL never comes back from the API.
    const list = await page.request.get('/api/calendars')
    expect(await list.text()).not.toContain('moved.ics')

    page.once('dialog', (d) => void d.accept())
    await row.getByRole('button', { name: 'Remove E2E team calendar' }).click()
    await expect(row).toHaveCount(0)
  } finally {
    await ics.close()
  }
})

/** Drops a SessionStart hook record for a new repo into the daemon's spool, as `tally hook` would. */
function stageRepo(root: string) {
  const id = '01M6ECCFRWC438XWKXBTKY2KKK'
  const rec = {
    spool_v: 1,
    id,
    received_at: '2026-10-01T08:00:00.000000Z',
    hook_version: '0.3.0',
    plugin_version: '0.3.0',
    os: 'darwin',
    pid: 1,
    ppid: 1,
    env: { CLAUDE_CODE_ENTRYPOINT: 'cli', CLAUDE_CODE_SESSION_ATTENDED: '1' },
    git: { repo_root: root, branch: 'main', detached: false },
    payload: {
      session_id: '7d0f2e8a-0000-4000-8000-00000000e2e5',
      transcript_path: '/nonexistent/e2e/projects/-x/7d0f2e8a-0000-4000-8000-00000000e2e5.jsonl',
      cwd: root,
      hook_event_name: 'SessionStart',
      source: 'startup',
    },
    text: {},
  }
  const tmp = path.join(dataDir(), 'spool', 'tmp')
  mkdirSync(tmp, { recursive: true })
  const file = path.join(tmp, `${id}.json`)
  writeFileSync(file, JSON.stringify(rec))
  renameSync(file, path.join(dataDir(), 'spool', 'incoming', `${id}.json`))
}

test('ignore and track a repository', async ({ page }) => {
  // A repo of its own, so the lanes spec's acme-api is never ignored while it runs.
  // The ingester sees the record through fsnotify, or at the latest at its 30 s safety poll.
  test.setTimeout(90_000)
  stageRepo('/nonexistent/e2e/tally-e2e-sources-repo')
  await signIn(page)
  await expect
    .poll(async () => {
      const r = await page.request.get('/api/repos')
      return ((await r.json()) as { name: string }[]).some((x) => x.name === 'tally-e2e-sources-repo')
    }, { timeout: 60_000 })
    .toBe(true)

  await page.goto('/#/sources')
  const toggle = page.getByRole('switch', { name: 'Ignore tally-e2e-sources-repo' })
  await expect(toggle).not.toBeChecked()
  await page.getByText('Ignore tally-e2e-sources-repo').click()
  await expect(toggle).toBeChecked()
  const ignored = async () => {
    const r = await page.request.get('/api/repos')
    return ((await r.json()) as { name: string; ignored: boolean }[]).find((x) => x.name === 'tally-e2e-sources-repo')?.ignored
  }
  await expect.poll(ignored).toBe(true)
  await page.getByText('Ignore tally-e2e-sources-repo').click()
  await expect(toggle).not.toBeChecked()
  await expect.poll(ignored).toBe(false)
})

test('save an identity email', async ({ page }) => {
  await signIn(page)
  await page.goto('/#/sources')
  const form = page.getByRole('form', { name: 'Identity emails' })
  await form.getByLabel('Your emails').fill('E2E-Identity@Example.com')
  await form.getByRole('button', { name: 'Save emails' }).click()
  const emails = async () => ((await (await page.request.get('/api/settings')).json()) as { identity: { emails: string[] } }).identity.emails
  try {
    await expect.poll(emails).toContain('e2e-identity@example.com')
    await page.reload()
    await expect(form.getByLabel('Your emails')).toHaveValue(/e2e-identity@example\.com/)
  } finally {
    // Put the shared daemon's setting back (null resets a key to its default).
    await page.request.put('/api/settings', { data: { identity: { emails: null } } })
  }
})
