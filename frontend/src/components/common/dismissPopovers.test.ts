import { afterEach, describe, expect, it, vi } from 'vitest'
import { dismissPopoversInSubtree } from './dismissPopovers'
import * as TooltipModule from './Tooltip'

describe('dismissPopoversInSubtree', () => {
  afterEach(() => {
    document.body.replaceChildren()
    vi.restoreAllMocks()
  })

  it('dismisses the active tooltip even when root is null or undefined', () => {
    const dismissSpy = vi.spyOn(TooltipModule, 'dismissActiveTooltip')
    dismissPopoversInSubtree(null)
    dismissPopoversInSubtree(undefined)
    expect(dismissSpy).toHaveBeenCalledTimes(2)
  })

  it('hides every popover inside root, ignores popovers outside root, and tolerates throwing hidePopover', () => {
    const dismissSpy = vi.spyOn(TooltipModule, 'dismissActiveTooltip')
    const root = document.createElement('div')
    const outside = document.createElement('div')

    const insideOk = document.createElement('div')
    insideOk.setAttribute('popover', 'auto')
    const hideInsideOk = vi.fn()
    insideOk.hidePopover = hideInsideOk

    const insideThrows = document.createElement('div')
    insideThrows.setAttribute('popover', 'manual')
    const hideInsideThrows = vi.fn(() => {
      throw new DOMException('already closed', 'InvalidStateError')
    })
    insideThrows.hidePopover = hideInsideThrows

    const outsidePopover = document.createElement('div')
    outsidePopover.setAttribute('popover', 'auto')
    const hideOutside = vi.fn()
    outsidePopover.hidePopover = hideOutside

    root.append(insideOk, insideThrows)
    outside.append(outsidePopover)
    document.body.append(root, outside)

    expect(() => dismissPopoversInSubtree(root)).not.toThrow()
    expect(dismissSpy).toHaveBeenCalledOnce()
    expect(hideInsideOk).toHaveBeenCalledOnce()
    expect(hideInsideThrows).toHaveBeenCalledOnce()
    expect(hideOutside).not.toHaveBeenCalled()
  })
})
