// The per-tab undo/redo stack (PLAN.md §8.2). One step is the list of correlation ids one user
// action produced, in the order they were applied: one per action today (a multi-delete is one
// POST /api/entries/delete), but a step may hold several. Undo sends POST /api/undo
// {correlation_id} for each id in reverse order; redo sends POST /api/redo in forward order. The stack lives in module state, so it
// is per tab and survives route changes, but not reloads.
import { useSyncExternalStore } from 'react'

/** The correlation ids of one user action, in the order they were applied. */
export interface UndoStep {
  ids: readonly string[]
  /** Refetch this day even when replay from another day fails before returning affected dates. */
  conflictDate?: string
}

/** Undoable steps (last = most recent) and redoable ones. */
export interface UndoState {
  undo: UndoStep[]
  redo: UndoStep[]
}

/** The empty stack. */
export const emptyUndo: UndoState = { undo: [], redo: [] }

/** A new action was recorded: it becomes undoable and the redo branch is dropped. */
export function recordStep(s: UndoState, step: UndoStep): UndoState {
  return step.ids.length ? { undo: [...s.undo, step], redo: [] } : s
}

/** Takes the most recent undoable step and moves it to the redo stack before it is sent. */
export function takeUndo(s: UndoState): { step?: UndoStep; next: UndoState } {
  const step = s.undo.at(-1)
  if (!step) return { next: s }
  return { step, next: { undo: s.undo.slice(0, -1), redo: [...s.redo, step] } }
}

/** Takes the most recent redoable step and moves it back to the undo stack before it is sent. */
export function takeRedo(s: UndoState): { step?: UndoStep; next: UndoState } {
  const step = s.redo.at(-1)
  if (!step) return { next: s }
  return { step, next: { undo: [...s.undo, step], redo: s.redo.slice(0, -1) } }
}

/**
 * Settles a taken step after its requests ran. `done` are the ids the server applied. The rest go
 * back where they came from, or are dropped when the server said it does not know them (`forget`).
 * `dir` is the direction the step was taken in.
 */
export function settleStep(s: UndoState, dir: 'undo' | 'redo', step: UndoStep, done: readonly string[], forget: boolean): UndoState {
  if (done.length === step.ids.length) return s
  const rest = step.ids.filter((c) => !done.includes(c))
  const doneStep = step.ids.filter((c) => done.includes(c))
  const target = dir === 'undo' ? 'redo' : 'undo'
  const source = dir === 'undo' ? 'undo' : 'redo'
  // The taken step sits on top of `target`; replace it with what actually happened.
  const top = s[target].lastIndexOf(step)
  const targetList = [...s[target]]
  if (top >= 0) targetList.splice(top, 1, ...(doneStep.length ? [{ ...step, ids: doneStep }] : []))
  const sourceList = forget || rest.length === 0 ? s[source] : [...s[source], { ...step, ids: rest }]
  return { [target]: targetList, [source]: sourceList } as unknown as UndoState
}

let state: UndoState = emptyUndo
const listeners = new Set<() => void>()

/** The tab's stack. */
export const undoStore = {
  get: () => state,
  set(next: UndoState) {
    state = next
    for (const l of listeners) l()
  },
  subscribe(l: () => void) {
    listeners.add(l)
    return () => listeners.delete(l)
  },
}

/** React binding for the tab's stack. */
export function useUndoState(): UndoState {
  return useSyncExternalStore(undoStore.subscribe, undoStore.get, undoStore.get)
}
