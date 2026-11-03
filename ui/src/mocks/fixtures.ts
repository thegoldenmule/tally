// The C5 day fixtures (testdata/fixtures/days), imported directly so the mocks never drift from them.
// daymodel.sample.json is illustrative (not a golden); switch to expected.json once WP C writes it.
import type { Client, DayModel, Project, Rule, Task } from '@/api/types'
import meetingOverlapDay from '../../../testdata/fixtures/days/meeting-overlap/daymodel.sample.json'
import meetingOverlapExtra from '../../../testdata/fixtures/days/meeting-overlap/extra.json'
import singleRepoDay from '../../../testdata/fixtures/days/single-repo/daymodel.sample.json'
import singleRepoExtra from '../../../testdata/fixtures/days/single-repo/extra.json'
import twoReposDay from '../../../testdata/fixtures/days/two-parallel-repos/daymodel.sample.json'
import twoReposExtra from '../../../testdata/fixtures/days/two-parallel-repos/extra.json'

/** One scenario: its sample day model plus the catalog and rules from extra.json. */
export interface Scenario {
  name: string
  day: DayModel
  catalog: { clients: Client[]; projects: Project[]; tasks: Task[] }
  rules: Rule[]
}

interface Extra {
  catalog: Scenario['catalog']
  rules: Rule[]
}

function scenario(name: string, day: unknown, extra: unknown): Scenario {
  const x = extra as Extra
  return { name, day: day as DayModel, catalog: x.catalog, rules: x.rules }
}

/** All scenarios by name. */
export const scenarios: Record<string, Scenario> = {
  'meeting-overlap': scenario('meeting-overlap', meetingOverlapDay, meetingOverlapExtra),
  'single-repo': scenario('single-repo', singleRepoDay, singleRepoExtra),
  'two-parallel-repos': scenario('two-parallel-repos', twoReposDay, twoReposExtra),
}

/** The scenario used when none is chosen: the richest one (calendar, entry, gap mark, conflicts). */
export const DEFAULT_SCENARIO = 'meeting-overlap'
