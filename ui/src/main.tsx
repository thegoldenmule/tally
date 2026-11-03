import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'
import { applyTheme, storedTheme } from './lib/theme'

/**
 * React Aria's usePress injects a <style> for `[data-react-aria-pressable]` unless an element with
 * id `react-aria-pressable-style` exists. Inline styles violate CSP default-src 'self', so the rule
 * lives in index.css and this marker stops the injection.
 */
function claimPressableStyle() {
  if (document.getElementById('react-aria-pressable-style')) return
  const marker = document.createElement('meta')
  marker.id = 'react-aria-pressable-style'
  marker.name = 'tally-pressable-style'
  marker.content = 'see index.css'
  document.head.prepend(marker)
}

async function boot() {
  claimPressableStyle()
  applyTheme(storedTheme())
  // MSW serves the C5 fixtures in dev and Playwright runs. The import is behind a build-time
  // constant, so production bundles contain no mock code.
  if (import.meta.env.VITE_MSW === '1') {
    const { startMocks } = await import('./mocks/browser')
    await startMocks()
  }
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
}

void boot()
