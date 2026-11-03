// `#/week/$isoWeek` (PLAN.md §8.1). Placeholder until work package I builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The week screen route. */
export const weekRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/week/$isoWeek',
  component: () => (
    <Placeholder
      title="Week"
      purpose="Days by projects totals, day status chips and unresolved counts; click through to a day."
      owner="I"
    />
  ),
})
