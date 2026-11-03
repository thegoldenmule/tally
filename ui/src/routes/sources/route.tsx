// `#/sources` (PLAN.md §8.1). Placeholder until work package K builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The sources screen route. */
export const sourcesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/sources',
  component: () => (
    <Placeholder
      title="Sources"
      purpose="Calendars (ICS URL, file or CalDAV) and discovered repos."
      owner="K"
    />
  ),
})
