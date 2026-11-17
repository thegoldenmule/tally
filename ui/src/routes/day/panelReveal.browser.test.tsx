// Vitest browser mode: usePanelReveal on a bare page (a tall block standing in for the timeline,
// then a panel taller than the window), for what the day view's tests cannot reach: focus from
// code into a control low in the panel, and a reveal still pending when the panel goes away.
import { act, useEffect, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import { usePanelReveal, type PanelReveal } from './panelReveal'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let root: Root
let host: HTMLDivElement
/** The hook's latest result, published after each render. */
const latest: { api?: PanelReveal } = {}
const api = () => latest.api!

function Harness() {
  const [panel, setPanel] = useState<HTMLElement | null>(null)
  const reveal = usePanelReveal(panel)
  useEffect(() => {
    latest.api = reveal
  })
  return (
    <div>
      <button data-testid="outside">outside</button>
      <div style={{ height: 600 }} />
      <aside ref={setPanel} data-testid="panel" style={{ height: 1200 }}>
        <h2 data-panel-heading tabIndex={-1}>
          Heading
        </h2>
        <div style={{ height: 1000 }} />
        <button data-testid="low">low</button>
      </aside>
    </div>
  )
}

const frames = () => new Promise<void>((r) => requestAnimationFrame(() => requestAnimationFrame(() => r())))
const el = (id: string) => page.getByTestId(id).element() as HTMLElement

beforeEach(async () => {
  await page.viewport(414, 500) // the panel starts below the window
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  act(() => root.render(<Harness />))
  window.scrollTo(0, 0)
  await vi.waitFor(() => expect(api().below).toBe(true))
})

afterEach(async () => {
  act(() => root.unmount())
  host.remove()
  window.scrollTo(0, 0)
  vi.restoreAllMocks()
  await page.viewport(414, 896)
})

it('focus from code on a control low in a tall panel out of sight shows the panel and that control', async () => {
  const low = el('low')
  act(() => api().focusInPanel(low))
  expect(document.activeElement).toBe(low)
  const r = low.getBoundingClientRect()
  expect(r.top).toBeGreaterThanOrEqual(0)
  expect(r.bottom).toBeLessThanOrEqual(window.innerHeight + 0.5)
})

it('focus from code with the panel in sight is a plain focus', async () => {
  window.scrollTo(0, 400) // 400 px of panel show
  await vi.waitFor(() => expect(api().below).toBe(false))
  const spy = vi.spyOn(HTMLElement.prototype, 'scrollIntoView')
  act(() => api().focusInPanel(el('low')))
  expect(document.activeElement).toBe(el('low'))
  expect(spy).not.toHaveBeenCalled()
})

it('a reveal still pending when the panel goes away is cancelled', async () => {
  const spy = vi.spyOn(HTMLElement.prototype, 'scrollIntoView')
  await userEvent.keyboard('{Shift}') // a key: keyboard modality
  act(() => {
    el('outside').focus({ preventScroll: true })
    el('low').focus({ preventScroll: true })
  })
  act(() => root.unmount())
  await frames()
  expect(spy).not.toHaveBeenCalled()
  // afterEach unmounts again: render something to unmount.
  root = createRoot(host)
})
