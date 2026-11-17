// `#/settings/system` (PLAN.md §8.1). Work package J.
import { createRoute } from '@tanstack/react-router'
import { settingsRoute } from '../settings/route'
import { SystemView } from './SystemView'

/** The system screen route. */
export const systemRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: 'system',
  component: SystemView,
})
