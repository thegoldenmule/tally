// Light/dark theme via the `.dark` class on <html> (CSS tokens in index.css, PLAN.md §8.4).
// Applied from main.tsx before the first render; no inline script, so CSP default-src 'self' holds.

/** The user's theme choice; `system` follows prefers-color-scheme. */
export type ThemeChoice = 'light' | 'dark' | 'system'

const KEY = 'tally.theme'

/** Reads the stored choice (defaults to `system`). */
export function storedTheme(): ThemeChoice {
  try {
    const v = localStorage.getItem(KEY)
    return v === 'light' || v === 'dark' ? v : 'system'
  } catch {
    return 'system'
  }
}

/** Resolves a choice to the theme actually shown. */
export function resolveTheme(choice: ThemeChoice): 'light' | 'dark' {
  if (choice !== 'system') return choice
  return globalThis.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

/** Applies and stores a choice. */
export function applyTheme(choice: ThemeChoice): void {
  try {
    if (choice === 'system') localStorage.removeItem(KEY)
    else localStorage.setItem(KEY, choice)
  } catch {
    // Storage may be unavailable; the choice still applies to this page.
  }
  document.documentElement.classList.toggle('dark', resolveTheme(choice) === 'dark')
  document.documentElement.style.colorScheme = resolveTheme(choice)
}
