// `#/settings/rules` (PLAN.md §8.1): mapping rules (WP I).
import { createRoute } from '@tanstack/react-router'
import { settingsRoute } from '../settings/route'
import { RulesView } from './RulesView'

/** The rules screen route. */
export const rulesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: 'rules',
  component: RulesView,
})
