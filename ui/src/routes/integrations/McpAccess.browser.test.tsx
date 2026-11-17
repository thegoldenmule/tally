// Vitest browser mode: the MCP switch on its own, and on the integrations screen against an
// in-memory API (MSW service worker) that records the settings PUT.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import { codexStatus } from '@/mocks/codex'
import type { ClaudeIntegration } from './IntegrationsPanel'
import { IntegrationsView } from './IntegrationsView'
import { McpAccess, type McpAccessProps } from './McpAccess'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const LABEL = 'Claude can read and edit your timesheet (MCP)'

const status: ClaudeIntegration = {
  claude_cli: { found: true, path: '/usr/local/bin/claude', version: '2.1.325' },
  marketplace_registered: true,
  plugin: { installed: true, enabled: true, scope: 'user', version: '1.0.0', folder_version: '1.0.0', errors: [], error_details: [] },
  rendered_version: '1.0.0',
  daemon_version: '1.0.0',
  stale_sessions: [],
  policy_blockers: [],
  transcripts: { root: '/home/me/.claude/projects', cleanup_period_days: 365 },
  health: 'ok',
  advice: [],
  manual_commands: { install: [], repair: [], uninstall: [] },
}

let mcpEnabled = true
let settingsGets = 0
let settingsGate: Promise<void> | undefined
let puts: unknown[] = []
let failPut = false

const worker = setupWorker(
  http.get('/api/integrations/claude', () => HttpResponse.json(status)),
  http.get('/api/integrations/codex', () => HttpResponse.json(codexStatus())),
  http.get('/api/settings', async () => {
    settingsGets++
    if (settingsGate) await settingsGate
    return HttpResponse.json({ timezone: 'UTC', resolved_timezone: 'UTC', mcp: { enabled: mcpEnabled } })
  }),
  http.put('/api/settings', async ({ request }) => {
    const body = (await request.json()) as { mcp?: { enabled?: boolean } }
    puts.push(body)
    if (failPut) return HttpResponse.json({ title: 'Unprocessable Entity', detail: 'mcp.enabled: expected a boolean' }, { status: 422 })
    mcpEnabled = body.mcp?.enabled ?? true
    return HttpResponse.json({ mcp: { enabled: mcpEnabled } })
  }),
)

let root: Root
let host: HTMLDivElement

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

beforeEach(() => {
  mcpEnabled = true
  settingsGets = 0
  settingsGate = undefined
  puts = []
  failPut = false
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

function mount(over: Partial<McpAccessProps> = {}) {
  const onChange = vi.fn<(on: boolean) => void>()
  act(() => root.render(<McpAccess enabled={true} onChange={onChange} {...over} />))
  return onChange
}

describe('McpAccess', () => {
  it('shows the switch on, the privacy line and when a change takes effect', async () => {
    mount()
    const sw = page.getByRole('switch', { name: LABEL })
    await expect.element(sw).toBeChecked()
    expect(page.getByTestId('mcp-privacy').element().textContent).toContain('sent to your Claude model provider')
    expect(host.textContent).toContain('/reload-plugins')
  })

  it('toggles from its label text, and is described by the privacy line', async () => {
    const onChange = mount()
    await page.getByText(LABEL, { exact: true }).click()
    expect(onChange).toHaveBeenCalledWith(false)
    const input = page.getByRole('switch', { name: LABEL }).element()
    expect(input.getAttribute('aria-describedby')).toBe('mcp-privacy')
    expect(document.getElementById('mcp-privacy')?.textContent).toContain('sent to your Claude model provider')
  })

  it('shows off, and is disabled while loading or saving', async () => {
    mount({ enabled: false })
    await expect.element(page.getByRole('switch')).not.toBeChecked()
    expect(host.textContent).toContain('refuses every tool but status')
    mount({ enabled: undefined })
    await expect.element(page.getByRole('switch')).toBeDisabled()
    mount({ enabled: true, busy: true })
    await expect.element(page.getByRole('switch')).toBeDisabled()
  })
})

describe('IntegrationsView MCP switch', () => {
  function mountView() {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    act(() =>
      root.render(
        <QueryClientProvider client={qc}>
          <IntegrationsView />
        </QueryClientProvider>,
      ),
    )
  }

  it('turns MCP off and on with a partial settings PUT, busy until the refetch settles', async () => {
    mountView()
    const sw = page.getByRole('switch', { name: LABEL })
    const label = page.getByText(LABEL, { exact: true })
    await expect.element(sw).toBeChecked()
    await expect.element(sw).toBeEnabled()
    // Hold the settings refetch until the test lets it go.
    let release = () => {}
    settingsGate = new Promise<void>((r) => (release = r))
    const gets = settingsGets
    await label.click()
    await expect.poll(() => puts).toEqual([{ mcp: { enabled: false } }])
    // The PUT has answered and the refetch is in flight: still busy, never enabled on the old value.
    await expect.poll(() => settingsGets).toBeGreaterThan(gets)
    await expect.element(sw).toBeDisabled()
    release()
    settingsGate = undefined
    await expect.element(sw).toBeEnabled()
    await expect.element(sw).not.toBeChecked()
    await label.click()
    await expect.poll(() => puts.length).toBe(2)
    expect(puts[1]).toEqual({ mcp: { enabled: true } })
    await expect.element(sw).toBeChecked()
  })

  it('keeps the stored value when the daemon refuses the change', async () => {
    failPut = true
    mountView()
    const sw = page.getByRole('switch', { name: LABEL })
    await expect.element(sw).toBeEnabled()
    await page.getByText(LABEL, { exact: true }).click()
    await expect.poll(() => puts.length).toBe(1)
    await expect.element(sw).toBeEnabled()
    await expect.element(sw).toBeChecked()
  })
})
