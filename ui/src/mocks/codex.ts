// The Codex integration in memory (docs/CODEX-PLAN.md §3.6): GET /api/integrations/codex and
// POST /api/integrations/codex/mcp with the daemon's rules (internal/api/system/codexsvc): a
// foreign server named tally is replaced or removed only with `replace`, and no codex is a 424.
import { http, HttpResponse } from 'msw'
import type { components } from '@/api/schema'
import type { ActivityBlock, DayModel } from '@/api/types'

type S = components['schemas']
export type CodexIntegration = S['CodexIntegration']
export type CodexMCPBody = S['CodexMCPBody']

/** Add a Claude turn to acme-web in the claude-codex-overlap golden to exercise a mixed lane. */
export function withMixedAgentLane(day: DayModel): DayModel {
  const agents = day.lanes.agents.map((lane) => {
    if (lane.label !== 'acme-web') return lane
    const codexTurn = lane.blocks.find((b) => b.kind === 'turn')!
    const claudeTurn: ActivityBlock = {
      ...codexTurn,
      agent: 'claude',
      session_id: 'mock-claude-acme-web',
      prompt_id: 'mock-claude-acme-web-prompt',
      start: '2026-11-03T15:20:00Z',
      end: '2026-11-03T15:34:00Z',
    }
    return { ...lane, blocks: [...lane.blocks, claudeTurn] }
  })
  return { ...day, lanes: { ...day.lanes, agents } }
}

/** tally's command in the mock, as codexsvc reports it. */
export const MOCK_TALLY = { command: '/Users/me/Library/Application Support/tally/bin/tally', args: ['mcp', '--data-dir', '/Users/me/Library/Application Support/tally'] }

/** A healthy reader with tally registered; override any part. */
export function codexStatus(over: { reader?: Partial<S['CodexReader']>; mcp?: Partial<S['CodexMCP']> } = {}): CodexIntegration {
  return {
    reader: {
      enabled: true,
      running: true,
      home: '/Users/me/.codex',
      home_found: true,
      passes: 4,
      files: 12,
      threads: 9,
      events: 340,
      errors: 0,
      last_pass: '2026-11-03T16:58:00Z',
      last_activity: '2026-11-03T16:42:10Z',
      newest_cli_version: '0.169.0',
      tested_cli_version: '0.169.0',
      version_untested: false,
      ...over.reader,
    },
    mcp: {
      state: 'registered',
      ours: true,
      server_enabled: true,
      command: MOCK_TALLY.command,
      args: MOCK_TALLY.args,
      cli: '/Users/me/.local/bin/codex',
      summary: 'mcp registered',
      ...over.mcp,
    },
  }
}

/** The mutable Codex state behind the handlers; `calls` records every POST body. */
export class CodexMock {
  status: CodexIntegration
  calls: CodexMCPBody[] = []
  /** When set, the next codex mcp add|remove fails with this message (a 424 codex_action_failed). */
  failWith?: string

  constructor(status: CodexIntegration = codexStatus()) {
    this.status = status
  }

  /** Applies a POST the way codexsvc.SetMCP does; returns the HTTP status and body. */
  setMcp(b: CodexMCPBody): { status: number; body: unknown } {
    this.calls.push(b)
    const m = this.status.mcp
    const problem = (status: number, code: string, detail: string) => ({ status, body: { status, title: status === 409 ? 'Conflict' : 'Failed Dependency', detail, code } })
    if (m.state === 'codex_not_found') return problem(424, 'codex_cli_missing', 'the codex CLI was not found; install Codex, then register tally’s MCP server here or with `tally codex mcp on`')
    const foreign = m.state === 'other' && !m.ours
    if (b.action === 'register' && m.state === 'registered') return { status: 200, body: this.status }
    if (b.action === 'unregister' && m.state === 'not_registered') return { status: 200, body: this.status }
    if (foreign && !b.replace) return problem(409, 'codex_mcp_foreign', `codex has an MCP server named tally that is not this install's (${m.current ?? ''})`)
    if (this.failWith) {
      const detail = this.failWith
      this.failWith = undefined
      return problem(424, 'codex_action_failed', detail)
    }
    const next: S['CodexMCP'] =
      b.action === 'register'
        ? { ...m, state: 'registered', ours: true, server_enabled: true, current: undefined, summary: 'mcp registered' }
        : { ...m, state: 'not_registered', ours: false, server_enabled: false, current: undefined, summary: 'mcp not registered' }
    this.status = { ...this.status, mcp: next }
    return { status: 200, body: this.status }
  }

  /** The MSW handlers over this state. */
  handlers() {
    return [
      http.get('/api/integrations/codex', () => HttpResponse.json(this.status)),
      http.post('/api/integrations/codex/mcp', async ({ request }) => {
        const r = this.setMcp((await request.json()) as CodexMCPBody)
        return HttpResponse.json(r.body as never, { status: r.status, headers: r.status >= 400 ? { 'Content-Type': 'application/problem+json' } : undefined })
      }),
    ]
  }
}
