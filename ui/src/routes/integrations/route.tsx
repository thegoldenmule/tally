// `#/integrations` (PLAN.md §8.1). Placeholder until work package J builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The integrations screen route. */
export const integrationsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/integrations',
  component: () => (
    <Placeholder
      title="Integrations"
      purpose="Claude plugin status and actions, transcript retention and backfill coverage."
      owner="J"
    />
  ),
})
