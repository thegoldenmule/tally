// Vitest browser mode: the Claude integration panel with the CLI present, absent and failing.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import { IntegrationsPanel, type ClaudeIntegration, type IntegrationsPanelProps, type PluginAction } from './IntegrationsPanel'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const healthy: ClaudeIntegration = {
  claude_cli: { found: true, path: '/usr/local/bin/claude', version: '2.1.317' },
  marketplace_registered: true,
  plugin: { installed: true, enabled: true, scope: 'user', version: '0.3.0', folder_version: '0.3.0', read_from_folder: '/data/claude-marketplace/plugins/tally', errors: [], error_details: [] },
  rendered_version: '0.3.0',
  daemon_version: '0.3.0',
  last_event: { at: '2026-11-02T21:40:11Z', plugin_version: '0.3.0', session_id: 'abcdef1234' },
  stale_sessions: [{ session_id: 'deadbeef99', plugin_version: '0.2.4', last_seen: '2026-11-02T20:00:00Z' }],
  policy_blockers: [],
  transcripts: { root: '/home/me/.claude/projects', cleanup_period_days: 30, oldest_available: '2026-10-03' },
  health: 'degraded',
  advice: ['One session runs an older plugin; restart it.'],
  manual_commands: {
    install: ['claude plugin marketplace add "/data/claude-marketplace" --scope user', 'claude plugin install tally@tally-local --scope user'],
    repair: ['claude plugin enable tally@tally-local -s user'],
    uninstall: ['claude plugin uninstall tally@tally-local -s user'],
  },
}

let root: Root
let host: HTMLDivElement
let onAction: ReturnType<typeof vi.fn<(a: PluginAction) => void>>
let onRetention: ReturnType<typeof vi.fn<(days: number) => void>>

function mount(over: Partial<IntegrationsPanelProps> = {}) {
  act(() => root.render(<IntegrationsPanel status={healthy} onAction={onAction} onRetention={onRetention} {...over} />))
}

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  onAction = vi.fn()
  onRetention = vi.fn()
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

describe('IntegrationsPanel', () => {
  it('shows the three version signals, stale sessions and advice', async () => {
    mount()
    await expect.element(page.getByLabelText('Health: degraded')).toBeVisible()
    expect(host.textContent).toContain('2.1.317')
    expect(host.textContent).toContain('tally-local is registered')
    expect(host.textContent).toContain('Version 0.3.0; loaded 0.3.0')
    expect(host.textContent).toContain('0.3.0 vs 0.3.0')
    expect(host.textContent).toContain('deadbeef')
    expect(host.textContent).toContain('runs 0.2.4')
    await expect.element(page.getByText('One session runs an older plugin; restart it.')).toBeVisible()
    expect(host.querySelector('[data-testid="manual-commands"]')).toBeNull()
  })

  it('flags a rendered version that differs from the daemon', () => {
    mount({ status: { ...healthy, rendered_version: '0.2.0' } })
    expect(host.textContent).toContain('Out of date')
  })

  it('runs install and repair; uninstall needs a second press', async () => {
    mount()
    await page.getByRole('button', { name: 'Install', exact: true }).click()
    expect(onAction).toHaveBeenLastCalledWith('install')
    await page.getByRole('button', { name: 'Repair' }).click()
    expect(onAction).toHaveBeenLastCalledWith('repair')
    await page.getByRole('button', { name: 'Uninstall' }).click()
    expect(onAction).toHaveBeenCalledTimes(2)
    await page.getByRole('button', { name: 'Confirm uninstall' }).click()
    expect(onAction).toHaveBeenLastCalledWith('uninstall')
  })

  it('with no claude CLI disables the actions and shows the commands to run by hand', async () => {
    mount({ status: { ...healthy, claude_cli: { found: false }, plugin: { ...healthy.plugin, installed: false }, health: 'broken' } })
    await expect.element(page.getByRole('button', { name: 'Install', exact: true })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Repair' })).toBeDisabled()
    const manual = host.querySelector('[data-testid="manual-commands"]')!
    expect(manual.textContent).toContain('claude plugin install tally@tally-local --scope user')
    expect(manual.textContent).toContain('claude plugin uninstall tally@tally-local -s user')
  })

  it('lists policy blockers and plugin errors', () => {
    mount({
      status: {
        ...healthy,
        policy_blockers: [{ setting: 'disableAllHooks', file: '/etc/claude/managed-settings.json' }],
        plugin: { ...healthy.plugin, errors: ['marketplace failed'], error_details: [{ type: 'marketplace-load-failed', marketplace: 'tally-local' }] },
      },
    })
    expect(host.textContent).toContain('disableAllHooks')
    expect(host.textContent).toContain('/etc/claude/managed-settings.json')
    expect(host.textContent).toContain('marketplace failed')
    expect(host.textContent).toContain('marketplace-load-failed (tally-local)')
  })

  it('changes transcript retention only after an explicit confirmation', async () => {
    mount()
    expect(host.textContent).toContain('30 days')
    await page.getByRole('button', { name: 'Keep transcripts for 365 days' }).click()
    expect(host.textContent).toContain('backs the file up first')
    const go = page.getByRole('button', { name: 'Set to 365 days' })
    await expect.element(go).toBeDisabled()
    await page.getByRole('checkbox', { name: /I understand/ }).click()
    await expect.element(go).toBeEnabled()
    expect(onRetention).not.toHaveBeenCalled()
    await go.click()
    expect(onRetention).toHaveBeenCalledWith(365)
  })

  it('offers no retention change when Claude already keeps a year', () => {
    mount({ status: { ...healthy, transcripts: { ...healthy.transcripts, cleanup_period_days: 365 } } })
    expect(host.textContent).not.toContain('Keep transcripts for')
  })

  it('shows a failed action with its commands', () => {
    mount({ failure: { message: 'the claude CLI was not found on PATH', commands: ['claude plugin install tally@tally-local --scope user'] } })
    const alert = host.querySelector('[role=alert]')!
    expect(alert.textContent).toContain('not found on PATH')
    expect(alert.textContent).toContain('claude plugin install')
  })
})
