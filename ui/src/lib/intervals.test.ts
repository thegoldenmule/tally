// Runs every shared interval vector (testdata/vectors/intervals, contract C5) against intervals.ts.
import { readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'
import * as I from './intervals'

const dir = path.resolve(import.meta.dirname, '../../../testdata/vectors/intervals')

type WireInterval = [string, string]
interface Case {
  name: string
  op: string
  args: Record<string, unknown>
  want: unknown
}

const toIv = ([s, e]: WireInterval): I.Interval => ({ start: I.parseInstant(s), end: I.parseInstant(e) })
const toList = (a: unknown) => (a as WireInterval[]).map(toIv)
const fromIv = (i: I.Interval): WireInterval => [I.formatInstant(i.start), I.formatInstant(i.end)]
const fromList = (a: I.Interval[]) => a.map(fromIv)

function run(c: Case): unknown {
  const a = c.args
  switch (c.op) {
    case 'union':
      return fromList(I.union(toList(a.a)))
    case 'intersect':
      return fromList(I.intersect(toList(a.a), toList(a.b)))
    case 'subtract':
      return fromList(I.subtract(toList(a.a), toList(a.b)))
    case 'split':
      return fromList(I.split(toIv(a.interval as WireInterval), (a.at as string[]).map(I.parseInstant)))
    case 'merge':
      return fromList(I.merge(toList(a.a), I.parseDuration(a.max_gap as string)))
    case 'snap':
      return I.formatInstant(
        I.snap(I.parseInstant(a.t as string), a.tz as string, a.grid_minutes as number, a.mode as I.SnapMode),
      )
    case 'grid':
      return I.grid(a.tz as string, a.grid_minutes as number, toIv(a.window as WireInterval)).map(I.formatInstant)
    case 'day_bounds':
      return fromIv(I.dayBounds(a.date as string, a.tz as string))
    case 'split_days':
      return fromList(I.splitDays(toIv(a.interval as WireInterval), a.tz as string))
    case 'sweep':
      return I.sweep(
        (a.sets as { key: string; intervals: WireInterval[] }[]).map((s) => ({
          key: s.key,
          intervals: s.intervals.map(toIv),
        })),
      ).map((p) => ({ start: I.formatInstant(p.start), end: I.formatInstant(p.end), keys: p.keys }))
    default:
      throw new Error(`unknown op ${c.op} in case ${c.name}`)
  }
}

const files = readdirSync(dir).filter((f) => f.endsWith('.json')).sort()

describe('shared interval vectors', () => {
  it('finds the vector files', () => {
    expect(files.length).toBeGreaterThanOrEqual(10)
  })
  let total = 0
  for (const file of files) {
    const doc = JSON.parse(readFileSync(path.join(dir, file), 'utf8')) as { format: number; cases: Case[] }
    describe(file.replace(/\.json$/, ''), () => {
      it('has format 1', () => expect(doc.format).toBe(1))
      for (const c of doc.cases) {
        total++
        it(`${file.replace(/\.json$/, '')}/${c.name}`, () => {
          expect(run(c)).toEqual(c.want)
        })
      }
    })
  }
  it('covers at least 40 cases', () => expect(total).toBeGreaterThanOrEqual(40))
})

describe('helpers', () => {
  it('parses Go durations', () => {
    expect(I.parseDuration('1h30m')).toBe(90 * I.MINUTE)
    expect(I.parseDuration('0s')).toBe(0)
    expect(() => I.parseDuration('5 minutes')).toThrow()
  })
  it('steps to adjacent grid lines', () => {
    const t = I.parseInstant('2026-11-02T15:07:00Z')
    expect(I.formatInstant(I.nextLine(t, 'America/Chicago', 15))).toBe('2026-11-02T15:15:00Z')
    expect(I.formatInstant(I.prevLine(t, 'America/Chicago', 15))).toBe('2026-11-02T15:00:00Z')
    const on = I.parseInstant('2026-11-02T15:15:00Z')
    expect(I.formatInstant(I.nextLine(on, 'America/Chicago', 15))).toBe('2026-11-02T15:30:00Z')
  })
  it('snaps to whole minutes', () => {
    const t = I.parseInstant('2026-11-02T15:07:31Z')
    expect(I.formatInstant(I.snap(t, 'Asia/Kolkata', 1, 'nearest'))).toBe('2026-11-02T15:08:00Z')
  })
  it('handles a day whose midnight is skipped', () => {
    const b = I.dayBounds('2026-09-06', 'America/Santiago')
    expect(fromIv(b)).toEqual(['2026-09-06T04:00:00Z', '2026-09-07T03:00:00Z'])
    expect(I.grid('America/Santiago', 60, b)[0]).toBe(b.start)
  })
})
