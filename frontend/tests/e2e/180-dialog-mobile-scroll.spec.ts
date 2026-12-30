import { expect } from '@playwright/test'
import { test } from './fixtures'

test.describe('launcher and dialog on a phone', () => {
  test.use({
    viewport: { width: 390, height: 667 },
  })

  test('scrolls the launcher without a workspace, with every control reachable', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // The section header menu that holds "New Workspace" lives behind the
    // workspaces drawer on a phone; open the drawer first.
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    await page.locator('[data-testid="sidebar-section-menu-workspaces_in_progress"]:visible').click()
    await page.locator('[data-testid="sidebar-new-workspace"]:visible').click()
    const launcher = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(launcher.getByRole('heading', { name: 'Start Working', exact: true })).toBeVisible()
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

  test('keeps long content and actions reachable without a section, with and without a form', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').click()
    const dialog = page.getByTestId('ssh-host-dialog')
    await expect(dialog).toBeVisible()
    await page.setViewportSize({ width: 390, height: 360 })
    // Use the shipped dialog shell and styles. Substitute the content shapes
    // that have no dedicated scroller, including an unwrapped group of fields.
    for (const form of [false, true]) {
      for (const wrapped of [false, true]) {
        const metrics = await dialog.evaluate((source, shape) => {
          const panel = source.cloneNode(false) as HTMLDialogElement
          panel.removeAttribute('open')
          panel.removeAttribute('data-testid')
          panel.style.transition = 'none'
          // History can include a 200-byte entry title in its heading.
          const header = source.querySelector(':scope > header')!.cloneNode(false) as HTMLElement
          const heading = document.createElement('h2')
          heading.textContent = 'W'.repeat(200)
          header.append(heading)
          const body = source.querySelector(':scope > div')!.cloneNode(false) as HTMLElement
          panel.append(header, body)
          const fields = shape.form ? document.createElement('form') : body
          if (shape.form)
            body.append(fields)
          const content = shape.wrapped ? document.createElement('div') : fields
          if (shape.wrapped)
            fields.append(content)
          for (let i = 0; i < 100; i++) {
            const p = document.createElement('p')
            p.textContent = String(i)
            content.append(p)
          }
          const last = content.lastElementChild!
          const footer = document.createElement('footer')
          const button = document.createElement('button')
          button.textContent = 'Save'
          footer.append(button)
          fields.append(footer)
          document.body.append(panel)
          panel.showModal()
          const before = button.getBoundingClientRect().top
          content.scrollTop = content.scrollHeight
          const rect = button.getBoundingClientRect()
          const result = {
            scroll: content.scrollTop,
            lastVisible: last.getBoundingClientRect().bottom <= rect.top,
            pinned: before === rect.top,
            clickable: document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2) === button,
          }
          panel.close()
          panel.remove()
          return result
        }, { form, wrapped })
        expect(metrics.scroll, JSON.stringify({ form, wrapped, metrics })).toBeGreaterThan(0)
        expect(metrics.lastVisible).toBe(true)
        expect(metrics.clickable).toBe(true)
        if (wrapped)
          expect(metrics.pinned).toBe(true)
      }
    }
  })

  test('overflowing dialog scrolls as one container with pinned footer, stacked columns, and edge-aligned scrollbar', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').click()
    const dialog = page.getByTestId('ssh-host-dialog')
    await expect(dialog).toBeVisible()
    await dialog.getByTestId('ssh-host-advanced-toggle').click()
    await expect(dialog.getByTestId('ssh-host-advanced-panel')).toBeVisible()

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
