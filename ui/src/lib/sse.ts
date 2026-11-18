// One EventSource per tab (PLAN.md §9: plain HTTP/1.1 on loopback allows only 6 connections per
// origin). Writes are REST; on each SSE event the UI invalidates the matching TanStack queries.
import { useEffect } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { isPathQuery } from '@/api/queryKeys'
import type { DayChangedEvent, ToastEvent } from '@/api/types'
import { toast } from './toast'

/** SSE event names served by `GET /api/stream` (internal/api/live StreamEvents). */
export const STREAM_EVENTS = ['day.changed', 'days.changed', 'live.changed', 'integration.changed', 'update.status', 'toast'] as const

/** One stream event name. */
export type StreamEventName = (typeof STREAM_EVENTS)[number]

/** Applies one stream event to the query cache. Exported for tests. */
export function handleStreamEvent(qc: QueryClient, name: StreamEventName, data: unknown): void {
  switch (name) {
    case 'day.changed': {
      const { date } = data as DayChangedEvent
      void qc.invalidateQueries({ predicate: isPathQuery('/api/days/{date}', { date }) })
      void qc.invalidateQueries({ predicate: isPathQuery('/api/weeks/{isoWeek}') })
      return
    }
    case 'days.changed':
      // Settings, rules or the catalog changed: every day and week may now look different, and the
      // settings themselves (the zone "today" is in, WP L's review badges).
      void qc.invalidateQueries({ predicate: isPathQuery('/api/days/{date}') })
      void qc.invalidateQueries({ predicate: isPathQuery('/api/weeks/{isoWeek}') })
      void qc.invalidateQueries({ predicate: isPathQuery('/api/settings') })
      void qc.invalidateQueries({ predicate: isPathQuery('/api/repos') })
      return
    case 'live.changed':
      void qc.invalidateQueries({ predicate: isPathQuery('/api/live') })
      return
    case 'integration.changed':
      void qc.invalidateQueries({ predicate: isPathQuery('/api/integrations/claude') })
      return
    case 'update.status':
      void qc.invalidateQueries({ predicate: isPathQuery('/api/system') })
      return
    case 'toast': {
      const t = data as ToastEvent
      toast(t.message, t.level)
      return
    }
  }
}

/** What a stream subscriber receives: an event, or a notice that the connection was re-established. */
export type StreamMessage = { name: StreamEventName; data: unknown } | { name: 'reconnect' }

type Listener = (m: StreamMessage) => void

interface Shared {
  source: EventSource | null
  users: number
  listeners: Set<Listener>
  retry: ReturnType<typeof setTimeout> | null
  backoff: number
  hadError: boolean
}

let shared: Shared | null = null

/** First and maximum delay before reopening a stream the browser gave up on. */
export const RECONNECT_MIN_MS = 1000
export const RECONNECT_MAX_MS = 30_000

function connect(s: Shared): void {
  const source = new EventSource('/api/stream')
  s.source = source
  for (const name of STREAM_EVENTS) {
    source.addEventListener(name, (ev) => {
      let data: unknown = undefined
      try {
        data = JSON.parse((ev as MessageEvent<string>).data)
      } catch {
        return
      }
      for (const l of s.listeners) l({ name, data })
    })
  }
  source.addEventListener('error', () => {
    s.hadError = true
    // The browser retries a dropped connection by itself, but a non-200 reply or a wrong content
    // type closes the stream for good: reopen it with exponential backoff.
    if (source.readyState === 2 /* CLOSED */ && s.source === source && !s.retry && s.users > 0) {
      source.close()
      s.source = null
      const delay = s.backoff
      s.backoff = Math.min(s.backoff * 2, RECONNECT_MAX_MS)
      s.retry = setTimeout(() => {
        s.retry = null
        if (s.users > 0) connect(s)
      }, delay)
    }
  })
  source.addEventListener('open', () => {
    s.backoff = RECONNECT_MIN_MS
    // After a reconnect we may have missed events the server could not replay: resync.
    if (s.hadError) for (const l of s.listeners) l({ name: 'reconnect' })
    s.hadError = false
  })
}

/** Subscribes to the tab's single EventSource, opening it on first use. Returns an unsubscribe. */
export function subscribeStream(fn: Listener): () => void {
  if (!shared) {
    shared = { source: null, users: 0, listeners: new Set(), retry: null, backoff: RECONNECT_MIN_MS, hadError: false }
    connect(shared)
  }
  const s = shared
  s.users++
  s.listeners.add(fn)
  return () => {
    s.listeners.delete(fn)
    s.users--
    if (s.users === 0) {
      s.source?.close()
      s.source = null
      if (s.retry) clearTimeout(s.retry)
      s.retry = null
      if (shared === s) shared = null
    }
  }
}

/** Mounts the tab's stream once (in the app root) and routes events into the query cache. */
export function useEventStream(): void {
  const qc = useQueryClient()
  useEffect(
    () =>
      subscribeStream((m) => {
        if (m.name === 'reconnect') void qc.invalidateQueries()
        else handleStreamEvent(qc, m.name, m.data)
      }),
    [qc],
  )
}
