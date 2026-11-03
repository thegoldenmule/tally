// `#/settings` (PLAN.md §8.1). Placeholder until work package J builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The settings screen route. */
export const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/settings',
  component: () => (
    <Placeholder
      title="Settings"
      purpose="Grid, thresholds, work hours, time zone, retention and update channel."
      owner="J"
    />
  ),
})
