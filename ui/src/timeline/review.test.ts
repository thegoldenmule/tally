// Review mode's shared definition of "unresolved" and the review_time boundary (PLAN.md §8.3).
import { describe, expect, it } from 'vitest'
import type { DayModel, Entry } from '@/api/types'
import { parseInstant } from '@/lib/intervals'
import { scenarios } from '@/mocks/fixtures'
import { buildLanes } from './model'
import { describeUnresolved, isReadyForReview, isUnresolvedBlock, reviewInstant, reviewSummary, unresolvedItems, zoneOf } from './review'

const sample = scenarios['sample:meeting-overlap']
const day: DayModel = sample.day
const catalog = { projects: sample.catalog.projects, tasks: sample.catalog.tasks }

describe('unresolvedItems', () => {
  it('counts gaps, conflicts, entries without a project and low-confidence suggestions', () => {
    const u = unresolvedItems(day)
    expect(u.gaps).toHaveLength(day.gaps.length)
    expect(u.conflicts).toHaveLength(2)
    expect(u.needsProject).toHaveLength(0)
    expect(u.lowConfidence.map((p) => p.id)).toEqual(['p-2', 'p-5'])
    expect(u.count).toBe(day.gaps.length + 2 + 0 + 2)
  })

  it('shows a cap on the activity span and counts only the remaining gaps for review', () => {
    const { day, catalog } = scenarios['unattended-cap']
    const spans = buildLanes(day, day.entries, catalog, new Set()).flatMap((lane) => lane.blocks).filter((b) => b.variant === 'capped')
    expect(spans.length).toBeGreaterThan(0)
    for (const span of spans) {
      expect(span.hover).toContain('shortened by the unattended limit')
      expect(isUnresolvedBlock(span, day)).toBe(false)
    }
    expect(unresolvedItems(day).count).toBe(day.gaps.length)
  })

  it("counts the day's own project-less entries only, and skips hidden suggestions", () => {
    const own: Entry = { ...day.entries[0], id: 'x', project_id: undefined }
    const neighbour: Entry = { ...own, id: 'y', date: '2026-11-01' }
    const u = unresolvedItems(day, [...day.entries, own, neighbour], new Set(['p-5']))
    expect(u.needsProject.map((e) => e.id)).toEqual(['x'])
    expect(u.lowConfidence.map((p) => p.id)).toEqual(['p-2'])
  })

  it('the review filter keeps exactly the unresolved blocks and the blocks in conflicts', () => {
    const own: Entry = { ...day.entries[0], id: 'x', project_id: undefined, start: '2026-11-02T22:00:00Z', end: '2026-11-02T22:30:00Z' }
    const lanes = buildLanes(day, [...day.entries, own], catalog, new Set())
    const kept = lanes.flatMap((l) => l.blocks.filter((b) => isUnresolvedBlock(b, day)).map((b) => b.id))
    expect(kept).toContain('entry:x')
    expect(kept).not.toContain(`entry:${day.entries[0].id}`) // has a project, no conflict
    expect(kept).toContain('proposal:p-2') // low confidence
    expect(kept).toContain('proposal:p-5')
    expect(kept).not.toContain('proposal:p-4') // high confidence
    expect(kept.filter((id) => id.startsWith('gap:'))).toHaveLength(day.gaps.length)
    expect(kept.some((id) => id.startsWith('gapmark:'))).toBe(false)
    expect(kept.some((id) => id.startsWith('meeting:'))).toBe(true) // the standup is in the multitasking conflict
  })

  it('describes what is left', () => {
    expect(describeUnresolved(unresolvedItems({ ...day, gaps: [], conflicts: [], proposals: [] }))).toBe('Nothing left to resolve')
    expect(describeUnresolved({ gaps: [day.gaps[0]], conflicts: day.conflicts, needsProject: [day.entries[0]], lowConfidence: [], count: 4 })).toBe(
      '1 gap, 2 conflicts and 1 entry without a project',
    )
  })

  it("review mode's summary: what is left, nothing left, or approved", () => {
    const left = { gaps: [day.gaps[0]], conflicts: day.conflicts, needsProject: [], lowConfidence: [], count: 3 }
    expect(reviewSummary(left, false)).toBe('1 gap and 2 conflicts left')
    const none = { gaps: [], conflicts: [], needsProject: [], lowConfidence: [], count: 0 }
    expect(reviewSummary(none, false)).toBe('Nothing left to resolve: ready to approve')
    // Approved wins over whatever is left.
    expect(reviewSummary(left, true)).toBe('This day is approved')
    expect(reviewSummary(none, true)).toBe('This day is approved')
  })
})

describe('review_time', () => {
  it('is the wall-clock time on the day, in the day zone', () => {
    expect(reviewInstant('2026-11-02', 'America/Chicago', '17:30')).toBe(parseInstant('2026-11-02T23:30:00Z'))
    // The day DST ends: still 17:30 local, now UTC−6.
    expect(reviewInstant('2026-11-01', 'America/Chicago', '17:30')).toBe(parseInstant('2026-11-01T23:30:00Z'))
    expect(reviewInstant('2026-10-31', 'America/Chicago', '17:30')).toBe(parseInstant('2026-10-31T22:30:00Z'))
    expect(reviewInstant('2026-11-02', 'America/Chicago', 'bad')).toBeUndefined()
  })

  it('makes a day ready from that instant on', () => {
    const at = parseInstant('2026-11-02T23:30:00Z')
    expect(isReadyForReview('2026-11-02', 'America/Chicago', '17:30', at - 1)).toBe(false)
    expect(isReadyForReview('2026-11-02', 'America/Chicago', '17:30', at)).toBe(true)
  })
})

describe('zoneOf', () => {
  it('is the timezone setting, or the browser zone for system (or before settings load)', () => {
    const browser = Intl.DateTimeFormat().resolvedOptions().timeZone
    expect(zoneOf('America/Chicago')).toBe('America/Chicago')
    expect(zoneOf('system')).toBe(browser)
    expect(zoneOf(undefined)).toBe(browser)
  })

  it("prefers the daemon's resolved zone, so system is the daemon's zone, not the browser's", () => {
    const browser = Intl.DateTimeFormat().resolvedOptions().timeZone
    expect(zoneOf('system', 'Asia/Kathmandu')).toBe('Asia/Kathmandu')
    expect(zoneOf('America/Chicago', 'America/Chicago')).toBe('America/Chicago')
    expect(zoneOf('system', '')).toBe(browser) // the daemon cannot name its zone
  })
})
