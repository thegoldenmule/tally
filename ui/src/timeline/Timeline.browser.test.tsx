// Vitest browser mode (real Chromium layout): the Timeline's pointer pipeline from DOM events to
// commands, without the app, router or mocks around it.
import { act } from 'react'
import { CoffeeIcon } from 'lucide-react'
import { createRoot, type Root } from 'react-dom/client'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import type { DayModel, Entry, GridMinutes } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { parseInstant } from '@/lib/intervals'
import { toastQueue } from '@/lib/toast'
import type { DayCommands } from './commands'
import { emptySelection, selectionReducer, type SelectionState } from './selection'
import type { Zoom } from './geometry'
import { buildLanes, type BlockFilter } from './model'
import { reviewFilter } from './review'
import { Timeline, type TimelineProps } from './Timeline'

const day: DayModel = scenarios['sample:meeting-overlap'].day
const catalog = scenarios['sample:meeting-overlap'].catalog
const ENTRY = 'entry:01M6F4DGR04RE2FNA6Z78Y6YCF'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function fakeCommands() {
  const ok = vi.fn(async () => {})
  return {
    create: vi.fn(async () => 'new-id'),
    patch: ok,
    setRange: vi.fn(async () => {}),
    move: vi.fn(async () => {}),
    remove: ok,
    split: vi.fn(async () => {}),
    merge: ok,
    duplicate: ok,
    snap: ok,
    accept: vi.fn(async () => {}),
    dismiss: ok,
    undo: ok,
    redo: ok,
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
let selection: SelectionState
/** The block popover's body: a stand-in that names the block and has a picker (BlockDetails has its own tests). */
let popoverSlot: TimelineProps['renderBlockPopover']
const standIn: NonNullable<TimelineProps['renderBlockPopover']> = (t, api) => (
  <div data-testid="stand-in">
    <h2 id={api.headingId} tabIndex={-1} data-block-heading>
      {t.selected ? `${t.selected.length} selected` : t.block.label}
    </h2>
    <button type="button" ref={api.pickerRef}>
      Project
    </button>
    <button type="button" onClick={api.close}>
      Done
    </button>
  </div>
)

let shown: DayModel = day
let grid: GridMinutes = 15
let zoom: Zoom = 'work'
let now = parseInstant('2026-11-02T16:30:00Z')
let readOnly = false
let filter: BlockFilter | undefined

function render(d: DayModel = shown, g: GridMinutes = grid, finish?: TimelineProps['finish']) {
  shown = d
  grid = g
  act(() =>
    root.render(
      <Timeline
        day={d}
        entries={d.entries}
        hiddenProposals={new Set()}
        lanes={buildLanes(d, d.entries, catalog, new Set())}
        gridMinutes={grid}
        zoom={zoom}
        now={now}
        finish={finish}
        commands={commands}
        selection={selection}
        onSelection={(a) => {
          selection = selectionReducer(selection, a)
          render()
        }}
        renderBlockPopover={popoverSlot}
        readOnly={readOnly}
        filter={filter}
      />,
    ),
  )
}

beforeEach(() => {
  host = document.createElement('div')
  host.style.width = '1200px'
  document.body.append(host)
  root = createRoot(host)
  grid = 15
  zoom = 'work'
  now = parseInstant('2026-11-02T16:30:00Z')
  commands = fakeCommands()
  selection = emptySelection
  popoverSlot = undefined
  readOnly = false
  filter = undefined
  render(day)
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

function tracks() {
  return host.querySelector<HTMLElement>('[data-testid="timeline-tracks"]')!
}

function xOf(iso: string) {
  const el = tracks()
  const r = el.getBoundingClientRect()
  const s = Number(el.dataset.viewStart)
  const e = Number(el.dataset.viewEnd)
  return r.left + ((parseInstant(iso) - s) / (e - s)) * r.width
}

function pointer(type: string, target: Element, x: number, y: number, init: PointerEventInit = {}) {
  act(() => {
    target.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 7, button: 0, clientX: x, clientY: y, ...init }))
  })
}

function drag(target: Element, from: [number, number], to: [number, number], init: PointerEventInit = {}) {
  pointer('pointerdown', target, ...from, init)
  for (let i = 1; i <= 8; i++) pointer('pointermove', tracks(), from[0] + ((to[0] - from[0]) * i) / 8, from[1] + ((to[1] - from[1]) * i) / 8, init)
  pointer('pointerup', tracks(), ...to, init)
}

describe('Timeline pointer machine in a real browser', () => {
  it('drags an entry body to move it by the snapped delta', async () => {
    const el = host.querySelector(`[data-block-id="${ENTRY}"]`)!
    const r = el.getBoundingClientRect()
    const y = r.top + r.height / 2
    // Grab at 13:30, release at 14:33: start 14:03 snaps to 14:00.
    drag(el, [r.left + r.width / 2, y], [xOf('2026-11-02T20:33:00Z'), y])
    await vi.waitFor(() => expect(commands.move).toHaveBeenCalled())
    expect(commands.move).toHaveBeenCalledWith(['01M6F4DGR04RE2FNA6Z78Y6YCF'], 60 * 60_000, 'Moved to 2:00–3:00 pm.', { '01M6F4DGR04RE2FNA6Z78Y6YCF': 1 }) // version seen at pointerdown
  })

  it('drags the end edge to resize, with Alt for 1-minute precision', async () => {
    const el = host.querySelector(`[data-block-id="${ENTRY}"] [data-edge="end"]`)!
    const r = el.getBoundingClientRect()
    const y = r.top + r.height / 2
    drag(el, [r.left + 2, y], [xOf('2026-11-02T20:41:00Z'), y], { altKey: true })
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    const [id, range] = commands.setRange.mock.calls[0] as unknown as [string, { start: number; end: number }]
    expect(id).toBe('01M6F4DGR04RE2FNA6Z78Y6YCF')
    expect(new Date(range.end).toISOString()).toBe('2026-11-02T20:41:00.000Z')
  })

  it('click-drags on empty timesheet space to create', async () => {
    const lane = host.querySelector('[role=group][data-lane-id="timesheet"]')!
    const r = lane.getBoundingClientRect()
    const y = r.top + r.height / 2
    drag(lane, [xOf('2026-11-02T22:10:00Z'), y], [xOf('2026-11-02T22:40:00Z'), y])
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T22:00:00.000Z', '2026-11-02T22:45:00.000Z'])
  })

  it('a press without movement selects instead of editing', () => {
    const el = host.querySelector(`[data-block-id="${ENTRY}"]`)!
    const r = el.getBoundingClientRect()
    drag(el, [r.left + 20, r.top + 5], [r.left + 21, r.top + 5])
    expect(selection.selected).toEqual([ENTRY])
    expect(commands.move).not.toHaveBeenCalled()
  })

  it('a suggestion dragged onto the timesheet is accepted', async () => {
    const el = host.querySelector('[data-block-id="proposal:p-1"]')!
    const r = el.getBoundingClientRect()
    const lane = host.querySelector('[role=group][data-lane-id="timesheet"]')!.getBoundingClientRect()
    drag(el, [r.left + 4, r.top + r.height / 2], [r.left + 4, lane.top + lane.height / 2])
    await vi.waitFor(() => expect(commands.accept).toHaveBeenCalledWith(['p-1']))
  })

  it('keyboard: Shift+Enter grabs, arrows move, Enter commits', async () => {
    const el = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => el.focus())
    await userEvent.keyboard('{Shift>}{Enter}{/Shift}{ArrowRight}{Enter}')
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    const [, range] = commands.setRange.mock.calls[0] as unknown as [string, { start: number; end: number }]
    expect(new Date(range.start).toISOString()).toBe('2026-11-02T19:15:00.000Z')
  })
})

describe('project lanes', () => {
  const LANE = 'project:/Users/me/src/acme-api'

  it('opens project details from the header and restores focus on Escape', async () => {
    const header = page.getByRole('button', { name: 'Details for acme-api' })
    const dialog = page.getByRole('dialog', { name: 'acme-api' })
    await userEvent.click(header)
    await expect.element(dialog.getByText('/Users/me/src/acme-api', { exact: true })).toBeVisible()
    await expect.element(dialog.getByText('Activity', { exact: true })).toBeVisible()
    await expect.element(dialog.getByRole('button', { name: 'Copy path' })).toBeVisible()
    await userEvent.keyboard('{Escape}')
    await expect.element(dialog).not.toBeInTheDocument()
    await expect.element(header).toHaveFocus()
  })

  it('reaches the project header with Left Arrow without adding a Tab stop', async () => {
    const first = host.querySelector<HTMLElement>(`[data-lane-id="${LANE}"] [data-kind="span"]`)!
    act(() => first.focus())
    await userEvent.keyboard('{ArrowLeft}')
    const header = page.getByRole('button', { name: 'Details for acme-api' })
    await expect.element(header).toHaveFocus()
    expect((header.element() as HTMLButtonElement).tabIndex).toBe(-1)
    await userEvent.keyboard('{Enter}')
    await expect.element(page.getByRole('dialog', { name: 'acme-api' })).toBeVisible()
    await userEvent.keyboard('{Escape}')
    await expect.element(header).toHaveFocus()
    await userEvent.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(first)
  })

  it('shows the project name with a Claude badge, names the lane as Claude activity and lists its folder', () => {
    const header = host.querySelector<HTMLElement>(`[data-testid="lane-header-${LANE}"]`)!
    expect(header.textContent).toBe('acme-api')
    expect(header.querySelector('[data-badge="claude"]')).not.toBeNull()
    expect(header.title).toBe('/Users/me/src/acme-api')
    const group = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    expect(group.getAttribute('aria-label')).toBe('Claude activity in acme-api')
    expect(host.querySelector('[role=group][data-lane-id="commits"]')).toBeNull()
    expect(host.textContent).not.toContain('Claude:')
  })

  it('draws no commit markers: the span a commit was made in counts it in its hover and name', () => {
    expect(host.querySelector('[data-kind="commit"]')).toBeNull()
    const spans = Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-kind="span"]`))
    // The commit at 15:51 is in the 15:38–15:55 span, not the one before it.
    expect(spans.map((el) => /commit/.test(el.title))).toEqual([false, true, false, false, false])
    expect(spans[1].title.split('\n')[2]).toMatch(/ · 1 turn · 17 min active · 1 commit$/)
    expect(spans[1].getAttribute('aria-label')).toMatch(/, 1 turn, 17 min active, 1 commit, maps to /)
  })

  it('joins by the engine’s idle_threshold, whatever the snap grid', () => {
    const bars = () =>
      Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-kind="span"]`)).map((el) => [el.dataset.blockId, el.title])
    const at15 = bars()
    // The fixture's 15-minute pause (15:23–15:38) is longer than its 10-minute idle_threshold.
    expect(at15).toHaveLength(5)
    render(shown, 60)
    expect(bars()).toEqual(at15)
    render(shown, 5)
    expect(bars()).toEqual(at15)
    render({ ...day, settings: { ...day.settings, idle_threshold: '16m' } }, 5)
    expect(bars()).toHaveLength(4)
  })

  it('joins six short bursts with commits within an hour into one block, with no commit marks', async () => {
    // The screenshots: bursts of a few minutes, a few minutes apart, each with a commit.
    const lane = day.lanes.agents[0]
    const base = lane.blocks.find((b) => b.kind === 'turn')!
    const bursts = [
      ['21:00', '21:04', '21:03'],
      ['21:10', '21:15', '21:14'],
      ['21:22', '21:27', '21:26'],
      ['21:33', '21:38', '21:37'],
      ['21:45', '21:50', '21:49'],
      ['21:55', '22:00', '21:59'],
    ]
    const iso = (hm: string) => `2026-11-02T${hm}:00Z`
    const turns = bursts.map(([s, e], i) => ({ ...base, prompt_id: `b${i}`, start: iso(s), end: iso(e) }))
    const commits = bursts.map(([, , c], i) => ({ repo_id: lane.key, sha: `${i}`.repeat(40), at: iso(c), subject: `burst ${i}` }))
    render({ ...day, lanes: { ...day.lanes, agents: [{ ...lane, blocks: [...lane.blocks, ...turns] }], commits: [...day.lanes.commits, ...commits] } })
    const track = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    const bars = Array.from(track.querySelectorAll<HTMLElement>('[data-kind="span"]')).filter((el) => {
      const r = el.getBoundingClientRect()
      return r.right > xOf('2026-11-02T21:00:00Z') && r.left < xOf('2026-11-02T22:00:00Z')
    })
    expect(bars).toHaveLength(1)
    const [bar] = bars
    const r = bar.getBoundingClientRect()
    expect(r.left).toBeCloseTo(xOf('2026-11-02T21:00:00Z'), 0)
    expect(r.right).toBeCloseTo(xOf('2026-11-02T22:00:00Z'), 0)
    // One bar with one accent edge.
    expect(getComputedStyle(bar).borderLeftWidth).toBe('4px')
    expect(host.querySelectorAll('[data-kind="commit"]')).toHaveLength(0)
    expect(bar.title.split('\n')[2]).toBe('3:00–4:00 pm · 6 turns · 29 min active · 6 commits')
    // "Create entry from this" (the context menu) makes an entry over the whole block with its mapping.
    act(() => bar.focus())
    await userEvent.keyboard('{Shift>}{F10}{/Shift}')
    await userEvent.click(page.getByRole('menuitem', { name: 'Create entry from this' }))
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range, fields] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }, { project_id?: string }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T21:00:00.000Z', '2026-11-02T22:00:00.000Z'])
    expect(fields.project_id).toBe(base.key.project_id)
  })

  it('draws six concurrent worktrees as one full-height bar in a lane of fixed height, with a hover title', async () => {
    const lane = day.lanes.agents[0]
    const turns = Array.from({ length: 6 }, (_, i) => ({
      ...lane.blocks.find((b) => b.kind === 'turn')!,
      session_id: `wt-${i}`,
      prompt_id: `wt-${i}`,
      branch: `wt-${i}`,
      start: `2026-11-02T16:${String(i * 2).padStart(2, '0')}:00Z`,
      end: '2026-11-02T17:30:00Z',
    }))
    const before = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!.getBoundingClientRect().height
    const wts = turns.map((b, i) => ({ key: `dir:/Users/me/src/acme-api/.claude/worktrees/w${i}`, label: '', blocks: [b] }))
    render({ ...day, lanes: { ...day.lanes, agents: [lane, ...wts] } })
    const track = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    const header = host.querySelector<HTMLElement>(`[data-testid="lane-header-${LANE}"]`)!
    const tr = track.getBoundingClientRect()
    expect(tr.height).toBe(before)
    expect(header.getBoundingClientRect().height).toBe(tr.height)
    expect(track.querySelector('[data-kind="turn"]')).toBeNull()
    // The worktrees' turns and the lane's own 16:18–16:51 turn are one bar to 17:30, joined across
    // a 5-minute pause with the lane's 15:38–15:55 turn before them.
    const bars = Array.from(track.querySelectorAll<HTMLElement>('[data-kind="span"]')).filter((el) => {
      const r = el.getBoundingClientRect()
      return r.right > xOf('2026-11-02T16:00:00Z') && r.left < xOf('2026-11-02T17:30:00Z')
    })
    expect(bars).toHaveLength(1)
    const bar = bars[0].getBoundingClientRect()
    expect(bar.left).toBeCloseTo(xOf('2026-11-02T15:38:00Z'), 0)
    expect(bar.right).toBeCloseTo(xOf('2026-11-02T17:30:00Z'), 0)
    expect(bar.height).toBe(track.clientHeight - 6)
    expect(bars[0].getAttribute('aria-roledescription')).toBe('activity')
    expect(bars[0].getAttribute('aria-label')).toMatch(/^Activity in acme-api on feature\/ABC-123, wt-0, .* and wt-5, .*, 8 turns, /)
    expect(bars[0].title.split('\n')).toEqual([
      'acme-api',
      'Branches: feature/ABC-123, wt-0, wt-1, wt-2, wt-3, wt-4, wt-5',
      expect.stringMatching(/–.* · 8 turns · .* active · 1 commit$/),
      expect.stringMatching(/^Maps to /),
    ])
    // It is one keyboard stop, selected as a whole.
    act(() => bars[0].focus())
    await userEvent.keyboard('{Shift>} {/Shift}')
    expect(selection.selected).toEqual([bars[0].dataset.blockId])
  })

  it('an entry made from time two projects shared (split_even) has no project, and opens to choose one', async () => {
    popoverSlot = standIn
    const lane = day.lanes.agents[0]
    const base = lane.blocks.find((b) => b.kind === 'turn')!
    // Another project of the same client: time two clients share would split the row instead.
    const other = { project_id: 'prj-acme-web', billable: false }
    const at = { start: '2026-11-02T22:00:00Z', end: '2026-11-02T23:00:00Z' }
    const pair = (session: string, key = base.key) => [
      { ...base, ...at, session_id: session, prompt_id: session, key },
      { ...base, ...at, kind: 'attention' as const, session_id: session, prompt_id: undefined, key, weight: 0.5 },
    ]
    const wt = { key: 'dir:/Users/me/src/acme-api/.claude/worktrees/w', label: '', blocks: pair('x2', other) }
    render({ ...day, lanes: { ...day.lanes, agents: [{ ...lane, blocks: [...lane.blocks, ...pair('x1')] }, wt] } })
    const shared = Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-kind="span"]`)).find((el) =>
      /split between/.test(el.getAttribute('aria-label') ?? ''),
    )!
    // The new entry reaches the timeline after the create resolves.
    commands.create.mockImplementation(async () => {
      queueMicrotask(() => render({ ...shown, entries: [...shown.entries, { ...shown.entries[0], id: 'new-id', ...at, project_id: undefined, task_id: undefined } as Entry] }))
      return 'new-id'
    })
    act(() => shared.focus())
    await userEvent.keyboard('{Shift>}{F10}{/Shift}')
    await userEvent.click(page.getByRole('menuitem', { name: 'Create entry from this' }))
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range, fields] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }, { project_id?: string }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T22:00:00.000Z', '2026-11-02T23:00:00.000Z'])
    expect(fields.project_id).toBeUndefined()
    // No default project: the new entry's popover opens with its picker focused.
    await expect.element(page.getByRole('dialog')).toBeVisible()
    expect(selection.selected).toEqual(['entry:new-id'])
    await vi.waitFor(() => expect(document.activeElement).toBe(page.getByRole('button', { name: 'Project' }).element()))
    expect(host.querySelector('[data-block-id="entry:new-id"]')!.getAttribute('aria-expanded')).toBe('true')
  })

  it('arrow keys move between spans in time order, with no stops for commits', async () => {
    const blocks = Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-block-id]`))
    expect(blocks.map((el) => el.dataset.kind)).toEqual(['span', 'span', 'span', 'span', 'span'])
    act(() => blocks[0].focus())
    await userEvent.keyboard('{ArrowRight}{ArrowRight}')
    expect(document.activeElement).toBe(host.querySelector(`[data-block-id="${blocks[2].dataset.blockId}"]`))
    await userEvent.keyboard('{ArrowRight}')
    expect(selection.selected).toEqual([blocks[3].dataset.blockId])
  })

  it('draws attention only where no bar covers it, as a lighter full-height band', () => {
    const bandsOf = () => host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!.querySelectorAll<HTMLElement>('[data-testid="attention"]')
    // The fixture's attention all lies under its bars.
    expect(bandsOf()).toHaveLength(0)
    const lane = day.lanes.agents[0]
    const att = lane.blocks.find((b) => b.kind === 'attention')!
    render({ ...day, lanes: { ...day.lanes, agents: [{ ...lane, blocks: [...lane.blocks, { ...att, start: '2026-11-02T22:00:00Z', end: '2026-11-02T22:30:00Z' }] }] } })
    const track = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    const bands = bandsOf()
    expect(bands).toHaveLength(1)
    expect(bands[0].getBoundingClientRect().left).toBeCloseTo(xOf('2026-11-02T22:00:00Z'), 0)
    expect(bands[0].getBoundingClientRect().height).toBe(track.clientHeight - 6)
    expect(bands[0].getAttribute('aria-hidden')).toBe('true')
  })

  it('gives every kind of block a hover title, apart from its accessible name', () => {
    const titleOf = (sel: string) => host.querySelector<HTMLElement>(sel)!.title
    const meeting = host.querySelector<HTMLElement>('[data-kind="meeting"]')!
    expect(meeting.title).toMatch(/^.+\n\d{1,2}:\d{2}( [ap]m)?–\d{1,2}:\d{2} [ap]m$/)
    expect(meeting.title).not.toBe(meeting.getAttribute('aria-label'))
    expect(titleOf('[data-block-id="proposal:p-1"]')).toMatch(/\n\d{1,2}:\d{2}( [ap]m)?–\d{1,2}:\d{2} [ap]m$/)
    expect(titleOf(`[data-block-id="${ENTRY}"]`)).toMatch(/\n\d{1,2}:\d{2}( [ap]m)?–\d{1,2}:\d{2} [ap]m$/)
    expect(titleOf('[data-kind="span"]')).toMatch(/^acme-api\nBranch: feature\/ABC-123\n.* · 1 turn · 20 min active\nMaps to /)
  })
})

describe('agent glyphs (Claude and Codex)', () => {
  // The golden day with a Claude session in acme-api and a Codex session in acme-web at once.
  const overlap: DayModel = scenarios['claude-codex-overlap'].day
  const mixed: DayModel = scenarios['sample:claude-codex-mixed-lane'].day
  const laneOf = (name: string) => host.querySelector<HTMLElement>(`[role=group][aria-label$=" activity in ${name}"]`)!
  const headerOf = (lane: HTMLElement) => host.querySelector<HTMLElement>(`[data-testid="lane-header-${lane.dataset.laneId}"]`)!
  const webDisclosure = () => page.getByRole('button', { name: 'Show Claude and Codex rows for acme-web' })
  const reviewConflicts: DayModel['conflicts'] = mixed.lanes.agents.map((lane) => ({
    id: `${lane.label}-conflict`, kind: 'multitasking', start: '2026-11-03T15:23:00Z', end: '2026-11-03T15:31:00Z',
    session_ids: [lane.blocks.find((b) => b.kind === 'turn')!.session_id], entry_ids: [], proposal_ids: [], occurrence_keys: [], candidates: [],
  }))
  const apiConflicts = reviewConflicts.filter((conflict) => conflict.id !== 'acme-web-conflict')

  it('names each lane after its agent with a header glyph; its spans carry no badge and name no agent', () => {
    now = parseInstant('2026-11-03T18:00:00Z')
    render(overlap)
    const web = laneOf('acme-web')
    const api = laneOf('acme-api')
    expect(web.getAttribute('aria-label')).toBe('Codex activity in acme-web')
    expect(api.getAttribute('aria-label')).toBe('Claude activity in acme-api')
    expect(Array.from(headerOf(web).querySelectorAll('[data-badge]')).map((b) => b.getAttribute('data-badge'))).toEqual(['codex'])
    expect(Array.from(headerOf(api).querySelectorAll('[data-badge]')).map((b) => b.getAttribute('data-badge'))).toEqual(['claude'])

    const spans = [web, api].flatMap((l) => Array.from(l.querySelectorAll<HTMLElement>('[data-kind="span"]')))
    expect(spans.length).toBeGreaterThan(1)
    for (const s of spans) {
      expect(s.getAttribute('aria-roledescription')).toBe('activity')
      expect(s.getAttribute('aria-label')).toMatch(/^Activity in acme-(web|api)/)
      expect(s.innerText).toBe('')
    }
    expect(host.querySelector('[data-agent-badge]')).toBeNull()
  })

  it('uses the same row treatment for every code lane and a distinct one for calendar', () => {
    render(mixed)
    const treatment = (el: Element) => {
      const style = getComputedStyle(el)
      return [style.backgroundColor, style.borderBottomStyle, style.borderBottomColor]
    }
    const code = treatment(laneOf('acme-web'))
    expect(treatment(laneOf('acme-api'))).toEqual(code)
    const calendar = treatment(host.querySelector('[role="group"][data-lane-id="calendar"]')!)
    expect(calendar[0]).not.toBe(code[0])
    expect(calendar[1]).toBe('dashed')
    expect(code[1]).toBe('solid')
  })

  it('gives a lane holding both agents both glyphs and a name with both', () => {
    now = parseInstant('2026-11-03T18:00:00Z')
    render(mixed)
    const web = laneOf('acme-web')
    expect(web.getAttribute('aria-label')).toBe('Claude and Codex activity in acme-web')
    expect(Array.from(headerOf(web).querySelectorAll('[data-badge]')).map((b) => b.getAttribute('data-badge'))).toEqual(['claude', 'codex'])
  })

  it('discloses two aligned rows only on a mixed lane and adds height only while expanded', async () => {
    // Measure the timeline's full footprint, including any margins outside its root.
    host.style.display = 'flow-root'
    const timelineHeight = () => host.getBoundingClientRect().height
    render(overlap)
    expect(host.querySelectorAll('button[aria-controls]')).toHaveLength(0)
    const collapsedHeight = timelineHeight()

    render(mixed)
    const web = laneOf('acme-web')
    const header = headerOf(web)
    const show = page.getByRole('button', { name: 'Show Claude and Codex rows for acme-web' })
    await expect.element(show).toHaveAttribute('aria-expanded', 'false')
    expect(host.querySelectorAll('button[aria-controls]')).toHaveLength(1)
    const labels = document.getElementById(show.element().getAttribute('aria-controls')!)!
    expect(header.contains(labels)).toBe(true)
    expect(labels.hidden).toBe(true)
    expect(timelineHeight()).toBe(collapsedHeight)
    const span = web.querySelector('[data-kind="span"]')!
    const spanHeight = span.getBoundingClientRect().height

    await userEvent.click(show)
    const hide = page.getByRole('button', { name: 'Hide Claude and Codex rows for acme-web' })
    await expect.element(hide).toHaveAttribute('aria-expanded', 'true')
    expect(hide.element().getAttribute('aria-controls')).toBe(labels.id)
    expect(labels.hidden).toBe(false)
    expect(Array.from(labels.children, (el) => el.textContent)).toEqual(['Claude', 'Codex'])
    const extraHeight = labels.getBoundingClientRect().height
    expect(extraHeight).toBeGreaterThan(0)
    expect(timelineHeight()).toBe(collapsedHeight + extraHeight)
    expect(web.getBoundingClientRect().bottom).toBe(header.getBoundingClientRect().bottom)
    expect(span.getBoundingClientRect().height).toBe(spanHeight)

    render({ ...mixed })
    expect(timelineHeight()).toBe(collapsedHeight + extraHeight)
    await userEvent.click(hide)
    await expect.element(show).toHaveAttribute('aria-expanded', 'false')
    expect(labels.hidden).toBe(true)
    expect(timelineHeight()).toBe(collapsedHeight)
  })

  it('keeps the collapsed lane at the original height with a 32px root font', () => {
    const html = document.documentElement
    const fontSize = html.style.fontSize
    try {
      html.style.fontSize = '32px'
      render(overlap)
      const originalHeight = laneOf('acme-web').getBoundingClientRect().height

      render(mixed)
      const web = laneOf('acme-web')
      expect(web.getBoundingClientRect().height).toBe(originalHeight)
      expect(headerOf(web).getBoundingClientRect().height).toBe(originalHeight)
    } finally {
      html.style.fontSize = fontSize
    }
  })

  it('shows agent bars only in visible spans in review mode', async () => {
    render(mixed)
    const show = page.getByRole('button', { name: 'Show Claude and Codex rows for acme-web' })
    const hide = page.getByRole('button', { name: 'Hide Claude and Codex rows for acme-web' })
    await userEvent.click(show)
    const web = laneOf('acme-web')
    const spans = () => web.querySelectorAll('[data-kind="span"]')
    const bars = () => Array.from(web.querySelectorAll('[data-testid="agent-bar"]'))
    expect(spans()).toHaveLength(1)
    expect(bars()).toHaveLength(2)

    filter = reviewFilter
    render(mixed)
    expect(spans()).toHaveLength(0)
    expect(bars()).toHaveLength(0)
    await expect.element(hide).not.toBeInTheDocument()
    await expect.element(show).not.toBeInTheDocument()

    // Shared attribution splits the span inside both turns, so each agent's bar must be clipped.
    const webSource = mixed.lanes.agents.find((lane) => lane.label === 'acme-web')!
    const claude = webSource.blocks.find((b) => b.agent === 'claude')!
    const start = '2026-11-03T15:23:00Z'
    const end = '2026-11-03T15:31:00Z'
    const shared = { ...claude, kind: 'attention' as const, start, end, key: { ...claude.key, project_id: 'prj-acme-api' } }
    render({
      ...mixed,
      lanes: { ...mixed.lanes, agents: mixed.lanes.agents.map((lane) => lane === webSource ? { ...lane, blocks: [...lane.blocks, shared] } : lane) },
      conflicts: [{
        id: 'web-conflict', kind: 'multitasking', start, end,
        session_ids: [claude.session_id], entry_ids: [], proposal_ids: [], occurrence_keys: [], candidates: [],
      }],
    })
    expect(spans()).toHaveLength(1)
    expect(bars()).toHaveLength(2)
    for (const bar of bars()) {
      const rect = bar.getBoundingClientRect()
      expect(rect.left).toBeCloseTo(xOf(start), 0)
      expect(rect.right).toBeCloseTo(xOf(end), 0)
    }
    await expect.element(hide).toHaveAttribute('aria-expanded', 'true')
  })

  it('moves focus without scrolling when a refresh removes the focused agent disclosure in review mode', async () => {
    await page.viewport(1400, 900)
    host.style.paddingBlock = '100vh'
    filter = reviewFilter
    render({ ...mixed, conflicts: reviewConflicts })
    const disclosure = webDisclosure().element() as HTMLButtonElement
    const next = laneOf('acme-api').querySelector('[data-kind="span"]')!
    const scroller = host.querySelector<HTMLElement>('[data-testid="timeline-scroller"]')!
    const headers = host.querySelector('[data-testid="lane-headers"]')!
    act(() => {
      disclosure.focus({ preventScroll: true })
      window.scrollTo(0, window.scrollY + disclosure.getBoundingClientRect().top - 80)
      // Leave the next span partly behind the sticky headers.
      scroller.scrollLeft += next.getBoundingClientRect().left - headers.getBoundingClientRect().right + 5
    })
    expect(document.activeElement).toBe(disclosure)
    const scrollBefore = [window.scrollY, scroller.scrollLeft]

    render({ ...mixed, conflicts: apiConflicts })

    expect(disclosure.isConnected).toBe(false)
    expect(laneOf('acme-web').querySelector('[data-kind="span"]')).toBeNull()
    expect(document.activeElement).toBe(next)
    expect([window.scrollY, scroller.scrollLeft]).toEqual(scrollBefore)
  })

  it('leaves the track in place when a no-op keyboard snap precedes disclosure recovery', async () => {
    await page.viewport(1400, 900)
    const entry = {
      ...day.entries[0], date: mixed.date, start: '2026-11-03T15:15:00Z', end: '2026-11-03T15:45:00Z', project_id: undefined, task_id: undefined,
    }
    const reviewing = { ...mixed, conflicts: reviewConflicts, entries: [entry] }
    filter = reviewFilter
    render(reviewing)
    act(() => host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!.focus())
    await userEvent.keyboard('g')
    expect(commands.snap).toHaveBeenCalledWith([entry.id], 15, expect.anything())

    const disclosure = webDisclosure().element()
    await userEvent.click(webDisclosure())
    expect(document.activeElement).toBe(disclosure)
    const next = laneOf('acme-api').querySelector('[data-kind="span"]')!
    const scroller = host.querySelector<HTMLElement>('[data-testid="timeline-scroller"]')!
    const headers = host.querySelector('[data-testid="lane-headers"]')!
    const edge = headers.getBoundingClientRect().right
    act(() => {
      scroller.scrollLeft += next.getBoundingClientRect().left - edge + 5
    })
    expect(next.getBoundingClientRect().left).toBeLessThan(edge)
    expect(next.getBoundingClientRect().right).toBeGreaterThan(edge)
    const scrollBefore = [window.scrollY, scroller.scrollLeft]

    render({ ...reviewing, conflicts: apiConflicts })

    expect(disclosure.isConnected).toBe(false)
    expect(document.activeElement).toBe(next)
    expect([window.scrollY, scroller.scrollLeft]).toEqual(scrollBefore)
  })

  it('focuses the next surviving lane when a refresh removes the disclosure’s entire lane', async () => {
    await page.viewport(1400, 900)
    zoom = 'day'
    render(mixed)
    const web = laneOf('acme-web')
    const disclosure = webDisclosure().element() as HTMLButtonElement
    const next = laneOf('acme-api').querySelector('[data-kind="span"]')!
    act(() => disclosure.focus())
    expect(document.activeElement).toBe(disclosure)

    render({ ...mixed, lanes: { ...mixed.lanes, agents: mixed.lanes.agents.filter((lane) => lane.label !== 'acme-web') } })

    expect(web.isConnected).toBe(false)
    expect(document.activeElement).toBe(next)
  })

  it('prefers a visible block to an earlier candidate below the viewport', async () => {
    await page.viewport(1400, 900)
    host.style.paddingBlock = '100vh'
    host.style.overflowAnchor = 'none'
    zoom = 'day'
    const base = { ...mixed.proposals[0], confidence: 'low' as const }
    // Same start: the shorter proposal sorts first, but is packed into the lower row.
    const short = { ...base, id: 'short' }
    const long = { ...base, id: 'long', end: '2026-11-03T15:45:00Z' }
    const reviewing = {
      ...mixed,
      lanes: { ...mixed.lanes, agents: mixed.lanes.agents.filter((lane) => lane.label === 'acme-web') },
      proposals: [short, long],
      conflicts: reviewConflicts,
    }
    filter = reviewFilter
    render(reviewing)
    const disclosure = webDisclosure().element() as HTMLButtonElement
    const below = host.querySelector('[data-block-id="proposal:short"]')!
    const visible = host.querySelector('[data-block-id="proposal:long"]')!
    const viewportBottom = document.documentElement.clientHeight
    act(() => {
      disclosure.focus({ preventScroll: true })
      const fold = (visible.getBoundingClientRect().top + below.getBoundingClientRect().top) / 2
      window.scrollTo(0, window.scrollY + fold - viewportBottom)
    })
    expect(below.getBoundingClientRect().top).toBeGreaterThan(viewportBottom)
    expect(visible.getBoundingClientRect().top).toBeLessThan(viewportBottom)
    expect(document.activeElement).toBe(disclosure)
    const scrollBefore = window.scrollY

    render({ ...reviewing, conflicts: [] })

    expect(disclosure.isConnected).toBe(false)
    expect(document.activeElement).toBe(visible)
    expect(window.scrollY).toBe(scrollBefore)
  })

  it('keeps expanded bars hidden from assistive technology and out of focus and pointer navigation', async () => {
    render(mixed)
    await userEvent.click(page.getByRole('button', { name: 'Show Claude and Codex rows for acme-web' }))
    const web = laneOf('acme-web')
    const bars = Array.from(web.querySelectorAll<HTMLElement>('[data-testid="agent-bar"]'))
    expect(bars).toHaveLength(2)
    for (const bar of bars) {
      expect(bar.getAttribute('aria-hidden')).toBe('true')
      expect(bar.tabIndex).toBe(-1)
      expect(bar.innerText).toBe('')
      expect(getComputedStyle(bar).pointerEvents).toBe('none')
    }
    const span = web.querySelector<HTMLElement>('[data-kind="span"]')!
    act(() => span.focus())
    await userEvent.keyboard('{ArrowDown}')
    expect(laneOf('acme-api').contains(document.activeElement)).toBe(true)
    await userEvent.keyboard('{ArrowUp}')
    expect(document.activeElement).toBe(span)

    const r = bars[0].getBoundingClientRect()
    pointer('pointerdown', bars[0].parentElement!, r.x, r.y)
    pointer('pointermove', tracks(), r.x + 30, r.y + 40)
    expect(host.querySelector('[data-testid="marquee"]')).toBeNull()
    pointer('pointerup', tracks(), r.x + 30, r.y + 40)
  })
})

describe('block labels and status indicators', () => {
  // The sample day plus an entry that needs a project and a span with a capped turn, so every kind
  // and state of block is on the track: meetings (one not counted), spans, suggestions, entries,
  // a gap mark, gaps and conflicts.
  const NEEDS = 'entry:needs-project'
  function richDay(): DayModel {
    const e = day.entries[0]
    const needs = { ...e, id: 'needs-project', project_id: undefined, task_id: undefined, start: '2026-11-02T21:00:00Z', end: '2026-11-02T21:30:00Z' }
    const agents = day.lanes.agents.map((l, i) => (i === 0 ? { ...l, blocks: l.blocks.map((b) => (b.kind === 'turn' ? { ...b, capped: true } : b)) } : l))
    // A declined 8-minute meeting: a few pixels wide at 24 h, narrower than the strike's 4px insets.
    const m = day.lanes.calendar.find((x) => !x.counted)!
    const sliver = { ...m, occurrence_key: `${m.occurrence_key}-sliver`, title: 'Sliver', start: '2026-11-02T23:30:00Z', end: '2026-11-02T23:38:00Z' }
    return { ...day, entries: [...day.entries, needs], lanes: { ...day.lanes, agents, calendar: [...day.lanes.calendar, sliver] } }
  }
  const blocks = () => Array.from(host.querySelectorAll<HTMLElement>('[data-block-id]'))
  const block = (sel: string) => host.querySelector<HTMLElement>(sel)!

  beforeEach(() => {
    zoom = 'day'
    render(richDay())
  })

  it('labels suggestions with a single client and gives every block an accessible name', () => {
    const kinds = new Set(blocks().map((b) => b.dataset.kind))
    expect([...kinds].sort()).toEqual(['entry', 'gap', 'gapmark', 'meeting', 'proposal', 'span'])
    const labels: Record<string, string> = {
      [ENTRY]: 'Acme Corp',
      'proposal:p-1': 'Acme Corp',
      'proposal:p-2': 'Internal',
      'proposal:p-3': 'Acme Corp',
      'proposal:p-4': 'Acme Corp',
      'proposal:p-5': 'No client',
    }
    for (const b of blocks()) {
      expect(b.innerText, b.dataset.blockId).toBe(labels[b.dataset.blockId!] ?? '')
      expect(b.getAttribute('aria-label'), b.dataset.blockId).toMatch(/\w/)
      expect(b.getAttribute('aria-roledescription'), b.dataset.blockId).toMatch(/\w/)
    }
    // Suggestions have no inline accept or dismiss buttons: A, the context menu and the panel do it.
    expect(host.querySelectorAll('[data-kind="proposal"] button, [data-kind="proposal"] [role=button]')).toHaveLength(0)
    // Without text, a conflict is still marked by an outline, a hatch and an icon, not colour alone.
    const conflicted = blocks().filter((b) => b.dataset.conflict !== undefined)
    expect(conflicted.length).toBeGreaterThan(0)
    for (const b of conflicted) {
      expect(getComputedStyle(b).outlineStyle).toBe('solid')
      expect(b.querySelector('.tl-conflict-hatch')).not.toBeNull()
      expect(b.querySelector('[data-testid="conflict-icon"]')).not.toBeNull()
      expect(b.getAttribute('aria-label')).toMatch(/has (a|\d+) conflicts?/)
    }
  })

  it('draws an entry that needs a project with a dashed border and a question mark', () => {
    const needs = block(`[data-block-id="${NEEDS}"]`)
    expect(needs.dataset.variant).toBe('needs-project')
    const border = needs.querySelector<HTMLElement>('[data-testid="needs-project-border"]')!
    expect(getComputedStyle(border).borderStyle).toBe('dashed')
    expect(border.getBoundingClientRect().width).toBe(needs.getBoundingClientRect().width)
    expect(needs.querySelector('[data-testid="needs-project-icon"]')).not.toBeNull()
    // The dashed border is drawn over the block, not as its border, so the resize edges still reach
    // the block's outer pixels.
    const end = needs.querySelector<HTMLElement>('[data-edge="end"]')!.getBoundingClientRect()
    expect(end.right).toBe(needs.getBoundingClientRect().right)
    const other = block(`[data-block-id="${ENTRY}"]`)
    expect(other.querySelector('[data-testid="needs-project-border"]')).toBeNull()
    expect(other.querySelector('[data-testid="needs-project-icon"]')).toBeNull()
  })

  it('gives a marked gap its kind’s icon and a capped span its timer icon', () => {
    const mark = block('[data-kind="gapmark"]')
    expect(mark.dataset.variant).toBe('break')
    // The break's coffee cup, as on the gap popover's Break button.
    const coffee = document.createElement('div')
    coffee.innerHTML = renderToStaticMarkup(<CoffeeIcon />)
    expect(mark.querySelector('[data-testid="gap-mark-icon"]')!.innerHTML).toBe(coffee.firstElementChild!.innerHTML)
    expect(block('[data-kind="span"][data-variant="capped"]').querySelector('[data-testid="capped-icon"]')).not.toBeNull()
  })

  it('shows a moving or resized block’s times in a readout above it, only while the gesture lasts', async () => {
    const readout = () => host.querySelector<HTMLElement>('[data-testid="time-readout"]')
    const el = block(`[data-block-id="${ENTRY}"]`)
    expect(readout()).toBeNull()
    // Pointer move: 1:00–2:00 pm dragged by an hour.
    const r = el.getBoundingClientRect()
    const y = r.top + r.height / 2
    pointer('pointerdown', el, r.left + r.width / 2, y)
    for (let i = 1; i <= 8; i++) pointer('pointermove', tracks(), r.left + r.width / 2 + ((xOf('2026-11-02T20:30:00Z') - r.left - r.width / 2) * i) / 8, y)
    expect(readout()!.textContent).toBe('2:00–3:00 pm')
    expect(el.innerText).toBe('Acme Corp')
    const rr = readout()!.getBoundingClientRect()
    const er = el.getBoundingClientRect()
    expect(rr.bottom).toBeLessThanOrEqual(er.top)
    expect(rr.left).toBeCloseTo(er.left, 0)
    pointer('pointerup', tracks(), xOf('2026-11-02T20:30:00Z'), y)
    await vi.waitFor(() => expect(commands.move).toHaveBeenCalled())
    expect(readout()).toBeNull()
    // Resize by the end edge.
    const edge = el.querySelector('[data-edge="end"]')!
    const er2 = edge.getBoundingClientRect()
    pointer('pointerdown', edge, er2.left + 2, y)
    for (let i = 1; i <= 8; i++) pointer('pointermove', tracks(), er2.left + 2 + ((xOf('2026-11-02T20:30:00Z') - er2.left - 2) * i) / 8, y)
    expect(readout()!.textContent).toBe('1:00–2:30 pm')
    pointer('pointerup', tracks(), xOf('2026-11-02T20:30:00Z'), y)
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    expect(readout()).toBeNull()
    // Two selected entries moving together: their count and the range they span together.
    const needs = block(`[data-block-id="${NEEDS}"]`)
    selection = selectionReducer(selection, { type: 'set', ids: [ENTRY, NEEDS] })
    render()
    const r3 = el.getBoundingClientRect()
    pointer('pointerdown', el, r3.left + r3.width / 2, y)
    for (let i = 1; i <= 8; i++) pointer('pointermove', tracks(), r3.left + r3.width / 2 + ((xOf('2026-11-02T20:30:00Z') - r3.left - r3.width / 2) * i) / 8, y)
    expect(readout()!.textContent).toBe('2 entries · 2:00–4:30 pm')
    expect(readout()!.getBoundingClientRect().left).toBeCloseTo(el.getBoundingClientRect().left, 0)
    expect(needs.innerText).toBe('')
    pointer('pointerup', tracks(), xOf('2026-11-02T20:30:00Z'), y)
    await vi.waitFor(() => expect(commands.move).toHaveBeenCalledTimes(2))
    expect(readout()).toBeNull()
    // A keyboard grab and an arrow.
    act(() => el.focus())
    await userEvent.keyboard('{Shift>}{Enter}{/Shift}')
    await userEvent.keyboard('{ArrowRight}')
    expect(readout()!.textContent).toBe('1:15–2:15 pm')
    await userEvent.keyboard('{Escape}')
    expect(readout()).toBeNull()
  })

  it('strikes a meeting that does not count through with a drawn line, not text decoration', () => {
    const meetings = blocks().filter((b) => b.dataset.kind === 'meeting')
    const muted = meetings.filter((b) => /not counted/.test(b.getAttribute('aria-label')!))
    expect(muted.length).toBeGreaterThan(0)
    const sliver = muted.find((b) => b.getAttribute('aria-label')!.startsWith('Meeting: Sliver,'))!
    // Its padding keeps it 14px wide; without it, it is as narrow as its 2 minutes.
    sliver.style.padding = '0'
    expect(sliver.getBoundingClientRect().width).toBeLessThan(8)
    for (const m of muted) {
      expect(m.classList).toContain('tl-strike')
      const line = getComputedStyle(m, '::after')
      // Drawn on every muted meeting, the narrowest too: a line inside it, wider than nothing.
      expect(parseFloat(line.width), m.getAttribute('aria-label')!).toBeGreaterThan(0)
      expect(parseFloat(line.width)).toBeLessThan(m.getBoundingClientRect().width)
      // A border, not a background, so forced-colors (high contrast) mode keeps it.
      expect(line.borderTopStyle).toBe('solid')
      expect(parseFloat(line.borderTopWidth)).toBeGreaterThanOrEqual(1)
      expect(getComputedStyle(m).textDecorationLine).toBe('none')
    }
    for (const m of meetings.filter((b) => !muted.includes(b))) expect(getComputedStyle(m, '::after').content).toBe('none')
  })
})

describe('horizontal scroll', () => {
  // The fixture day is in Chicago (CST, UTC-6): 8 am is 14:00Z and 5 pm is 23:00Z. At 8 am–5 pm
  // the workday fills the visible track less a 48 px margin at each end (twice the 24 px
  // auto-scroll zones), and the day opens with 8 am 48 px inside the left edge.
  const MARGIN = 48
  const scroller = () => host.querySelector<HTMLElement>('[data-testid="timeline-scroller"]')!
  /** The part of the track in sight, in client x: right of the lane headers. */
  const visible = () => ({
    left: host.querySelector<HTMLElement>('[data-testid="lane-headers"]')!.getBoundingClientRect().right,
    right: scroller().getBoundingClientRect().left + scroller().clientWidth,
  })
  const timesheet = () => host.querySelector<HTMLElement>('[role=group][data-lane-id="timesheet"]')!
  const midY = (el: Element) => {
    const r = el.getBoundingClientRect()
    return r.top + r.height / 2
  }
  /** The instant at client x. */
  const timeAtX = (x: number) => {
    const el = tracks()
    const r = el.getBoundingClientRect()
    const s = Number(el.dataset.viewStart)
    return s + ((x - r.left) / r.width) * (Number(el.dataset.viewEnd) - s)
  }
  /** Scrolls so `iso` is at the visible track's left edge. */
  const scrollTo = (iso: string) => act(() => void (scroller().scrollLeft += xOf(iso) - visible().left))
  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
  const created = () => {
    const [range] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }]
    return [range.start, range.end].map((t) => new Date(t).toISOString())
  }
  /** Renders afresh (a new day view opens where openingScroll says). */
  const remount = (d: DayModel) => {
    act(() => root.unmount())
    root = createRoot(host)
    render(d)
  }
  const late = { ...day.entries[0], id: 'late', start: '2026-11-03T03:00:00Z', end: '2026-11-03T04:00:00Z' } // 9–10 pm
  // A viewport wider than the host, so the whole timeline is on screen (what is in sight is
  // clipped to the viewport); and focus in an earlier test can leave the page scrolled.
  beforeEach(async () => {
    await page.viewport(1400, 900)
    window.scrollTo(0, 0)
  })

  it('opens at 8 am, with 8 am–5 pm filling the visible track (less its margins) and an hour label every hour', () => {
    const v = visible()
    expect(Math.abs(xOf('2026-11-02T14:00:00Z') - (v.left + MARGIN))).toBeLessThan(1)
    expect(Math.abs(xOf('2026-11-02T23:00:00Z') - (v.right - MARGIN))).toBeLessThan(1)
    expect(scroller().scrollWidth).toBeGreaterThan(scroller().clientWidth * 2)
    expect(Array.from(host.querySelectorAll('[data-hour]')).map((e) => e.textContent)).toHaveLength(24)
    // The 8 am label shows whole, right of the corner that masks labels scrolled past.
    const label = host.querySelector('[data-hour="8 am"]')!.getBoundingClientRect()
    expect(label.left).toBeGreaterThanOrEqual(v.left)
  })

  it('opens on today with now in sight when now is outside 8 am–5 pm', () => {
    now = parseInstant('2026-11-03T02:30:00Z') // 8:30 pm: near the right edge
    remount(day)
    expect(Math.abs(xOf('2026-11-03T02:30:00Z') - (visible().right - MARGIN))).toBeLessThan(1)
    now = parseInstant('2026-11-02T12:00:00Z') // 6 am: near the left edge
    remount(day)
    expect(Math.abs(xOf('2026-11-02T12:00:00Z') - (visible().left + MARGIN))).toBeLessThan(1)
  })

  it('opens on another day at its first block when none falls in 8 am–5 pm', () => {
    now = parseInstant('2026-11-05T16:30:00Z') // another day
    const early = { ...late, id: 'early', start: '2026-11-02T12:00:00Z', end: '2026-11-02T13:00:00Z' } // 6–7 am
    const quiet = { ...day, lanes: { ...day.lanes, calendar: [], agents: [], commits: [] }, proposals: [], conflicts: [], gaps: [], gap_marks: [], entries: [late, early] }
    remount(quiet)
    expect(Math.abs(xOf(early.start) - (visible().left + MARGIN))).toBeLessThan(1)
    // With a block in the workday it opens at 8 am, whatever else the day holds.
    remount({ ...quiet, entries: [...day.entries, late, early] })
    expect(Math.abs(xOf('2026-11-02T14:00:00Z') - (visible().left + MARGIN))).toBeLessThan(1)
  })

  const after = () => host.querySelector<HTMLElement>('[data-testid="offscreen-after"]')
  const before = () => host.querySelector<HTMLElement>('[data-testid="offscreen-before"]')

  it('counts the blocks out of sight at each end from the first paint, and a press on the count scrolls there', () => {
    // A fresh day view: the counts are right before any scroll event.
    remount({ ...day, entries: [...day.entries, late] })
    expect(after()?.textContent).toBe('1 ›')
    expect(after()?.getAttribute('aria-hidden')).toBe('true')
    expect(before()).toBeNull()
    // Clear of the 5 pm label.
    expect(after()!.getBoundingClientRect().left).toBeGreaterThan(host.querySelector('[data-hour="5 pm"]')!.getBoundingClientRect().right)
    act(() => after()!.click())
    const r = host.querySelector('[data-block-id="entry:late"]')!.getBoundingClientRect()
    expect(r.left).toBeGreaterThanOrEqual(visible().left)
    expect(r.right).toBeLessThanOrEqual(visible().right)
    expect(after()).toBeNull()
    expect(Number(before()?.textContent?.slice(2))).toBeGreaterThan(0)
  })

  it('does not count a block that reaches into sight at the left edge', () => {
    const entry = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    scrollTo('2026-11-02T19:37:00Z') // 1:37 pm: the 1–2 pm entry overlaps the left edge
    act(() => void scroller().dispatchEvent(new Event('scroll')))
    expect(entry.getBoundingClientRect().left).toBeLessThan(visible().left)
    expect(entry.getBoundingClientRect().right).toBeGreaterThan(visible().left)
    // Every block (gaps aside) wholly left of the edge, and no other.
    const left = visible().left
    const wholly = Array.from(host.querySelectorAll<HTMLElement>('[data-block-id]')).filter(
      (el) => el.dataset.kind !== 'gap' && el.getBoundingClientRect().right <= left + 0.5,
    )
    expect(wholly.length).toBeGreaterThan(0)
    expect(before()?.textContent).toBe(`‹ ${wholly.length}`)
  })

  it('a press on a count leaves focus, and a keyboard grab, where they were', async () => {
    render({ ...day, entries: [...day.entries, late] })
    const entry = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => entry.focus())
    await userEvent.keyboard('{Shift>}{Enter}{/Shift}')
    expect(entry.getAttribute('aria-label')).toMatch(/grabbed/)
    await userEvent.click(after()!)
    expect(document.activeElement).toBe(entry)
    expect(entry.getAttribute('aria-label')).toMatch(/grabbed/)
    await userEvent.keyboard('{Escape}')
  })

  it('keeps the lane headers in place, on top, while the axis and tracks scroll under them', () => {
    const header = host.querySelector<HTMLElement>('[data-testid="lane-header-timesheet"]')!
    const at = header.getBoundingClientRect().left
    // Scroll the fixture entry (1–2 pm) under the headers.
    const entry = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => void (scroller().scrollLeft += entry.getBoundingClientRect().left - (at + 20)))
    expect(header.getBoundingClientRect().left).toBe(at)
    expect(entry.getBoundingClientRect().left).toBeLessThan(at + 30)
    expect(header.contains(document.elementFromPoint(at + 40, midY(entry)))).toBe(true)
    // The axis moved with the tracks: each label is centred on its hour.
    const label = host.querySelector('[data-hour="3 pm"]')!.getBoundingClientRect()
    expect(label.left + label.width / 2).toBeCloseTo(xOf('2026-11-02T21:00:00Z'), 0)
    act(() => void (scroller().scrollLeft = scroller().scrollWidth))
    expect(header.getBoundingClientRect().left).toBe(at)
    expect(xOf(day.end)).toBeCloseTo(visible().right, 0)
  })

  it('keeps the time at the left edge when the width changes', async () => {
    scrollTo('2026-11-02T17:00:00Z') // 11 am
    const before = scroller().scrollWidth
    host.style.width = '900px'
    await vi.waitFor(() => expect(scroller().scrollWidth).not.toBe(before))
    await vi.waitFor(() => expect(Math.abs(timeAtX(visible().left) - parseInstant('2026-11-02T17:00:00Z'))).toBeLessThan(60_000))
  })

  it('creates from a drag after scrolling, at the times under the pointer', async () => {
    scrollTo('2026-11-03T00:00:00Z') // 6 pm at the left edge
    const y = midY(timesheet())
    drag(timesheet(), [xOf('2026-11-03T01:10:00Z'), y], [xOf('2026-11-03T01:40:00Z'), y])
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    expect(created()).toEqual(['2026-11-03T01:00:00.000Z', '2026-11-03T01:45:00.000Z'])
  })

  it('does not scroll when a drag ends at 5 pm and is held there', async () => {
    const y = midY(timesheet())
    const before = scroller().scrollLeft
    pointer('pointerdown', timesheet(), xOf('2026-11-02T22:05:00Z'), y)
    pointer('pointermove', tracks(), xOf('2026-11-02T22:30:00Z'), y)
    pointer('pointermove', tracks(), xOf('2026-11-02T23:00:00Z'), y)
    await sleep(600)
    expect(scroller().scrollLeft).toBe(before)
    pointer('pointerup', tracks(), xOf('2026-11-02T23:00:00Z'), y)
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    expect(created()).toEqual(['2026-11-02T22:00:00.000Z', '2026-11-02T23:00:00.000Z'])
  })

  it('does not scroll for a drag that starts in an edge zone and stays there', async () => {
    const y = midY(timesheet())
    const before = scroller().scrollLeft
    const x = visible().right - 4
    pointer('pointerdown', timesheet(), x, y)
    pointer('pointermove', tracks(), x - 12, y)
    pointer('pointermove', tracks(), x - 2, y)
    await sleep(600)
    expect(scroller().scrollLeft).toBe(before)
    pointer('pointerup', tracks(), x - 2, y)
  })

  it('scrolls while a drag is held at the right edge, and the preview follows each frame', async () => {
    const y = midY(timesheet())
    const sc = scroller()
    const before = sc.scrollLeft
    const edge = visible().right - 2
    const preview = () => host.querySelector('[data-testid="create-preview"]')?.textContent
    pointer('pointerdown', timesheet(), xOf('2026-11-02T22:10:00Z'), y)
    pointer('pointermove', tracks(), xOf('2026-11-02T22:40:00Z'), y)
    pointer('pointermove', tracks(), edge, y)
    // Not at once: the zone arms after about 250 ms.
    await sleep(100)
    expect(sc.scrollLeft).toBe(before)
    await vi.waitFor(() => expect(sc.scrollLeft).toBeGreaterThan(before + 100), { timeout: 3000 })
    const seen = preview()
    expect(seen).toMatch(/^4:00/)
    // The pointer has not moved, but the preview runs on with the scroll.
    await vi.waitFor(() => expect(preview()).not.toBe(seen), { timeout: 3000 })
    pointer('pointerup', tracks(), edge, y)
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [start, end] = created()
    expect(start).toBe('2026-11-02T22:00:00.000Z')
    expect(Date.parse(end)).toBeGreaterThan(parseInstant('2026-11-02T23:30:00Z'))
    expect(Math.abs(xOf(end) - edge)).toBeLessThan(40)
  })

  it('a new press that starts in an edge zone does not inherit the last press\'s arming', async () => {
    const y = midY(timesheet())
    const sc = scroller()
    const edge = visible().right - 2
    // First press: armed (outside, then in the zone), released at once.
    pointer('pointerdown', timesheet(), xOf('2026-11-02T22:10:00Z'), y)
    pointer('pointermove', tracks(), xOf('2026-11-02T22:40:00Z'), y)
    pointer('pointermove', tracks(), edge, y)
    pointer('pointerup', tracks(), edge, y)
    const at = sc.scrollLeft
    // Second press, in the zone from the start.
    pointer('pointerdown', timesheet(), edge, y)
    pointer('pointermove', tracks(), edge - 10, y)
    pointer('pointermove', tracks(), edge, y)
    await sleep(600)
    expect(sc.scrollLeft).toBe(at)
    pointer('pointerup', tracks(), edge, y)
  })

  it('leaving an edge zone restarts its dwell', async () => {
    // A controlled clock for the dwell (performance.now): real frames, fake time.
    let clock = 1_000_000
    const spy = vi.spyOn(performance, 'now').mockImplementation(() => clock)
    try {
      const y = midY(timesheet())
      const sc = scroller()
      const at = sc.scrollLeft
      const edge = visible().right - 2
      pointer('pointerdown', timesheet(), xOf('2026-11-02T22:10:00Z'), y)
      pointer('pointermove', tracks(), xOf('2026-11-02T22:40:00Z'), y)
      pointer('pointermove', tracks(), edge, y) // in the zone at t
      clock += 150
      pointer('pointermove', tracks(), xOf('2026-11-02T22:40:00Z'), y) // out at t + 150
      pointer('pointermove', tracks(), edge, y) // back in at t + 150
      clock += 150 // t + 300: 300 ms since the first entry, but only 150 since this one
      await sleep(150)
      expect(sc.scrollLeft).toBe(at)
      clock += 150 // 300 ms since this entry
      await vi.waitFor(() => expect(sc.scrollLeft).toBeGreaterThan(at))
      pointer('pointerup', tracks(), edge, y)
    } finally {
      spy.mockRestore()
    }
  })

  it('scrolls while a drag is held at the left edge', async () => {
    const y = midY(timesheet())
    const sc = scroller()
    const before = sc.scrollLeft
    const edge = visible().left + 2
    pointer('pointerdown', timesheet(), xOf('2026-11-02T17:10:00Z'), y) // 11:10 am
    pointer('pointermove', tracks(), xOf('2026-11-02T16:00:00Z'), y)
    pointer('pointermove', tracks(), edge, y)
    await vi.waitFor(() => expect(sc.scrollLeft).toBeLessThan(before - 100), { timeout: 3000 })
    pointer('pointerup', tracks(), edge, y)
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [start, end] = created()
    expect(Date.parse(start)).toBeLessThan(parseInstant('2026-11-02T13:30:00Z')) // before 7:30 am
    expect(end).toBe('2026-11-02T17:15:00.000Z')
  })

  it('a click on a block at the edge selects it without scrolling', () => {
    const entry = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    // Only the entry's first 20 px show, at the right edge.
    act(() => void (scroller().scrollLeft += entry.getBoundingClientRect().left - (visible().right - 20)))
    const before = scroller().scrollLeft
    const x = visible().right - 10
    drag(entry, [x, midY(entry)], [x, midY(entry)])
    expect(selection.selected).toEqual([ENTRY])
    expect(document.activeElement).toBe(entry)
    expect(scroller().scrollLeft).toBe(before)
  })

  it('scrolls a block reached with the arrow keys into view', async () => {
    render({ ...day, entries: [...day.entries, late] })
    const el = () => host.querySelector<HTMLElement>('[data-block-id="entry:late"]')!
    expect(el().getBoundingClientRect().left).toBeGreaterThan(visible().right)
    act(() => host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!.focus())
    for (let i = 0; i < 6 && document.activeElement !== el(); i++) await userEvent.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(el())
    const r = el().getBoundingClientRect()
    expect(r.left).toBeGreaterThanOrEqual(visible().left)
    expect(r.right).toBeLessThanOrEqual(visible().right)
  })

  it('does not pull the track back when the focused block changes by itself', async () => {
    // Focus a block from the keyboard, scroll elsewhere, then let its range change (a live span
    // growing, an edit from the CLI): the track stays where the user put it.
    const entry = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => entry.focus())
    await userEvent.keyboard('{Shift>} {/Shift}') // keyboard input: selects it
    expect(document.activeElement).toBe(entry)
    scrollTo('2026-11-03T01:00:00Z') // 7 pm
    const at = scroller().scrollLeft
    const moved = day.entries.map((e) => (`entry:${e.id}` === ENTRY ? { ...e, start: '2026-11-02T18:30:00Z', end: '2026-11-02T20:00:00Z', version: e.version + 1 } : e))
    render({ ...day, entries: moved })
    expect(entry.getAttribute('aria-label')).toMatch(/12:30–2:00 pm/)
    expect(document.activeElement).toBe(entry)
    expect(scroller().scrollLeft).toBe(at)
  })

  it('follows a grabbed entry moved with the arrow keys past the edge', async () => {
    const half = { ...day.entries[0], id: 'half', start: '2026-11-02T22:30:00Z', end: '2026-11-02T23:00:00Z' } // 4:30–5 pm
    render({ ...day, entries: [...day.entries, half] })
    const el = host.querySelector<HTMLElement>('[data-block-id="entry:half"]')!
    act(() => el.focus())
    await userEvent.keyboard('{Shift>}{Enter}{/Shift}')
    for (let i = 0; i < 8; i++) await userEvent.keyboard('{ArrowRight}') // to 6:30–7 pm
    expect(el.getAttribute('aria-label')).toMatch(/grabbed/)
    const r = el.getBoundingClientRect()
    expect(r.left).toBeGreaterThanOrEqual(visible().left)
    expect(r.right).toBeLessThanOrEqual(visible().right)
    await userEvent.keyboard('{Escape}')
  })

  it('S after a scroll splits at the time now under the pointer', async () => {
    const entry = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => entry.focus())
    // Hover at 1:15 pm, then scroll half an hour later without moving the pointer: 1:45 pm is under it.
    const x = xOf('2026-11-02T19:15:00Z')
    pointer('pointermove', tracks(), x, midY(entry))
    const step = xOf('2026-11-02T19:45:00Z') - x
    act(() => void (scroller().scrollLeft += step))
    await vi.waitFor(() => expect(Math.abs(xOf('2026-11-02T19:45:00Z') - x)).toBeLessThan(1))
    await sleep(50) // the scroll event
    await userEvent.keyboard('s')
    await vi.waitFor(() => expect(commands.split).toHaveBeenCalled())
    const [, at] = commands.split.mock.calls[0] as unknown as [string, number]
    expect(new Date(at).toISOString()).toBe('2026-11-02T19:45:00.000Z')
  })

  it('fits the whole day at 24 h with nothing to scroll and no minimum lost, and opens at 8 am again on return', () => {
    zoom = 'day'
    render()
    expect(scroller().scrollWidth).toBeLessThanOrEqual(scroller().clientWidth)
    expect(xOf(day.start)).toBeCloseTo(visible().left, 0)
    expect(xOf(day.end)).toBeCloseTo(visible().right, 0)
    expect(host.querySelector('[data-testid="offscreen-after"]')).toBeNull()
    zoom = 'work'
    render()
    expect(Math.abs(xOf('2026-11-02T14:00:00Z') - (visible().left + MARGIN))).toBeLessThan(1)
  })

  it('at 24 h in a narrow container keeps the day legible and scrolls it itself', () => {
    host.style.width = '500px'
    zoom = 'day'
    remount(day)
    expect(host.querySelector<HTMLElement>('[data-testid="timeline"]')!.getBoundingClientRect().width).toBeLessThanOrEqual(500)
    // The track keeps its 35rem minimum, in the timeline's own scroller, under sticky lane names.
    expect(tracks().getBoundingClientRect().width).toBeCloseTo(35 * 16, 0)
    expect(scroller().scrollWidth).toBeGreaterThan(scroller().clientWidth)
    const header = host.querySelector<HTMLElement>('[data-testid="lane-header-timesheet"]')!
    const at = header.getBoundingClientRect().left
    act(() => void (scroller().scrollLeft = scroller().scrollWidth))
    expect(header.getBoundingClientRect().left).toBe(at)
    expect(xOf(day.end)).toBeCloseTo(visible().right, 0)
  })

  it('fits a narrow container without a second scroller around it', () => {
    host.style.width = '600px'
    remount(day)
    expect(host.querySelector<HTMLElement>('[data-testid="timeline"]')!.getBoundingClientRect().width).toBeLessThanOrEqual(600)
    // 5 pm is just inside the visible right edge, so the right auto-scroll zone can be reached.
    expect(Math.abs(xOf('2026-11-02T23:00:00Z') - (visible().right - MARGIN))).toBeLessThan(1)
  })
})

describe('block popover', () => {
  const entryEl = () => host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
  const dialog = () => document.querySelector<HTMLElement>('[data-testid="block-popover"]')
  const scroller = () => host.querySelector<HTMLElement>('[data-testid="timeline-scroller"]')!
  const visibleRight = () => scroller().getBoundingClientRect().left + scroller().clientWidth
  const scrollPosition = () => [scroller().scrollLeft, window.scrollX, window.scrollY]
  const staysOpenInPlace = async (before: number[]) => {
    await expect.element(page.getByRole('dialog')).toBeVisible()
    const opened = dialog()
    await new Promise((resolve) => setTimeout(resolve, 500))
    expect(dialog()).toBe(opened)
    expect(scrollPosition()).toEqual(before)
  }
  const midY = (el: Element) => {
    const r = el.getBoundingClientRect()
    return r.top + r.height / 2
  }
  /** A press without movement on a block. */
  const press = (el: Element, init: PointerEventInit = {}) => {
    const r = el.getBoundingClientRect()
    drag(el, [r.left + 10, midY(el)], [r.left + 10, midY(el)], init)
  }
  const live = () => Array.from(document.querySelectorAll('[aria-live]'), (n) => n.textContent ?? '').join(' | ')
  const later = { ...day.entries[0], id: 'later', start: '2026-11-02T21:00:00Z', end: '2026-11-02T22:00:00Z' } // 3–4 pm

  beforeEach(async () => {
    popoverSlot = standIn
    await page.viewport(1400, 900)
    window.scrollTo(0, 0)
    render(day)
  })

  it('a click opens the block’s popover, named by its heading, which takes focus', async () => {
    expect(entryEl().getAttribute('aria-haspopup')).toBe('dialog')
    expect(entryEl().getAttribute('aria-expanded')).toBe('false')
    press(entryEl())
    await expect.element(page.getByRole('dialog')).toBeVisible()
    expect(selection.selected).toEqual([ENTRY])
    expect(entryEl().getAttribute('aria-expanded')).toBe('true')
    await expect.element(page.getByRole('dialog')).toHaveAccessibleName(entryEl().getAttribute('aria-label')!)
    await vi.waitFor(() => expect(document.activeElement).toBe(dialog()!.querySelector('h2')))
    // Below the block, not over it.
    expect(dialog()!.closest('[data-block-popover]')!.getBoundingClientRect().top).toBeGreaterThanOrEqual(entryEl().getBoundingClientRect().bottom)
  })

  it('a drag, a resize, a marquee or a Shift-click never opens it', async () => {
    press(entryEl())
    await expect.element(page.getByRole('dialog')).toBeVisible()
    const r = entryEl().getBoundingClientRect()
    drag(entryEl(), [r.left + r.width / 2, midY(entryEl())], [xOf('2026-11-02T20:33:00Z'), midY(entryEl())])
    await vi.waitFor(() => expect(commands.move).toHaveBeenCalled())
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    const edge = entryEl().querySelector('[data-edge="end"]')!
    drag(edge, [r.right - 2, midY(entryEl())], [xOf('2026-11-02T20:30:00Z'), midY(entryEl())])
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    expect(dialog()).toBeNull()
    const lane = host.querySelector('[role=group][data-lane-id="timesheet"]')!
    drag(lane, [xOf('2026-11-02T17:00:00Z'), midY(lane)], [xOf('2026-11-02T20:30:00Z'), midY(lane)], { shiftKey: true })
    expect(dialog()).toBeNull()
    press(host.querySelector('[data-block-id="proposal:p-1"]')!, { shiftKey: true })
    expect(selection.selected).toContain('proposal:p-1')
    expect(dialog()).toBeNull()
  })

  it('a press on the open block closes it rather than opening it again, and focus stays on the block', async () => {
    press(entryEl())
    await expect.element(page.getByRole('dialog')).toBeVisible()
    press(entryEl())
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    expect(entryEl().getAttribute('aria-expanded')).toBe('false')
    await vi.waitFor(() => expect(document.activeElement).toBe(entryEl()))
    // The next press opens it again.
    press(entryEl())
    await expect.element(page.getByRole('dialog')).toBeVisible()
  })

  it('a press elsewhere on the tracks closes it and still starts a drag there', async () => {
    render({ ...day, entries: [...day.entries, later] })
    press(entryEl())
    await expect.element(page.getByRole('dialog')).toBeVisible()
    const other = host.querySelector<HTMLElement>('[data-block-id="entry:later"]')!
    const r = other.getBoundingClientRect()
    drag(other, [r.left + r.width / 2, midY(other)], [xOf('2026-11-02T22:03:00Z'), midY(other)])
    await vi.waitFor(() => expect(commands.move).toHaveBeenCalledWith(['later'], 30 * 60_000, 'Moved to 3:30–4:30 pm.', { later: 1 }))
    expect(dialog()).toBeNull()
    // And a click on another block opens that one's.
    press(other)
    await expect.element(page.getByRole('dialog')).toHaveAccessibleName(other.getAttribute('aria-label')!)
  })

  it('Enter and Space open it; Escape closes it and focuses the block; a second Escape clears the selection', async () => {
    act(() => entryEl().focus())
    await userEvent.keyboard('{Enter}')
    await expect.element(page.getByRole('dialog')).toBeVisible()
    expect(selection.selected).toEqual([ENTRY])
    await userEvent.keyboard('{Escape}')
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    expect(document.activeElement).toBe(entryEl())
    expect(commands.setRange).not.toHaveBeenCalled() // Enter no longer grabs
    await userEvent.keyboard(' ')
    await expect.element(page.getByRole('dialog')).toBeVisible()
    await userEvent.click(page.getByRole('button', { name: 'Done' }))
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    expect(document.activeElement).toBe(entryEl())
    await userEvent.keyboard('{Escape}')
    expect(selection.selected).toEqual([])
  })

  it('Shift+Space adds to the selection; Enter on one of several selected opens the selection’s popover', async () => {
    const entry = page.getByRole('button', { name: entryEl().getAttribute('aria-label')!, exact: true })
    await expect.element(entry).not.toHaveAccessibleDescription(/^Selected\./)
    act(() => entryEl().focus())
    await userEvent.keyboard('{Shift>} {/Shift}')
    expect(selection.selected).toEqual([ENTRY])
    await expect.element(entry).toHaveAccessibleDescription(/^Selected\. Arrow keys/)
    expect(entryEl().hasAttribute('aria-pressed')).toBe(false)
    act(() => host.querySelector<HTMLElement>('[data-block-id="proposal:p-1"]')!.focus())
    await userEvent.keyboard('{Shift>} {/Shift}')
    expect(selection.selected).toEqual([ENTRY, 'proposal:p-1'])
    expect(dialog()).toBeNull()
    await userEvent.keyboard('{Enter}')
    await expect.element(page.getByRole('dialog')).toHaveAccessibleName('2 selected')
    // Fewer than two left selected: it closes.
    act(() => {
      selection = { selected: [ENTRY] }
      render()
    })
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
  })

  it.each([
    ['meeting', 'Create entry from this', 'create'],
    ['gapmark', 'Remove mark', 'unmarkGap'],
  ] as const)('uses the %s details and menu when the selection has no entry or suggestion', async (kind, action, command) => {
    const first = host.querySelector<HTMLElement>('[data-kind="meeting"]')!
    const target = Array.from(host.querySelectorAll<HTMLElement>(`[data-kind="${kind}"]`)).find((el) => el !== first)!
    act(() => first.focus())
    await userEvent.keyboard('{Shift>} {/Shift}')
    act(() => target.focus())
    await userEvent.keyboard('{Shift>} {/Shift}')
    const ids = [first.dataset.blockId, target.dataset.blockId]
    expect(selection.selected).toEqual(ids)

    await userEvent.keyboard('{Enter}')
    await expect.element(page.getByRole('dialog')).toHaveAccessibleName(target.getAttribute('aria-label')!)
    await userEvent.keyboard('{Escape}')
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    expect(selection.selected).toEqual(ids)

    const r = target.getBoundingClientRect()
    act(() => void target.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 10, clientY: midY(target) })))
    const item = page.getByRole('menuitem', { name: action })
    await expect.element(item).toBeVisible()
    await expect.element(page.getByTestId('menu-selection-header')).not.toBeInTheDocument()
    await userEvent.click(item)
    expect(commands[command]).toHaveBeenCalledOnce()
  })

  it('a click without a pointer (a screen reader’s browse mode) opens it', async () => {
    act(() => entryEl().click())
    await expect.element(page.getByRole('dialog')).toBeVisible()
    await vi.waitFor(() => expect(document.activeElement?.closest('[role=dialog]')).not.toBeNull())
  })

  it.each(['left', 'right'] as const)('stays open at the visible part of a block clipped at the %s scroll edge', async (edge) => {
    const sc = scroller()
    const wideTrack = sc.scrollWidth
    await page.viewport(390, 900)
    host.style.width = '390px'
    await vi.waitFor(() => expect(sc.scrollWidth).toBeLessThan(wideTrack))

    const visibleLeft = host.querySelector('[data-testid="lane-header-timesheet"]')!.getBoundingClientRect().right
    const edgeRight = visibleRight()
    const initial = entryEl().getBoundingClientRect()
    // Leave half the entry showing along the specified edge.
    const shownWidth = initial.width / 2
    const offset = edge === 'left' ? initial.right - (visibleLeft + shownWidth) : initial.left - (edgeRight - shownWidth)
    act(() => void (sc.scrollLeft += offset))
    const before = scrollPosition()
    const r = entryEl().getBoundingClientRect()
    const left = Math.max(r.left, visibleLeft)
    const right = Math.min(r.right, edgeRight)
    expect(Math.abs(right - left - shownWidth)).toBeLessThan(1)
    const viewport = sc.getBoundingClientRect()
    // Click the visible half using scroller coordinates so Playwright leaves the block clipped.
    await page.getByTestId('timeline-scroller').click({
      position: { x: (left + right) / 2 - viewport.left, y: midY(entryEl()) - viewport.top },
    })
    await staysOpenInPlace(before)
    const anchor = document.querySelector<HTMLElement>('[data-testid="block-popover-anchor"]')!.getBoundingClientRect()
    expect(anchor.left).toBeCloseTo(left, 0)
    expect(anchor.right).toBeCloseTo(right, 0)
    expect(anchor.top).toBeCloseTo(r.top, 0)
  })

  it('opens a wholly hidden block through a synthesized click without revealing it', async () => {
    act(() => void (scroller().scrollLeft += 2000))
    const visibleLeft = host.querySelector('[data-testid="lane-header-timesheet"]')!.getBoundingClientRect().right
    expect(entryEl().getBoundingClientRect().right).toBeLessThan(visibleLeft)
    const before = scrollPosition()
    act(() => entryEl().click())
    await staysOpenInPlace(before)
  })

  it('opens in place after arrow navigation reveals a hidden block, then closes on a wheel scroll', async () => {
    const late = { ...day.entries[0], id: 'late', start: '2026-11-03T03:00:00Z', end: '2026-11-03T04:00:00Z' }
    render({ ...day, entries: [...day.entries, late] })
    const target = host.querySelector<HTMLElement>('[data-block-id="entry:late"]')!
    expect(target.getBoundingClientRect().left).toBeGreaterThan(visibleRight())
    act(() => entryEl().focus({ preventScroll: true }))
    for (let i = 0; i < 6 && document.activeElement !== target; i++) await userEvent.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(target)
    expect(target.getBoundingClientRect().right).toBeLessThanOrEqual(visibleRight())

    const before = scrollPosition()
    await userEvent.keyboard('{Enter}')
    await staysOpenInPlace(before)

    await userEvent.wheel(page.getByTestId('lane-headers'), { delta: { x: -2000 } })
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    expect(document.activeElement).toBe(target)
    expect(scroller().scrollLeft).toBeLessThan(before[0])
    expect(target.getBoundingClientRect().left).toBeGreaterThan(visibleRight())
  })

  it('a block resolved and hidden by review mode closes its popover and moves focus to its nearest neighbour', async () => {
    const needs = { ...day.entries[0], project_id: undefined, task_id: undefined }
    const unresolved: BlockFilter = (b) => b.kind === 'entry' && b.variant === 'needs-project'
    filter = unresolved
    const other = { ...later, project_id: undefined, task_id: undefined }
    render({ ...day, entries: [needs, other] })
    press(entryEl())
    await expect.element(page.getByRole('dialog')).toBeVisible()
    await vi.waitFor(() => expect(document.activeElement?.closest('[role=dialog]')).not.toBeNull())
    // The entry gets its project (from the popover's picker, say): review mode now hides it.
    render({ ...day, entries: [{ ...needs, project_id: 'prj-acme-api' }, other] })
    await expect.element(page.getByRole('dialog')).not.toBeInTheDocument()
    expect(host.querySelector(`[data-block-id="${ENTRY}"]`)).toBeNull()
    await vi.waitFor(() => expect(live()).toContain('Resolved; hidden in review mode.'))
    // Not <body>: the nearest block still shown in the Timesheet lane.
    await vi.waitFor(() => expect((document.activeElement as HTMLElement).dataset.blockId).toBe('entry:later'))
  })

  it('opens read-only on an approved day: Enter says nothing, Shift+Enter still says why not', async () => {
    readOnly = true
    render()
    toastQueue.clear()
    act(() => entryEl().focus())
    await userEvent.keyboard('{Enter}')
    await expect.element(page.getByRole('dialog')).toBeVisible()
    expect(toastQueue.visibleToasts).toHaveLength(0)
    await userEvent.keyboard('{Escape}')
    await userEvent.keyboard('{Shift>}{Enter}{/Shift}')
    expect(toastQueue.visibleToasts.map((t) => t.content.message)).toEqual(['Not changed: this day is approved. Choose “Reopen day” to edit it.'])
    expect(dialog()).toBeNull()
    toastQueue.clear()
  })

  it('the context menu on one of several selected blocks acts on all of them, by count', async () => {
    render({ ...day, entries: [...day.entries, later] })
    act(() => {
      selection = { selected: [ENTRY, 'entry:later', 'proposal:p-1'] }
      render()
    })
    const r = entryEl().getBoundingClientRect()
    act(() => void entryEl().dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 10, clientY: midY(entryEl()) })))
    const menu = page.getByRole('menu')
    await expect.element(menu).toHaveAccessibleName('Actions for 3 selected')
    expect(page.getByTestId('menu-selection-header').element().textContent).toBe('3 selected')
    expect(page.getByRole('menuitem').elements().map((e) => e.textContent)).toEqual(['Snap 2 entries to grid', 'Delete 2 entries', 'Accept 1 suggestion', 'Dismiss 1 suggestion'])
    await userEvent.click(page.getByRole('menuitem', { name: 'Accept 1 suggestion' }))
    expect(commands.accept).toHaveBeenCalledWith(['p-1'])
  })
})

describe('quitting time', () => {
  it('draws the eight-hour reference without weekly data, keeping the label visible near the right edge', () => {
    // By 10:30 am (16:30Z) the suggestions hold 1h15m (9–10, 10:15–now): 6h45m to go.
    const line = host.querySelector<HTMLElement>('[data-testid="eight-hour-line"]')!
    const flag = host.querySelector<HTMLElement>('[data-testid="eight-hour-flag"]')!
    expect(line).not.toBeNull()
    expect(flag.textContent).toBe('8 h · 5:15 pm')
    expect(getComputedStyle(line).borderLeft).toContain('3px dotted')
    expect(getComputedStyle(line).pointerEvents).toBe('none')
    expect(host.querySelector('[data-testid="eight-hour-time"]')!.textContent).toBe('Eight-hour mark at 5:15 pm.')
    const at = xOf('2026-11-02T23:15:00Z')
    expect(Math.abs(line.getBoundingClientRect().left - at)).toBeLessThan(2)
    expect(Math.abs(flag.getBoundingClientRect().right - at)).toBeLessThan(2)
    expect(flag.getBoundingClientRect().right).toBeLessThan(host.getBoundingClientRect().right)
  })

  it('moves later as the day goes on without work', () => {
    now = parseInstant('2026-11-02T18:00:00Z')
    render()
    // 1h45m worked by noon; the 1h idle since 11 am pushes it back.
    const edge = host.querySelector<HTMLButtonElement>('[data-testid="eight-hour-edge"]')!
    expect(edge.textContent).toBe('8 h 6:15 pm')
    act(() => edge.click())
    expect(host.querySelector('[data-testid="eight-hour-edge"]')).toBeNull()
    expect(host.querySelector('[data-testid="eight-hour-flag"]')!.textContent).toBe('8 h · 6:15 pm')
    const line = host.querySelector('[data-testid="eight-hour-line"]')!.getBoundingClientRect()
    expect(line.left).toBeGreaterThan(host.querySelector('[data-testid="lane-headers"]')!.getBoundingClientRect().right)
    expect(line.right).toBeLessThan(host.getBoundingClientRect().right)
  })

  it('marks where a past day reached 8 hours', () => {
    // 9 am to 5 pm worked without a break: reached at 5 pm, not projected.
    const worked: DayModel = { ...day, proposals: [{ ...day.proposals[0], start: '2026-11-02T15:00:00Z', end: '2026-11-02T23:00:00Z' }] }
    now = parseInstant('2026-11-04T12:00:00Z')
    render(worked)
    expect(host.querySelector('[data-testid="eight-hour-flag"]')!.textContent).toBe('8 h · 5:00 pm')
  })

  it.each([false, true])('keeps the adjusted label below the tracks and the reference above (met: %s)', (reached) => {
    const at = parseInstant('2026-11-02T22:00:00Z')
    render(day, grid, { at, reached, target: 435 * 60000, eightHour: at + 45 * 60000 })
    const adjusted = host.querySelector<HTMLElement>('[data-testid="quitting-flag"]')!
    const eight = host.querySelector<HTMLElement>('[data-testid="eight-hour-flag"]')!
    const line = host.querySelector<HTMLElement>('[data-testid="quitting-line"]')!
    expect(eight.textContent).toBe('8 h · 4:45 pm')
    expect(eight.getBoundingClientRect().bottom).toBeLessThanOrEqual(tracks().getBoundingClientRect().top)
    expect(adjusted.textContent).toBe('Adjusted 4:00 pm')
    expect(adjusted.getBoundingClientRect().top).toBeGreaterThanOrEqual(tracks().getBoundingClientRect().bottom)
    expect(getComputedStyle(line.firstElementChild!).borderLeftStyle).toBe(reached ? 'solid' : 'dashed')
    expect(host.querySelector('[data-testid="quitting-time"]')!.textContent).toContain(reached ? 'met' : 'projected')
  })

  it('brings a reference hidden behind the lane headers back into view at either zoom', async () => {
    host.style.width = '390px'
    const sc = host.querySelector<HTMLElement>('[data-testid="timeline-scroller"]')!
    // Wait for the ResizeObserver to rescale the track as well as the host.
    await vi.waitFor(() => expect(tracks().getBoundingClientRect().width).toBe(960))
    const early = { ...day, proposals: [{ ...day.proposals[0], start: '2026-11-02T07:00:00Z', end: '2026-11-02T15:00:00Z' }] }
    for (const level of ['work', 'day'] as const) {
      zoom = level
      render(early)
      act(() => {
        sc.scrollLeft = sc.scrollWidth
        sc.dispatchEvent(new Event('scroll'))
      })
      const edge = host.querySelector<HTMLButtonElement>('[data-testid="eight-hour-edge"]')!
      expect(edge.getAttribute('aria-label')).toBe('Show eight-hour mark at 9:00 am')
      act(() => edge.click())
      const rect = host.querySelector('[data-testid="eight-hour-flag"]')!.getBoundingClientRect()
      expect(rect.left).toBeGreaterThanOrEqual(host.querySelector('[data-testid="lane-headers"]')!.getBoundingClientRect().right)
      expect(rect.right).toBeLessThanOrEqual(sc.getBoundingClientRect().right)
    }
  })

  it('keeps the flag inside the axis near the end of the day', () => {
    now = parseInstant('2026-11-03T05:50:00Z')
    render({ ...day, proposals: [{ ...day.proposals[0], start: '2026-11-02T22:00:00Z', end: '2026-11-03T05:50:00Z' }] })
    act(() => host.querySelector<HTMLButtonElement>('[data-testid="eight-hour-edge"]')!.click())
    const flag = host.querySelector<HTMLElement>('[data-testid="eight-hour-flag"]')!
    const axis = host.querySelector<HTMLElement>('[data-testid="time-axis"]')!
    expect(flag.getBoundingClientRect().right).toBeLessThanOrEqual(axis.getBoundingClientRect().right + 0.5)
  })

  it('has none before any work, or on a past day that fell short of 8 hours', () => {
    now = parseInstant('2026-11-02T14:00:00Z')
    render()
    expect(host.querySelector('[data-testid="eight-hour-line"]')).toBeNull()
    now = parseInstant('2026-11-04T12:00:00Z')
    render()
    expect(host.querySelector('[data-testid="eight-hour-line"]')).toBeNull()
    expect(host.querySelector('[data-testid="eight-hour-flag"]')).toBeNull()
  })
})
