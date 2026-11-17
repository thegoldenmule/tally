// The app router (PLAN.md §8.1), hash history so the daemon needs no SPA fallback. The routes are
// in routeTree.ts.
import { createHashHistory, createRouter } from '@tanstack/react-router'
import { routeTree } from './routeTree'

/** The app router. */
export const router = createRouter({ routeTree, history: createHashHistory() })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
