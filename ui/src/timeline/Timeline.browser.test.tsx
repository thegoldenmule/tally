// Vitest browser mode (real Chromium layout): the Timeline's pointer pipeline from DOM events to
// commands, without the app, router or mocks around it.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { userEvent } from 'vitest/browser'
import '@/index.css'
import type { DayModel, GridMinutes } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { parseInstant } from '@/lib/intervals'
import type { DayCommands } from './commands'
import { emptySelection, selectionReducer, type SelectionState } from './selection'
import { Timeline } from './Timeline'

const day: DayModel = scenarios['sample:meeting-overlap'].day
const catalog = { projects: scenarios['sample:meeting-overlap'].catalog.projects, tasks: scenarios['sample:meeting-overlap'].catalog.tasks }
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
let onEntryCreated: ReturnType<typeof vi.fn<(id: string) => void>>

let shown: DayModel = day
let grid: GridMinutes = 15

function render(d: DayModel = shown, g: GridMinutes = grid) {
  shown = d
  grid = g
  act(() =>
    root.render(
      <Timeline
        day={d}
        entries={d.entries}
        hiddenProposals={new Set()}
        catalog={catalog}
        gridMinutes={grid}
        zoom="work"
        now={parseInstant('2026-11-02T16:30:00Z')}
        commands={commands}
        selection={selection}
        onSelection={(a) => {
          selection = selectionReducer(selection, a)
          render()
        }}
        onEntryCreated={onEntryCreated}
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
  commands = fakeCommands()
  selection = emptySelection
  onEntryCreated = vi.fn<(id: string) => void>()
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

  it('keyboard: Enter grabs, arrows move, Enter commits', async () => {
    const el = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => el.focus())
    await userEvent.keyboard('{Enter}{ArrowRight}{Enter}')
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    const [, range] = commands.setRange.mock.calls[0] as unknown as [string, { start: number; end: number }]
    expect(new Date(range.start).toISOString()).toBe('2026-11-02T19:15:00.000Z')
  })
})

describe('project lanes', () => {
  const LANE = 'project:/Users/me/src/acme-api'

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
    const lane = day.lanes.claude[0]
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
    render({ ...day, lanes: { ...day.lanes, claude: [{ ...lane, blocks: [...lane.blocks, ...turns] }], commits: [...day.lanes.commits, ...commits] } })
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
    // Enter creates an entry over the whole block with its mapping.
    act(() => bar.focus())
    await userEvent.keyboard('{Enter}')
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range, fields] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }, { project_id?: string }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T21:00:00.000Z', '2026-11-02T22:00:00.000Z'])
    expect(fields.project_id).toBe(base.key.project_id)
  })

  it('draws six concurrent worktrees as one full-height bar in a lane of fixed height, with a hover title', async () => {
    const lane = day.lanes.claude[0]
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
    render({ ...day, lanes: { ...day.lanes, claude: [lane, ...wts] } })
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
    expect(bars[0].getAttribute('aria-roledescription')).toBe('Claude activity')
    expect(bars[0].getAttribute('aria-label')).toMatch(/^Claude activity in acme-api on feature\/ABC-123, wt-0, .* and wt-5, .*, 8 turns, /)
    expect(bars[0].title.split('\n')).toEqual([
      'acme-api',
      'Branches: feature/ABC-123, wt-0, wt-1, wt-2, wt-3, wt-4, wt-5',
      expect.stringMatching(/–.* · 8 turns · .* active · 1 commit$/),
      expect.stringMatching(/^Maps to /),
    ])
    // It is one keyboard stop, selected as a whole (the panel then lists its turns: DayView test).
    act(() => bars[0].focus())
    await userEvent.keyboard(' ')
    expect(selection.selected).toEqual([bars[0].dataset.blockId])
  })

  it('Enter on time two projects shared (split_even) creates an entry with no project', async () => {
    const lane = day.lanes.claude[0]
    const base = lane.blocks.find((b) => b.kind === 'turn')!
    const other = { project_id: 'prj-other', billable: false }
    const at = { start: '2026-11-02T22:00:00Z', end: '2026-11-02T23:00:00Z' }
    const pair = (session: string, key = base.key) => [
      { ...base, ...at, session_id: session, prompt_id: session, key },
      { ...base, ...at, kind: 'attention' as const, session_id: session, prompt_id: undefined, key, weight: 0.5 },
    ]
    const wt = { key: 'dir:/Users/me/src/acme-api/.claude/worktrees/w', label: '', blocks: pair('x2', other) }
    render({ ...day, lanes: { ...day.lanes, claude: [{ ...lane, blocks: [...lane.blocks, ...pair('x1')] }, wt] } })
    const shared = Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-kind="span"]`)).find((el) =>
      /split between/.test(el.getAttribute('aria-label') ?? ''),
    )!
    act(() => shared.focus())
    await userEvent.keyboard('{Enter}')
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range, fields] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }, { project_id?: string }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T22:00:00.000Z', '2026-11-02T23:00:00.000Z'])
    expect(fields.project_id).toBeUndefined()
    // No default project: the picker opens for the new entry.
    await vi.waitFor(() => expect(onEntryCreated).toHaveBeenCalledWith('new-id'))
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
    const lane = day.lanes.claude[0]
    const att = lane.blocks.find((b) => b.kind === 'attention')!
    render({ ...day, lanes: { ...day.lanes, claude: [{ ...lane, blocks: [...lane.blocks, { ...att, start: '2026-11-02T22:00:00Z', end: '2026-11-02T22:30:00Z' }] }] } })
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
