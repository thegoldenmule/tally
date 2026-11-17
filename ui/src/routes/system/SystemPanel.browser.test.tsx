// Vitest browser mode: the System screen's panels, event table and doctor table.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import { DoctorTable } from './DoctorPanel'
import { EventTable } from './EventLog'
import { SystemPanel, type SystemInfo, type SystemAction, type SystemPanelProps } from './SystemPanel'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const info: SystemInfo = {
  version: '0.3.0',
  commit: 'abc1234',
  build_date: '2026-11-01',
  os: 'darwin',
  arch: 'arm64',
  data_dir: '/Users/me/Library/Application Support/tally',
  db_size_bytes: 3 * 1024 * 1024,
  schema_version: 4,
  event_count: 12345,
  spool_backlog: 2,
  quarantined: 0,
  started_at: '2026-11-03T08:00:00Z',
  update: { state: 'available', source: 'github://acme/tally', channel: 'stable', current_version: '0.3.0', latest_version: '0.4.0', release_notes: '- faster rebuilds', can_rollback: true },
  backups: [
    { path: '/data/backups/manual-20261103-090000.db', reason: 'manual', created_at: '2026-11-03T09:00:00Z', size_bytes: 3 * 1024 * 1024 },
    { path: '/data/backups/daily-2026-11-02.db', reason: 'daily', created_at: '2026-11-02T09:00:00Z', size_bytes: 2 * 1024 * 1024 },
  ],
}

let root: Root
let host: HTMLDivElement
let onAction: ReturnType<typeof vi.fn<(a: SystemAction) => void>>

function mount(over: Partial<SystemPanelProps> = {}) {
  act(() => root.render(<SystemPanel info={info} onAction={onAction} {...over} />))
}

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  onAction = vi.fn()
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

describe('SystemPanel', () => {
  it('shows version, update with release notes, data and backups', async () => {
    mount()
    expect(host.textContent).toContain('0.3.0')
    expect(host.textContent).toContain('darwin/arm64')
    await expect.element(page.getByText('Update available')).toBeVisible()
    expect(host.textContent).toContain('Latest 0.4.0')
    expect(host.textContent).toContain('- faster rebuilds')
    expect(host.textContent).toContain('3.0 MB, schema 4, 12,345 events')
    expect(host.textContent).toContain('2 waiting, 0 quarantined')
    const rows = host.querySelectorAll('tbody tr')
    expect(rows.length).toBe(2)
    expect(rows[0].textContent).toContain('manual-20261103-090000.db')
    expect(rows[1].textContent).toContain('daily')
  })

  it('applies an update and rolls back only after a confirming press', async () => {
    mount()
    await page.getByRole('button', { name: 'Apply 0.4.0' }).click()
    expect(onAction).not.toHaveBeenCalled()
    await page.getByRole('button', { name: 'Apply and restart the daemon' }).click()
    expect(onAction).toHaveBeenLastCalledWith('apply')
    await page.getByRole('button', { name: 'Roll back' }).click()
    await page.getByRole('button', { name: 'Roll back and restart the daemon' }).click()
    expect(onAction).toHaveBeenLastCalledWith('rollback')
  })

  it('checks, backs up, rebuilds and purges', async () => {
    mount()
    await page.getByRole('button', { name: 'Check for updates' }).click()
    expect(onAction).toHaveBeenLastCalledWith('check')
    await page.getByRole('button', { name: 'Back up now' }).click()
    expect(onAction).toHaveBeenLastCalledWith('backup')
    await page.getByRole('button', { name: 'Rebuild projections' }).click()
    expect(onAction).toHaveBeenCalledTimes(2)
    await page.getByRole('button', { name: 'Rebuild now' }).click()
    expect(onAction).toHaveBeenLastCalledWith('rebuild')
    await page.getByRole('button', { name: 'Purge old prompts and commands' }).click()
    await expect.element(page.getByText(/^Also removes rollback recovery copies \(failed-\*\.db/)).toBeVisible()
    await page.getByRole('button', { name: 'Purge per retention' }).click()
    expect(onAction).toHaveBeenLastCalledWith('purge')
  })

  it('disables apply when nothing is available and rollback when there is no previous binary', async () => {
    mount({ info: { ...info, update: { ...info.update, state: 'up_to_date', can_rollback: false } } })
    await expect.element(page.getByRole('button', { name: /^Apply/ })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Roll back' })).toBeDisabled()
  })

  it('explains an update source that is off and shows an update error', async () => {
    mount({ info: { ...info, update: { ...info.update, state: 'disabled', latest_version: undefined, release_notes: undefined, error: 'signature mismatch' } } })
    await expect.element(page.getByRole('button', { name: 'Check for updates' })).toBeDisabled()
    expect(host.textContent).toContain('Set an update source in Settings → Preferences')
    expect(host.querySelector('[role=alert]')!.textContent).toBe('signature mismatch')
  })

  it('disables every action while one runs', async () => {
    mount({ busy: 'backup' })
    await expect.element(page.getByRole('button', { name: 'Backing up…' })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Check for updates' })).toBeDisabled()
  })
})

describe('EventTable and DoctorTable', () => {
  it('lists events with their data behind a disclosure', async () => {
    act(() =>
      root.render(
        <EventTable
          events={[
            { seq: 7, id: 'e7', stream: 'system', stream_version: 1, type: 'system.daemon_started', type_version: 1, occurred_at: '2026-11-03T08:00:00Z', recorded_at: '2026-11-03T08:00:00Z', source: 'system', actor: 'daemon', data: { version: '0.3.0' } },
          ]}
        />,
      ),
    )
    expect(host.textContent).toContain('system.daemon_started')
    expect(host.textContent).toContain('daemon')
    expect(host.querySelector('pre')!.textContent).toContain('"version": "0.3.0"')
    await expect.element(page.getByText('Show data of event 7')).toBeInTheDocument()
  })

  it('says so when a page is empty', () => {
    act(() => root.render(<EventTable events={[]} />))
    expect(host.textContent).toContain('No events here.')
  })

  it('shows each doctor check with its fix', () => {
    act(() =>
      root.render(
        <DoctorTable
          report={{
            generated_at: '2026-11-03T08:00:00Z',
            version: '0.3.0',
            ok: false,
            results: [
              { name: 'daemon', status: 'ok', detail: 'running' },
              { name: 'database', status: 'fail', detail: 'schema is newer', fix: 'install a newer tally' },
            ],
          }}
        />,
      ),
    )
    expect(host.textContent).toContain('Some checks failed.')
    expect(host.textContent).toContain('Fix: install a newer tally')
    expect(host.querySelectorAll('tbody tr').length).toBe(2)
  })
})
