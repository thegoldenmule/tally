// One EventSource per tab, shared by every subscriber; events invalidate the matching queries.
import { QueryClient } from '@tanstack/react-query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { dayQueryKey } from '@/api/queryKeys'
import { RECONNECT_MAX_MS, RECONNECT_MIN_MS, handleStreamEvent, subscribeStream, type StreamMessage } from './sse'

class FakeEventSource {
  static instances: FakeEventSource[] = []
  listeners = new Map<string, ((e: { data?: string }) => void)[]>()
  closed = false
  readyState = 1
  url: string
  constructor(url: string) {
    this.url = url
    FakeEventSource.instances.push(this)
  }
  addEventListener(name: string, fn: (e: { data?: string }) => void) {
    this.listeners.set(name, [...(this.listeners.get(name) ?? []), fn])
  }
  emit(name: string, data?: unknown) {
    for (const fn of this.listeners.get(name) ?? []) fn({ data: data === undefined ? undefined : JSON.stringify(data) })
  }
  close() {
    this.closed = true
  }
}

afterEach(() => {
  vi.unstubAllGlobals()
  FakeEventSource.instances = []
})

describe('subscribeStream', () => {
  it('shares one EventSource and closes it after the last subscriber leaves', () => {
    vi.stubGlobal('EventSource', FakeEventSource)
    const a: StreamMessage[] = []
    const b: StreamMessage[] = []
    const offA = subscribeStream((m) => a.push(m))
    const offB = subscribeStream((m) => b.push(m))
    expect(FakeEventSource.instances).toHaveLength(1)
    const es = FakeEventSource.instances[0]
    expect(es.url).toBe('/api/stream')
    es.emit('day.changed', { date: '2026-11-02' })
    expect(a).toEqual([{ name: 'day.changed', data: { date: '2026-11-02' } }])
    expect(b).toHaveLength(1)
    es.emit('error')
    es.emit('open')
    expect(a.at(-1)).toEqual({ name: 'reconnect' })
    offA()
    expect(es.closed).toBe(false)
    offB()
    expect(es.closed).toBe(true)
    subscribeStream(() => {})()
    expect(FakeEventSource.instances).toHaveLength(2)
  })
})

describe('reconnect', () => {
  it('reopens a stream the browser closed for good, with exponential backoff', () => {
    vi.useFakeTimers()
    vi.stubGlobal('EventSource', FakeEventSource)
    const got: StreamMessage[] = []
    const off = subscribeStream((m) => got.push(m))
    const close = (es: FakeEventSource) => {
      es.readyState = 2
      es.emit('error')
    }
    close(FakeEventSource.instances[0])
    expect(FakeEventSource.instances[0].closed).toBe(true)
    vi.advanceTimersByTime(RECONNECT_MIN_MS - 1)
    expect(FakeEventSource.instances).toHaveLength(1)
    vi.advanceTimersByTime(1)
    expect(FakeEventSource.instances).toHaveLength(2)
    close(FakeEventSource.instances[1])
    vi.advanceTimersByTime(RECONNECT_MIN_MS * 2 - 1)
    expect(FakeEventSource.instances).toHaveLength(2) // backoff doubled
    vi.advanceTimersByTime(1)
    expect(FakeEventSource.instances).toHaveLength(3)
    FakeEventSource.instances[2].emit('open')
    expect(got.at(-1)).toEqual({ name: 'reconnect' })
    // A transient error the browser retries itself (readyState CONNECTING) does not reopen.
    FakeEventSource.instances[2].readyState = 0
    FakeEventSource.instances[2].emit('error')
    vi.advanceTimersByTime(RECONNECT_MAX_MS)
    expect(FakeEventSource.instances).toHaveLength(3)
    off()
    close(FakeEventSource.instances[2])
    vi.advanceTimersByTime(RECONNECT_MAX_MS)
    expect(FakeEventSource.instances).toHaveLength(3) // nobody listening: stays closed
    vi.useRealTimers()
  })
})

describe('handleStreamEvent', () => {
  it('invalidates only the changed day (and weeks)', async () => {
    const qc = new QueryClient()
    qc.setQueryData(dayQueryKey('2026-11-02'), { x: 1 })
    qc.setQueryData(dayQueryKey('2026-11-03'), { x: 1 })
    qc.setQueryData(['get', '/api/weeks/{isoWeek}', { params: { path: { isoWeek: '2026-W45' } } }], { x: 1 })
    qc.setQueryData(['get', '/api/live'], { x: 1 })
    handleStreamEvent(qc, 'day.changed', { date: '2026-11-02' })
    const stale = qc
      .getQueryCache()
      .getAll()
      .filter((q) => q.state.isInvalidated)
      .map((q) => JSON.stringify(q.queryKey))
    expect(stale).toHaveLength(2)
    expect(stale.join()).toContain('2026-11-02')
    expect(stale.join()).toContain('weeks')
    handleStreamEvent(qc, 'live.changed', { at: '2026-11-02T16:00:00Z' })
    expect(qc.getQueryState(['get', '/api/live'])?.isInvalidated).toBe(true)
    expect(qc.getQueryState(dayQueryKey('2026-11-03'))?.isInvalidated).toBe(false)
  })

  it('days.changed invalidates every day, week, repository list and settings', () => {
    const qc = new QueryClient()
    qc.setQueryData(dayQueryKey('2026-11-02'), { x: 1 })
    qc.setQueryData(dayQueryKey('2026-11-03'), { x: 1 })
    qc.setQueryData(['get', '/api/weeks/{isoWeek}', { params: { path: { isoWeek: '2026-W45' } } }], { x: 1 })
    qc.setQueryData(['get', '/api/live'], { x: 1 })
    qc.setQueryData(['get', '/api/settings'], { x: 1 })
    qc.setQueryData(['get', '/api/repos'], [])
    handleStreamEvent(qc, 'days.changed', { at: '2026-11-02T16:00:00Z' })
    expect(qc.getQueryState(dayQueryKey('2026-11-02'))?.isInvalidated).toBe(true)
    expect(qc.getQueryState(dayQueryKey('2026-11-03'))?.isInvalidated).toBe(true)
    expect(qc.getQueryState(['get', '/api/weeks/{isoWeek}', { params: { path: { isoWeek: '2026-W45' } } }])?.isInvalidated).toBe(true)
    expect(qc.getQueryState(['get', '/api/settings'])?.isInvalidated).toBe(true)
    expect(qc.getQueryState(['get', '/api/repos'])?.isInvalidated).toBe(true)
    expect(qc.getQueryState(['get', '/api/live'])?.isInvalidated).toBe(false)
  })
})
