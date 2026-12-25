import type { MobileOverlay } from './MobileLayout'

interface DrawerFileOpenDeps {
  isMobileLayout: () => boolean
  overlay: () => MobileOverlay
  closeAll: () => void
  /** Give the focus to the file of the active tab. */
  focusFile: () => void
}

/**
 * What the Files section does after a file opened from it. On the phone, the section is in a drawer
 * that covers the file, so the drawer closes, and the focus goes to the file: a closed drawer is
 * inert. The drawer stays open when the file did not open, and the desktop has no drawer.
 */
export function createDrawerFileOpen(deps: DrawerFileOpenDeps) {
  const afterOpen = () => {
    const overlay = deps.overlay()
    if (!deps.isMobileLayout() || (overlay !== 'left' && overlay !== 'right'))
      return
    deps.closeAll()
    deps.focusFile()
  }
  return {
    afterOpen,
    /** Run an open, and close the drawer when it succeeds. */
    async open(run: () => Promise<boolean>): Promise<void> {
      if (await run())
        afterOpen()
    },
  }
}
