// Vitest browser mode: a switch's label sits beside its track, never over it.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import { Switch } from './switch'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let root: Root
let host: HTMLDivElement
beforeEach(() => {
  host = document.createElement('div')
  host.style.width = '320px'
  document.body.append(host)
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

for (const size of ['default', 'sm'] as const) {
  it(`puts the ${size} label beside the track, and the label toggles it`, async () => {
    act(() =>
      root.render(
        <Switch size={size}>
          <span className="text-sm">Billable</span>
        </Switch>,
      ),
    )
    const track = host.querySelector('[data-slot="switch-track"]')!.getBoundingClientRect()
    const label = page.getByText('Billable').element().getBoundingClientRect()
    expect(label.left).toBeGreaterThanOrEqual(track.right)
    expect(label.width).toBeGreaterThan(track.width)
    await page.getByText('Billable').click()
    await expect.element(page.getByRole('switch', { name: 'Billable' })).toBeChecked()
  })
}
