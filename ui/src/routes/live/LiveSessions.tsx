// What is being tracked right now (PLAN.md §8.1 `#/live`): open sessions with their agent (Claude
// or Codex), repo, branch, the running turn's timer, the last event and, for Claude, the plugin
// version each session runs.
import { useEffect, useState } from 'react'
import type { LiveModel } from '@/api/types'
import { Badge } from '@/components/ui/badge'
import { agentName } from '@/lib/agents'
import { formatDateTime } from '@/lib/time'

type Session = LiveModel['sessions'][number]

/** Props of {@link LiveSessions}. */
export interface LiveSessionsProps {
  sessions: Session[]
  /** The current time in ms (the screen ticks it once a second). */
  now: number
  /** The daemon's plugin version; Claude sessions on another one are flagged as old. */
  currentPluginVersion?: string
  /** The settings zone, for clock times (default: the browser's). */
  tz?: string
}

/** "4m 05s", "1h 02m 03s": a stopwatch reading. */
export function formatElapsed(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  if (h > 0) return `${h}h ${pad(m)}m ${pad(s)}s`
  if (m > 0) return `${m}m ${pad(s)}s`
  return `${s}s`
}

/** "just now", "3 min ago", "2 h ago". */
export function formatAgo(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  if (s < 10) return 'just now'
  if (s < 60) return `${s} s ago`
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  return `${Math.floor(s / 3600)} h ago`
}

/** The open sessions as cards. */
export function LiveSessions({ sessions, now, currentPluginVersion, tz = Intl.DateTimeFormat().resolvedOptions().timeZone }: LiveSessionsProps) {
  if (sessions.length === 0) {
    return (
      <p className="rounded-xl border p-4 text-sm text-muted-foreground" role="status">
        No Claude or Codex sessions are open. Start one and it appears here within a moment.
      </p>
    )
  }
  return (
    <ul className="flex flex-col gap-3" aria-label="Open sessions">
      {sessions.map((s) => {
        const turn = s.current_turn
        // Codex is read from its session files: no hooks, no plugin.
        const codex = s.agent === 'codex'
        const old = !codex && currentPluginVersion !== undefined && s.plugin_version !== '' && s.plugin_version !== currentPluginVersion
        return (
          <li key={s.session_id} className="rounded-xl border p-4" data-session={s.session_id} data-agent={s.agent}>
            <div className="flex flex-wrap items-center gap-2">
              <Badge data-testid="session-agent">
                <span className="sr-only">Agent: </span>
                {agentName(s.agent)}
              </Badge>
              <h2 className="font-heading text-base font-semibold">{s.repo_name ?? s.cwd}</h2>
              {s.branch && <Badge variant="secondary">{s.branch}</Badge>}
              <Badge variant="outline">{s.surface}</Badge>
              {!s.attended && <Badge variant="outline">unattended</Badge>}
            </div>
            <p className="mt-1 text-xs break-all text-muted-foreground">{s.cwd}</p>
            <dl className="mt-3 grid gap-x-6 gap-y-1 text-sm sm:grid-cols-2">
              <div>
                <dt className="text-muted-foreground">Turn</dt>
                <dd>
                  {turn ? (
                    <>
                      <span role="timer" aria-label="Turn running for" className="font-mono tabular-nums">
                        {formatElapsed(now - Date.parse(turn.started_at))}
                      </span>
                      <span className="text-muted-foreground">
                        {' '}
                        ({turn.tool_count} tool calls, last activity {formatAgo(now - Date.parse(turn.last_heartbeat_at))})
                      </span>
                    </>
                  ) : (
                    <span className="text-muted-foreground">Idle</span>
                  )}
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">{codex ? 'Last event' : 'Last hook event'}</dt>
                <dd>
                  {s.last_hook_event} <span className="text-muted-foreground">{formatAgo(now - Date.parse(s.last_seen_at))}</span>
                </dd>
              </div>
              <div>
                <dt className="text-muted-foreground">Session started</dt>
                <dd data-testid="session-started">{formatDateTime(s.started_at, tz)}</dd>
              </div>
              {codex ? (
                <div>
                  <dt className="text-muted-foreground">Recorded from</dt>
                  <dd>Codex session files</dd>
                </div>
              ) : (
                <div>
                  <dt className="text-muted-foreground">Plugin version</dt>
                  <dd>
                    {s.plugin_version || 'unknown'}
                    {old && (
                      <Badge className="ml-2" variant="outline">
                        older than the daemon&apos;s {currentPluginVersion}; restart this session
                      </Badge>
                    )}
                  </dd>
                </div>
              )}
            </dl>
          </li>
        )
      })}
    </ul>
  )
}

/** Milliseconds since the epoch, refreshed every `intervalMs`. */
export function useNow(intervalMs = 1000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(id)
  }, [intervalMs])
  return now
}
