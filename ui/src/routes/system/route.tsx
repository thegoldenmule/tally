// `#/system` (PLAN.md §8.1). Placeholder until work package J builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The system screen route. */
export const systemRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/system',
  component: () => (
    <Placeholder
      title="System"
      purpose="Version, updates, data directory, backups, event log and doctor output."
      owner="J"
    />
  ),
})
