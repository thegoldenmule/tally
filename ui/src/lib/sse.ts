// One EventSource per tab (PLAN.md §9: plain HTTP/1.1 on loopback allows only 6 connections per
// origin). Writes are REST; on each SSE event the UI invalidates the matching TanStack queries.
import { useEffect } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { isPathQuery } from '@/api/queryKeys'
import type { DayChangedEvent, ToastEvent } from '@/api/types'
import { toast } from './toast'

/** SSE event names served by `GET /api/stream` (internal/api/live StreamEvents). */
export const STREAM_EVENTS = ['day.changed', 'live.changed', 'integration.changed', 'update.status', 'toast'] as const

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
  source: EventSource
  users: number
  listeners: Set<Listener>
}

let shared: Shared | null = null

/** Subscribes to the tab's single EventSource, opening it on first use. Returns an unsubscribe. */
export function subscribeStream(fn: Listener): () => void {
  if (!shared) {
    const source = new EventSource('/api/stream')
    const s: Shared = { source, users: 0, listeners: new Set() }
    let hadError = false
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
      hadError = true
    })
    source.addEventListener('open', () => {
      // After a reconnect we may have missed events the server could not replay: resync.
      if (hadError) for (const l of s.listeners) l({ name: 'reconnect' })
      hadError = false
    })
    shared = s
  }
  const s = shared
  s.users++
  s.listeners.add(fn)
  return () => {
    s.listeners.delete(fn)
    s.users--
    if (s.users === 0) {
      s.source.close()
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
