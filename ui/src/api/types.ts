// Short aliases for the generated API schema types (ui/src/api/schema.d.ts is generated; never edit it).
import type { components } from './schema'

type S = components['schemas']

export type DayModel = S['DayModel']
export type Entry = S['Entry']
export type Proposal = S['Proposal']
export type Conflict = S['Conflict']
export type ConflictCandidate = S['ConflictCandidate']
export type Gap = S['Gap']
export type ExportResult = S['ExportResult']
export type GapMark = S['GapMark']
export type Evidence = S['Evidence']
export type ActivityBlock = S['ActivityBlock']
export type ActivityLane = S['ActivityLane']
export type MeetingBlock = S['MeetingBlock']
export type CommitMarker = S['CommitMarker']
export type ProjectKey = S['ProjectKey']
export type Project = S['Project']
export type Task = S['Task']
export type Client = S['Client']
export type Rule = S['Rule']
export type RuleTestResult = S['RuleTestResult']
export type RuleBody = S['RuleBody']
export type Settings = Omit<S['SettingsBody'], 'resolved_timezone'>
export type CommandResult = S['CommandResult']
export type CreateEntryBody = S['CreateEntryBody']
export type PatchEntryBody = S['PatchEntryBody']
export type ErrorModel = S['ErrorModel']
export type ToastEvent = S['ToastEvent']
export type DayChangedEvent = S['DayChangedEvent']
export type WeekModel = S['WeekModel']
export type LiveModel = S['LiveModel']

/** The grid sizes the API accepts (Appendix B `grid_minutes`). */
export type GridMinutes = Settings['grid_minutes']
export const GRID_OPTIONS: readonly GridMinutes[] = [5, 6, 10, 15, 30, 60]
