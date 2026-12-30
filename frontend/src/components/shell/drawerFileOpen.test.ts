import type { MobileOverlay } from './MobileLayout'
import { describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { createDrawerFileOpen } from './drawerFileOpen'
import { createMobileOverlayState } from './MobileLayout'

function setup(start: MobileOverlay, mobile = true) {
  const state = createMobileOverlayState()
  if (start === 'sheet')
    state.toggleSheet()
  else if (start === 'drafts')
    state.openDrafts()
  else if (start !== 'none')
    state.openDrawer(start)
  const focusFile = vi.fn(() => expect(state.overlay(), 'a closed drawer gives the focus free').toBe('none'))
  return { ...state, focusFile, files: createDrawerFileOpen({ isMobileLayout: () => mobile, overlay: state.overlay, closeAll: state.closeAll, focusFile }) }
}

describe('createDrawerFileOpen', () => {
  it.each(['left', 'right'] as const)('closes the %s drawer when the file is open, and not before', async (side) => {
    const h = setup(side)
    const opened = deferred<boolean>()
    const done = h.files.open(() => opened.promise)
    expect(h.overlay()).toBe(side)
    opened.resolve(true)
    await done
    expect(h.overlay()).toBe('none')
    expect(h.focusFile).toHaveBeenCalledOnce()
  })

  it('keeps the drawer when the file does not open', async () => {
    const h = setup('right')
    await h.files.open(async () => false)
    expect(h.overlay()).toBe('right')
    expect(h.focusFile).not.toHaveBeenCalled()
  })

  it.each([
    ['on the desktop', 'none', false],
    ['after the user closed the drawer', 'none', true],
    ['while the list of the tabs is open', 'sheet', true],
  ] as const)('moves no focus %s', (_label, overlay, mobile) => {
    const h = setup(overlay, mobile)
    h.files.afterOpen()
    expect(h.overlay()).toBe(overlay)
    expect(h.focusFile).not.toHaveBeenCalled()
  })
})
