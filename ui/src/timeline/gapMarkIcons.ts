// Each gap-mark kind's icon, shared by the gap popover's buttons and the marked gap on the
// timeline, so a mark looks like the button that made it. "Left unknown" is a dashed circle, not a
// question mark: a question mark is the timesheet's cue for an entry that still needs a project.
import { CircleDashedIcon, CoffeeIcon, UserIcon, WalletIcon, type LucideIcon } from 'lucide-react'
import type { GapMark } from '@/api/types'

export const GAP_MARK_ICONS: Record<GapMark['kind'], LucideIcon> = {
  break: CoffeeIcon,
  personal: UserIcon,
  non_billable: WalletIcon,
  unknown_ack: CircleDashedIcon,
}
