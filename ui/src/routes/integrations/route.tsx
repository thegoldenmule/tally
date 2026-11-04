// `#/integrations` (PLAN.md §8.1). Work package J.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { IntegrationsView } from './IntegrationsView'

/** The integrations screen route. */
export const integrationsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/integrations',
  component: IntegrationsView,
})
