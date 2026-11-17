// Vitest browser mode: the open-sessions list.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import '@/index.css'
import { LiveSessions } from './LiveSessions'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let root: Root
let host: HTMLDivElement
const now = Date.parse('2026-11-03T10:05:00Z')

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

describe('LiveSessions', () => {
  it('shows repo, branch, turn timer, last hook event and plugin version per session', () => {
    act(() =>
      root.render(
        <LiveSessions
          now={now}
          currentPluginVersion="0.3.0"
          sessions={[
            {
              session_id: 's1',
              agent: 'claude',
              surface: 'cli',
              attended: true,
              cwd: '/work/acme-api',
              repo_name: 'acme-api',
              branch: 'ACME-12-fix',
              started_at: '2026-11-03T09:00:00Z',
              last_seen_at: '2026-11-03T10:04:30Z',
              last_hook_event: 'PostToolUse',
              plugin_version: '0.3.0',
              current_turn: { prompt_id: 'p1', started_at: '2026-11-03T10:00:55Z', last_heartbeat_at: '2026-11-03T10:04:30Z', tool_count: 9 },
            },
            {
              session_id: 's2',
              agent: 'claude',
              surface: 'sdk-cli',
              attended: false,
              cwd: '/work/scratch',
              started_at: '2026-11-03T08:00:00Z',
              last_seen_at: '2026-11-03T09:00:00Z',
              last_hook_event: 'Stop',
              plugin_version: '0.2.4',
            },
          ]}
        />,
      ),
    )
    const s1 = host.querySelector('[data-session="s1"]')!
    expect(s1.textContent).toContain('acme-api')
    expect(s1.textContent).toContain('ACME-12-fix')
    expect(s1.querySelector('[role=timer]')!.textContent).toBe('4m 05s')
    expect(s1.textContent).toContain('9 tool calls')
    expect(s1.textContent).toContain('PostToolUse')
    expect(s1.textContent).toContain('30 s ago')
    expect(s1.textContent).not.toContain('older than')
    const s2 = host.querySelector('[data-session="s2"]')!
    expect(s2.textContent).toContain('/work/scratch')
    expect(s2.textContent).toContain('unattended')
    expect(s2.textContent).toContain('Idle')
    expect(s2.textContent).toContain('older than the daemon')
  })

  it('shows the session start in the settings zone, not the browser zone (WP P5-time)', () => {
    const session = {
      session_id: 's1', agent: 'claude' as const, surface: 'cli', attended: true, cwd: '/w', started_at: '2026-11-03T12:00:00Z',
      last_seen_at: '2026-11-03T12:00:00Z', last_hook_event: 'Stop', plugin_version: '0.3.0',
    }
    act(() => root.render(<LiveSessions sessions={[session]} now={now} tz="Asia/Kathmandu" />))
    expect(host.querySelector('[data-testid=session-started]')!.textContent).toBe('2026-11-03 5:45 pm GMT+5:45')
    act(() => root.render(<LiveSessions sessions={[session]} now={now} tz="Pacific/Kiritimati" />))
    expect(host.querySelector('[data-testid=session-started]')!.textContent).toBe('2026-11-04 2:00 am GMT+14')
  })

  it('says so when no session is open', () => {
    act(() => root.render(<LiveSessions sessions={[]} now={now} />))
    expect(host.textContent).toContain('No Claude sessions are open')
  })
})
