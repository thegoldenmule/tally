// The app-wide toast queue (React Aria). Anything may call `toast(...)`; <Toaster/> renders it.
import { UNSTABLE_ToastQueue as ToastQueue } from 'react-aria-components'
import type { ToastEvent } from '@/api/types'

/** One toast's content. `level` matches the SSE `toast` event. */
export interface ToastContent {
  level: ToastEvent['level']
  message: string
}

/** The single toast queue for the tab. */
export const toastQueue = new ToastQueue<ToastContent>({ maxVisibleToasts: 4 })

/** How long a toast stays by default (ms). */
export const TOAST_TIMEOUT = 6000

/**
 * Shows a toast; errors stay until dismissed, others time out after `timeout` ms (6 s by default;
 * pass longer for a message worth reading closely or copying, such as a file path).
 */
export function toast(message: string, level: ToastContent['level'] = 'info', timeout = TOAST_TIMEOUT): string {
  return toastQueue.add({ level, message }, level === 'error' ? undefined : { timeout })
}
