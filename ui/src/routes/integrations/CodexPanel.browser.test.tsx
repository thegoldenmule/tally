// Vitest browser mode: the Codex card on its own, and on the integrations screen against an
// in-memory API (MSW service worker, src/mocks/codex.ts) that records the settings PUT and the
// MCP actions.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import { CodexMock, codexStatus } from '@/mocks/codex'
import { CodexPanel, type CodexPanelProps } from './CodexPanel'
import type { ClaudeIntegration } from './IntegrationsPanel'
import { IntegrationsView } from './IntegrationsView'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const READER = 'Read Codex sessions as activity'

const claude: ClaudeIntegration = {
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

let codex = new CodexMock()
let codexEnabled = true
let puts: unknown[] = []

const worker = setupWorker(
  http.get('/api/integrations/claude', () => HttpResponse.json(claude)),
  http.get('/api/settings', () => HttpResponse.json({ timezone: 'UTC', resolved_timezone: 'UTC', mcp: { enabled: true }, codex: { enabled: codexEnabled, home: '' } })),
  http.put('/api/settings', async ({ request }) => {
    const body = (await request.json()) as { codex?: { enabled?: boolean } }
    puts.push(body)
    codexEnabled = body.codex?.enabled ?? codexEnabled
    codex.status = { ...codex.status, reader: { ...codex.status.reader, enabled: codexEnabled } }
    return HttpResponse.json({ codex: { enabled: codexEnabled, home: '' } })
  }),
  // The Codex endpoints answer from the shared mock's state (src/mocks/codex.ts), whatever `codex` is now.
  http.get('/api/integrations/codex', () => HttpResponse.json(codex.status)),
  http.post('/api/integrations/codex/mcp', async ({ request }) => {
    const r = codex.setMcp((await request.json()) as never)
    return HttpResponse.json(r.body as never, { status: r.status })
  }),
)

let root: Root
let host: HTMLDivElement

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

beforeEach(() => {
  codex = new CodexMock()
  codexEnabled = true
  puts = []
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

function mount(over: Partial<CodexPanelProps> = {}) {
  const onMcp = vi.fn<CodexPanelProps['onMcp']>()
  const onReader = vi.fn<(on: boolean) => void>()
  act(() => root.render(<CodexPanel status={codexStatus()} readerEnabled={true} onReader={onReader} onMcp={onMcp} tz="UTC" {...over} />))
  return { onMcp, onReader }
}

describe('CodexPanel', () => {
  it('shows the reader status lines and the registration', async () => {
    mount()
    await expect.element(page.getByRole('switch', { name: READER })).toBeChecked()
    const text = host.textContent ?? ''
    expect(text).toContain('/Users/me/.codex')
    expect(text).toContain('9 threads in 12 session files')
    expect(text).toContain('2026-11-03 4:42 pm')
    expect(text).toContain('0.169.0')
    expect(page.getByTestId('codex-mcp-state').element().textContent).toBe('Registered')
    expect(host.querySelector('[data-testid=codex-version-warning]')).toBeNull()
    expect(page.getByTestId('codex-mcp-privacy').element().textContent).toContain('sent to your Codex model provider')
    const sw = page.getByRole('switch', { name: READER }).element()
    expect(sw.getAttribute('aria-describedby')).toBe('codex-reader-privacy')
    await expect.element(page.getByRole('button', { name: 'Register' })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Unregister' })).toBeEnabled()
  })

  it('warns, in text, about a Codex version past the tested one', async () => {
    mount({ status: codexStatus({ reader: { newest_cli_version: '0.171.2', version_untested: true } }) })
    await expect.element(page.getByTestId('codex-untested')).toHaveTextContent('Untested Codex version')
    expect(page.getByTestId('codex-version-warning').element().textContent).toContain('Newer than 0.169.0')
  })

  it('treats a missing Codex home and a missing codex CLI as states, not errors', async () => {
    mount({ status: codexStatus({ reader: { home_found: false, threads: 0, last_activity: undefined }, mcp: { state: 'codex_not_found', cli: undefined, summary: 'codex not found' } }) })
    const text = host.textContent ?? ''
    expect(text).toContain('no sessions here yet')
    expect(text).toContain('None seen yet')
    expect(text).toContain('The codex CLI was not found on PATH')
    expect(host.querySelector('[role=alert]')).toBeNull()
    expect(page.getByRole('button', { name: 'Register' }).query()).toBeNull()
  })

  it('toggles the reader from its label text', async () => {
    const { onReader } = mount()
    await page.getByText(READER, { exact: true }).click()
    expect(onReader).toHaveBeenCalledWith(false)
    mount({ readerEnabled: undefined })
    await expect.element(page.getByRole('switch', { name: READER })).toBeDisabled()
  })

  it('confirms before replacing a foreign server named tally', async () => {
    const { onMcp } = mount({ status: codexStatus({ mcp: { state: 'other', ours: false, current: '/opt/other/server --stdio', summary: 'other' } }) })
    expect(page.getByTestId('codex-mcp-state').element().textContent).toBe('Another server named tally')
    expect(host.textContent).toContain('/opt/other/server --stdio')
    await page.getByRole('button', { name: "Replace with tally's" }).click()
    const group = page.getByRole('group', { name: "Confirm replacing Codex's server" })
    await expect.element(group).toBeVisible()
    // Focus moves into the confirm (onto Cancel, so a second Enter cannot replace), and back on Cancel.
    await expect.element(page.getByRole('button', { name: 'Cancel' })).toHaveFocus()
    expect(onMcp).not.toHaveBeenCalled()
    await page.getByRole('button', { name: 'Cancel' }).click()
    expect(onMcp).not.toHaveBeenCalled()
    await expect.element(page.getByRole('button', { name: "Replace with tally's" })).toHaveFocus()
    await page.getByRole('button', { name: "Replace with tally's" }).click()
    await page.getByRole('button', { name: 'Replace it' }).click()
    expect(onMcp).toHaveBeenCalledWith('register', true)
  })

  it('closes an open confirm when a refetch shows the foreign entry is gone', async () => {
    const { onMcp } = mount({ status: codexStatus({ mcp: { state: 'other', ours: false, current: '/opt/other/server --stdio', summary: 'other' } }) })
    await page.getByRole('button', { name: 'Remove it' }).click()
    await expect.element(page.getByRole('group', { name: "Confirm replacing Codex's server" })).toBeVisible()
    mount({ onMcp, status: codexStatus() })
    expect(page.getByRole('group', { name: "Confirm replacing Codex's server" }).query()).toBeNull()
    expect(onMcp).not.toHaveBeenCalled()
  })

  it('registers over an older tally command without asking', async () => {
    const { onMcp } = mount({ status: codexStatus({ mcp: { state: 'other', ours: true, current: '/old/tally mcp --data-dir /d' } }) })
    expect(page.getByTestId('codex-mcp-state').element().textContent).toBe('Registered with an older tally command')
    await page.getByRole('button', { name: 'Register' }).click()
    expect(onMcp).toHaveBeenCalledWith('register', false)
  })
})

describe('IntegrationsView Codex card', () => {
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

  it('turns the reader off and on with a partial settings PUT', async () => {
    mountView()
    const sw = page.getByRole('switch', { name: READER })
    await expect.element(sw).toBeChecked()
    await expect.element(sw).toBeEnabled()
    await page.getByText(READER, { exact: true }).click()
    await expect.poll(() => puts).toEqual([{ codex: { enabled: false } }])
    await expect.element(sw).not.toBeChecked()
    await expect.element(sw).toBeEnabled()
    await page.getByText(READER, { exact: true }).click()
    await expect.poll(() => puts.length).toBe(2)
    expect(puts[1]).toEqual({ codex: { enabled: true } })
    await expect.element(sw).toBeChecked()
  })

  it('unregisters and registers tally’s MCP server', async () => {
    mountView()
    await expect.element(page.getByTestId('codex-mcp-state')).toHaveTextContent('Registered')
    await page.getByRole('button', { name: 'Unregister' }).click()
    await expect.element(page.getByTestId('codex-mcp-state')).toHaveTextContent('Not registered')
    await page.getByRole('button', { name: 'Register' }).click()
    await expect.element(page.getByTestId('codex-mcp-state')).toHaveTextContent('Registered')
    expect(codex.calls).toEqual([
      { action: 'unregister', replace: false },
      { action: 'register', replace: false },
    ])
  })

  it('replaces a foreign entry only after the confirmation, and shows a failing codex', async () => {
    codex = new CodexMock(codexStatus({ mcp: { state: 'other', ours: false, current: '/opt/other/server', summary: 'other' } }))
    mountView()
    await page.getByRole('button', { name: "Replace with tally's" }).click()
    await page.getByRole('button', { name: 'Replace it' }).click()
    await expect.element(page.getByTestId('codex-mcp-state')).toHaveTextContent('Registered')
    expect(codex.calls).toEqual([{ action: 'register', replace: true }])

    codex.failWith = 'codexcli: codex mcp remove tally: exit status 1: config is read-only'
    await page.getByRole('button', { name: 'Unregister' }).click()
    await expect.poll(() => host.querySelector('[data-testid=codex-panel] [role=alert]')?.textContent).toContain('config is read-only')
    await expect.element(page.getByTestId('codex-mcp-state')).toHaveTextContent('Registered')
  })
})
