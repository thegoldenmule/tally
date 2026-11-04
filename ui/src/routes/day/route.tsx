// `#/day/:date` (home = today), PLAN.md §8.1. `?review=1` turns on review mode (§8.3, WP L).
import { createRoute, redirect, useNavigate } from '@tanstack/react-router'
import { todayLocal } from '@/lib/time'
import { rootRoute } from '../root'
import { DayView } from './DayView'

/** Search params of the day route. */
export interface DaySearch {
  review?: boolean
}

/** `#/` redirects to today's day view. */
export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/day/$date', params: { date: todayLocal() } })
  },
})

/** The day route. */
export const dayRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/day/$date',
  validateSearch: (s: Record<string, unknown>): DaySearch => (s.review === true || s.review === '1' || s.review === 1 ? { review: true } : {}),
  beforeLoad: ({ params }) => {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(params.date)) throw redirect({ to: '/day/$date', params: { date: todayLocal() } })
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
        onReview={(on) => void navigate({ to: '/day/$date', params: { date }, search: on ? { review: true } : {}, replace: true })}
      />
    )
  },
})
