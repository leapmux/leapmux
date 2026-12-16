import { describe, expect, it, vi } from 'vitest'
import { clickHoveredAction } from './sitePageHelpers'

describe('clickHoveredAction', () => {
  it('hovers once and clicks once with a bounded attempt timeout when the row stays hovered', async () => {
    const order: string[] = []
    const row = {
      hover: vi.fn(async () => {
        order.push('hover')
      }),
    }
    const trigger = {
      click: vi.fn(async () => {
        order.push('click')
      }),
    }

    await clickHoveredAction(row, trigger, { timeoutMs: 5_000, attemptTimeoutMs: 250, pollMs: 1 })

    expect(order).toEqual(['hover', 'click'])
    expect(row.hover).toHaveBeenCalledOnce()
    expect(trigger.click).toHaveBeenCalledWith({ timeout: 250 })
  })

  it('re-hovers the row and retries when a layout shift causes pointer-event interception', async () => {
    const order: string[] = []
    let shifted = true
    const row = {
      hover: vi.fn(async () => {
        order.push('hover')
      }),
    }
    const trigger = {
      click: vi.fn(async () => {
        order.push('click')
        if (shifted) {
          shifted = false
          throw new Error('<div data-testid="workspace-item-1"> intercepts pointer events')
        }
      }),
    }

    await clickHoveredAction(row, trigger, { timeoutMs: 5_000, attemptTimeoutMs: 100, pollMs: 1 })

    expect(order).toEqual(['hover', 'click', 'hover', 'click'])
    expect(row.hover).toHaveBeenCalledTimes(2)
    expect(trigger.click).toHaveBeenCalledTimes(2)
  })

  it('rethrows the last click failure once the overall timeout expires', async () => {
    const interception = new Error('<div data-testid="workspace-item-1"> intercepts pointer events')
    const row = {
      hover: vi.fn(async () => {}),
    }
    const trigger = {
      click: vi.fn(async () => {
        throw interception
      }),
    }

    await expect(
      clickHoveredAction(row, trigger, { timeoutMs: 20, attemptTimeoutMs: 10, pollMs: 10 }),
    ).rejects.toThrow(interception)
    expect(row.hover).toHaveBeenCalled()
    expect(trigger.click).toHaveBeenCalled()
  })

  it('clamps the per-attempt click timeout to the remaining overall budget and propagates hover failures', async () => {
    const row = {
      hover: vi.fn(async () => {}),
    }
    const trigger = {
      click: vi.fn(async () => {}),
    }

    await clickHoveredAction(row, trigger, { timeoutMs: 40, attemptTimeoutMs: 500, pollMs: 1 })
    const clickArg = (trigger.click.mock.calls[0] as unknown as [{ timeout: number }])[0]
    expect(clickArg.timeout).toBeGreaterThanOrEqual(1)
    expect(clickArg.timeout).toBeLessThanOrEqual(40)

    const hoverFailure = new Error('Target page, context or browser has been closed')
    const failingRow = {
      hover: vi.fn(async () => {
        throw hoverFailure
      }),
    }
    await expect(
      clickHoveredAction(failingRow, trigger, { timeoutMs: 500, attemptTimeoutMs: 100, pollMs: 1 }),
    ).rejects.toThrow(hoverFailure)
  })
})
