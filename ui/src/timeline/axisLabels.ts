// Which hour labels the time axis draws at a given width. Gridlines are drawn for every hour
// elsewhere; only the text thins, so labels never run into each other.
import { wallTime, type Instant, type Interval } from '@/lib/intervals'
import { formatAxisHour, zoneAbbrev } from '@/lib/time'

/** One label on the axis. */
export interface AxisLabel {
  at: Instant
  /** The hour as `formatAxisHour` gives it (`1 am`), without a zone; the `data-hour` value. */
  hour: string
  /** What is drawn: `1 am`, or `1 am CDT` in a repeated hour when there is room. */
  text: string
  /** The full form when the drawn text leaves it out (a collapsed repeated hour): `1 am CDT, then 1 am CST`. */
  title?: string
}

/** Estimated width in px of axis text (11px tabular figures and am/pm, about 6.5px a character). */
export function estimateLabelWidth(text: string): number {
  return text.length * 6.5
}

/** Clear space kept between neighbouring labels, px. */
export const LABEL_GAP_PX = 6

/** Label every n-th wall hour, the smallest n that fits. */
const STEPS = [1, 2, 3, 4, 6, 12]

const HOUR_MS = 3600e3

/**
 * The labels for the hour lines `hours` on an axis `widthPx` wide showing `view`. Every hour is
 * labelled when the labels fit side by side; otherwise every 2nd, 3rd, 4th, 6th or 12th wall hour
 * (`12 am`, `3 am`, `6 am` …), the first step at which no two labels come closer than
 * `LABEL_GAP_PX` (a spring-forward day can bring two of them an hour closer). On a fall-back day the
 * repeated hour carries its zone (`1 am CDT`, `1 am CST`) when both fit; when they do not, only the
 * first is drawn, as `1 am`, with both in its `title`. A `widthPx` of 0 (not measured yet) labels
 * every hour.
 */
export function axisLabels(
  hours: readonly Instant[],
  view: Interval,
  tz: string,
  widthPx: number,
  measure: (text: string) => number = estimateLabelWidth,
): AxisLabel[] {
  const shown = hours.filter((h) => h >= view.start && h <= view.end)
  const plain = shown.map((h) => formatAxisHour(h, tz))
  const repeated = new Set(plain.filter((l, i) => plain.indexOf(l) !== i))
  const wallHour = shown.map((h) => new Date(wallTime(h, tz)).getUTCHours())
  if (!(widthPx > 0)) return pick(1, Infinity)
  const pxPerHour = (widthPx * HOUR_MS) / (view.end - view.start)
  const x = (t: Instant) => ((t - view.start) / (view.end - view.start)) * widthPx
  const fits = (ls: AxisLabel[]) =>
    ls.every((l, i) => i === 0 || x(l.at) - x(ls[i - 1].at) >= (measure(l.text) + measure(ls[i - 1].text)) / 2 + LABEL_GAP_PX)
  for (const step of STEPS) {
    const ls = pick(step, pxPerHour)
    if (fits(ls)) return ls
  }
  return pick(24, pxPerHour)

  function pick(step: number, pxPerHour: number): AxisLabel[] {
    const out: AxisLabel[] = []
    const collapsed = new Set<string>()
    shown.forEach((h, i) => {
      if (wallHour[i] % step !== 0) return
      const hour = plain[i]
      if (!repeated.has(hour)) {
        out.push({ at: h, hour, text: hour })
        return
      }
      const full = `${hour} ${zoneAbbrev(h, tz)}`
      // The two zoned labels are an hour apart: each needs its own width.
      if (pxPerHour >= measure(full) + LABEL_GAP_PX) {
        out.push({ at: h, hour, text: full })
        return
      }
      if (collapsed.has(hour)) return
      collapsed.add(hour)
      const all = shown.filter((_, j) => plain[j] === hour).map((t) => `${hour} ${zoneAbbrev(t, tz)}`)
      out.push({ at: h, hour, text: hour, title: all.join(', then ') })
    })
    return out
  }
}
