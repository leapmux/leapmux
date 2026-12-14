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
    // Clear the auto-suggested homeDir chip so the inline directory picker renders inside the launcher.
    await launcher.getByTestId('choose-primary').click()
    await launcher.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(launcher.getByTestId('tree-root-node')).toBeVisible()
    const size = await launcher.evaluate((panel) => {
      const tree = panel.querySelector('[data-testid="tree-root-node"]')
      const options = panel.querySelector('[data-testid="launcher-options"]')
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
    // Chip layout places Options in the context bar above the inline directory picker.
    expect(size.optionsTop).toBeLessThanOrEqual(size.treeBottom)
    const action = launcher.getByTestId('launch-agent')
    await action.scrollIntoViewIfNeeded()
    await expect(action).toBeInViewport()
    const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
    await prompt.scrollIntoViewIfNeeded()
    await expect(prompt).toBeInViewport()
  })

  test('overflowing dialog scrolls as one container with pinned footer, stacked columns, and edge-aligned scrollbar', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await page.getByRole('button', { name: 'Toggle workspaces' }).click()
    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').click()
    const dialog = page.getByTestId('ssh-host-dialog')
    await expect(dialog).toBeVisible()
    await dialog.getByTestId('ssh-host-advanced-toggle').click()
    await expect(dialog.getByTestId('ssh-host-advanced-panel')).toBeVisible()

    const geometry = await page.evaluate(() => {
      const dlg = document.querySelector<HTMLDialogElement>('dialog[open][data-testid="ssh-host-dialog"]')
      const body = dlg?.querySelector<HTMLElement>(':scope > div')
      const form = body?.querySelector<HTMLElement>(':scope > form')
      const section = form?.querySelector<HTMLElement>(':scope > section')
      const footer = form?.querySelector<HTMLElement>(':scope > footer')
      const content = section?.firstElementChild as HTMLElement | null
      const userField = dlg?.querySelector<HTMLElement>('[data-testid="ssh-host-user-input"]')?.closest('label, div')
      const portField = dlg?.querySelector<HTMLElement>('[data-testid="ssh-host-port-input"]')?.closest('label, div')
      if (!(dlg && body && form && section && footer && content && userField && portField))
        return null
      const rect = (el: Element) => {
        const r = el.getBoundingClientRect()
        return {
          top: r.top,
          bottom: r.bottom,
          left: r.left,
          right: r.right,
          height: r.height,
        }
      }
      return {
        viewportH: window.innerHeight,
        dialog: rect(dlg),
        bodyPaddingLeft: Number.parseFloat(getComputedStyle(body).paddingLeft),
        section: {
          ...rect(section),
          overflowY: getComputedStyle(section).overflowY,
          scrollH: section.scrollHeight,
          clientH: section.clientHeight,
        },
        contentLeft: rect(content).left,
        footer: rect(footer),
        userBottom: rect(userField).bottom,
        portTop: rect(portField).top,
      }
    })
    expect(geometry, 'the overflowing dialog form/section/footer structure').not.toBeNull()
    const g = geometry!

    // Full-viewport cap raised past Oat's 85vh ceiling on phone.
    expect(g.dialog.top).toBeGreaterThanOrEqual(-1)
    expect(g.dialog.height).toBeGreaterThanOrEqual(g.viewportH * 0.95)

    // Single scroll container with real overflow.
    expect(g.section.overflowY).toBe('auto')
    expect(g.section.scrollH).toBeGreaterThan(g.section.clientH)

    // Pinned footer never overlaps or gets pushed outside the dialog.
    expect(g.section.bottom).toBeLessThanOrEqual(g.footer.top + 1)
    expect(g.footer.bottom).toBeLessThanOrEqual(g.dialog.bottom + 1)

    // Two-column fields stack cleanly without overlap.
    expect(g.userBottom).toBeLessThanOrEqual(g.portTop + 1)

    // Scrollbar sits at the dialog edge while inner content keeps the body padding inset.
    expect(Math.abs(g.section.right - g.dialog.right)).toBeLessThanOrEqual(1)
    expect(Math.abs((g.contentLeft - g.dialog.left) - g.bodyPaddingLeft)).toBeLessThanOrEqual(1)
  })
})
