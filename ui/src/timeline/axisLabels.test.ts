// Thinning the time axis labels to the width available.
import { describe, expect, it } from 'vitest'
import { dayStart, addDays, grid, type Interval } from '@/lib/intervals'
import { LABEL_GAP_PX, axisLabels, estimateLabelWidth } from './axisLabels'

const CHI = 'America/Chicago'
const dayView = (date: string): Interval => ({ start: dayStart(date, CHI), end: dayStart(addDays(date, 1), CHI) })
const labels = (date: string, width: number) => {
  const view = dayView(date)
  return axisLabels(grid(CHI, 60, view), view, CHI, width)
}
/** The smallest clear space between neighbouring labels, by the same estimate. */
function minGap(date: string, width: number): number {
  const view = dayView(date)
  const ls = axisLabels(grid(CHI, 60, view), view, CHI, width)
  const x = (t: number) => ((t - view.start) / (view.end - view.start)) * width
  let gap = Infinity
  for (let i = 1; i < ls.length; i++) {
    gap = Math.min(gap, x(ls[i].at) - estimateLabelWidth(ls[i].text) / 2 - (x(ls[i - 1].at) + estimateLabelWidth(ls[i - 1].text) / 2))
  }
  return gap
}

describe('axisLabels', () => {
  it('labels every hour when there is room', () => {
    const ls = labels('2026-11-02', 1200)
    expect(ls.map((l) => l.text)).toEqual([
      '12 am', '1 am', '2 am', '3 am', '4 am', '5 am', '6 am', '7 am', '8 am', '9 am', '10 am', '11 am',
      '12 pm', '1 pm', '2 pm', '3 pm', '4 pm', '5 pm', '6 pm', '7 pm', '8 pm', '9 pm', '10 pm', '11 pm',
    ])
    expect(ls.every((l) => l.hour === l.text && l.title === undefined)).toBe(true)
  })

  it('labels every hour before the axis is measured', () => {
    expect(labels('2026-11-02', 0)).toHaveLength(24)
  })

  it('thins to every 2nd, 3rd … wall hour at narrow widths, without overlaps', () => {
    // The narrowest timeline (44rem less the 9rem lane column) at 24 h zoom.
    expect(labels('2026-11-02', 560).map((l) => l.text)).toEqual(['12 am', '2 am', '4 am', '6 am', '8 am', '10 am', '12 pm', '2 pm', '4 pm', '6 pm', '8 pm', '10 pm'])
    expect(labels('2026-11-02', 300).map((l) => l.text)).toEqual(['12 am', '3 am', '6 am', '9 am', '12 pm', '3 pm', '6 pm', '9 pm'])
    expect(labels('2026-11-02', 200).map((l) => l.text)).toEqual(['12 am', '6 am', '12 pm', '6 pm'])
    for (const w of [200, 300, 400, 560, 700, 944, 1200]) {
      expect(minGap('2026-11-02', w), `width ${w}`).toBeGreaterThanOrEqual(LABEL_GAP_PX)
      expect(minGap('2026-11-01', w), `fall-back width ${w}`).toBeGreaterThanOrEqual(LABEL_GAP_PX)
      expect(minGap('2026-03-08', w), `spring-forward width ${w}`).toBeGreaterThanOrEqual(LABEL_GAP_PX)
    }
  })

  it('shows a fall-back hour twice with its zones when both fit', () => {
    const ls = labels('2026-11-01', 1600)
    expect(ls.filter((l) => l.hour === '1 am').map((l) => l.text)).toEqual(['1 am CDT', '1 am CST'])
  })

  it('collapses the repeated pair to one label, with both in its title, when they do not fit', () => {
    const ls = labels('2026-11-01', 1000)
    const ones = ls.filter((l) => l.hour === '1 am')
    expect(ones).toHaveLength(1)
    expect(ones[0].text).toBe('1 am')
    expect(ones[0].title).toBe('1 am CDT, then 1 am CST')
    expect(ls.map((l) => l.text).slice(0, 4)).toEqual(['12 am', '1 am', '2 am', '3 am'])
  })

  it('drops the repeated hour entirely when thinning skips it', () => {
    const ls = labels('2026-11-01', 560)
    expect(ls.some((l) => l.hour === '1 am')).toBe(false)
    expect(ls.map((l) => l.text).slice(0, 3)).toEqual(['12 am', '2 am', '4 am'])
  })

  it('has no 2 am on a spring-forward day', () => {
    expect(labels('2026-03-08', 1200).map((l) => l.text).slice(0, 3)).toEqual(['12 am', '1 am', '3 am'])
  })
})
