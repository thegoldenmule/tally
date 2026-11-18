// Transient drawer feedback. Only a confirmed day read supplies the cards themselves.
import { useEffect } from 'react'
import { onlineManager, skipToken, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { dayQueryKey } from '@/api/queryKeys'
import type { DayModel } from '@/api/types'

interface ConflictAction {
  date: string
  // A history mark locks every card in this date's drawer.
  id?: string
  seq: number
  status: 'writing' | 'refreshing' | 'failed'
  cleanup?: () => void
}

const key = (date: string) => ['conflict-actions', date] as const
const empty: ConflictAction[] = []
let sequence = 0

function actions(qc: QueryClient, date: string) {
  return qc.getQueryData<ConflictAction[]>(key(date)) ?? empty
}

function settle(qc: QueryClient, mark: ConflictAction, failed = false) {
  const current = actions(qc, mark.date)
  mark.cleanup?.()
  if (!current.some((a) => a.seq === mark.seq)) return
  const rest = current.filter((a) => a.seq !== mark.seq)
  if (failed) rest.push({ ...mark, status: 'failed', cleanup: undefined })
  qc.setQueryData(key(mark.date), rest)
}

function add(qc: QueryClient, date: string, status: 'writing' | 'refreshing', id?: string) {
  const mark: ConflictAction = { date, id, seq: ++sequence, status }
  // History writes already have the command queue's request timeout.
  const timer = id !== undefined || status === 'refreshing' ? setTimeout(() => settle(qc, mark, true), 10_000) : undefined
  const unsubscribe = onlineManager.subscribe((online) => {
    if (!online) settle(qc, mark, true)
  })
  mark.cleanup = () => {
    clearTimeout(timer)
    unsubscribe()
  }
  qc.setQueryData(key(date), [...actions(qc, date), mark])
  return mark
}

export function useConflictActions(date: string) {
  const qc = useQueryClient()
  useEffect(() => () => clearConflictActions(qc, date), [qc, date])
  const all = useQuery<ConflictAction[]>({ queryKey: key(date), queryFn: skipToken }).data ?? empty
  return {
    historyBusy: all.some((a) => a.id === undefined && a.status !== 'failed'),
    historyFailed: all.some((a) => a.id === undefined && a.status === 'failed'),
    cards: all.filter((a) => a.id !== undefined),
  }
}

export function conflictPending(qc: QueryClient, { date, id }: { date: string; id: string }) {
  return actions(qc, date).some((a) => a.status !== 'failed' && (a.id === undefined || a.id === id))
}

export function startConflictAction(qc: QueryClient, { date, id }: { date: string; id: string }) {
  const old = actions(qc, date).find((a) => a.id === id)
  if (old) settle(qc, old)
  const mark = add(qc, date, 'writing', id)
  return (success: boolean) => {
    const current = actions(qc, mark.date)
    if (!current.some((a) => a.seq === mark.seq && a.status === 'writing')) return
    if (!success || !onlineManager.isOnline()) settle(qc, mark, true)
    else qc.setQueryData(key(date), current.map((a) => a.seq === mark.seq ? { ...a, status: 'refreshing' } : a))
  }
}

export function startHistoryAction(qc: QueryClient, date: string, queued = false) {
  // The drawer may have unmounted while this command waited for earlier edits.
  if (queued && !qc.getQueryCache().find({ queryKey: key(date) })?.getObserversCount()) return
  const mark = add(qc, date, 'writing')
  return (dates: Iterable<string>) => {
    if (!actions(qc, date).some((a) => a.seq === mark.seq && a.status === 'writing')) return
    // Only mounted days will actually refetch. Concurrent history writes share the next day read.
    for (const d of dates) {
      if (!qc.getQueryCache().find({ queryKey: dayQueryKey(d) })?.isActive()) continue
      for (const old of actions(qc, d)) {
        if (old.id === undefined && old.status !== 'writing') settle(qc, old)
      }
      const refresh = add(qc, d, 'refreshing')
      if (!onlineManager.isOnline()) settle(qc, refresh, true)
    }
    settle(qc, mark)
  }
}

export function finishConflictRefresh(qc: QueryClient, day: DayModel, success: boolean) {
  for (const mark of actions(qc, day.date)) {
    if (mark.status === 'refreshing') settle(qc, mark, !success)
    else if (success && mark.id !== undefined && !day.conflicts.some((card) => card.id === mark.id)) settle(qc, mark)
    else if (success && mark.id === undefined && mark.status === 'failed') settle(qc, mark)
  }
}

export function clearConflictActions(qc: QueryClient, date: string) {
  for (const mark of actions(qc, date)) settle(qc, mark)
}
