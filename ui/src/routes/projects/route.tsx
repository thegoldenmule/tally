// `#/projects` (PLAN.md §8.1). Placeholder until work package I builds the screen.
import { createRoute } from '@tanstack/react-router'
import { rootRoute } from '../root'
import { Placeholder } from '../Placeholder'

/** The projects screen route. */
export const projectsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects',
  component: () => (
    <Placeholder
      title="Projects"
      purpose="Clients, projects and tasks catalog."
      owner="I"
    />
  ),
})
