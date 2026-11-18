// `#/day/:date` (home = today), PLAN.md §8.1. `?review=1` turns on review mode (§8.3, WP L).
import { createRoute, redirect, useNavigate } from '@tanstack/react-router'
import { api } from '@/api/client'
import { localDateOf } from '@/lib/intervals'
import { todayLocal } from '@/lib/time'
import { zoneOf } from '@/timeline/review'
import { rootRoute } from '../root'
import { DayView } from './DayView'

/** Search params of the day route. */
export interface DaySearch {
  review?: boolean
}

/**
 * Today in the settings zone (WP P5-time: the browser's zone may be another one, and the dates
 * differ for hours around midnight). Without an answer from the daemon it falls back to the
 * browser's zone; the day view then shows the daemon's problem, if any.
 */
async function today(): Promise<string> {
  try {
    const { data } = await api.GET('/api/settings')
    if (data) return localDateOf(Date.now(), zoneOf(data.timezone, data.resolved_timezone))
  } catch {
    // unreachable daemon: fall through
  }
  return todayLocal()
}

/** `#/` redirects to today's day view. */
export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  beforeLoad: async () => {
    throw redirect({ to: '/day/$date', params: { date: await today() } })
  },
})

/** The day route. */
export const dayRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/day/$date',
  validateSearch: (s: Record<string, unknown>): DaySearch => (s.review === true || s.review === '1' || s.review === 1 ? { review: true } : {}),
  beforeLoad: async ({ params }) => {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(params.date)) throw redirect({ to: '/day/$date', params: { date: await today() } })
  },
  component: function DayRouteComponent() {
    const { date } = dayRoute.useParams()
    const { review } = dayRoute.useSearch()
    const navigate = useNavigate()
    return (
      <DayView
        key={date}
        date={date}
        review={review}
        onReview={(on) => void navigate({ to: '/day/$date', params: { date }, search: on ? { review: true } : {}, replace: true, resetScroll: false })}
      />
    )
  },
})
