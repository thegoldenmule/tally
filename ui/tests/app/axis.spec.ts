// The time axis at the narrowest timeline: labels thin out rather than overlap, gridlines stay,
// and a fall-back day's repeated hour keeps both zones in a tooltip.
import { expect, test, type Page } from '@playwright/test'
import { openDay, xAt } from './helpers'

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
    for (const zoom of ['24 h', '8 am–5 pm']) {
      await page.getByRole('radio', { name: zoom }).click()
      const boxes = await axisBoxes(page)
      expect(boxes.length).toBeGreaterThan(3)
      expectNoOverlap(boxes)
    }
    // At 8 am–5 pm the hour is wide enough for every label, even here.
    expect((await axisBoxes(page)).map((b) => b.text)).toHaveLength(24)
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

test.describe('the scrolling day', () => {
  test('opens at 8 am with 8 am–5 pm in sight and scrolls to the rest; 24 h fits the day', async ({ page }) => {
    await openDay(page)
    const scroller = page.getByTestId('timeline-scroller')
    const headers = page.getByTestId('lane-headers')
    const visibleLeft = async () => {
      const b = (await headers.boundingBox())!
      return b.x + b.width
    }
    const visibleRight = () => scroller.evaluate((el) => el.getBoundingClientRect().left + el.clientWidth)
    // The fixture day is in Chicago: 8 am is 14:00Z, 5 pm 23:00Z. Each sits 32 px inside its edge,
    // clear of the 24 px auto-scroll zones.
    expect(Math.abs((await xAt(page, '2026-11-02T14:00:00Z')) - ((await visibleLeft()) + 32))).toBeLessThan(2)
    expect(Math.abs((await xAt(page, '2026-11-02T23:00:00Z')) - ((await visibleRight()) - 32))).toBeLessThan(2)
    expect(await page.locator('[data-hour]').allTextContents()).toHaveLength(24)

    // Scrolling to the evening keeps the lane headers where they were.
    const before = (await headers.boundingBox())!.x
    await scroller.evaluate((el) => (el.scrollLeft = el.scrollWidth))
    expect((await headers.boundingBox())!.x).toBe(before)
    await expect(page.getByTestId('lane-header-timesheet')).toBeInViewport()

    await page.getByRole('radio', { name: '24 h' }).click()
    expect(await scroller.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
    expect(Math.abs((await xAt(page, '2026-11-02T06:00:00Z')) - (await visibleLeft()))).toBeLessThan(2)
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
