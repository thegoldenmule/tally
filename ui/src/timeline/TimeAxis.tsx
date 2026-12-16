// The hour labels above the lanes, thinned to the axis width (axisLabels.ts).
import { CheckIcon, FlagIcon } from 'lucide-react'
import type { Instant, Interval } from '@/lib/intervals'
import { axisLabels, estimateLabelWidth } from './axisLabels'
import { pct } from './geometry'

/** The finish label stays inside the visible track, including near a scroll edge. */
export const FLAG_WIDTH = 112
export const COMBINED_WIDTH = 140
export type FlagPosition = 'before' | 'left' | 'center' | 'right' | 'after'

/** The quitting-time flag on the axis: where (percent of the track) and its clock text. */
export interface QuitMark {
  combined: boolean
  position: FlagPosition
  goal: string
  pct: number
  text: string
  /** Estimated until confirmed by entries. */
  projected: boolean
}

/**
 * The time axis: hour labels across the tracks' width. Decorative (aria-hidden); every time is
 * also in the block labels. `width` is the whole track's width in px (wider than the visible part
 * when the track scrolls), so labels thin by the scaled hour width; 0 (not measured yet) labels
 * every hour. `quit` flags quitting time above its line (the Timeline says it to screen
 * readers).
 */
export function TimeAxis({ hours, view, tz, width, quit }: { hours: readonly Instant[]; view: Interval; tz: string; width: number; quit?: QuitMark }) {
  const flagWidth = quit?.combined ? COMBINED_WIDTH : FLAG_WIDTH
  const offset = quit?.position === 'left' ? 0 : quit?.position === 'right' ? flagWidth : flagWidth / 2
  const flagLeft = quit && (width * quit.pct) / 100 - offset
  return (
    <div aria-hidden className="relative h-6 border-b text-[11px] text-muted-foreground tabular-nums" data-testid="time-axis">
      {axisLabels(hours, view, tz, width).map((l) => (
        <span
          key={l.at}
          className="absolute -translate-x-1/2 whitespace-nowrap"
          style={{ left: `${pct(l.at, view)}%` }}
          // Keep the gridline but avoid half-visible hour text behind the flag.
          hidden={flagLeft !== undefined && Math.abs(width * pct(l.at, view) / 100 - flagLeft - flagWidth / 2) < (flagWidth + estimateLabelWidth(l.text)) / 2 + 3}
          data-hour={l.hour}
          title={l.title}
        >
          {l.text}
        </span>
      ))}
      {quit && (
        <span
          data-testid="quitting-flag"
          className="absolute top-0 z-10 flex h-[22px] items-center justify-center gap-1 rounded-md bg-quit text-xs font-semibold whitespace-nowrap text-background shadow-sm"
          style={{ left: `${quit.pct}%`, marginLeft: -offset, width: flagWidth }}
          title={`${quit.projected ? 'Projected quitting time' : 'Quitting time'}: ${quit.goal} worked at ${quit.text}`}
        >
          {quit.projected ? <FlagIcon className="size-3 fill-current" /> : <CheckIcon className="size-3.5" />}
          {quit.projected ? 'Finish' : 'Met'}{quit.combined && ' · 8 h'} {quit.text}
        </span>
      )}
    </div>
  )
}
