import type { Locator, Page } from '@playwright/test'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test as base } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { compactionNoticeRows } from './helpers/compaction'
import { CLAUDE_SUMMARIZER_PATTERN } from './helpers/manualCompaction'
import { addMemoryEntryViaAPI, resetMemoryViaAPI, setMemoryViaAPI } from './helpers/memory'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import {
  composerEditor,
  firstAssistantMessageRow,
  focusComposer,
  launcherPrompt,
  messageBubbles,
  platformModifier,
  tabById,
  userBubbles,
  visibleLauncher,
  waitForAgentIdle,
  waitForSettingsHydrated,
  waitForSettingsIdle,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo } from './helpers/worktree'

const longArgumentHint = '[environment] [region] [revision] [service] [deployment-group] [owner] [change-id] [rollout-policy] [approval-reference]'

const test = base.extend<{ completionSession: { secondAgentId: string } }>({
  completionSession: async ({ page, authenticatedEmptyWorkspace, leapmuxServer }, use) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace
    const repo = createGitRepo(dataDir, `completion-${workspaceId}`)
    commitFile(repo, 'src/retryInvoice.ts', 'export function retryInvoice() { return true }\n', 'Add retryInvoice')
    commitFile(repo, 'src/billing.ts', 'export const billing = 1\n', 'Add billing')
    const deployCheckSkill = [
      '---',
      'name: deploy-check',
      'description: Check deploy readiness before releasing',
      `argument-hint: "${longArgumentHint}"`,
      '---',
      'Inspect deploy readiness for the requested environment.',
      '',
    ].join('\n')
    commitFile(repo, '.claude/skills/deploy-check/SKILL.md', deployCheckSkill, 'Add Claude project deploy-check skill')
    commitFile(repo, '.agents/skills/deploy-check/SKILL.md', deployCheckSkill, 'Add cross-provider deploy-check skill')

    await resetMemoryViaAPI(leapmuxServer)
    await setMemoryViaAPI(leapmuxServer, true)
    try {
      await addMemoryEntryViaAPI(
        leapmuxServer,
        'Retry Invoice Runbook',
        'Always verify idempotency keys before retrying failed invoice charges.',
      )

      const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
      const secondAgentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Billing Reviewer' })
      await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
      await tabById(page, agentId).click()
      await waitForAgentIdle(page)

      await use({ secondAgentId })
    }
    finally {
      await resetMemoryViaAPI(leapmuxServer)
    }
  },
})

/** The live composer and a new draft, with the controls that show their settings. */
async function settingSurfaces(page: Page, surface: 'chat' | 'draft') {
  if (surface === 'chat') {
    const editor = await focusComposer(page)
    await waitForSettingsHydrated(page)
    return {
      editor,
      model: page.getByTestId('composer-model-trigger'),
      effort: page.getByTestId('composer-effort-trigger'),
      mode: page.getByTestId('composer-mode-trigger'),
      settled: () => waitForSettingsIdle(page),
    }
  }
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const launcher = visibleLauncher(page)
  const editor = launcherPrompt(launcher)
  await editor.click()
  return {
    editor,
    model: launcher.getByTestId('launcher-model-picker-trigger'),
    effort: launcher.getByTestId('launcher-effort-trigger'),
    mode: launcher.getByTestId('launcher-mode-trigger'),
    settled: async () => {},
  }
}

test.describe('Autocompletion and Command Palette skills', () => {
  for (const surface of ['chat', 'draft'] as const) {
    test(`changes the settings of a ${surface} from slash completion`, async ({ page, completionSession: _session }) => {
      const { editor, model, effort, mode, settled } = await settingSurfaces(page, surface)
      const messages = await userBubbles(page).count()
      const popover = page.getByTestId('completion-popover').and(page.locator(':visible'))
      const active = popover.getByRole('option', { selected: true })

      // The command opens the list of its options, which starts on the present one.
      await page.keyboard.type('/model')
      await expect(active).toContainText('/model')
      const badge = active.locator('.badge.compact')
      await expect(badge).toHaveText('LeapMux')
      await expect(badge).toHaveCSS('border-width', '0px')
      // The detail of the active row has the text color of the row.
      await expect(active.getByText(/Current:/)).toHaveCSS('color', await active.evaluate(el => getComputedStyle(el).color))
      await expect(popover.getByText('/model', { exact: true })).toHaveCount(1)
      await page.keyboard.press('Enter')
      await expect(editor).toHaveText('/model')
      await expect(popover.getByRole('option', { name: /^Opus/ })).toBeVisible()
      await page.keyboard.type('opus')
      await expect(active).toContainText('Opus')
      await expect(popover).toContainText('Apply')
      await page.keyboard.press('Enter')
      await expect(model).toContainText('Opus')
      await expect(editor).toHaveText('')
      await expect(editor).toBeFocused()
      await settled()

      // A value works without its command, and the prompt after it stays.
      await page.keyboard.type('fix the bug')
      await page.keyboard.press('Home')
      await page.keyboard.type('/low')
      await page.keyboard.type(' ')
      await page.keyboard.press('ArrowLeft')
      await expect(active).toContainText('Effort: Low')
      await page.keyboard.press('Tab')
      await expect(effort).toContainText('Low')
      await expect(editor).toHaveText('fix the bug')
      await settled()

      await page.keyboard.press(`${platformModifier(process.platform)}+A`)
      await page.keyboard.type('/plan')
      await expect(active).toContainText('Enter Plan Mode')
      await page.keyboard.press('Enter')
      await expect(mode).toContainText('Plan')
      await settled()
      await page.keyboard.type('/plan')
      await expect(active).toContainText('Exit Plan Mode')
      await page.keyboard.press('Enter')
      await expect(mode).not.toContainText('Plan')
      await expect(editor).toHaveText('')
      expect(await userBubbles(page).count()).toBe(messages)
    })

    test(`changes the settings of a ${surface} from the Command Palette`, async ({ page, completionSession: _session }) => {
      const { editor, model, effort, mode, settled } = await settingSurfaces(page, surface)
      const palette = page.getByTestId('command-palette')
      const search = palette.getByTestId('command-palette-search')
      const openPalette = async () => {
        await page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
        await expect(search).toBeFocused()
      }
      for (const [query, chip, text] of [['opus', model, 'Opus'], ['low', effort, 'Low'], ['plan', mode, 'Plan']] as const) {
        await openPalette()
        await search.fill(query)
        await expect(palette.getByRole('menuitemradio').first()).toContainText(text)
        await page.keyboard.press('Enter')
        await expect(palette).toBeHidden()
        await expect(chip).toContainText(text)
        await expect(editor).toHaveText('')
        await settled()
      }

      await openPalette()
      await search.fill('switch model')
      await page.keyboard.press('Enter')
      const back = palette.getByTestId('command-palette-setting-back')
      await expect(back).toHaveText('Model')
      await expect(palette.getByRole('menuitemradio', { checked: true })).toContainText('Opus')
      await page.keyboard.press('Escape')
      await expect(back).toBeHidden()
      await expect(search).toHaveValue('switch model')
      await page.keyboard.press('Enter')
      await search.fill('haiku')
      await page.keyboard.press('Enter')
      await expect(palette).toBeHidden()
      await expect(model).toContainText('Haiku')
    })
  }

  test('completes slash commands and shows argument hints', async ({ page, completionSession: _session }) => {
    const editor = await focusComposer(page)
    // 1. Slash skill completion opens, inserts on Tab, and displays ghost argument_hint for parameterized skills.
    await page.keyboard.type('/comp')
    const popover = page.getByTestId('completion-popover')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /\/compact/ })).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(popover).toBeHidden()
    await expect(editor).toContainText('/compact')

    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    await page.keyboard.type('/bt')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /\/btw/ })).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(popover).toBeHidden()
    await expect(editor).toContainText('/btw')
    await expect(editor.getByTestId('completion-argument-hint')).toBeVisible()
    await expect(editor.getByTestId('completion-argument-hint')).toHaveText('[question]')
  })

  test('replaces and reverts shortcodes and keeps Enter passive', async ({ page, completionSession: _session, modelScript }) => {
    const editor = await focusComposer(page)
    const popover = page.getByTestId('completion-popover')
    // 2. Emoji Tab completion, closing-delimiter auto-replace + 1-Backspace atomic revert, and invisible entity guard.
    await page.keyboard.type(':laugh')
    await expect(popover).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(popover).toBeHidden()
    await expect(editor).toContainText('😆')

    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    await page.keyboard.type(':laugh:')
    await expect(editor).toContainText('😆')
    await page.keyboard.press('Backspace')
    await expect(editor).toContainText(':laugh:')

    await page.keyboard.type(' :slight_smile: :raised_hand_with_part_between_middle_and_ring_fingers:')
    await expect(editor).toContainText('🙂 🖖')
    await page.keyboard.press('Backspace')
    await expect(editor).toContainText('🙂 :raised_hand_with_part_between_middle_and_ring_fingers:')

    await page.keyboard.type(' &middot;')
    await expect(editor).toContainText('·')
    await page.keyboard.press('Backspace')
    await expect(editor).toContainText('&middot;')

    // Invisible entity `&nbsp;` never auto-replaces.
    await page.keyboard.type(' &nbsp;')
    await expect(editor).toContainText('&nbsp;')

    // Clear composer for passive Enter check on `:` popup.
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    // 3. Passive Enter on `:` sends in enter-sends mode when un-arrowed instead of accepting a popup item.
    await page.getByTestId('composer-plus-trigger').click()
    await page.getByTestId('composer-plus-popover').getByRole('menuitemcheckbox', { name: /^Send with / }).click()
    await focusComposer(page)
    await modelScript.queue({ text: 'Passive enter acknowledged.' })
    await page.keyboard.type(`${modelScript.prompt('Note').replace(/\n+/g, ' ')} :sm`)
    await expect(popover).toBeVisible()
    await page.keyboard.press('Enter')
    await modelScript.waitForSteps()
    await waitForAgentIdle(page)
    await expect(messageBubbles(page).filter({ hasText: ':sm' }).first()).toBeVisible()
    await expect(messageBubbles(page).filter({ hasText: 'Passive enter acknowledged.' }).first()).toBeVisible()
    // Restore default cmd-enter-sends mode.
    await page.getByTestId('composer-plus-trigger').click()
    await page.getByTestId('composer-plus-popover').getByRole('menuitemcheckbox', { name: /^Send with / }).click()
  })

  test('mentions a memory entry by a word deep in its text', async ({ page, completionSession: _session, leapmuxServer }) => {
    // The shell compares only the title and the start of the text, so the search index must find this word.
    await addMemoryEntryViaAPI(leapmuxServer, 'Ledger export', `${'The export runs each night after the books close. '.repeat(4)}Quarantined rows need a manual check.`)
    const editor = await focusComposer(page)
    await page.keyboard.type('@quarantine')
    const option = page.getByTestId('completion-popover').getByRole('option', { name: /Ledger export/ })
    await expect(option).toContainText('Quarantined rows')
    await option.click()
    await expect(editor.locator('[data-leapmux-mention="memory"]')).toContainText('Ledger export')
  })

  test('scrolls two-line completion rows without compressing the text or hiding the keyboard hints', async ({ page, completionSession: _session }) => {
    const editor = await focusComposer(page)
    await page.keyboard.type(':sm')
    const popover = page.getByTestId('completion-popover')
    const options = popover.getByRole('option')
    await expect(options.first()).toBeVisible()
    const geometry = await options.evaluateAll((rows) => {
      const list = rows[0]!.closest('[role="listbox"]')!
      const scroller = Array.from(list.children).find(child => child.contains(rows[0]!))!
      return {
        scrollable: scroller.scrollHeight > scroller.clientHeight,
        crowded: rows.filter(row => row.scrollHeight > row.clientHeight).map(row => row.textContent),
      }
    })
    expect.soft(geometry.scrollable).toBe(true)
    expect.soft(geometry.crowded).toEqual([])
    await page.keyboard.press('ArrowUp')
    await expect(options.last()).toHaveAttribute('aria-selected', 'true')
    await expect(options.last()).toBeInViewport({ ratio: 0.98 })
    await expect(popover.getByText('Navigate')).toBeVisible()
    await expect(popover.getByRole('group', { name: 'Emoji skin tone' })).toBeVisible()
    await expect(editor).toBeFocused()
  })

  test('keeps the skill name and source visible when a 120-character hint overflows the palette row', async ({ page, completionSession: _session }) => {
    await focusComposer(page)
    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
    const palette = page.getByTestId('command-palette')
    const search = palette.getByTestId('command-palette-search')
    await search.fill('/deploy-check')
    const row = palette.getByRole('menuitemradio').filter({ hasText: '/deploy-check' })
    const label = row.getByTestId(/-label$/)
    const hint = row.getByText(longArgumentHint, { exact: true })
    const source = row.getByText('Project', { exact: true })
    await expect(hint).toBeAttached()
    await expect(label).toHaveText('/deploy-check')
    expect(await label.evaluate(el => el.clientWidth > 0 && el.scrollWidth <= el.clientWidth)).toBe(true)
    await expect(hint).toHaveCSS('text-overflow', 'ellipsis')
    expect(await hint.evaluate(el => el.clientWidth > 0 && el.scrollWidth > el.clientWidth)).toBe(true)
    await expect(source).toBeInViewport()
    const hintBox = (await hint.boundingBox())!
    expect(hintBox.x + hintBox.width).toBeLessThanOrEqual((await source.boundingBox())!.x)
    expect(await row.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)

    await search.fill('/code-review')
    const review = palette.getByRole('menuitemradio').filter({ hasText: '/code-review' })
    const reviewLabel = review.getByTestId(/-label$/)
    await expect(reviewLabel).toHaveText('/code-review')
    const tag = review.locator('.badge')
    const origin = review.getByText('Built-in', { exact: true })
    await expect(origin).toBeVisible()
    const tagBox = (await tag.boundingBox())!
    const rowBox = (await review.boundingBox())!
    expect(tagBox.width).toBeGreaterThan(rowBox.width / 2)
    expect((await origin.boundingBox())!.x - tagBox.x - tagBox.width).toBeCloseTo(8, 0)
    expect(await reviewLabel.evaluate(el => el.clientWidth > 0 && el.scrollWidth === el.clientWidth)).toBe(true)
    expect(await review.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  })

  test('matches the Files filter tabs in both category bars and keeps the active result distinct', async ({ page, completionSession: _session }) => {
    const pillStyle = (tab: Locator) => tab.evaluate((el) => {
      const { backgroundColor, color, borderRadius, borderWidth, boxShadow } = getComputedStyle(el)
      return { backgroundColor, color, borderRadius, borderWidth, boxShadow }
    })
    const selectedStyle = await pillStyle(page.getByTestId('files-filter-all'))
    const checkCategories = async (panel: Locator) => {
      const bar = panel.getByRole('tablist', { name: /categories$/ })
      await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)')
      await expect(bar).toHaveCSS('border-radius', '0px')
      await expect(bar).toHaveCSS('border-width', '0px 0px 1px')
      await expect.poll(() => pillStyle(bar.getByRole('tab', { selected: true }))).toEqual(selectedStyle)
    }

    await focusComposer(page)
    await page.keyboard.type('@retryInv')
    const popup = page.getByTestId('completion-popover')
    await expect(popup.getByRole('option', { name: /retryInvoice\.ts/ })).toBeVisible()
    await checkCategories(popup)
    const result = popup.getByRole('option', { selected: true })
    const highlight = await result.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(highlight).not.toBe(selectedStyle.backgroundColor)
    await page.keyboard.press('Escape')

    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+Period`)
    const picker = page.getByTestId('emoji-picker')
    await checkCategories(picker)
    await expect(picker.getByRole('gridcell', { selected: true })).toHaveCSS('background-color', highlight)
  })

  test('inserts a toned emoji from the shortcut, shares the preference and restores focus in both editors', async ({ page, completionSession: _session }) => {
    const editor = await focusComposer(page)
    await page.keyboard.type('Hello!')
    await page.keyboard.press('ArrowLeft')
    await expect(page.getByTestId('emoji-picker-trigger')).toHaveCount(0)
    const mod = platformModifier(process.platform)
    await page.keyboard.press(`${mod}+Shift+Period`)
    const picker = page.getByTestId('emoji-picker')
    const search = picker.getByRole('combobox', { name: 'Search emoji' })
    await expect(search).toBeFocused()
    await expect(picker.getByRole('tab', { name: 'Smileys & Emotion' })).toHaveAttribute('aria-selected', 'true')
    const liveBox = (await picker.boundingBox())!
    expect(liveBox.y + liveBox.height).toBeLessThanOrEqual((await editor.locator('p').first().boundingBox())!.y)
    await search.fill('wave')
    await picker.getByRole('button', { name: 'Medium skin tone', exact: true }).click()
    const wave = picker.getByRole('gridcell', { name: 'waving hand', exact: true })
    await expect(wave).toHaveText('👋🏽')
    await wave.click()
    await expect(picker).toBeHidden()
    await expect(editor).toBeFocused()
    await expect(editor).toHaveText('Hello👋🏽!')
    await page.keyboard.press('End')
    await page.keyboard.type(' :wave')
    const popup = page.getByTestId('completion-popover')
    await expect(popup.getByRole('option').first()).toContainText('👋🏽')
    await page.keyboard.press('Escape')
    await page.keyboard.press(`${mod}+Shift+Period`)
    await expect(picker.getByRole('tab', { name: 'Recent' })).toHaveAttribute('aria-selected', 'true')
    await expect(wave).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(editor).toBeFocused()

    await page.locator('[data-testid="new-tab-button"]:visible').first().click()
    const launcher = visibleLauncher(page)
    const draft = launcherPrompt(launcher)
    await draft.click()
    await page.keyboard.type('Ship it!')
    await page.keyboard.press('Shift+ArrowLeft')
    await expect(launcher.getByTestId('emoji-picker-trigger')).toHaveCount(0)
    await page.keyboard.press(`${mod}+Shift+Period`)
    await search.fill('rocket')
    await expect(picker.getByRole('gridcell').first()).toHaveText('🚀')
    await page.keyboard.press('Enter')
    await expect(draft).toBeFocused()
    await expect(draft).toHaveText('Ship it🚀')
    await page.keyboard.press(`${mod}+Shift+P`)
    const palette = page.getByTestId('command-palette')
    await palette.getByTestId('command-palette-search').fill('/unicode')
    await expect(palette.getByRole('menuitemradio').first()).toContainText('LeapMux')
    await page.keyboard.press('Enter')
    await expect(picker.getByRole('combobox', { name: 'Search Unicode characters' })).toBeFocused()
    const lineBottom = await draft.evaluate((el) => {
      const range = el.ownerDocument.createRange()
      range.selectNodeContents(el.querySelector('p')!.lastChild!)
      range.collapse(false)
      return range.getBoundingClientRect().bottom
    })
    expect((await picker.boundingBox())!.y).toBe(Math.round(lineBottom + 6))
    await page.keyboard.press('Escape')
    await expect(draft).toBeFocused()
  })

  test('centers long Unicode arrows inside their selected cells', async ({ page, completionSession: _session }) => {
    await focusComposer(page)
    await page.keyboard.press(`${platformModifier(process.platform)}+Alt+Period`)
    const picker = page.getByTestId('emoji-picker')
    await picker.getByRole('tab', { name: 'Arrows' }).click()
    for (const arrow of ['⟶', '⟺']) {
      const cell = picker.getByRole('gridcell').filter({ hasText: arrow })
      await cell.hover()
      await expect(cell).toHaveAttribute('aria-selected', 'true')
      expect(await cell.textContent()).toBe(arrow)
      const box = (await cell.boundingBox())!
      const x = Math.round(box.x)
      const y = Math.round(box.y)
      const clip = { x, y, width: Math.round(box.x + box.width) - x, height: Math.round(box.y + box.height) - y }
      // Measure painted pixels. A text range includes the font's ascent and descent.
      const png = await page.screenshot({ clip, scale: 'css', animations: 'disabled' })
      const ink = await page.evaluate(async (encoded) => {
        const bytes = Uint8Array.from(atob(encoded), ch => ch.charCodeAt(0))
        const image = await createImageBitmap(new Blob([bytes], { type: 'image/png' }))
        const { width, height } = image
        const ctx = new OffscreenCanvas(width, height).getContext('2d')!
        ctx.drawImage(image, 0, 0)
        image.close()
        const { data } = ctx.getImageData(0, 0, width, height)
        const background = 4 * (width + Math.floor(width / 2))
        let left = width
        let right = width
        let top = height
        let bottom = height
        // Skip the rounded corners and ignore faint antialiasing at the edges.
        for (let row = 4; row < height - 4; row++) {
          for (let col = 0; col < width; col++) {
            const pixel = 4 * (row * width + col)
            if (Math.max(
              Math.abs(data[pixel]! - data[background]!),
              Math.abs(data[pixel + 1]! - data[background + 1]!),
              Math.abs(data[pixel + 2]! - data[background + 2]!),
            ) < 48) {
              continue
            }
            left = Math.min(left, col)
            right = Math.min(right, width - 1 - col)
            top = Math.min(top, row)
            bottom = Math.min(bottom, height - 1 - row)
          }
        }
        return { left, right, top, bottom, width: width - left - right, height: height - top - bottom }
      }, png.toString('base64'))
      expect(ink.width).toBeGreaterThan(0)
      expect(ink.height).toBeGreaterThan(0)
      expect(Math.min(ink.left, ink.right)).toBeGreaterThanOrEqual(4)
      expect(Math.abs(ink.left - ink.right)).toBeLessThanOrEqual(2)
      expect(Math.abs(ink.top - ink.bottom)).toBeLessThanOrEqual(3)
      expect(await cell.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0)
      await expect(cell).toHaveCSS('font-size', '18px')
      expect(box.width).toBeCloseTo(await cell.evaluate(el => el.parentElement!.clientWidth / 8), 0)
    }
  })

  test('opens the Unicode grid from the shortcut and switches modes without losing the selection', async ({ page, completionSession: _session }) => {
    const editor = await focusComposer(page)
    await page.keyboard.type('A?B')
    await page.keyboard.press('ArrowLeft')
    await page.keyboard.press('Shift+ArrowLeft')
    await page.keyboard.press(`${platformModifier(process.platform)}+Alt+Period`)
    const picker = page.getByTestId('emoji-picker')
    const search = picker.getByRole('combobox', { name: 'Search Unicode characters' })
    await expect(search).toBeFocused()
    await picker.getByRole('tab', { name: 'Emoji', exact: true }).click()
    await expect(picker.getByRole('combobox', { name: 'Search emoji' })).toBeVisible()
    await picker.getByRole('tab', { name: 'Unicode', exact: true }).click()
    await search.fill('&LongRightArrow;')
    await expect(picker.getByRole('gridcell').first()).toHaveText('⟶')
    await expect(picker).toContainText('U+27F6')
    await page.keyboard.press('Enter')
    await expect(editor).toHaveText('A⟶B')
    await expect(editor).toBeFocused()
  })

  test('opens both picker modes from Commands and slash mode in the palette', async ({ page, completionSession: _session }) => {
    const editor = await focusComposer(page)
    const mod = platformModifier(process.platform)
    const picker = page.getByTestId('emoji-picker')
    await page.keyboard.type('Draft')
    for (const [query, tab, hint] of [
      ['>Insert Emoji', 'Emoji', /Shift\+\.|⇧⌘\./],
      ['>Insert Unicode Character', 'Unicode', /Alt\+\.|⌥⌘\./],
      ['/emoji', 'Emoji', /LeapMux/],
      ['/unicode', 'Unicode', /LeapMux/],
    ] as const) {
      await page.keyboard.press(`${mod}+Shift+P`)
      const palette = page.getByTestId('command-palette')
      await palette.getByTestId('command-palette-search').fill(query)
      await expect(palette.getByRole('menuitemradio').first()).toContainText(hint)
      await page.keyboard.press('Enter')
      await expect(picker.getByRole('tab', { name: tab, exact: true })).toHaveAttribute('aria-selected', 'true')
      await expect(picker.getByRole('combobox')).toBeFocused()
      await page.keyboard.press('Escape')
      await expect(editor).toBeFocused()
      await expect(editor).toHaveText('Draft')
    }
  })

  test('consumes local picker commands in live and draft editors without sending a message', async ({ page, completionSession: _session }) => {
    const picker = page.getByTestId('emoji-picker')
    const editor = await focusComposer(page)
    const mod = platformModifier(process.platform)
    for (const surface of ['chat', 'draft']) {
      if (surface === 'draft')
        await page.locator('[data-testid="new-tab-button"]:visible').first().click()
      const input = surface === 'chat' ? editor : launcherPrompt(visibleLauncher(page))
      await input.click()
      for (const [token, search, glyph] of [['/emoji', 'rocket', '🚀'], ['/unicode', '2192', '→']] as const) {
        await page.keyboard.press(`${mod}+A`)
        await page.keyboard.type(token)
        const option = page.getByTestId('completion-popover').getByRole('option', { selected: true })
        await expect(option).toContainText(token)
        await expect(option).toContainText('LeapMux')
        await page.keyboard.press(token === '/emoji' ? 'Tab' : 'Enter')
        await expect(picker.getByRole('combobox')).toBeFocused()
        await expect(input).toHaveText('')
        await picker.getByRole('combobox').fill(search)
        const first = picker.getByRole('gridcell').first()
        await expect(first).toHaveText(glyph)
        await first.click()
        await expect(input).toHaveText(glyph)
        await expect(input).toBeFocused()
      }
    }
    await expect(userBubbles(page)).toHaveCount(0)
  })

  test('filters mentions from the keyboard without leaving the composer', async ({ page, completionSession: _session }) => {
    const editor = await focusComposer(page)
    await page.keyboard.type('@retryInv')
    const popover = page.getByTestId('completion-popover')
    await expect(popover.getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('Alt+ArrowRight')
    await expect(popover.getByRole('tab', { name: 'Files' })).toHaveAttribute('aria-selected', 'true')
    await expect(popover.getByRole('option', { name: /retryInvoice\.ts/ })).toBeVisible()
    await expect(editor).toBeFocused()
    await page.keyboard.press('Alt+ArrowLeft')
    await expect(popover.getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('Escape')
    await expect(popover).toBeHidden()
    await expect(editor).toContainText('@retryInv')
  })

  test('opens, removes, sends, and quotes mention chips', async ({ page, completionSession, modelScript }) => {
    const { secondAgentId } = completionSession
    const editor = composerEditor(page)
    const popover = page.getByTestId('completion-popover')
    // 4. `@` file, tab, and memory mentions insert atomic inline mention chips with Open/Remove actions,
    //    render clickable chips with hover tooltips + read-only skill chip popover, and round-trip via Quote.
    await focusComposer(page)
    await page.keyboard.type('@retryInv')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /retryInvoice\.ts/ }).first()).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(popover).toBeHidden()

    const editorFileChip = editor.locator('[data-leapmux-mention="file"]')
    await expect(editorFileChip).toHaveAttribute('data-mention-id', 'src/retryInvoice.ts')
    await expect(editorFileChip).toContainText('retryInvoice.ts')

    // Click the inline chip to open the Open/Remove action strip, then click Remove.
    await editorFileChip.click()
    const chipToolbar = page.getByRole('toolbar', { name: 'Mention actions' })
    await expect(chipToolbar).toBeVisible()
    await expect(chipToolbar.getByRole('button', { name: 'Open' })).toBeVisible()
    await chipToolbar.getByRole('button', { name: 'Remove' }).click()
    await expect(editorFileChip).toHaveCount(0)

    // Insert file, tab, and memory mentions into one message and send.
    await modelScript.queue({
      text: 'Checked [src/retryInvoice.ts](leapmux:file/src/retryInvoice.ts) and [compact](leapmux:skill/compact).',
    })
    await focusComposer(page)
    await page.keyboard.type(`${modelScript.prompt('Check')} @retryInv`)
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /retryInvoice\.ts/ }).first()).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(popover).toBeHidden()

    await page.keyboard.type('@tab:Billing')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /Billing Reviewer/ }).first()).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(popover).toBeHidden()
    await expect(editor.locator('[data-leapmux-mention="agent"]')).toHaveCount(1)

    await page.keyboard.type('@memory:Retry')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /Retry Invoice Runbook/ }).first()).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(popover).toBeHidden()
    await expect(editor.locator('[data-leapmux-mention="memory"]')).toHaveCount(1)

    await page.keyboard.press(`${platformModifier(process.platform)}+Enter`)
    await modelScript.waitForSteps()
    await waitForAgentIdle(page)

    const sentUserBubble = userBubbles(page).filter({ hasText: 'Retry Invoice Runbook' }).first()
    await expect(sentUserBubble.locator('[data-leapmux-mention="file"]').first()).toContainText('retryInvoice.ts')
    await expect(sentUserBubble.locator(`[data-leapmux-mention="agent"][data-mention-href*="leapmux:agent/${secondAgentId}"]`)).toBeVisible()
    await expect(sentUserBubble.locator('[data-leapmux-mention="memory"]').first()).toContainText('Retry Invoice Runbook')

    const transcriptFileChip = messageBubbles(page).locator('[data-leapmux-mention="file"]').first()
    await expect(transcriptFileChip).toBeVisible()
    await transcriptFileChip.hover()
    const chipTooltip = page.locator('[role="tooltip"]:visible').first()
    await expect(chipTooltip).toBeVisible()
    await expect(chipTooltip).toContainText('retryInvoice.ts')

    // Quote the assistant message containing rendered mention chips and verify chip round-trip into composer blockquote.
    const assistantWithChips = messageBubbles(page)
      .filter({ hasText: 'Checked' })
      .filter({ has: page.locator('[data-leapmux-mention="skill"]') })
      .first()
    const assistantRow = assistantWithChips.locator('..')
    await assistantRow.hover()
    const quoteButton = assistantRow.getByTestId('message-quote')
    await expect(quoteButton).toBeVisible()
    await quoteButton.click()
    await expect(composerEditor(page).locator('blockquote')).toBeVisible()
    await expect(composerEditor(page).locator('blockquote [data-leapmux-mention="file"]')).toContainText('retryInvoice.ts')
    await expect(composerEditor(page).locator('blockquote [data-leapmux-mention="skill"]')).toContainText('compact')

    // Clear quoted draft and exercise the read-only skill chip popover.
    await focusComposer(page)
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    const skillChip = messageBubbles(page).locator('[data-leapmux-mention="skill"]').first()
    await expect(skillChip).toBeVisible()
    await skillChip.click()
    const skillPopover = page.getByTestId('skill-mention-info-popover')
    await expect(skillPopover).toBeVisible()
    await skillPopover.getByRole('button', { name: 'Insert into Composer' }).click()
    await expect(skillPopover).toBeHidden()
    await expect(composerEditor(page)).toContainText('/compact')
  })

  test('prepares and runs skills from the Command Palette', async ({ page, completionSession: _session, modelScript }) => {
    await sendScriptedTurn(page, modelScript)
    // 5. Command Palette `/` skill mode:
    //    (a) Enter on non-fast-path skill prepares `/btw ` at composer start preserving existing draft text.
    await focusComposer(page)
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')
    await page.keyboard.type('check billing')

    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
    const palette = page.getByTestId('command-palette')
    await expect(palette).toBeVisible()
    const search = page.getByTestId('command-palette-search')
    await search.fill('/btw')
    await expect(page.getByTestId('command-palette-skill-target')).toBeVisible()
    await expect(page.getByTestId('command-palette-skill-preview')).toContainText('/btw')
    await expect(page.getByTestId('command-palette-run-key-hint')).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(palette).toBeHidden()
    await expect(composerEditor(page)).toContainText('/btw')
    await expect(composerEditor(page)).toContainText('check billing')

    //    (b) Explicit Run button / Mod+Enter dispatches a project skill immediately without preparing in composer.
    await focusComposer(page)
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')
    await modelScript.queue({ text: 'Deploy check acknowledged.' })
    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
    await expect(palette).toBeVisible()
    await search.fill('/deploy-check')
    await expect(page.getByTestId('command-palette-skill-preview')).toContainText('/deploy-check')
    await page.getByTestId('command-palette-run-skill').click()
    await expect(palette).toBeHidden()
    await expect(composerEditor(page)).toHaveText('')
    await modelScript.waitForSteps()
    await waitForAgentIdle(page)
    await expect(messageBubbles(page).filter({ hasText: 'Deploy check acknowledged.' }).first()).toBeVisible()

    //    (c) Fast-path Enter on `/compact` (empty idle composer) dispatches immediately instead of preparing.
    //        Preserve the scenario marker in the compacted summary so any subsequent unmarked turn stays routed to `modelScript`.
    const compactRuleName = 'autocompletion-compact-summary'
    await modelScript.rule({
      name: compactRuleName,
      when: { user: CLAUDE_SUMMARIZER_PATTERN },
      respond: { text: modelScript.prompt('Compacted summary for autocompletion E2E.') },
    })

    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
    await expect(palette).toBeVisible()
    await search.fill('/compact')
    await expect(page.getByTestId('command-palette-skill-preview')).toContainText('/compact')
    await page.keyboard.press('Enter')
    await expect(palette).toBeHidden()
    await expect(composerEditor(page)).toHaveText('')
    await expect.poll(
      async () => (await modelScript.status()).ruleMatches[compactRuleName] ?? 0,
      'the /compact summarizer request reached the mock model',
    ).toBeGreaterThan(0)
    await expect(
      userBubbles(page).filter({ hasText: '/compact' }).or(compactionNoticeRows(page)).first(),
    ).toBeVisible()
    await waitForAgentIdle(page)

    // Verify assistant row helper stays clean when quoting or reading transcript.
    await expect(firstAssistantMessageRow(page)).toBeVisible()
  })

  test('inserts a Codex skill into an agent draft', async ({ page, completionSession: _session }) => {
    // 6. Draft tab view: opening a new draft tab offers predicted skills on `/` and switches to Codex `$` insertion.
    await page.locator('[data-testid="new-tab-button"]:visible').first().click()
    const launcher = visibleLauncher(page)
    await expect(launcher).toBeVisible()
    const draftEditor = launcherPrompt(launcher)
    await expect(draftEditor).toBeVisible()
    await draftEditor.click()
    await page.keyboard.type('/comp')
    const launcherPopover = launcher.getByTestId('launcher-box').getByTestId('completion-popover')
    await expect(launcherPopover).toBeVisible()
    await expect(launcherPopover.getByRole('option', { name: /\/compact/ })).toBeVisible()
    await expect.poll(async () => {
      const lineBottom = await draftEditor.evaluate((el) => {
        const range = el.ownerDocument.createRange()
        range.selectNodeContents(el.querySelector('p')!)
        return range.getBoundingClientRect().bottom
      })
      return (await launcherPopover.boundingBox())!.y - Math.round(lineBottom)
    }, { timeout: 3000 }).toBe(6)
    await page.keyboard.press('Escape')

    // Switch draft provider to Codex and verify `/` skill completion inserts Codex's `$deploy-check`.
    await launcher.getByTestId('launcher-model-picker-trigger').click()
    const pickerMenu = page.locator('[data-testid="launcher-model-picker-menu"]:visible')
    await expect(pickerMenu).toBeVisible()
    await pickerMenu.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`).click()
    await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
    await draftEditor.click()
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')
    await page.keyboard.type('/deploy')
    await expect(launcherPopover).toBeVisible()
    await expect(launcherPopover.getByRole('option', { name: /\$deploy-check/ })).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(launcherPopover).toBeHidden()
    await expect(draftEditor).toContainText('$deploy-check')
  })

  test('renders touch-friendly docked completion sheet on a narrow mobile viewport (390x844)', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace
    const repo = createGitRepo(dataDir, 'autocompletion-mobile-e2e')
    commitFile(repo, 'src/mobile.ts', 'export const mobile = true\n', 'Add mobile')

    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
    await page.setViewportSize({ width: 390, height: 844 })

    const editor = await focusComposer(page)
    await page.keyboard.type('Looks good :sparkle')
    const popover = page.getByTestId('completion-popover')
    await expect(popover).toBeVisible()

    await expect(popover.getByRole('group', { name: 'Emoji skin tone' })).toBeVisible()
    await expect(popover.getByText('Navigate')).toBeHidden()
    const box = await popover.boundingBox()
    expect(box).not.toBeNull()
    expect(box!.x).toBeGreaterThanOrEqual(0)
    expect(box!.x + box!.width).toBeLessThanOrEqual(391)

    const firstRow = popover.getByRole('option').first()
    await expect(firstRow).toBeVisible()
    const rowBox = await firstRow.boundingBox()
    expect(rowBox).not.toBeNull()
    expect(rowBox!.height).toBeGreaterThanOrEqual(40)
    // The result count changes while typing. The footer must stay above the text.
    await expect(firstRow).toContainText(':sparkle:')
    await expect.poll(async () => {
      const popup = (await popover.boundingBox())!
      const line = (await editor.locator('p').first().boundingBox())!
      return line.y - popup.y - popup.height
    }, { timeout: 3000 }).toBeGreaterThanOrEqual(0)
    await page.keyboard.press('Escape')
    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+Period`)
    const picker = page.getByTestId('emoji-picker')
    const cells = picker.getByRole('gridcell')
    await expect(cells.first()).toBeVisible()
    await expect(cells.first()).toHaveCSS('height', '42px')
    await expect(cells.first()).toHaveCSS('width', '42px')
    expect(await picker.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    const pickerBox = (await picker.boundingBox())!
    expect(pickerBox.x).toBeGreaterThanOrEqual(8)
    expect(pickerBox.width).toBe(374)
    expect(pickerBox.x + pickerBox.width).toBeLessThanOrEqual(382)
  })
})
