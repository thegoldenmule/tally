// `#/system` (PLAN.md §8.1). Work package J.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { SystemView } from './SystemView'

/** The system screen route. */
export const systemRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/system',
  component: SystemView,
})
