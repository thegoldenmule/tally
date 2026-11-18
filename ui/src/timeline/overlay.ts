// Optimistic edits not yet confirmed by the API, per day (PLAN.md §8.2 client-side model). Each op
// knows how to apply itself to an entry list; the view shows server entries with every pending op
// applied, so a drag lands instantly and the server result replaces it when it arrives.
import { useSyncExternalStore } from 'react'
import type { Entry } from '@/api/types'

/** Maps a temporary client id to the server id once the create succeeds. */
export type IdResolver = (id: string) => string

/** One optimistic edit. */
export interface PendingOp {
  seq: number
  apply: (entries: Entry[], resolve: IdResolver) => Entry[]
  /** Proposals the op consumes (accept, dismiss). */
  hideProposals?: string[]
  /** Guards a queued write even if the drawer unmounts or its feedback expires. */
  conflictId?: string
}

/** Applies pending ops in order to the server entries. Pure. */
export function applyOps(entries: Entry[], ops: readonly PendingOp[], resolve: IdResolver): Entry[] {
  return ops.reduce((acc, op) => op.apply(acc, resolve), entries)
}

/** Proposal ids hidden by pending ops. */
export function hiddenProposals(ops: readonly PendingOp[]): Set<string> {
  return new Set(ops.flatMap((o) => o.hideProposals ?? []))
}

const byDate = new Map<string, PendingOp[]>()
const listeners = new Set<() => void>()
const EMPTY: PendingOp[] = []

function emit() {
  for (const l of listeners) l()
}

/** The per-tab overlay store. */
export const overlayStore = {
  get(date: string): PendingOp[] {
    return byDate.get(date) ?? EMPTY
  },
  add(date: string, op: PendingOp) {
    byDate.set(date, [...overlayStore.get(date), op])
    emit()
  },
  remove(date: string, seq: number) {
    const next = overlayStore.get(date).filter((o) => o.seq !== seq)
    if (next.length) byDate.set(date, next)
    else byDate.delete(date)
    emit()
  },
  clear(date: string) {
    if (byDate.delete(date)) emit()
  },
  subscribe(l: () => void) {
    listeners.add(l)
    return () => listeners.delete(l)
  },
}

/** React binding: the pending ops of one day. */
export function useOverlay(date: string): PendingOp[] {
  return useSyncExternalStore(
    overlayStore.subscribe,
    () => overlayStore.get(date),
    () => overlayStore.get(date),
  )
}

const tempIds = new Map<string, string>()
let tempSeq = 0

/** A new temporary entry id for an optimistic create. */
export function newTempId(): string {
  tempSeq++
  return `tmp-${tempSeq}`
}

/** Resolves a temporary id to its server id (or returns the id unchanged). */
export const resolveId: IdResolver = (id) => tempIds.get(id) ?? id

/** Records the server id of a temporary id. */
export function bindTempId(tmp: string, real: string): void {
  tempIds.set(tmp, real)
}
