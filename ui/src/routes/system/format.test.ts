import { describe, expect, it } from 'vitest'
import { formatElapsed, formatAgo } from '../live/LiveSessions'
import { baseName, formatBytes, latestPageStart, previousPageStart, purgeNotice } from './format'

describe('system formatting', () => {
  it('formats bytes', () => {
    expect(formatBytes(512)).toBe('512 B')
    expect(formatBytes(1536)).toBe('1.5 KB')
    expect(formatBytes(5 * 1024 * 1024)).toBe('5.0 MB')
  })
  it('reports a purge with its rollback recovery copies', () => {
    expect(purgeNotice({ deleted: 0, bytes: 0, artifacts: 0 })).toBe('Nothing to purge')
    expect(purgeNotice({ deleted: 3, bytes: 1536, artifacts: 0 })).toBe('Purged 3 blobs (1.5 KB)')
    expect(purgeNotice({ deleted: 3, bytes: 1536, artifacts: 2 })).toBe('Purged 3 blobs (1.5 KB); removed 2 rollback recovery copies')
    expect(purgeNotice({ deleted: 0, bytes: 0, artifacts: 1 })).toBe('Removed 1 rollback recovery copy')
  })
  it('names a backup file on either separator', () => {
    expect(baseName('/data/backups/daily-2026-11-01.db')).toBe('daily-2026-11-01.db')
    expect(baseName('C:\\data\\backups\\manual-1.db')).toBe('manual-1.db')
  })
  it('pages the event log back from the newest', () => {
    expect(latestPageStart(1000, 50)).toBe(950)
    expect(latestPageStart(10, 50)).toBe(0)
    expect(previousPageStart(950, 50)).toBe(900)
    expect(previousPageStart(20, 50)).toBe(0)
  })
})

describe('live timers', () => {
  it('formats a stopwatch', () => {
    expect(formatElapsed(4_000)).toBe('4s')
    expect(formatElapsed(245_000)).toBe('4m 05s')
    expect(formatElapsed(3_723_000)).toBe('1h 02m 03s')
    expect(formatElapsed(-5)).toBe('0s')
  })
  it('formats "ago"', () => {
    expect(formatAgo(2_000)).toBe('just now')
    expect(formatAgo(30_000)).toBe('30 s ago')
    expect(formatAgo(180_000)).toBe('3 min ago')
    expect(formatAgo(7_300_000)).toBe('2 h ago')
  })
})
