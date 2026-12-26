import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { clickTerminalText, printTerminalHyperlink, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { openAboutDialog, openPreferencesDialog, openTerminalViaUI, userBubbles } from './helpers/ui'

/**
 * Record what the app tries to open instead of opening it.
 *
 * `openExternalUrl` takes the browser branch here -- there is no desktop shell
 * behind a Playwright page -- and a real `window.open` would put a request on
 * the network for an address that does not exist. Patched live rather than
 * through `addInitScript`, because the workspace fixture has already navigated
 * and the app reads `window.open` at call time.
 */
async function recordOpenedUrls(page: Page): Promise<void> {
  await page.evaluate(() => {
    const opened: string[] = [];
    (window as any).__openedUrls = opened
    window.open = ((url?: string | URL) => {
      opened.push(String(url))
      return null
    }) as typeof window.open
  })
}

/**
 * Record every anchor click, and whether the app took it over.
 *
 * Registered on `window` in the BUBBLE phase, so the app's own capture-phase
 * listener has already decided by the time this runs: `defaultPrevented` is
 * exactly the answer to "did the prompt claim this link". It then stops the
 * navigation itself, because these addresses are outside the test.
 */
async function recordAnchorClicks(page: Page): Promise<void> {
  await page.evaluate(() => {
    const clicks: { href: string, defaultPrevented: boolean }[] = [];
    (window as any).__anchorClicks = clicks
    window.addEventListener('click', (event) => {
      const anchor = event.composedPath().find(node => node instanceof HTMLAnchorElement)
      if (!anchor)
        return
      clicks.push({ href: (anchor as HTMLAnchorElement).href, defaultPrevented: event.defaultPrevented })
      event.preventDefault()
    })
  })
}

function anchorClicks(page: Page): Promise<{ href: string, defaultPrevented: boolean }[]> {
  return page.evaluate(() => ((window as any).__anchorClicks ?? []) as { href: string, defaultPrevented: boolean }[])
}

function openedUrls(page: Page): Promise<string[]> {
  return page.evaluate(() => ((window as any).__openedUrls ?? []) as string[])
}

const dialog = (page: Page) => page.locator('dialog[data-testid="untrusted-link-dialog"]')

/**
 * A terminal hyperlink and an agent-written markdown link carry the same risk:
 * the text states one address and the link opens another. Both reach the same
 * prompt, and these are the only tests that prove the whole path -- a real
 * OSC 8 sequence from a real shell, xterm's own hit testing, the app's policy,
 * and the dialog.
 *
 * The unit suites own the policy itself (`src/lib/untrustedLinks.test.ts`, 40+
 * cases over schemes, wrapped labels and loopback). What only a browser can
 * show is that the link is clickable at all.
 */
test.describe('Untrusted link prompt', () => {
  test('warns before opening a terminal hyperlink whose text names a different address', async ({ page, authenticatedWorkspace }) => {
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    await recordOpenedUrls(page)

    await printTerminalHyperlink(page, 'https://evil.example/steal', 'https://good.example')
    await waitForTerminalText(page, 'https://good.example')
    await clickTerminalText(page, 'https://good.example')

    // Both strings, side by side: comparing them is the whole point.
    await expect(dialog(page)).toBeVisible()
    await expect(dialog(page).getByTestId('untrusted-link-shown')).toHaveText('https://good.example')
    await expect(dialog(page).getByTestId('untrusted-link-target')).toHaveText('https://evil.example/steal')

    // Cancel opens nothing. A prompt that navigated anyway would be worse than
    // no prompt, because the reader would believe they had refused.
    await dialog(page).getByTestId('untrusted-link-cancel').click()
    await expect(dialog(page)).toBeHidden()
    expect(await openedUrls(page)).toEqual([])

    // Then the override. The text reads as an address of its own, so the
    // primary is a two-click ConfirmButton.
    await clickTerminalText(page, 'https://good.example')
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('untrusted-link-open').click()
    await page.getByRole('button', { name: 'Confirm?' }).click()

    await expect(dialog(page)).toBeHidden()
    await expect.poll(() => openedUrls(page)).toEqual(['https://evil.example/steal'])
  })

  // The mirror. A prompt on every link would pass the test above and teach the
  // reader to confirm without reading.
  test('opens a terminal hyperlink that spells its own address, with no prompt', async ({ page, authenticatedWorkspace }) => {
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    await recordOpenedUrls(page)

    await printTerminalHyperlink(page, 'https://example.test/docs', 'https://example.test/docs')
    await waitForTerminalText(page, 'https://example.test/docs')
    await clickTerminalText(page, 'https://example.test/docs')

    await expect.poll(() => openedUrls(page)).toEqual(['https://example.test/docs'])
    await expect(dialog(page)).toBeHidden()
  })

  test('warns before opening a markdown link whose text names a different address', async ({ page, authenticatedWorkspace, modelScript }) => {
    await recordOpenedUrls(page)
    // Rendered through the same pipeline an agent's reply takes, so the anchor
    // carries the mark `rehypeMarkdownLinks` puts on every external link it hardens.
    await sendScriptedTurn(page, modelScript, { prompt: '[https://good.example](https://evil.example/steal)', answer: 'Noted.' })

    const link = userBubbles(page).first().getByRole('link', { name: 'https://good.example' })
    await expect(link).toBeVisible()
    await link.click()

    await expect(dialog(page)).toBeVisible()
    await expect(dialog(page).getByTestId('untrusted-link-target')).toHaveText('https://evil.example/steal')
    expect(await openedUrls(page)).toEqual([])

    await dialog(page).getByTestId('untrusted-link-open').click()
    await page.getByRole('button', { name: 'Confirm?' }).click()
    await expect.poll(() => openedUrls(page)).toEqual(['https://evil.example/steal'])
  })

  /**
   * The app's OWN links must not prompt.
   *
   * The mark that routes a link to the prompt is opt-IN, and this dialog is
   * why. Its licence link reads "Functional Source License, Version 1.1, ALv2
   * Future License" over a leapmux.dev address -- honest copy the app wrote,
   * and a text/address mismatch at the same time. Under an opt-OUT default it
   * would raise the prompt every time, over first-party text that carries no
   * deception risk at all.
   */
  test('opens the About dialog links with no prompt, first-party text included', async ({ page, authenticatedWorkspace }) => {
    await recordOpenedUrls(page)
    await recordAnchorClicks(page)
    const about = await openAboutDialog(page)

    // The licence link first: prose label, mismatched address, and the whole
    // reason the default runs this way round.
    await about.getByRole('link', { name: /Functional Source License/ }).click()
    await expect(dialog(page)).toBeHidden()

    // Then the plain ones, and NOTICE.html, which is same-origin and relative.
    await about.getByRole('link', { name: 'leapmux.dev' }).click()
    await about.getByRole('link', { name: 'github.com/leapmux/leapmux' }).click()
    await about.getByRole('link', { name: 'NOTICE.html' }).click()

    await expect(dialog(page)).toBeHidden()
    // Untouched by the app: every one reached the browser's own handling, and
    // nothing was routed through `openExternalUrl`.
    const clicks = await anchorClicks(page)
    expect(clicks.map(c => c.defaultPrevented)).toEqual([false, false, false, false])
    expect(clicks.map(c => c.href)).toEqual([
      'https://leapmux.dev/docs/reference/legal/',
      'https://leapmux.dev/',
      'https://github.com/leapmux/leapmux',
      `${new URL(page.url()).origin}/NOTICE.html`,
    ])
    expect(await openedUrls(page)).toEqual([])
  })

  test('opens default trusted domains without prompting and respects exact, wildcard, cancel, and Preferences edits', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await recordOpenedUrls(page)
    await recordAnchorClicks(page)

    await sendScriptedTurn(page, modelScript, {
      prompt: [
        '[PR #472](https://github.com/leapmux/leapmux/pull/472)',
        '[Acme PR](https://review.acme.example/pull/1)',
        '[Acme Docs](https://docs.acme.example/guide)',
        '[Acme Deep](https://a.b.acme.example/item)',
        '[Acme Apex](https://acme.example/home)',
        '[Plain HTTP](http://github.com/leapmux/leapmux)',
      ].join(' '),
      answer: 'Links ready.',
    })

    const bubble = userBubbles(page).first()

    // 1. Default trusted domain (github.com) opens directly without prompting.
    await bubble.getByRole('link', { name: 'PR #472' }).click()
    await expect(dialog(page)).toBeHidden()
    expect((await anchorClicks(page)).at(-1)).toEqual({
      href: 'https://github.com/leapmux/leapmux/pull/472',
      defaultPrevented: false,
    })

    // 2. Unencrypted http still prompts even on a trusted host.
    await bubble.getByRole('link', { name: 'Plain HTTP' }).click()
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('untrusted-link-remember').check()
    await expect(dialog(page).getByTestId('untrusted-link-scope-exact')).toHaveCount(0)
    await expect(dialog(page).getByTestId('untrusted-link-scope-all')).toBeChecked()
    // Cancel must not save the choice.
    await dialog(page).getByTestId('untrusted-link-cancel').click()
    await expect(dialog(page)).toBeHidden()

    // 3. Trust exact host (review.acme.example) from the dialog.
    await bubble.getByRole('link', { name: 'Acme PR' }).click()
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('untrusted-link-remember').check()
    await expect(dialog(page).getByTestId('untrusted-link-scope-exact')).toBeChecked()
    await dialog(page).getByTestId('untrusted-link-open').click()
    await expect(dialog(page)).toBeHidden()
    await expect.poll(() => openedUrls(page)).toContain('https://review.acme.example/pull/1')

    // Second click to the same exact host bypasses the dialog.
    await bubble.getByRole('link', { name: 'Acme PR' }).click()
    await expect(dialog(page)).toBeHidden()
    expect((await anchorClicks(page)).at(-1)).toEqual({
      href: 'https://review.acme.example/pull/1',
      defaultPrevented: false,
    })

    // 4. Sibling subdomain still prompts; trust *.acme.example (strict wildcard).
    await bubble.getByRole('link', { name: 'Acme Docs' }).click()
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('untrusted-link-remember').check()
    await dialog(page).getByTestId('untrusted-link-scope-wildcard').check()
    await dialog(page).getByTestId('untrusted-link-open').click()
    await expect(dialog(page)).toBeHidden()

    // Multi-level subdomain matches *.acme.example directly.
    await bubble.getByRole('link', { name: 'Acme Deep' }).click()
    await expect(dialog(page)).toBeHidden()
    expect((await anchorClicks(page)).at(-1)).toEqual({
      href: 'https://a.b.acme.example/item',
      defaultPrevented: false,
    })

    // Apex acme.example does NOT match *.acme.example and still prompts.
    await bubble.getByRole('link', { name: 'Acme Apex' }).click()
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('untrusted-link-cancel').click()
    await expect(dialog(page)).toBeHidden()

    // 5. Preferences -> Files & Applications reflects saved domains, Clear List, Reset to Defaults, and global toggle.
    await openPreferencesDialog(page, 'files')
    const prefs = page.getByRole('dialog', { name: 'Preferences' })
    const domainsControl = prefs.getByTestId('trusted-link-domains-control')
    await expect(domainsControl).toContainText('review.acme.example')
    await expect(domainsControl).toContainText('*.acme.example')

    // Clear List (two-click confirm) makes github.com prompt again.
    await domainsControl.getByTestId('trusted-link-domains-clear').click()
    await domainsControl.getByRole('button', { name: 'Confirm?' }).click()
    await expect(domainsControl).toContainText('No trusted domains configured')
    await prefs.getByLabel('Close').click()
    await expect(prefs).toHaveCount(0)

    await bubble.getByRole('link', { name: 'PR #472' }).click()
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('untrusted-link-cancel').click()

    // Reset to Defaults (two-click confirm) restores github.com, and toggling Confirm off opens http without prompting.
    await openPreferencesDialog(page, 'files')
    const prefsAgain = page.getByRole('dialog', { name: 'Preferences' })
    const domainsAgain = prefsAgain.getByTestId('trusted-link-domains-control')
    await domainsAgain.getByTestId('trusted-link-domains-reset-defaults').click()
    await domainsAgain.getByRole('button', { name: 'Confirm?' }).click()
    await expect(domainsAgain).toContainText('github.com')
    await prefsAgain.getByRole('switch', { name: 'Confirm before opening untrusted links' }).click()
    await expect(domainsAgain).toBeHidden()
    await prefsAgain.getByLabel('Close').click()
    await expect(prefsAgain).toHaveCount(0)

    await bubble.getByRole('link', { name: 'Plain HTTP' }).click()
    await expect(dialog(page)).toBeHidden()
    expect((await anchorClicks(page)).at(-1)).toEqual({
      href: 'http://github.com/leapmux/leapmux',
      defaultPrevented: false,
    })

    // Restore account defaults so later specs sharing this account see clean defaults.
    await openPreferencesDialog(page, 'files')
    const prefsRestore = page.getByRole('dialog', { name: 'Preferences' })
    await prefsRestore.getByRole('switch', { name: 'Confirm before opening untrusted links' }).click()
    await expect(prefsRestore.getByTestId('trusted-link-domains-control')).toBeVisible()
    await prefsRestore.getByLabel('Close').click()
    await expect(prefsRestore).toHaveCount(0)
  })
})

test.describe('About on a phone', () => {
  test.use({
    viewport: { width: 402, height: 874 },
    isMobile: true,
    hasTouch: true,
    deviceScaleFactor: 3,
  })

  test('opens NOTICE without laying out every license and follows links across the document', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const about = await openAboutDialog(page)
    const [notice] = await Promise.all([
      page.waitForEvent('popup'),
      about.getByRole('link', { name: 'NOTICE.html' }).tap(),
    ])
    try {
      await notice.waitForLoadState()
      await expect(notice.getByRole('heading', { name: 'Third-Party Licenses' })).toBeVisible()
      const entries = notice.locator('a[href^="#"]')
      const licenses = notice.locator('pre code')
      const count = await entries.count()
      expect(count).toBeGreaterThan(1)
      await expect(licenses).toHaveCount(count)
      expect(await notice.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      const renderedLicenses = () => licenses.evaluateAll(blocks =>
        blocks.filter(block => block.checkVisibility({ contentVisibilityAuto: true })).length)
      expect(await renderedLicenses()).toBe(0)

      for (const entry of [
        entries.first(),
        entries.last(),
      ]) {
        const title = await entry.textContent()
        expect(title).toBeTruthy()
        await entry.tap()
        const target = notice.locator('h3:target')
        await expect(target).toHaveText(title!)
        await expect(target).toBeInViewport()
        const text = target.locator('xpath=following-sibling::pre[1]')
        await expect(text.locator('code')).toBeInViewport()
        expect(await text.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
        await notice.goBack()
      }

      await notice.emulateMedia({ media: 'print' })
      expect(await renderedLicenses()).toBe(count)
    }
    finally {
      await notice.close()
    }
  })
})
