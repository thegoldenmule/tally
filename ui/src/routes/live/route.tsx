// `#/live` (PLAN.md §8.1). Placeholder until work package H0 / D builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The live screen route. */
export const liveRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/live',
  component: () => (
    <Placeholder
      title="Live"
      purpose="What is being tracked right now: open sessions, repo, branch, turn timer, last hook event and plugin version."
      owner="H0 / D"
    />
  ),
})
