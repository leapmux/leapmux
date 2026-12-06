import type { Locator } from '@playwright/test'
import { realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, composerEditor } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

function fillerParagraphs(prefix: string, count: number): string[] {
  return Array.from({ length: count }, (_, i) => `${prefix} filler paragraph ${i + 1} with enough prose to scroll cleanly past the viewport.\n`)
}

async function scrollableAncestorScrollTop(target: Locator): Promise<number> {
  return target.evaluate((el) => {
    let cur: HTMLElement | null = el.parentElement
    while (cur) {
      const oy = getComputedStyle(cur).overflowY
      if ((oy === 'auto' || oy === 'scroll') && cur.scrollHeight > cur.clientHeight + 1)
        return cur.scrollTop
      cur = cur.parentElement
    }
    return 0
  })
}

async function resetScrollableAncestorTop(target: Locator): Promise<void> {
  await target.evaluate((el) => {
    let cur: HTMLElement | null = el.parentElement
    while (cur) {
      const oy = getComputedStyle(cur).overflowY
      if ((oy === 'auto' || oy === 'scroll') && cur.scrollHeight > cur.clientHeight + 1) {
        cur.scrollTop = 0
        return
      }
      cur = cur.parentElement
    }
  })
}

const test = base.extend({
  // eslint-disable-next-line no-empty-pattern -- Playwright requires a destructuring pattern for the fixture argument
  agentWorkingDir: async ({}, use) => {
    const dir = realpathSync(createTestDirectory('md-fragments-repo-'))
    writeFileSync(
      join(dir, 'index.md'),
      [
        '# Index Document',
        '',
        'Jump locally to [Overview](#overview), open [Foo](a.md#foo), open [Bar](a.md#bar), jump to [Real L123](a.md#L123), inspect [Lines 5-7](b.md#L5-L7), or check [Code](sample.ts#L12-L15).',
        '',
        ...fillerParagraphs('Index', 35),
        '## Overview',
        '',
        'Overview target body reached.',
      ].join('\n'),
    )
    writeFileSync(
      join(dir, 'a.md'),
      [
        '# Document A',
        '',
        ...fillerParagraphs('Alpha', 30),
        '## Foo',
        '',
        'Foo section marker.',
        '',
        ...fillerParagraphs('Beta', 30),
        '## Bar',
        '',
        'Bar section marker.',
        '',
        ...fillerParagraphs('Gamma', 25),
        '## L123',
        '',
        'Real heading named L123.',
      ].join('\n'),
    )
    writeFileSync(
      join(dir, 'b.md'),
      [
        '# Document B',
        '',
        'Intro paragraph on line 3.',
        '',
        'Line five paragraph.',
        '',
        'Line seven paragraph.',
        '',
        'Line nine paragraph.',
      ].join('\n'),
    )
    writeFileSync(
      join(dir, 'sample.ts'),
      `${Array.from({ length: 60 }, (_, i) => `export const value_${i + 1} = ${i + 1}`).join('\n')}\n`,
    )
    try {
      await use(dir)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  },
  authenticatedWorkspace: async ({ authenticatedWorkspace, leapmuxServer }, use) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, authenticatedWorkspace.workspaceId)
    await use(authenticatedWorkspace)
  },
})

test.describe('Markdown fragment links, anchor navigation, and line selection', () => {
  test('renders fragment links with hash icon and tooltips, jumps to in-document anchors, and preserves fragments in hover tooltips', async ({ page, authenticatedWorkspace, modelScript }) => {
    const workingDir = authenticatedWorkspace.workingDir!
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link index.md.',
      answer: 'Open [Index](./index.md) to explore.',
    })

    await assistantBubbles(page).locator('[data-local-link="./index.md"]').first().click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Index Document' })).toBeVisible()

    // In-document fragment link `#overview` renders with Hash icon and `#overview` tooltip.
    const overviewLink = fileContent.locator('[data-fragment-link="#overview"]').first()
    await expect(overviewLink).toBeVisible()
    await expect(overviewLink.locator('svg[data-markdown-link-icon="fragment"][aria-hidden="true"]')).toBeVisible()
    await overviewLink.hover()
    const tooltip = page.getByRole('tooltip')
    await expect(tooltip).toBeVisible()
    await expect(tooltip).toHaveText('#overview')

    // Local file links preserve `#foo` and `#L12-L15` in their hover tooltips.
    const fooLink = fileContent.locator('[data-local-link="a.md#foo"]').first()
    await fooLink.hover()
    await expect(tooltip).toHaveText(`${join(workingDir, 'a.md')}#foo`)

    const codeLink = fileContent.locator('[data-local-link="sample.ts#L12-L15"]').first()
    await codeLink.hover()
    await expect(tooltip).toHaveText(`${join(workingDir, 'sample.ts')}#L12-L15`)

    // Clicking `#overview` scrolls to `## Overview` and stamps `data-md-anchor-target`.
    await overviewLink.click()
    const overviewHeading = fileContent.locator('h2[data-md-anchor="overview"]')
    await expect(overviewHeading).toHaveAttribute('data-md-anchor-target', '')
    await expect(overviewHeading).toBeInViewport()
    await expect.poll(() => scrollableAncestorScrollTop(overviewHeading)).toBeGreaterThan(0)
  })

  test('reuses one FileTab across a.md#foo and a.md#bar and re-jumps on repeat click after scrolling away', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link a.md sections.',
      answer: 'Jump to [Foo](./a.md#foo) or [Bar](./a.md#bar).',
    })

    const fooLink = assistantBubbles(page).locator('[data-local-link="./a.md#foo"]').first()
    const barLink = assistantBubbles(page).locator('[data-local-link="./a.md#bar"]').first()

    // First click opens a.md at #foo.
    await fooLink.click()
    const aTabs = page.locator('[data-testid="tab"][data-tab-type="file"]').filter({ hasText: 'a.md' })
    await expect(aTabs).toHaveCount(1)
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent.locator('h2[data-md-anchor="foo"]')).toHaveAttribute('data-md-anchor-target', '')

    // Second click on a.md#bar reuses the single a.md tab and jumps to #bar.
    await agentTabs(page).first().click()
    await barLink.click()
    await expect(aTabs).toHaveCount(1)
    const barHeading = fileContent.locator('h2[data-md-anchor="bar"]')
    await expect(barHeading).toHaveAttribute('data-md-anchor-target', '')
    await expect(barHeading).toBeInViewport()
    await expect.poll(() => scrollableAncestorScrollTop(barHeading)).toBeGreaterThan(0)

    // Scroll back to top manually, return to chat, and click a.md#bar again: must re-jump.
    await resetScrollableAncestorTop(barHeading)
    await expect.poll(() => scrollableAncestorScrollTop(barHeading)).toBe(0)
    await agentTabs(page).first().click()
    await barLink.click()
    await expect(aTabs).toHaveCount(1)
    await expect(barHeading).toHaveAttribute('data-md-anchor-target', '')
    await expect(barHeading).toBeInViewport()
    await expect.poll(() => scrollableAncestorScrollTop(barHeading)).toBeGreaterThan(0)
  })

  test('prefers real #L123 heading over line numbers and preserves b.md#L5-L7 selection across Preview, Source, and Split modes', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link L123 heading and b.md lines.',
      answer: 'Check [Heading L123](./a.md#L123) and [Lines 5-7](./b.md#L5-L7).',
    })

    // Real heading `## L123` beats line number 123 and stays in Preview mode.
    await assistantBubbles(page).locator('[data-local-link="./a.md#L123"]').first().click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    const l123Heading = fileContent.locator('h2[data-md-anchor="l123"]')
    await expect(l123Heading).toHaveAttribute('data-md-anchor-target', '')
    await expect(l123Heading).toBeInViewport()
    await expect(page.getByRole('button', { name: 'Rendered view' })).toBeVisible()

    // b.md#L5-L7 has no `L5-L7` anchor -> highlights rendered blocks for lines 5..7 in Preview.
    await agentTabs(page).first().click()
    await assistantBubbles(page).locator('[data-local-link="./b.md#L5-L7"]').first().click()
    const selectedBlocks = fileContent.locator('[data-md-line-selected]')
    await expect(selectedBlocks).toHaveCount(2)
    await expect(selectedBlocks.nth(0)).toContainText('Line five paragraph.')
    await expect(selectedBlocks.nth(1)).toContainText('Line seven paragraph.')

    // Toggle to Source mode: exact lines 5..7 are selected.
    await page.getByRole('button', { name: 'Source view' }).click()
    const selectedSourceLines = fileContent.locator('[data-line][data-selected-line]')
    await expect(selectedSourceLines).toHaveCount(3)
    await expect(selectedSourceLines.nth(0)).toHaveAttribute('data-line-num', '5')
    await expect(selectedSourceLines.nth(2)).toHaveAttribute('data-line-num', '7')

    // Toggle to Split mode: both left Preview blocks AND right Source lines 5..7 are highlighted.
    await page.getByRole('button', { name: 'Side-by-side view' }).click()
    await expect(fileContent.locator('[data-md-line-selected]')).toHaveCount(2)
    const splitSelectedLines = fileContent.locator('[data-line][data-selected-line]')
    await expect(splitSelectedLines).toHaveCount(3)
    await expect(splitSelectedLines.nth(0)).toHaveAttribute('data-line-num', '5')
    await expect(splitSelectedLines.nth(2)).toHaveAttribute('data-line-num', '7')
  })

  test('highlights code line range quietly on link jump, quotes manual gutter Shift+click range into composer, and clears on Escape', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link sample.ts lines 12-15.',
      answer: 'Inspect [Sample lines](./sample.ts#L12-L15).',
    })

    await assistantBubbles(page).locator('[data-local-link="./sample.ts#L12-L15"]').first().click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()

    // Link jump highlights lines 12..15 quietly WITHOUT opening the Quote/Copy popover.
    const selectedLines = fileContent.locator('[data-line][data-selected-line]')
    await expect(selectedLines).toHaveCount(4)
    await expect(selectedLines.nth(0)).toHaveAttribute('data-line-num', '12')
    await expect(selectedLines.nth(3)).toHaveAttribute('data-line-num', '15')
    await expect(page.getByTestId('quote-selection-popover')).toBeHidden()

    // Escape clears the quiet link selection.
    await page.keyboard.press('Escape')
    await expect(selectedLines).toHaveCount(0)

    // Manual gutter click on line 12 + Shift+click on line 15 opens Quote popover.
    const gutter12 = fileContent.locator('[data-column-number="12"]').first()
    const gutter15 = fileContent.locator('[data-column-number="15"]').first()
    await gutter12.click()
    await gutter15.click({
      modifiers: ['Shift'],
    })
    await expect(selectedLines).toHaveCount(4)

    const popover = page.getByTestId('quote-selection-popover')
    await expect(popover).toBeVisible()
    await page.getByTestId('quote-selection-button').click()

    // Active agent composer receives the formatted blockquoted excerpt.
    await agentTabs(page).first().click()
    const editor = composerEditor(page)
    await expect(editor).toContainText('From @sample.ts (Line 12-15):')
    await expect(editor.locator('blockquote')).toContainText('export const value_12 = 12')
    await expect(editor.locator('blockquote')).toContainText('export const value_15 = 15')
  })
})
