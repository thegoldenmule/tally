// Transient drawer feedback. Only a confirmed day read supplies the cards themselves.
import { useEffect } from 'react'
import { onlineManager, skipToken, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { dayQueryKey } from '@/api/queryKeys'
import type { DayModel } from '@/api/types'

interface ConflictAction {
  date: string
  // History acts on entries across days and locks the whole drawer.
  id?: string
  seq: number
  status: 'writing' | 'refreshing' | 'failed'
  cleanup?: () => void
}

const key = ['conflict-actions'] as const
const empty: ConflictAction[] = []
let sequence = 0

function actions(qc: QueryClient) {
  return qc.getQueryData<ConflictAction[]>(key) ?? empty
}

function settle(qc: QueryClient, mark: ConflictAction, failed = false) {
  const current = actions(qc)
  mark.cleanup?.()
  if (!current.some((a) => a.seq === mark.seq)) return
  const rest = current.filter((a) => a.seq !== mark.seq)
  if (failed) rest.push({ ...mark, status: 'failed', cleanup: undefined })
  qc.setQueryData(key, rest)
}

function add(qc: QueryClient, date: string, status: 'writing' | 'refreshing', id?: string) {
  const mark: ConflictAction = { date, id, seq: ++sequence, status }
  // History writes already have the command queue's request timeout.
  if (id !== undefined || status === 'refreshing') {
    const timer = setTimeout(() => settle(qc, mark, true), 10_000)
    const unsubscribe = onlineManager.subscribe((online) => {
      if (!online && actions(qc).some((a) => a.seq === mark.seq && a.status === 'refreshing')) settle(qc, mark, true)
    })
    mark.cleanup = () => {
      clearTimeout(timer)
      unsubscribe()
    }
  }
  qc.setQueryData(key, [...actions(qc), mark])
  return mark
}

export function useConflictActions(date: string) {
  const qc = useQueryClient()
  useEffect(() => () => clearConflictActions(qc, date), [qc, date])
  const all = useQuery<ConflictAction[]>({ queryKey: key, queryFn: skipToken }).data ?? empty
  return {
    historyBusy: all.some((a) => a.id === undefined && a.status !== 'failed'),
    historyFailed: all.some((a) => a.date === date && a.id === undefined && a.status === 'failed'),
    cards: all.filter((a) => a.date === date && a.id !== undefined),
  }
}

export function conflictPending(qc: QueryClient, { date, id }: { date: string; id: string }) {
  return actions(qc).some((a) => a.status !== 'failed' && (a.id === undefined || (a.date === date && a.id === id)))
}

export function startConflictAction(qc: QueryClient, { date, id }: { date: string; id: string }) {
  const old = actions(qc).find((a) => a.date === date && a.id === id)
  if (old) settle(qc, old)
  const mark = add(qc, date, 'writing', id)
  return (success: boolean) => {
    const current = actions(qc)
    if (!current.some((a) => a.seq === mark.seq && a.status === 'writing')) return
    if (!success || !onlineManager.isOnline()) settle(qc, mark, true)
    else qc.setQueryData(key, current.map((a) => a.seq === mark.seq ? { ...a, status: 'refreshing' } : a))
  }
}

export function startHistoryAction(qc: QueryClient, date: string) {
  const mark = add(qc, date, 'writing')
  return (dates: Iterable<string>) => {
    // Only mounted days will actually refetch. Concurrent history writes share the next day read.
    for (const d of dates) {
      if (!qc.getQueryCache().find({ queryKey: dayQueryKey(d) })?.isActive()) continue
      for (const old of actions(qc)) {
        if (old.date === d && old.id === undefined && old.status !== 'writing') settle(qc, old)
      }
      const refresh = add(qc, d, 'refreshing')
      if (!onlineManager.isOnline()) settle(qc, refresh, true)
    }
    settle(qc, mark)
  }
}

export function finishConflictRefresh(qc: QueryClient, day: DayModel, success: boolean) {
  for (const mark of actions(qc)) {
    if (mark.date !== day.date) continue
    if (mark.status === 'refreshing') settle(qc, mark, !success)
    else if (success && mark.id !== undefined && !day.conflicts.some((card) => card.id === mark.id)) settle(qc, mark)
    else if (success && mark.id === undefined && mark.status === 'failed') settle(qc, mark)
  }
}

export function clearConflictActions(qc: QueryClient, date: string) {
  for (const mark of actions(qc)) {
    if (mark.date === date && !(mark.id === undefined && mark.status === 'writing')) settle(qc, mark)
  }
}
