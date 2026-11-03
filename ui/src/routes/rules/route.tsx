// `#/rules` (PLAN.md §8.1). Placeholder until work package I builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The rules screen route. */
export const rulesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/rules',
  component: () => (
    <Placeholder
      title="Rules"
      purpose="Rule list, priority ordering, and testing a rule against a past day."
      owner="I"
    />
  ),
})
