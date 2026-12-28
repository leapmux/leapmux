import { dismissActiveTooltip } from './Tooltip'

/**
 * Dismiss every open top-layer `[popover]` inside `root` along with any active
 * portaled tooltip. Kept-alive subtrees hidden via `visibility: hidden` and
 * `inert` do not automatically close browser top-layer popovers or body-portaled
 * tooltips, so every hiding boundary calls this helper when going off-screen.
 */
export function dismissPopoversInSubtree(root: ParentNode | null | undefined): void {
  dismissActiveTooltip()
  if (!root)
    return
  for (const popover of root.querySelectorAll<HTMLElement>('[popover]')) {
    try {
      popover.hidePopover()
    }
    catch { /* popover may already be closed or unsupported in tests */ }
  }
}
