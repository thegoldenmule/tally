// The C5 day fixtures (testdata/fixtures/days), imported directly so the mocks never drift from them.
// Every scenario serves WP C's golden expected.json (the engine's real output for inputs.json),
// selected with `?scenario=<name>`. Sample variants cover illustrative ids and shapes used by
// the timeline tests, including a repo lane shared by Claude and Codex.
import type { Client, DayModel, Project, Rule, Settings, Task } from '@/api/types'
import codexOverlap from '../../../testdata/fixtures/days/claude-codex-overlap/expected.json'
import meetingOverlapSample from '../../../testdata/fixtures/days/meeting-overlap/daymodel.sample.json'
import singleRepoSample from '../../../testdata/fixtures/days/single-repo/daymodel.sample.json'
import twoReposSample from '../../../testdata/fixtures/days/two-parallel-repos/daymodel.sample.json'
import { withMixedAgentLane } from './codex'

/** One scenario: its day model plus the catalog and rules from extra.json. */
export interface Scenario {
  name: string
  day: DayModel
  settings: Settings
  catalog: { clients: Client[]; projects: Project[]; tasks: Task[] }
  rules: Rule[]
}

interface Extra {
  catalog: Scenario['catalog']
  rules: Rule[]
}

const goldens = import.meta.glob('../../../testdata/fixtures/days/*/expected.json', { eager: true, import: 'default' })
const configs = import.meta.glob<{ settings: Partial<Settings> }>('../../../testdata/fixtures/days/*/scenario.json', { eager: true, import: 'default' })
const extras = import.meta.glob('../../../testdata/fixtures/days/*/extra.json', { eager: true, import: 'default' })

function dirName(p: string): string {
  const parts = p.split('/')
  return parts[parts.length - 2]
}

function scenario(name: string, day: unknown, extra: unknown): Scenario {
  const x = extra as Extra
  const model = day as DayModel
  const config = configs[`../../../testdata/fixtures/days/${name.replace(/^sample:/, '')}/scenario.json`]
  const settings = { ...model.settings, weekly_goal_hours: config?.settings.weekly_goal_hours ?? 40, conflicts: config?.settings.conflicts ?? { prefer_client: true } }
  return { name, day: model, settings, catalog: x.catalog, rules: x.rules }
}

function extraOf(name: string): unknown {
  const e = Object.entries(extras).find(([p]) => dirName(p) === name)
  if (!e) throw new Error(`no extra.json for scenario ${name}`)
  return e[1]
}

/** All scenarios by name: the goldens, plus `sample:<name>` for illustrative variants. */
export const scenarios: Record<string, Scenario> = {
  ...Object.fromEntries(
    Object.entries(goldens).map(([p, day]) => {
      const name = dirName(p)
      return [name, scenario(name, day, extraOf(name))]
    }),
  ),
  'sample:meeting-overlap': scenario('sample:meeting-overlap', meetingOverlapSample, extraOf('meeting-overlap')),
  'sample:single-repo': scenario('sample:single-repo', singleRepoSample, extraOf('single-repo')),
  'sample:two-parallel-repos': scenario('sample:two-parallel-repos', twoReposSample, extraOf('two-parallel-repos')),
  'sample:claude-codex-mixed-lane': scenario('sample:claude-codex-mixed-lane', withMixedAgentLane(codexOverlap as DayModel), extraOf('claude-codex-overlap')),
}

/** The scenario used when none is chosen: the richest golden (calendar, entry, gap mark, conflicts). */
export const DEFAULT_SCENARIO = 'meeting-overlap'

/** The illustrative sample the timeline tests are written against. */
export const SAMPLE_SCENARIO = 'sample:meeting-overlap'
