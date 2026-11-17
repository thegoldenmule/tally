// WP J against the real daemon (no mocks): the settings screen saves and validates, the system
// screen shows the data directory, takes a backup, lists events and runs the doctor, and the
// integrations screen reports the Claude plugin. The daemon's Claude config is a scratch dir, and
// nothing here clicks Install, Repair or Uninstall, so no claude CLI ever runs.
import { existsSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Page } from '@playwright/test'

async function signIn(page: Page) {
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signInPath } = (await res.json()) as { path: string }
  await page.goto(signInPath)
}

// backups.daily_keep is harmless to the other specs (they read days, which it does not touch).
test('settings: edit, validate client-side, save, reload, reset', async ({ page }) => {
  await signIn(page)
  await page.goto('/#/settings')
  await expect(page.getByRole('heading', { name: 'Preferences', level: 1 })).toBeVisible()
  for (const label of ['Grid', 'Lead-in', 'Time zone', 'Update source', 'Preferred port', 'Daily backups to keep']) {
    await expect(page.getByLabel(label, { exact: true })).toBeVisible()
  }
  await expect(page.getByRole('button', { name: 'Add a Monday range' })).toBeVisible()

  const keep = page.getByLabel('Daily backups to keep', { exact: true })
  const save = page.getByRole('button', { name: 'Save settings' })
  await expect(save).toBeDisabled()

  await keep.fill('99')
  await expect(page.getByText('Must be 1 to 60.')).toBeVisible()
  await expect(save).toBeDisabled()

  await keep.fill('14')
  await expect(save).toBeEnabled()
  await save.click()
  await expect(page.getByText('Saved.')).toBeVisible()
  const stored = await page.request.get('/api/settings')
  expect(((await stored.json()) as { backups: { daily_keep: number } }).backups.daily_keep).toBe(14)

  await page.reload()
  await expect(page.getByLabel('Daily backups to keep', { exact: true })).toHaveValue('14')

  await page.getByRole('button', { name: 'Reset Daily backups to keep to its default' }).click()
  await page.getByRole('button', { name: 'Save settings' }).click()
  await expect(page.getByText('Saved.')).toBeVisible()
  await expect
    .poll(async () => ((await (await page.request.get('/api/settings')).json()) as { backups: { daily_keep: number } }).backups.daily_keep)
    .toBe(7)

  // The change is in the audit log, by the user.
  const log = await page.request.get('/api/events?limit=1000')
  const events = ((await log.json()) as { events: { type: string; actor?: string; data: { key?: string } }[] }).events
  expect(events.some((e) => e.type === 'settings.changed' && e.actor === 'user' && e.data.key === 'backups.daily_keep')).toBe(true)
})

test('settings: the server rejects what the client let through', async ({ page }) => {
  await signIn(page)
  // A ticket regex Go's RE2 rejects but JavaScript accepts (a lookahead).
  await page.goto('/#/settings')
  await page.getByLabel('Ticket pattern', { exact: true }).fill('(?=x)y')
  await page.getByRole('button', { name: 'Save settings' }).click()
  await expect(page.getByRole('alert').filter({ hasText: /regexp|regular expression|invalid/i }).first()).toBeVisible()
  const stored = await page.request.get('/api/settings')
  expect(((await stored.json()) as { ticket_regex: string }).ticket_regex).not.toBe('(?=x)y')
})

test('system: version, data, backup now, events, doctor', async ({ page }) => {
  await signIn(page)
  await page.goto('/#/system')
  await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible()
  await expect(page.locator('code', { hasText: process.env.E2E_DATA_DIR! })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Version and updates' })).toBeVisible()
  // The dev build has no update source.
  await expect(page.getByText('Updates are off')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Check for updates' })).toBeDisabled()

  await page.getByRole('button', { name: 'Back up now' }).click()
  const backups = page.getByRole('table', { name: 'Backups, newest first' })
  await expect(backups.getByRole('row', { name: /manual-\d{8}-\d{6}.*\.db/ }).first()).toBeVisible()

  const events = page.getByRole('region', { name: 'Event log' })
  await expect(events.getByRole('cell', { name: 'system.backup_created' }).first()).toBeVisible()
  await events.getByRole('button', { name: 'First' }).click()
  await expect(events.getByRole('cell', { name: /^\d+$/ }).first()).toHaveText('1')

  const doctor = page.getByRole('region', { name: 'Doctor' })
  await doctor.getByRole('button', { name: 'Run checks' }).click()
  await expect(doctor.getByRole('cell', { name: 'data_dir', exact: true })).toBeVisible({ timeout: 20_000 })
  await expect(doctor.getByRole('cell', { name: 'claude_plugin', exact: true })).toBeVisible({ timeout: 20_000 })
})

test('integrations: status of the Claude plugin, with the CLI present or absent', async ({ page }) => {
  await signIn(page)
  const status = (await (await page.request.get('/api/integrations/claude')).json()) as {
    claude_cli: { found: boolean }
    health: string
    daemon_version: string
  }
  await page.goto('/#/integrations')
  await expect(page.getByRole('heading', { name: 'Integrations', level: 1 })).toBeVisible()
  await expect(page.getByLabel(`Health: ${status.health}`)).toBeVisible()
  await expect(page.getByText('Rendered vs daemon')).toBeVisible()
  await expect(page.getByText('Transcript retention', { exact: true })).toBeVisible()
  const install = page.getByRole('button', { name: 'Install', exact: true })
  if (status.claude_cli.found) {
    await expect(install).toBeEnabled()
    await expect(page.getByTestId('manual-commands')).toHaveCount(0)
  } else {
    await expect(install).toBeDisabled()
    await expect(page.getByTestId('manual-commands')).toContainText('claude plugin install tally@tally-local')
  }
  // Nothing was changed in Claude's config by looking.
  await expect(page.getByRole('button', { name: 'Confirm uninstall' })).toHaveCount(0)
})

// The MCP switch (docs/MCP-PLAN.md §3): mcp.enabled through the settings API, and the daemon's
// re-render adds or removes the plugin's .mcp.json. It ends where it started (on), so the specs
// after it see the default. (The switch is not part of any day's inputs hash.)
test('integrations: the MCP switch renders and removes .mcp.json', async ({ page }) => {
  const mcpFile = path.join(process.env.E2E_DATA_DIR!, 'claude-marketplace', 'plugins', 'tally', '.mcp.json')
  const enabled = async () => ((await (await page.request.get('/api/settings')).json()) as { mcp: { enabled: boolean } }).mcp.enabled
  await signIn(page)
  expect(await enabled()).toBe(true)
  await expect.poll(() => existsSync(mcpFile)).toBe(true)
  const server = (JSON.parse(readFileSync(mcpFile, 'utf8')) as { mcpServers: Record<string, { command: string; args: string[] }> }).mcpServers.tally
  expect(server.args).toEqual(['mcp', '--data-dir', process.env.E2E_DATA_DIR!])
  expect(path.isAbsolute(server.command)).toBe(true)

  await page.goto('/#/integrations')
  const label = 'Claude can read and edit your timesheet (MCP)'
  const sw = page.getByRole('switch', { name: label })
  await expect(sw).toBeChecked()
  await expect(page.getByText('sent to your Claude model provider')).toBeVisible()

  // A day's inputs hash before the switch: an open review tab's accept must not turn stale.
  const day = new Date().toISOString().slice(0, 10)
  const inputsHash = async () => ((await (await page.request.get(`/api/days/${day}`)).json()) as { inputs_hash: string }).inputs_hash
  const hashBefore = await inputsHash()

  await page.getByText(label, { exact: true }).click() // the label text toggles it
  await expect(sw).not.toBeChecked()
  await expect.poll(enabled).toBe(false)
  expect(await inputsHash()).toBe(hashBefore)
  await expect.poll(() => existsSync(mcpFile)).toBe(false)
  // The rest of the plugin stays.
  expect(existsSync(path.join(path.dirname(mcpFile), 'hooks', 'hooks.json'))).toBe(true)

  await page.getByText(label, { exact: true }).click()
  await expect(sw).toBeChecked()
  await expect.poll(enabled).toBe(true)
  await expect.poll(() => existsSync(mcpFile)).toBe(true)

  const log = await page.request.get('/api/events?limit=1000')
  const events = ((await log.json()) as { events: { type: string; actor?: string; data: { key?: string } }[] }).events
  expect(events.filter((e) => e.type === 'settings.changed' && e.data.key === 'mcp.enabled' && e.actor === 'user').length).toBeGreaterThanOrEqual(2)
})

test('live: the screen loads with its empty state', async ({ page }) => {
  await signIn(page)
  await page.goto('/#/live')
  await expect(page.getByRole('heading', { name: 'Live', level: 1 })).toBeVisible()
  await expect(page.getByRole('status').or(page.getByRole('list', { name: 'Open sessions' })).first()).toBeVisible()
})
