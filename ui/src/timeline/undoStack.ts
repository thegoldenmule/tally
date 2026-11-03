// The per-tab undo/redo stack of command correlation ids (PLAN.md §8.2). Undo sends
// POST /api/undo {correlation_id}; redo sends POST /api/redo with the same id. The stack lives in
// module state, so it is per tab and survives route changes, but not reloads.
import { useSyncExternalStore } from 'react'

/** Correlation ids that can be undone (last = most recent) and redone. */
export interface UndoState {
  undo: string[]
  redo: string[]
}

/** The empty stack. */
export const emptyUndo: UndoState = { undo: [], redo: [] }

/** A new command was recorded: it becomes undoable and the redo branch is dropped. */
export function recordCommand(s: UndoState, cid: string): UndoState {
  return { undo: [...s.undo, cid], redo: [] }
}

/** An undo of `cid` succeeded: it moves to the redo stack. */
export function undone(s: UndoState, cid: string): UndoState {
  return { undo: without(s.undo, cid), redo: [...s.redo, cid] }
}

/** A redo of `cid` succeeded: it moves back to the undo stack. */
export function redone(s: UndoState, cid: string): UndoState {
  return { undo: [...s.undo, cid], redo: without(s.redo, cid) }
}

/** `cid` can no longer be undone or redone (the server refused): forget it. */
export function forget(s: UndoState, cid: string): UndoState {
  return { undo: without(s.undo, cid), redo: without(s.redo, cid) }
}

function without(a: string[], cid: string): string[] {
  const i = a.lastIndexOf(cid)
  return i < 0 ? a : [...a.slice(0, i), ...a.slice(i + 1)]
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
