// The hour labels above the lanes, thinned to the axis width (axisLabels.ts).
import type { Instant, Interval } from '@/lib/intervals'
import { axisLabels, estimateLabelWidth } from './axisLabels'
import { EIGHT_HOUR_WIDTH, flagOffset, pct, type FlagPosition } from './geometry'

interface EightHourMark {
  position: FlagPosition
  pct: number
  text: string
}

/**
 * The time axis: hour labels across the tracks' width. Decorative (aria-hidden); every time is
 * also in the block labels. `width` is the whole track's width in px (wider than the visible part
 * when the track scrolls), so labels thin by the scaled hour width; 0 (not measured yet) labels
 * every hour. The eight-hour reference sits above the lanes, with the adjusted target below.
 */
export function TimeAxis({ hours, view, tz, width, eight }: { hours: readonly Instant[]; view: Interval; tz: string; width: number; eight?: EightHourMark }) {
  const offset = eight ? flagOffset(eight.position, EIGHT_HOUR_WIDTH) : 0
  const flagLeft = eight && (width * eight.pct) / 100 - offset
  return (
    <div aria-hidden className="relative h-6 border-b text-[11px] text-muted-foreground tabular-nums" data-testid="time-axis">
      {axisLabels(hours, view, tz, width).map((l) => (
        <span
          key={l.at}
          className="absolute -translate-x-1/2 whitespace-nowrap"
          style={{ left: `${pct(l.at, view)}%` }}
          // Keep the gridline but avoid half-visible hour text behind the flag.
          hidden={flagLeft !== undefined && Math.abs(width * pct(l.at, view) / 100 - flagLeft - EIGHT_HOUR_WIDTH / 2) < (EIGHT_HOUR_WIDTH + estimateLabelWidth(l.text)) / 2 + 3}
          data-hour={l.hour}
          title={l.title}
        >
          {l.text}
        </span>
      ))}
      {eight && (
        <span
          data-testid="eight-hour-flag"
          className="absolute top-0 z-10 flex h-[22px] items-center justify-center rounded-md bg-violet-100 text-xs font-semibold whitespace-nowrap text-violet-900 dark:bg-violet-950 dark:text-violet-200"
          style={{ left: `${eight.pct}%`, marginLeft: -offset, width: EIGHT_HOUR_WIDTH }}
          title={`Eight-hour mark at ${eight.text}`}
        >
          8 h · {eight.text}
        </span>
      )}
    </div>
  )
}
