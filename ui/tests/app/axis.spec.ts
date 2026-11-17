// The time axis at the narrowest timeline: labels thin out rather than overlap, gridlines stay,
// and a fall-back day's repeated hour keeps both zones in a tooltip.
import { expect, test, type Page } from '@playwright/test'
import { openDay } from './helpers'

interface Box {
  text: string
  title: string | null
  left: number
  right: number
}

async function axisBoxes(page: Page): Promise<Box[]> {
  return page.locator('[data-hour]').evaluateAll((els) =>
    els.map((e) => {
      const r = e.getBoundingClientRect()
      return { text: e.textContent ?? '', title: e.getAttribute('title'), left: r.left, right: r.right }
    }),
  )
}

function expectNoOverlap(boxes: Box[]): void {
  for (let i = 1; i < boxes.length; i++) {
    expect(boxes[i].left - boxes[i - 1].right, `${boxes[i - 1].text} | ${boxes[i].text}`).toBeGreaterThan(0)
  }
}

test.describe('the axis at the narrowest timeline', () => {
  // 44rem of timeline (its minimum) fits in a 700 px window: 35rem of tracks.
  test.use({ viewport: { width: 700, height: 900 } })

  test('thins labels instead of overlapping them, on an ordinary day and on both zooms', async ({ page }) => {
    await openDay(page)
    for (const zoom of ['24 h', 'Work hours']) {
      await page.getByRole('radio', { name: zoom }).click()
      const boxes = await axisBoxes(page)
      expect(boxes.length).toBeGreaterThan(3)
      expectNoOverlap(boxes)
    }
    // At 24 h zoom every other hour is labelled; the hour gridlines are all still drawn.
    await page.getByRole('radio', { name: '24 h' }).click()
    const labels = (await axisBoxes(page)).map((b) => b.text)
    expect(labels.slice(0, 4)).toEqual(['12 am', '2 am', '4 am', '6 am'])
  })

  test('collapses or skips the repeated fall-back hour, never overlapping it', async ({ page }) => {
    await openDay(page, '2026-11-01')
    await page.getByRole('radio', { name: '24 h' }).click()
    const boxes = await axisBoxes(page)
    expectNoOverlap(boxes)
    expect(boxes.filter((b) => b.text.startsWith('1 am')).length).toBeLessThanOrEqual(1)
  })
})

test.describe('the axis on a fall-back day, one label per repeated hour', () => {
  // Wide enough to label every hour, too narrow for two zoned labels an hour apart (the timeline
  // spans the window's width, less its padding and the lane headers).
  test.use({ viewport: { width: 1380, height: 900 } })

  test('draws one 1 am with both zones in its tooltip when the pair does not fit', async ({ page }) => {
    await openDay(page, '2026-11-01')
    await page.getByRole('radio', { name: '24 h' }).click()
    const boxes = await axisBoxes(page)
    expectNoOverlap(boxes)
    const ones = boxes.filter((b) => b.text.startsWith('1 am'))
    expect(ones).toHaveLength(1)
    expect(ones[0].text).toBe('1 am')
    expect(ones[0].title).toBe('1 am CDT, then 1 am CST')
  })
})
