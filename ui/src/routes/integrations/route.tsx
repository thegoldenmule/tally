// `#/settings/integrations` (PLAN.md §8.1). Work package J.
import { createRoute } from '@tanstack/react-router'
import { settingsRoute } from '../settings/route'
import { IntegrationsView } from './IntegrationsView'

/** The integrations screen route. */
export const integrationsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: 'integrations',
  component: IntegrationsView,
})
