// The hour labels above the lanes, thinned to the axis width (axisLabels.ts).
import type { Instant, Interval } from '@/lib/intervals'
import { axisLabels } from './axisLabels'
import { pct } from './geometry'

/**
 * The time axis: hour labels across the tracks' width. Decorative (aria-hidden); every time is
 * also in the block labels. `width` is the whole track's width in px (wider than the visible part
 * when the track scrolls), so labels thin by the scaled hour width; 0 (not measured yet) labels
 * every hour.
 */
export function TimeAxis({ hours, view, tz, width }: { hours: readonly Instant[]; view: Interval; tz: string; width: number }) {
  return (
    <div aria-hidden className="relative h-6 border-b text-[11px] text-muted-foreground tabular-nums" data-testid="time-axis">
      {axisLabels(hours, view, tz, width).map((l) => (
        <span
          key={l.at}
          className="absolute -translate-x-1/2 whitespace-nowrap"
          style={{ left: `${pct(l.at, view)}%` }}
          data-hour={l.hour}
          title={l.title}
        >
          {l.text}
        </span>
      ))}
    </div>
  )
}
