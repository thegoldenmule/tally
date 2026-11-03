// `#/rules` (PLAN.md §8.1): mapping rules (WP I).
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { RulesView } from './RulesView'

/** The rules screen route. */
export const rulesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/rules',
  component: RulesView,
})
