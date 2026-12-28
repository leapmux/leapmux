import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { activeXterm } from './helpers/terminal'
import { openTerminalViaUI, terminalTabs } from './helpers/ui'

/** Number of terminals currently holding a live WebGL context. */
function webglTerminalCount(page: Page): Promise<number> {
  return page.evaluate(() => (window as any).__webglTerminalCount?.() ?? -1)
}

/** Which renderer ('webgl' | 'dom') the given terminal id is currently using. */
function rendererFor(page: Page, terminalId: string): Promise<string> {
  return page.evaluate(id => (window as any).__terminalRendererFor?.(id) ?? 'unknown', terminalId)
}

/** The terminal ids currently mounted, split by whether the tab is active. */
function terminalIds(page: Page): Promise<{ active: string[], hidden: string[] }> {
  return page.evaluate(() => {
    const active: string[] = []
    const hidden: string[] = []
    for (const el of document.querySelectorAll<HTMLElement>('[data-terminal-id]')) {
      const id = el.dataset.terminalId!
      ;(el.dataset.active === 'true'
        ? active
        : hidden).push(id)
    }
    return { active, hidden }
  })
}

test.describe('Terminal WebGL context pool', () => {
  // Recent hidden terminals retain a warm WebGL context up to the background
  // cap (4) so quick tab bounces avoid rebuilding GPU contexts and glyph
  // atlases, while opening more terminals evicts the coldest background slot
  // cleanly to DOM without losing any GPU context.
  test('retains recent warm terminals on WebGL up to the background cap and evicts older tabs cleanly', async ({ page, authenticatedWorkspace }) => {
    const contextLostLogs: string[] = []
    page.on('console', (msg) => {
      if (msg.text().includes('terminal_renderer_webgl_context_lost'))
        contextLostLogs.push(msg.text())
    })

    // Open three terminals in the same tile: 1 active + 2 warm background (under the cap of 4).
    await openTerminalViaUI(page)
    await openTerminalViaUI(page)
    await openTerminalViaUI(page)

    const terminals = terminalTabs(page)
    await expect(terminals).toHaveCount(3)
    await expect.poll(() => webglTerminalCount(page)).toBe(3)

    const { active, hidden } = await terminalIds(page)
    expect(active).toHaveLength(1)
    expect(hidden).toHaveLength(2)
    for (const id of [...active, ...hidden])
      await expect.poll(() => rendererFor(page, id)).toBe('webgl')

    // Switching back and forth keeps all 3 warm with zero eviction.
    await terminals.nth(0).click()
    await expect(activeXterm(page)).toBeVisible()
    await expect.poll(() => webglTerminalCount(page)).toBe(3)

    await terminals.nth(1).click()
    await expect(activeXterm(page)).toBeVisible()
    await expect.poll(() => webglTerminalCount(page)).toBe(3)

    // Open three more terminals (6 total = 1 active + 5 hidden > background cap of 4).
    await openTerminalViaUI(page)
    await openTerminalViaUI(page)
    await openTerminalViaUI(page)
    await expect(terminals).toHaveCount(6)

    // Hard cap: 1 active + at most 4 background = 5 live WebGL contexts; coldest hidden tab falls back to DOM.
    await expect.poll(() => webglTerminalCount(page)).toBe(5)
    const afterSix = await terminalIds(page)
    expect(afterSix.active).toHaveLength(1)
    expect(afterSix.hidden).toHaveLength(5)
    await expect.poll(() => rendererFor(page, afterSix.active[0]!)).toBe('webgl')
    const hiddenRenderers = await Promise.all(afterSix.hidden.map(id => rendererFor(page, id)))
    expect(hiddenRenderers.filter(r => r === 'webgl')).toHaveLength(4)
    expect(hiddenRenderers.filter(r => r === 'dom')).toHaveLength(1)

    // No terminal ever lost its GPU context.
    expect(contextLostLogs).toEqual([])
  })
})
