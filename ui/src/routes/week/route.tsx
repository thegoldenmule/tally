// `#/week/$isoWeek` (PLAN.md §8.1): days × projects totals, status chips and export (WP I).
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { WeekView } from './WeekView'

/** The week screen route. */
export const weekRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/week/$isoWeek',
  component: function WeekRouteComponent() {
    const { isoWeek } = weekRoute.useParams()
    return <WeekView key={isoWeek} isoWeek={isoWeek} />
  },
})
