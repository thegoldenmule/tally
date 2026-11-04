// Request-body types for the mock handlers, from the generated schema.
import type { components } from '@/api/schema'

type S = components['schemas']

export type AcceptProposalsBody = S['AcceptProposalsBody']
export type ApproveDayBodyT = S['ApproveDayBody']
export type CorrelationBody = S['CorrelationBody']
export type DeleteBody = S['DeleteEntriesBody']
export type MarkGapBodyT = S['MarkGapBody']
export type MergeBody = S['MergeEntriesBody']
export type ProposalIDsBodyT = S['ProposalIDsBody']
export type ResolveConflictBodyT = S['ResolveConflictBody']
export type ShiftBody = S['ShiftEntriesBody']
export type SnapBody = S['SnapEntriesBody']
export type SplitBody = S['SplitEntryBody']
