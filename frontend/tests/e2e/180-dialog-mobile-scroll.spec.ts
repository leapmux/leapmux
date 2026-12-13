import { expect } from '@playwright/test'
import { test } from './fixtures'

test.describe('creation dialog on a phone', () => {
  test.use({
    viewport: { width: 390, height: 667 },
  })

  test('keeps workspace confirmation compact and the launcher scrollable', async ({ page, authenticatedWorkspace }) => {
    // The section header menu that holds "New workspace..." lives behind the
    // workspaces drawer on a phone; open the drawer first.
    await page.getByRole('button', { name: 'Toggle workspaces' }).click()
    await page.locator('[data-testid="sidebar-section-menu-workspaces_in_progress"]').click()
    await page.locator('[data-testid="sidebar-new-workspace"]:visible').click()
    await expect(page.getByRole('heading', { name: 'New workspace', level: 2 })).toBeVisible()

    const dialog = page.getByRole('dialog', { name: 'New workspace' })
    await expect(dialog.getByTestId('tree-root-node')).toHaveCount(0)
    const submit = dialog.getByRole('button', { name: 'Create', exact: true })
    await expect(submit).toBeInViewport()
    await expect(dialog.getByTestId('title-input')).toBeFocused()

    // The top-layer panel must declare safe-area insets itself — body's
    // padding-top does not reach the top layer. Chromium reports 0 here, so
    // we assert the shipped :modal rule wires each edge, not merely that the
    // inset names appear somewhere in the stylesheet.
    const modalSafeArea = await page.evaluate(() => {
      const edges = [
        ['top', 'safe-area-inset-top'],
        ['right', 'safe-area-inset-right'],
        ['bottom', 'safe-area-inset-bottom'],
        ['left', 'safe-area-inset-left'],
      ] as const
      for (const sheet of Array.from(document.styleSheets)) {
        let rules: CSSRuleList
        try {
          rules = sheet.cssRules
        }
        catch {
          continue
        }
        for (const rule of Array.from(rules)) {
          if (!(rule instanceof CSSStyleRule))
            continue
          const sel = rule.selectorText
          if (!sel.includes('dialog') || !sel.includes(':modal'))
            continue
          // Prefer the base panel rule (no .tall/.huge compound) if several match.
          const wired = edges.every(([prop, inset]) => {
            const value = rule.style.getPropertyValue(prop)
            return value.includes(inset)
          })
          if (wired)
            return { selector: sel, ok: true as const }
        }
      }
      return { selector: null, ok: false as const }
    })
    expect(modalSafeArea.ok, 'dialog:modal must wire all four safe-area edges').toBe(true)
    expect(modalSafeArea.selector, 'matched a dialog:modal rule').toBeTruthy()

    await submit.click()
    await expect(dialog).toBeHidden()
    const launcher = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(launcher.getByTestId('tree-root-node')).toBeVisible()
    const size = await launcher.evaluate((panel) => {
      const tree = panel.querySelector('[data-testid="tree-root-node"]')
      const options = panel.querySelector('details')
      if (!tree || !options)
        throw new Error('The picker and options must be present.')
      return {
        overflowY: getComputedStyle(panel).overflowY,
        scrollHeight: panel.scrollHeight,
        height: panel.clientHeight,
        width: panel.clientWidth,
        scrollWidth: panel.scrollWidth,
        treeBottom: tree.getBoundingClientRect().bottom,
        optionsTop: options.getBoundingClientRect().top,
      }
    })
    expect(size.overflowY).toBe('auto')
    expect(size.scrollHeight).toBeGreaterThan(size.height)
    expect(size.scrollWidth).toBeLessThanOrEqual(size.width)
    expect(size.treeBottom).toBeLessThanOrEqual(size.optionsTop)
    const action = launcher.getByTestId('launch-agent')
    await action.scrollIntoViewIfNeeded()
    await expect(action).toBeInViewport()
    const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
    await prompt.scrollIntoViewIfNeeded()
    await expect(prompt).toBeInViewport()
  })
})
