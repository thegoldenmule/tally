// Vitest browser mode: the block popovers' bodies on their own (not wired into the timeline yet),
// over the sample day's lanes, with mocked commands: which controls each kind shows, which command
// each calls, the read-only (approved) state and an entry that is still saving.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import type { DayModel, Entry } from '@/api/types'
import { parseInstant } from '@/lib/intervals'
import { scenarios } from '@/mocks/fixtures'
import type { DayCommands } from './commands'
import { snapRange } from './entryOps'
import { BlockDetails, SelectionDetails, type BlockDetailsProps } from './BlockDetails'
import { buildLanes, findBlock, type Catalog, type TLBlock, type TLLane } from './model'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const sample = scenarios['sample:meeting-overlap']
const day: DayModel = sample.day
const catalog: Catalog = { projects: sample.catalog.projects, tasks: sample.catalog.tasks }
const ENTRY_ID = '01M6F4DGR04RE2FNA6Z78Y6YCF'
const MARK_ID = '01M6F4FBB0T3CYPPXZ375AN1PP'

function fakeCommands() {
  return {
    create: vi.fn(async () => 'new-id' as string | undefined),
    patch: vi.fn(async () => {}),
    setRange: vi.fn(async () => {}),
    move: vi.fn(async () => {}),
    remove: vi.fn(async () => {}),
    split: vi.fn(async () => {}),
    merge: vi.fn(async () => {}),
    duplicate: vi.fn(async () => {}),
    snap: vi.fn(async () => {}),
    accept: vi.fn(async () => {}),
    dismiss: vi.fn(async () => {}),
    undo: vi.fn(async () => {}),
    redo: vi.fn(async () => {}),
    reopen: vi.fn(async () => true),
    markGap: vi.fn(async () => true),
    unmarkGap: vi.fn(async () => true),
    ignoreConflict: vi.fn(async () => true),
    resolveConflict: vi.fn(async () => true),
    canUndo: false,
    canRedo: false,
  } satisfies DayCommands
}

let root: Root
let host: HTMLDivElement
let commands: ReturnType<typeof fakeCommands>
let close: ReturnType<typeof vi.fn<() => void>>
let onRemember: ReturnType<typeof vi.fn<BlockDetailsProps['onRemember']>>
let onCreated: ReturnType<typeof vi.fn<NonNullable<BlockDetailsProps['onCreated']>>>

beforeEach(() => {
  host = document.createElement('div')
  host.style.width = '320px'
  document.body.append(host)
  root = createRoot(host)
  commands = fakeCommands()
  close = vi.fn<() => void>()
  onRemember = vi.fn<BlockDetailsProps['onRemember']>()
  onCreated = vi.fn<NonNullable<BlockDetailsProps['onCreated']>>()
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

function lanesOf(d: DayModel, entries: Entry[] = d.entries): TLLane[] {
  return buildLanes(d, entries, catalog, new Set())
}

/** Renders the body of `block` (an id, or a block) on `d`. */
function show(block: string | TLBlock, opts: { d?: DayModel; entries?: Entry[]; readOnly?: boolean } = {}) {
  const d = opts.d ?? day
  const entries = opts.entries ?? d.entries
  const lanes = lanesOf(d, entries)
  const b = typeof block === 'string' ? findBlock(lanes, block) : block
  if (!b) throw new Error(`no block ${String(block)}`)
  act(() =>
    root.render(
      <BlockDetails
        block={b}
        day={d}
        entries={entries}
        lanes={lanes}
        catalog={catalog}
        commands={commands}
        readOnly={opts.readOnly ?? false}
        close={close}
        onRemember={onRemember}
        onCreated={onCreated}
      />,
    ),
  )
  return b
}

const firstSpan = () => lanesOf(day).flatMap((l) => l.blocks).find((b) => b.kind === 'span')!
const firstMeeting = () => lanesOf(day).flatMap((l) => l.blocks).find((b) => b.kind === 'meeting' && !b.muted)!

/** Every form control in the body, and the buttons. */
function controls() {
  return Array.from(host.querySelectorAll<HTMLElement>('button, input, textarea, select'))
}

function heading() {
  return host.querySelector<HTMLElement>('[data-block-heading]')!
}

/** The focusable heading names the dialog without labelling the body again. */
function expectBodyHeading() {
  const h = heading()
  expect(h.id).toBeTruthy()
  expect(h.tabIndex).toBe(-1)
  expect(h.closest('[role="group"]')).toBeNull()
  expect(host.querySelector(`[aria-labelledby="${h.id}"]`)).toBeNull()
}

describe('entry', () => {
  it('shows the editing controls and calls the right command for each', async () => {
    show(`entry:${ENTRY_ID}`)
    expectBodyHeading()
    expect(heading().textContent).toContain('Time entry')
    expect(heading().textContent).toContain('Acme API · Development')
    await expect.element(page.getByTestId('project-picker')).toBeEnabled()
    await expect.element(page.getByLabelText('Description')).toHaveValue('Code review with the team')
    await expect.element(page.getByRole('switch', { name: 'Billable' })).toBeChecked()

    // Project
    await userEvent.click(page.getByTestId('project-picker'))
    await userEvent.click(page.getByRole('option', { name: 'Acme Web' }))
    expect(commands.patch).toHaveBeenLastCalledWith(ENTRY_ID, { project_id: 'prj-acme-web', task_id: null }, 'Project set to Acme Web.')

    // Description, saved on blur when changed.
    await userEvent.clear(page.getByLabelText('Description'))
    await userEvent.type(page.getByLabelText('Description'), 'Pairing')
    act(() => (document.activeElement as HTMLElement).blur())
    expect(commands.patch).toHaveBeenLastCalledWith(ENTRY_ID, { description: 'Pairing' }, 'Description saved.')

    // Billable
    await userEvent.click(page.getByText('Billable', { exact: true }))
    expect(commands.patch).toHaveBeenLastCalledWith(ENTRY_ID, { billable: false }, 'Marked non-billable.')

    // Times: the typed alternative to dragging, 12-hour, am/pm guessed from the other field.
    const start = page.getByLabelText('Start', { exact: true })
    await expect.element(start).toHaveValue('1:00 pm')
    await userEvent.clear(start)
    await userEvent.type(start, '12:30{Enter}')
    expect(commands.setRange).toHaveBeenLastCalledWith(
      ENTRY_ID,
      { start: parseInstant('2026-11-02T18:30:00Z'), end: parseInstant('2026-11-02T20:00:00Z') },
      'Times set to 12:30–2:00 pm.',
    )

    // Footer
    await userEvent.click(page.getByRole('button', { name: 'Split' }))
    expect(commands.split).toHaveBeenCalledWith(ENTRY_ID, parseInstant('2026-11-02T19:30:00Z'))
    await userEvent.click(page.getByRole('button', { name: 'Duplicate' }))
    expect(commands.duplicate).toHaveBeenCalledWith(ENTRY_ID)
    // The only entry: nothing later to merge with, and the button says why.
    const merge = page.getByRole('button', { name: 'Merge with next' })
    await expect.element(merge).toBeDisabled()
    await expect.element(merge).toHaveAccessibleDescription('There is no later entry to merge with.')
    await expect.element(page.getByTestId('merge-why')).toBeVisible()
    expect(page.getByTestId('split-why').query()).toBeNull()
    await userEvent.click(page.getByRole('button', { name: 'Delete' }))
    expect(commands.remove).toHaveBeenCalledWith([ENTRY_ID])
    expect(close).toHaveBeenCalled()
  })

  it('merges with the next entry', async () => {
    const e = day.entries[0]
    const later: Entry = { ...e, id: 'later', start: '2026-11-02T20:30:00Z', end: '2026-11-02T21:00:00Z' }
    show(`entry:${ENTRY_ID}`, { entries: [e, later] })
    await userEvent.click(page.getByRole('button', { name: 'Merge with next' }))
    expect(commands.merge).toHaveBeenCalledWith(ENTRY_ID, 'later')
    expect(page.getByTestId('merge-why').query()).toBeNull()
  })

  it('says why a one-minute entry cannot be split', async () => {
    const e: Entry = { ...day.entries[0], start: '2026-11-02T19:00:00Z', end: '2026-11-02T19:01:00Z' }
    show(`entry:${ENTRY_ID}`, { entries: [e] })
    const split = page.getByRole('button', { name: 'Split' })
    await expect.element(split).toBeDisabled()
    await expect.element(split).toHaveAccessibleDescription('This entry is too short to split.')
    await expect.element(page.getByTestId('split-why')).toBeVisible()
  })

  it('names its conflict in words', async () => {
    const conflict = { ...day.conflicts[0], id: 'c-9', kind: 'overlap' as const, entry_ids: [ENTRY_ID], proposal_ids: [], session_ids: [], occurrence_keys: [], detail: 'Overlaps another entry' }
    show(`entry:${ENTRY_ID}`, { d: { ...day, conflicts: [...day.conflicts, conflict] } })
    await expect.element(page.getByTestId('conflict-line')).toHaveTextContent('In conflict: Overlaps another entry')
  })

  it('lists exactly five evidence rows with no "more" line', async () => {
    // A morning entry overlaps three turns, the standup and the commit.
    const e: Entry = { ...day.entries[0], start: '2026-11-02T15:00:00Z', end: '2026-11-02T17:00:00Z' }
    show(`entry:${ENTRY_ID}`, { entries: [e] })
    expect(host.querySelectorAll('ul[aria-label="Evidence"] > li')).toHaveLength(5)
    expect(page.getByText(/more$/).query()).toBeNull()
  })

  it('shows an end before the start as an error and saves nothing', async () => {
    show(`entry:${ENTRY_ID}`)
    const end = page.getByLabelText('End', { exact: true })
    await userEvent.clear(end)
    await userEvent.type(end, '12:30 pm{Enter}')
    await expect.element(page.getByText('The end must be after the start.')).toBeVisible()
    expect(commands.setRange).not.toHaveBeenCalled()
  })

  it('caps the evidence at five rows and says how many more', async () => {
    // A day-long entry overlaps the sample's five turns, two counted meetings and its commit.
    const e: Entry = { ...day.entries[0], start: '2026-11-02T15:00:00Z', end: '2026-11-02T22:00:00Z' }
    show(`entry:${ENTRY_ID}`, { entries: [e] })
    const rows = host.querySelectorAll('ul[aria-label="Evidence"] > li')
    expect(rows).toHaveLength(5)
    await expect.element(page.getByText('and 3 more', { exact: true })).toBeVisible()
    // Remember this offers the rule built from that evidence.
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
    expect(onRemember).toHaveBeenCalledWith(expect.objectContaining({ then: { project_id: 'prj-acme-api', task_id: 'tsk-acme-api-dev' } }))
  })

  it('is still saving while its id is temporary: fields disabled, the status says so', async () => {
    const tmp: Entry = { ...day.entries[0], id: 'tmp-1' }
    show('entry:tmp-1', { entries: [tmp] })
    await expect.element(page.getByTestId('entry-saving')).toHaveTextContent('Still saving…')
    expect(page.getByTestId('entry-saving').element().getAttribute('role')).toBe('status')
    await expect.element(page.getByTestId('project-picker')).toBeDisabled()
    await expect.element(page.getByLabelText('Description')).toBeDisabled()
    await expect.element(page.getByRole('switch', { name: 'Billable' })).toBeDisabled()
    await expect.element(page.getByLabelText('Start', { exact: true })).toBeDisabled()
    await expect.element(page.getByLabelText('End', { exact: true })).toBeDisabled()
    expect(page.getByTestId('read-only-note').query()).toBeNull()
  })
})

describe('suggestion', () => {
  it('says what it maps to, accepts, dismisses, explains, and remembers', async () => {
    show('proposal:p-1')
    expectBodyHeading()
    expect(heading().textContent).toContain('Suggestion')
    expect(host.textContent).toContain('Maps to Acme API · Development with medium confidence.')
    await expect.element(page.getByRole('heading', { name: 'Why this suggestion' })).toBeVisible()
    expect(host.querySelector('ul[aria-label="Evidence"]')!.textContent).toContain('Claude turn: acme-api · feature/ABC-123')
    await userEvent.click(page.getByRole('button', { name: 'Accept' }))
    expect(commands.accept).toHaveBeenCalledWith(['p-1'])
    expect(close).toHaveBeenCalledTimes(1)
    await userEvent.click(page.getByRole('button', { name: 'Dismiss' }))
    expect(commands.dismiss).toHaveBeenCalledWith(['p-1'])
    // The picker sets the rule's target, not the suggestion.
    await userEvent.click(page.getByTestId('project-picker'))
    await userEvent.click(page.getByRole('option', { name: 'Acme Web' }))
    expect(commands.patch).not.toHaveBeenCalled()
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
    expect(onRemember).toHaveBeenCalledWith(expect.objectContaining({ then: { project_id: 'prj-acme-web', task_id: undefined } }))
  })

  it('names its conflict in words', async () => {
    show('proposal:p-2')
    await expect.element(page.getByTestId('conflict-line')).toHaveTextContent('In conflict: Prompted Claude during a meeting')
  })
})

describe('activity', () => {
  it('shows project, branch, range, active time and mapping, with no turn count', async () => {
    const b = show(firstSpan())
    expectBodyHeading()
    await expect.element(page.getByRole('heading', { level: 2 })).toHaveAccessibleName(/^Activity, acme-api, 9:03–9:23\sam, 20 min active$/)
    expect(host.textContent).toContain('feature/ABC-123')
    expect(host.textContent).toContain('Maps to')
    expect(host.textContent).toContain('Acme API · Development')
    expect(b.turns!.length).toBeGreaterThan(0)
    // No turn count and no turns list.
    expect(host.textContent).not.toMatch(/\bturns?\b/i)
    expect(host.querySelector('ul[aria-label="Evidence"]')).toBeNull()
  })

  it('shows the recorded paths of folded checkouts', async () => {
    const roots = ['/src/repo/.claude/worktrees/one', '/src/repo/.claude/worktrees/two']
    show({ ...firstSpan(), checkoutRoots: roots })
    for (const root of roots) await expect.element(page.getByText(root, { exact: true })).toBeVisible()
  })

  it('shows recorded time and overlap under the active total for a mixed span', async () => {
    const d = scenarios['sample:claude-codex-mixed-lane'].day
    const span = lanesOf(d).find((lane) => lane.label === 'acme-web')!.blocks[0]
    show(span, { d })
    await expect.element(page.getByRole('heading', { name: /49 min active/ })).toBeVisible()
    await expect.element(page.getByText('Claude 0:14 · Codex 0:48 · 0:14 overlap', { exact: true })).toBeVisible()
    expect(host.textContent).not.toMatch(/\bturns?\b/i)

    show(firstSpan())
    await expect.element(page.getByText(/^Claude \d+:/)).not.toBeInTheDocument()
  })

  it('clips agent time and overlap to the active intervals inside the span', async () => {
    const d = scenarios['sample:claude-codex-mixed-lane'].day
    const span = lanesOf(d).find((lane) => lane.label === 'acme-web')!.blocks[0]
    const [first, second] = span.activeIntervals!
    show({ ...span, active: 37 * 60_000, activeIntervals: [{ ...first, start: parseInstant('2026-11-03T15:25:00Z') }, second] }, { d })
    await expect.element(page.getByText('Claude 0:09 · Codex 0:36 · 0:09 overlap', { exact: true })).toBeVisible()
  })

  it('lists the three most recent commits in time order, then how many more', async () => {
    const span = firstSpan()
    const c = span.commits?.[0] ?? { id: 'c', laneId: span.laneId, kind: 'commit' as const, start: span.start, end: span.start, title: '', label: '', hover: '', roleDescription: 'commit', conflictIds: [], ref: day.lanes.commits[0] }
    const commits = [1, 2, 3, 4, 5].map((n) => ({
      ...c,
      id: `c${n}`,
      start: span.start + n * 60_000,
      ref: { ...day.lanes.commits[0], sha: `${n}`.repeat(40), subject: `Commit ${n}` },
    }))
    show({ ...span, commits })
    await expect.element(page.getByRole('heading', { name: 'Commits' })).toBeVisible()
    const rows = page.getByRole('region', { name: 'Commits' }).getByRole('listitem').elements()
    expect(rows.map((row) => row.querySelector('span')?.textContent)).toEqual(['Commit 3', 'Commit 4', 'Commit 5'])
    await expect.element(page.getByText('2 more', { exact: true })).toBeVisible()
  })

  it('keeps a commit time visible when its subject is long', async () => {
    const span = firstSpan()
    const c = { id: 'c1', laneId: span.laneId, kind: 'commit' as const, start: span.start, end: span.start, title: '', label: '', hover: '', roleDescription: 'commit', conflictIds: [], ref: { ...day.lanes.commits[0], subject: 'A very long commit subject '.repeat(6) } }
    show({ ...span, commits: [c] })
    const li = host.querySelector<HTMLElement>('section li')!
    const time = li.lastElementChild as HTMLElement
    expect(time.textContent).toMatch(/\d:\d\d [ap]m/)
    expect(time.getBoundingClientRect().right).toBeLessThanOrEqual(li.getBoundingClientRect().right + 0.5)
    expect(time.getBoundingClientRect().width).toBeGreaterThan(20)
    expect(li.title).toBe(`${c.ref.subject} · ${time.textContent}`)
  })

  it('names the projects a shared span is split between', async () => {
    const span = firstSpan()
    show({ ...span, key: undefined, maps: [span.key!, { project_id: 'prj-internal', task_id: 'tsk-internal-standup', billable: false }] })
    expect(host.querySelector('dl')!.textContent).toContain('Split betweenAcme API · Development and Internal meetings · Stand-ups')
  })

  it('names its conflict in words', async () => {
    const span = lanesOf(day).flatMap((l) => l.blocks).find((b) => b.kind === 'span' && b.conflictIds.length > 0)!
    show(span)
    await expect.element(page.getByTestId('conflict-line')).toHaveTextContent('In conflict: Prompted Claude during a meeting')
  })

  it('creates and remembers exactly what the picker shows after a re-pick', async () => {
    show(firstSpan())
    // Away and back: the task is gone from the picker, so from both actions too.
    await userEvent.click(page.getByTestId('project-picker'))
    await userEvent.click(page.getByRole('option', { name: 'Acme Web' }))
    await userEvent.click(page.getByTestId('project-picker'))
    await userEvent.click(page.getByRole('option', { name: 'Acme API' }))
    await expect.element(page.getByText('No task', { exact: true })).toBeVisible()
    await userEvent.click(page.getByRole('button', { name: 'Create entry' }))
    expect(commands.create).toHaveBeenLastCalledWith(expect.anything(), { project_id: 'prj-acme-api', task_id: undefined, billable: true, description: undefined })
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
    expect(onRemember).toHaveBeenLastCalledWith(expect.objectContaining({ then: { project_id: 'prj-acme-api', task_id: undefined } }))
  })

  it('creates an entry from the activity, with the chosen project, and remembers', async () => {
    const span = show(firstSpan())
    await userEvent.click(page.getByRole('button', { name: 'Create entry' }))
    expect(commands.create).toHaveBeenCalledWith(
      snapRange({ start: span.start, end: span.end }, { tz: day.timezone, gridMinutes: 15, bounds: { start: parseInstant(day.start), end: parseInstant(day.end) } }),
      { project_id: 'prj-acme-api', task_id: 'tsk-acme-api-dev', billable: true, description: undefined },
    )
    expect(close).toHaveBeenCalled()
    await vi.waitFor(() => expect(onCreated).toHaveBeenCalledWith('new-id', span))
    await userEvent.click(page.getByTestId('project-picker'))
    await userEvent.click(page.getByRole('option', { name: 'Acme Web' }))
    await userEvent.click(page.getByRole('button', { name: 'Create entry' }))
    expect(commands.create).toHaveBeenLastCalledWith(expect.anything(), { project_id: 'prj-acme-web', task_id: undefined, billable: undefined, description: undefined })
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
    expect(onRemember).toHaveBeenCalledWith(expect.objectContaining({ match: { kind: 'repo', value: 'd3bcb7a418f29e5d' }, then: { project_id: 'prj-acme-web', task_id: undefined } }))
  })
})

describe('meeting', () => {
  it('shows title and range, creates an entry titled after it, and remembers', async () => {
    const m = show(firstMeeting())
    expectBodyHeading()
    await expect.element(page.getByRole('heading', { level: 2 })).toHaveAccessibleName(/^Meeting, Team standup, 9:30–10:00\sam, 30 min$/)
    await userEvent.click(page.getByRole('button', { name: 'Create entry' }))
    expect(commands.create).toHaveBeenCalledWith(
      { start: m.start, end: m.end },
      { project_id: 'prj-internal', task_id: 'tsk-internal-standup', billable: false, description: 'Team standup' },
    )
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
    expect(onRemember).toHaveBeenCalledWith(expect.objectContaining({ match: { kind: 'calendar_title_regex', value: '^Team standup$' } }))
  })

  it('names its conflict in words', async () => {
    const m = firstMeeting()
    expect(m.conflictIds.length).toBeGreaterThan(0)
    show(m)
    await expect.element(page.getByTestId('conflict-line')).toHaveTextContent('In conflict: Prompted Claude during a meeting')
  })
})

describe('gap mark', () => {
  it('shows its kind and range and removes the mark', async () => {
    show(`gapmark:${MARK_ID}`)
    expectBodyHeading()
    await expect.element(page.getByRole('heading', { level: 2 })).toHaveAccessibleName(/^Marked gap, Break, 12:00–12:45\spm, 45 min$/)
    await userEvent.click(page.getByRole('button', { name: 'Remove mark' }))
    expect(commands.unmarkGap).toHaveBeenCalledWith(MARK_ID)
    expect(close).toHaveBeenCalled()
  })

  it('has no body for a plain gap (GapPopover fills those)', () => {
    show(lanesOf(day).flatMap((l) => l.blocks).find((b) => b.kind === 'gap')!)
    expect(host.childElementCount).toBe(0)
  })
})

describe('read-only (approved day)', () => {
  const approved: DayModel = { ...day, status: 'approved' }
  const cases: [string, () => string | TLBlock][] = [
    ['entry', () => `entry:${ENTRY_ID}`],
    ['suggestion', () => 'proposal:p-1'],
    ['activity', firstSpan],
    ['meeting', firstMeeting],
    ['gap mark', () => `gapmark:${MARK_ID}`],
  ]
  it.each(cases)('%s: every control is disabled, with the note', async (_, which) => {
    show(which(), { d: approved, readOnly: true })
    await expect.element(page.getByTestId('read-only-note')).toHaveTextContent('Approved. Reopen the day to edit.')
    const cs = controls()
    expect(cs.length).toBeGreaterThan(0)
    for (const c of cs) expect(c.matches(':disabled') || c.getAttribute('aria-disabled') === 'true' || c.hasAttribute('data-disabled'), c.outerHTML).toBe(true)
  })

  it('selection: every control is disabled, with the note', async () => {
    act(() =>
      root.render(
        <SelectionDetails selected={[`entry:${ENTRY_ID}`, 'proposal:p-1']} day={approved} entries={day.entries} commands={commands} readOnly close={close} />,
      ),
    )
    await expect.element(page.getByTestId('read-only-note')).toBeVisible()
    const cs = controls()
    // Snap, Delete 1, Accept 1, Dismiss 1.
    expect(cs).toHaveLength(4)
    for (const c of cs) expect(c.matches(':disabled')).toBe(true)
  })

  it.each(cases)('%s: pressing its disabled controls runs no command', async (_, which) => {
    show(which(), { d: approved, readOnly: true })
    const buttons = Array.from(host.querySelectorAll<HTMLButtonElement>('button'))
    expect(buttons.length).toBeGreaterThan(0)
    for (const b of buttons) await userEvent.click(b, { force: true })
    for (const [name, fn] of Object.entries(commands)) if (typeof fn === 'function') expect(fn, name).not.toHaveBeenCalled()
    expect(onRemember).not.toHaveBeenCalled()
    expect(close).not.toHaveBeenCalled()
  })
})

describe('selection', () => {
  const later: Entry = { ...day.entries[0], id: 'later', start: '2026-11-02T20:30:00Z', end: '2026-11-02T21:00:00Z' }
  const entries = [day.entries[0], later]
  function render(selected: string[]) {
    act(() => root.render(<SelectionDetails selected={selected} day={day} entries={entries} commands={commands} readOnly={false} close={close} />))
  }

  it('counts what is selected and acts on the entries and the suggestions', async () => {
    render([`entry:${ENTRY_ID}`, 'entry:later', 'proposal:p-1', 'proposal:p-3', 'span:x'])
    expectBodyHeading()
    expect(heading().textContent).toBe('5 selected')
    await expect.element(page.getByTestId('selection-counts')).toHaveTextContent('2 entries, 1 h 30 min · 2 suggestions')
    await userEvent.click(page.getByRole('button', { name: 'Snap to grid' }))
    expect(commands.snap).toHaveBeenCalledWith([ENTRY_ID, 'later'], 15, expect.objectContaining({ tz: 'America/Chicago', gridMinutes: 15 }))
    await userEvent.click(page.getByRole('button', { name: 'Delete 2' }))
    expect(commands.remove).toHaveBeenCalledWith([ENTRY_ID, 'later'])
    await userEvent.click(page.getByRole('button', { name: 'Accept 2' }))
    expect(commands.accept).toHaveBeenCalledWith(['p-1', 'p-3'])
    await userEvent.click(page.getByRole('button', { name: 'Dismiss 2' }))
    expect(commands.dismiss).toHaveBeenCalledWith(['p-1', 'p-3'])
    expect(close).toHaveBeenCalledTimes(3)
  })

  it('offers only what applies', async () => {
    render(['proposal:p-1', 'proposal:p-3'])
    await expect.element(page.getByTestId('selection-counts')).toHaveTextContent('0 entries, 0 min · 2 suggestions')
    expect(page.getByRole('button', { name: 'Snap to grid' }).query()).toBeNull()
    expect(page.getByRole('button', { name: /^Delete/ }).query()).toBeNull()
    render([`entry:${ENTRY_ID}`, 'entry:later'])
    expect(page.getByRole('button', { name: /^Accept/ }).query()).toBeNull()
    await expect.element(page.getByRole('button', { name: 'Delete 2' })).toBeEnabled()
  })
})
