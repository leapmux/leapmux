/**
 * End-to-end coverage of `leapmux tab status`.
 *
 * Go tests cover the request, the validation and the Worker's store. This spec
 * runs the CLI against the real Hub and Worker, and observes the status beside
 * the tab's title in the tab bar and in the sidebar, across a reload, which
 * the Worker answers from its bootstrap replay, and after a clear.
 */

import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { contrast } from '~/styles/colorMath'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { tabbarLabels } from './helpers/tabLabels'
import { tabIdSelector } from './helpers/tabSelectors'
import { typeInTerminal } from './helpers/terminal'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import { openAgentInfoCard, openTerminalViaUI, sidebarLeafLabels, stableBox, tabById, waitForWorkspaceReady, workspaceChildren } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'

/** The sidebar row of one tab, below the visible row of its workspace. */
function sidebarLeaf(page: Page, workspaceId: string, tabId: string) {
  return workspaceChildren(page, workspaceId).locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(tabId)}`)
}

async function expectFirstLineAligned(label: Locator, value: Locator) {
  const firstLine = (target: Locator) => target.evaluate((el) => {
    const range = document.createRange()
    range.selectNodeContents(el)
    const line = range.getClientRects()[0]!
    return line.top + line.height / 2
  })
  const [labelY, valueY] = await Promise.all([firstLine(label), firstLine(value)])
  expect(Math.abs(labelY - valueY)).toBeLessThanOrEqual(1)
}

/** Measure the painted fill as well as its track. Both must stay inside the badge. */
async function expectBadgeProgress(row: Locator, percent: number) {
  const badge = row.getByTestId('tab-status')
  const track = badge.getByRole('progressbar')
  await expect(track).toHaveAttribute('aria-valuenow', String(percent))
  await expect(badge.getByTestId('tab-status-value')).toHaveText(`${percent}%`)
  await expect(badge.getByTestId('tab-status-value')).toBeVisible()
  const box = await stableBox(badge)
  expect(await track.boundingBox()).toEqual(box)
  expect(box.width).toBeLessThan((await stableBox(row)).width)
  await expect.poll(() => track.evaluate(el => Number.parseFloat(getComputedStyle(el, '::before').width)))
    .toBeCloseTo(box.width * percent / 100, 1)
}

async function expectProgressRing(row: Locator) {
  const badge = row.getByTestId('tab-status')
  const ring = badge.getByRole('progressbar')
  await expect(ring).toHaveAttribute('aria-valuenow', '60')
  await expect(ring).toHaveCSS('background-image', /conic-gradient.*60%/)
  await expect(ring).toHaveCSS('mask-image', /radial-gradient/)
  await expect(badge.getByTestId('tab-status-text')).toBeHidden()
  await expect(badge.getByTestId('tab-status-value')).toBeHidden()
  const box = await stableBox(ring)
  expect(box.width).toBe(14)
  expect(box.height).toBe(14)
}

test.describe('control CLI tab status', () => {
  test('shows live Agent Info across the tab bar, sidebar, and tab sheet', async ({ page, leapmuxServer }) => {
    const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, leapmuxServer, 'Tab details', {
      agentTitles: ['Build', 'Review'],
    })
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const parent = agentIds[0]!
    const child = agentIds[1]!
    const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string }
    const split = await runCLI(cli, ['tile', 'split', layout.root_node_id, '--direction', 'horizontal']) as { leaf_tile_with_empty_tabs_id: string }
    await runCLI(cli, ['tab', 'move', child, '--tile', split.leaf_tile_with_empty_tabs_id])
    await runCLI(cli, ['tab', 'set-parent', child, parent])
    await runCLI(cli, ['tab', 'pin', parent])
    await runCLI(cli, ['tab', 'status', 'set', parent, 'Running the integration tests', '--progress', '42'])

    const tab = tabById(page, parent)
    const leaf = sidebarLeaf(page, workspaceId, parent)
    const card = page.getByTestId('agent-tab-info')
    const status = card.getByTestId('info-row-tab-status')
    const targets = [
      tab.getByRole('tab').locator('svg').first(),
      tab.getByRole('tab').getByText('Build', { exact: true }),
      tab.getByTestId('tab-status'),
      leaf.getByTestId('sidebar-tab-label'),
      leaf.getByTestId('tab-status'),
    ]
    await expect(tab.getByRole('tab')).toHaveAccessibleDescription('Pinned, 1 child tab, Running the integration tests (42%)')
    for (const target of targets) {
      await page.mouse.move(0, 0)
      await expect(card).toBeHidden()
      await target.hover({ position: { x: 3, y: 5 } })
      await expect(card).toBeVisible()
      await expect(card.getByText('Build', { exact: true })).toBeVisible()
      await expect(card.getByText('Pinned · 1 child tab')).toBeVisible()
      await expect(card.getByTestId('info-row-agent-type')).toBeVisible()
      await expect(status.getByText('Status', { exact: true })).toBeVisible()
      await expect(status.getByTestId('tab-status-text')).toHaveText('Running the integration tests')
      await expect(status.getByTestId('tab-status-value')).toHaveText('42%')
      await expect(page.getByRole('tooltip')).toHaveCount(0)
    }
    await expectFirstLineAligned(status.getByText('Status', { exact: true }), status.getByTestId('tab-status-text'))
    await test.info().attach('tab-details', { body: await card.screenshot(), contentType: 'image/png' })
    await runCLI(cli, ['tab', 'status', 'set', parent, 'Publishing', '--progress', '0'])
    await expect(status.getByTestId('tab-status-text')).toHaveText('Publishing')
    await expect(status.getByTestId('tab-status-value')).toHaveText('0%')
    await runCLI(cli, ['tab', 'set-parent', child, '--top-level'])
    await expect(tab.getByRole('tab')).toHaveAccessibleDescription('Pinned, Publishing (0%)')
    await expect(leaf).toHaveAccessibleDescription('Pinned, Publishing (0%)')
    await page.mouse.move(0, 0)
    await expect(card).toBeHidden()
    await tab.getByRole('tab').click()
    await page.setViewportSize({ width: 620, height: 780 })
    await page.getByTestId('tab-chip').click()
    const sheet = page.getByTestId('tab-sheet')
    const sheetRow = sheet.getByTestId('tab-sheet-row').and(page.locator(tabIdSelector(parent)))
    await sheetRow.getByRole('tab').hover()
    await expect(status.getByTestId('tab-status-text')).toHaveText('Publishing')
    await expect(status.getByTestId('tab-status-value')).toHaveText('0%')
    const longStatus = 'Checking the results of all integration tests across the supported operating systems'
    await runCLI(cli, ['tab', 'status', 'set', parent, longStatus, '--progress', '100', '--tone', 'success'])
    const label = status.getByTestId('tab-status-text')
    await expect(label).toHaveText(longStatus)
    await expect(status.getByTestId('tab-status')).toHaveAttribute('data-variant', 'success')
    await expectBadgeProgress(status, 100)
    expect(await label.evaluate(el => el.clientHeight / Number.parseFloat(getComputedStyle(el).lineHeight))).toBeGreaterThan(1)
    await expectFirstLineAligned(status.getByText('Status', { exact: true }), label)
    expect(await label.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    expect(await card.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    await test.info().attach('sheet-agent-info', { body: await card.screenshot(), contentType: 'image/png' })
    await page.keyboard.press('Escape')
    await expect(card).toBeHidden()
    await expect(sheet).toBeInViewport()
  })

  test('keeps progress clear of the strip close button and floats sidebar actions over the row', async ({ page, leapmuxServer }) => {
    const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, leapmuxServer, 'Tab progress', {
      agentTitles: [
        '#783 feat(agent): Restore the workspace after a long interruption',
        'CI Fix Loop',
        'Agent Wyatt',
        'Workspaces, badges and completed messages',
        'Smart watch UI',
      ],
    })
    const agentId = agentIds[0]!
    const tab = tabById(page, agentId)
    await tab.click()
    await page.mouse.move(0, 0)
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Running the tests',
      '--progress',
      '60',
    ])
    await expectBadgeProgress(tab, 60)
    await expect(tab.getByTestId('tab-status-text')).toBeHidden()
    await expect(tab.getByRole('tab')).toHaveAccessibleDescription('Running the tests (60%)')
    const row = page.getByTestId('tab-bar').filter({ has: tab }).locator('../..')
    for (const width of [1280, 1645]) {
      await page.setViewportSize({ width, height: 800 })
      await test.info().attach(`tab-strip-${width}`, { body: await row.screenshot(), contentType: 'image/png' })
      const title = await stableBox(tab.getByRole('tab'))
      const badge = await stableBox(tab.getByTestId('tab-status'))
      const close = await stableBox(tab.getByTestId('tab-close'))
      expect(title.width).toBeGreaterThan(50)
      expect(title.x + title.width).toBeLessThan(badge.x)
      expect(badge.x + badge.width).toBeLessThan(close.x)
    }

    await tabById(page, agentIds[1]!).click()
    await expect(tab).toHaveAttribute('aria-selected', 'false')
    await expectBadgeProgress(tab, 60)
    const leaf = sidebarLeaf(page, workspaceId, agentId)
    await expect(leaf).toHaveAttribute('data-active', 'false')
    await expectBadgeProgress(leaf, 60)
    await expect(leaf.getByTestId('tab-status-text')).toBeHidden()
    const badge = leaf.getByTestId('tab-status')
    const close = leaf.getByTestId('workspace-tab-close')
    const menu = leaf.getByTestId('workspace-tab-menu-trigger')
    await expect(close).toHaveCSS('opacity', '0')
    await expect(menu).toHaveCSS('opacity', '0')
    const restingBadge = await stableBox(badge)
    await test.info().attach('resting-sidebar', { body: await leaf.screenshot(), contentType: 'image/png' })
    await leaf.hover()
    await expect(close).toHaveCSS('opacity', '1')
    await expect(menu).toHaveCSS('opacity', '1')
    const menuBox = await stableBox(menu)
    expect(restingBadge.x + restingBadge.width).toBeCloseTo(menuBox.x + menuBox.width, 0)
    expect(await stableBox(badge)).toEqual(restingBadge)
    await test.info().attach('inactive-sidebar', { body: await leaf.screenshot(), contentType: 'image/png' })

    const { root_node_id: rootId } = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string }
    await runCLI(cli, ['tile', 'make-grid', rootId, '--rows', '1', '--cols', '3'])
    await page.setViewportSize({ width: 1006, height: 800 })
    await expectProgressRing(tab)
  })

  test('distinguishes a text-only status from indeterminate terminal progress', async ({ page, leapmuxServer }) => {
    const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, leapmuxServer, 'Tab activity', {
      agentTitles: ['Review', 'Build'],
    })
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const review = tabById(page, agentIds[0]!)
    await runCLI(cli, ['tab', 'status', 'set', agentIds[1]!, 'In progress'])
    const terminalId = await openTerminalViaUI(page)
    await typeInTerminal(page, 'printf "\\033]9;4;3\\a"')
    await review.getByRole('tab').click()
    await page.mouse.move(0, 0)

    for (const row of [tabById(page, agentIds[1]!), sidebarLeaf(page, workspaceId, agentIds[1]!)]) {
      const badge = row.getByTestId('tab-status')
      await expect(badge.getByTestId('tab-status-text')).toBeVisible()
      await expect(badge).toHaveText('In progress')
      await expect(badge.locator('svg')).toBeVisible()
      await expect(row.getByRole('progressbar')).toHaveCount(0)
    }

    const terminal = tabById(page, terminalId)
    const leaf = sidebarLeaf(page, workspaceId, terminalId)
    for (const row of [terminal, leaf]) {
      const progress = row.getByRole('progressbar', { name: 'Terminal progress' })
      await expect(progress).toHaveAttribute('aria-valuetext', 'In progress')
      await expect(progress).not.toHaveAttribute('aria-valuenow')
      await expect(row.locator('[data-working="true"]')).toBeVisible()
    }
    const value = leaf.getByTestId('tab-status-value')
    await expect(value).toBeVisible()
    await expect(value).toHaveText('In progress')
    const badgeBox = await stableBox(leaf.getByTestId('tab-status'))
    const valueBox = await stableBox(value)
    expect(valueBox.x).toBeGreaterThanOrEqual(badgeBox.x)
    expect(valueBox.x + valueBox.width).toBeLessThanOrEqual(badgeBox.x + badgeBox.width)
    await expect(terminal.getByRole('tab')).toHaveAccessibleDescription('Terminal progress (In progress)')

    const capture = async (state: string) => {
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme })
        await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
        await test.info().attach(`${state}-strip-${colorScheme}`, { body: await page.getByTestId('tab-list').screenshot(), contentType: 'image/png' })
        await test.info().attach(`${state}-sidebar-${colorScheme}`, { body: await workspaceChildren(page, workspaceId).screenshot(), contentType: 'image/png' })
      }
    }
    await capture('activity')

    await runCLI(cli, ['tab', 'rename', terminalId, 'CI'])
    await expect(terminal.getByRole('tab')).toHaveAccessibleName('CI')
    await runCLI(cli, ['tab', 'status', 'set', terminalId, 'Compiling'])
    for (const row of [terminal, leaf]) {
      const badge = row.getByTestId('tab-status')
      const label = badge.getByTestId('tab-status-text')
      await expect(label).toHaveText('Compiling')
      await expect(label).toBeVisible()
      await expect.poll(() => label.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0)
      await expect(badge.getByTestId('tab-status-value')).toBeHidden()
      await expect(badge.getByRole('progressbar')).not.toHaveAttribute('aria-valuenow')
      await expect(row.locator('[data-working="true"]')).toBeVisible()
    }
    await expect(terminal.getByRole('tab')).toHaveAccessibleDescription('Compiling, Terminal progress (In progress)')
    await capture('combined')

    await runCLI(cli, ['tab', 'status', 'clear', terminalId])
    await expect(value).toBeVisible()
    await expect(terminal.getByTestId('tab-status-text')).toHaveCount(0)
  })

  test('shows terminal progress without a status and restores it after an explicit percentage clears', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const id = await openTerminalViaUI(page)
    const tab = tabById(page, id)
    const leaf = sidebarLeaf(page, authenticatedWorkspace.workspaceId, id)
    const title = await tab.getByRole('tab').getAttribute('aria-label')
    await typeInTerminal(page, 'printf "\\033]9;4;4;94\\a"')
    await expectBadgeProgress(tab, 94)
    await expectBadgeProgress(leaf, 94)
    await expect(tab.getByRole('tab')).toHaveAccessibleDescription('Paused (94%)')
    expect(await tabbarLabels(page, 'terminal')).toEqual([title])

    await runCLI(cli, ['tab', 'status', 'set', id, 'Restarting', '--progress', '0'])
    await expectBadgeProgress(tab, 0)
    await runCLI(cli, ['tab', 'status', 'clear', id])
    await expectBadgeProgress(tab, 94)
    await typeInTerminal(page, 'printf "\\033]9;4;0\\a"')
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    await expect(leaf.getByTestId('tab-status')).toHaveCount(0)
  })

  test.describe('phone', () => {
    test.use(COARSE_POINTER_METRICS)

    test('aligns sidebar tab grips with and without a status badge', async ({ page, leapmuxServer }) => {
      await page.setViewportSize({ width: 402, height: 874 })
      await page.emulateMedia({ colorScheme: 'dark' })
      const { workspaceId, agentIds } = await showWorkspaceWithAgents(page, leapmuxServer, 'Release checks', {
        agentTitles: ['Tab ordering', 'Plan Review', 'Implement'],
      })
      const parent = agentIds[0]!
      const review = agentIds[1]!
      const implement = agentIds[2]!
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      for (const id of [review, implement])
        await runCLI(cli, ['tab', 'set-parent', id, parent])
      await runCLI(cli, ['tab', 'status', 'set', parent, 'Verifying plan', '--progress', '60'])
      await runCLI(cli, ['tab', 'status', 'set', implement, 'Committed', '--progress', '100', '--tone', 'success'])
      await page.getByRole('button', { name: 'Toggle Workspaces' }).tap()
      const row = (id: string) => sidebarLeaf(page, workspaceId, id)
      const grip = (id: string) => row(id).getByTestId('sidebar-tab-drag-handle')
      const badge = row(review).getByTestId('tab-status')
      await expect(row(parent).getByTestId('tab-status')).toBeVisible()
      await expect(row(implement).getByTestId('tab-status')).toBeVisible()
      await expect(badge).toHaveCount(0)
      await expect(grip(review)).toBeInViewport()
      const column = (await stableBox(grip(parent))).x
      expect((await stableBox(grip(implement))).x).toBeCloseTo(column)
      await test.info().attach('sidebar-grips', {
        body: await workspaceChildren(page, workspaceId).screenshot({ animations: 'disabled' }),
        contentType: 'image/png',
      })
      expect((await stableBox(grip(review))).x).toBeCloseTo(column)

      await runCLI(cli, ['tab', 'status', 'set', review, 'Reviewing', '--progress', '50'])
      await expect(badge).toBeVisible()
      expect((await stableBox(grip(review))).x).toBeCloseTo(column)
      await runCLI(cli, ['tab', 'status', 'clear', review])
      await expect(badge).toHaveCount(0)
      expect((await stableBox(grip(review))).x).toBeCloseTo(column)
    })

    test('shows a ring in the chip and the full badge in the tab sheet', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      await runCLI(cli, ['tab', 'status', 'set', authenticatedWorkspace.agentId, 'Testing', '--progress', '60'])
      const chip = page.getByTestId('tab-chip')
      await expectProgressRing(chip)
      await expect(chip).toHaveAccessibleDescription('Testing (60%)')
      const idleId = await openAgentViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, undefined, { title: 'Review' })
      await chip.tap()
      const row = page.getByTestId('tab-sheet-row').and(page.locator(tabIdSelector(authenticatedWorkspace.agentId)))
      const idle = page.getByTestId('tab-sheet-row').and(page.locator(tabIdSelector(idleId)))
      // The check sits beside the label. The tab type icon sits inside its own wrapper.
      const check = (item: Locator) => item.getByRole('tab').locator(':scope > svg')
      await expect(row).toBeInViewport()
      await expect(check(row)).toBeVisible()
      await expect(check(idle)).toBeHidden()
      await expect(row.getByTestId('tab-status-text')).toBeVisible()
      await expectBadgeProgress(row, 60)
      await expect(row.getByRole('tab', { selected: true })).toHaveAccessibleDescription('Testing (60%)')
      // The context menu reserves ::before for long-press feedback.
      const highlight = await row.evaluate((el) => {
        const style = getComputedStyle(el, '::after')
        return { opacity: style.opacity, color: style.backgroundColor, content: style.content }
      })
      expect(highlight.content).not.toBe('none')
      expect(highlight.color).not.toBe('rgba(0, 0, 0, 0)')
      expect(highlight.opacity).toBe('1')
      await test.info().attach('status-sheet', { body: await page.getByTestId('tab-sheet').screenshot(), contentType: 'image/png' })

      await idle.getByRole('tab').tap()
      await expect(chip).toContainText('Review')
      await expect(chip).toHaveAccessibleDescription('')
      await expect(chip.getByTestId('tab-status')).toHaveCount(0)
      await chip.tap()
      await expect(check(idle)).toBeVisible()
      await expect(check(row)).toBeHidden()
      await expect(row).toHaveAttribute('aria-selected', 'false')
      await expectBadgeProgress(row, 60)
      await expect(idle.getByTestId('tab-status')).toHaveCount(0)
    })
  })

  test('shows the status and its progress on the tab, and clear removes it', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const tab = tabById(page, agentId)
    const leaf = sidebarLeaf(page, workspaceId, agentId)
    await expect(tab).toBeVisible()

    await runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Running the tests',
      '--progress',
      '40',
      '--tone',
      'warning',
    ])

    for (const row of [tab, leaf]) {
      const status = row.getByTestId('tab-status')
      await expect(status.getByTestId('tab-status-text')).toHaveText('Running the tests')
      await expect(status).toHaveAttribute('data-tone', 'warning')
      await expect(status).toHaveAttribute('data-variant', 'warning')
      await test.info().attach(row === tab
        ? 'status-tab'
        : 'status-leaf', { body: await row.screenshot(), contentType: 'image/png' })
      await expectBadgeProgress(row, 40)
      await expect(status.getByRole('progressbar')).toHaveAttribute('data-tone', 'warning')
    }

    const info = await openAgentInfoCard(page)
    const statusRow = info.getByTestId('info-row-tab-status')
    await expect(statusRow.getByTestId('tab-status')).toHaveAttribute('data-variant', 'warning')
    await expect(statusRow.getByTestId('tab-status-text')).toHaveText('Running the tests')
    await expectBadgeProgress(statusRow, 40)
    await page.keyboard.press('Escape')
    await expect(info).toBeHidden()

    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
      const colors = await tab.getByTestId('tab-status').evaluate((el) => {
        const style = getComputedStyle(el)
        const fill = getComputedStyle(el.querySelector('[role="progressbar"]')!, '::before')
        return { text: style.color, empty: style.backgroundColor, filled: fill.backgroundColor, duration: fill.transitionDuration }
      })
      // Oat sets every reduced-motion transition to 0.01ms. Chromium reports seconds.
      expect(Number.parseFloat(colors.duration)).toBeLessThanOrEqual(0.00001)
      expect(colors.filled).not.toBe(colors.empty)
      expect(contrast(colors.text, colors.filled)).toBeGreaterThanOrEqual(4.5)
      expect(contrast(colors.text, colors.empty)).toBeGreaterThanOrEqual(4.5)
    }
    expect(await sidebarLeafLabels(page, workspaceId)).toEqual([await tab.getByRole('tab').getAttribute('aria-label')])

    // A window that opens later shows the status too: the Worker replays each
    // status that is set when the window subscribes.
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tab.getByTestId('tab-status-text')).toHaveText('Running the tests')

    // A new status replaces the old one whole: no progress, another tone.
    await runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Tests passed',
      '--tone',
      'success',
    ])
    await expect(tab.getByTestId('tab-status-text')).toHaveText('Tests passed')
    await expect(tab.getByTestId('tab-status')).toHaveAttribute('data-tone', 'success')
    await expect(tab.getByRole('progressbar')).toHaveCount(0)

    await runCLI(cli, ['tab', 'status', 'clear', agentId])
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    await expect(leaf.getByTestId('tab-status')).toHaveCount(0)

    // Reloading after clear must keep the status absent, and invalid bounds/tones must fail with usage.
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    await expect(runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Out of bounds',
      '--progress',
      '101',
    ])).rejects.toMatchObject({ code: 'usage' })
    await expect(runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Bad tone',
      '--tone',
      'nonexistent',
    ])).rejects.toMatchObject({ code: 'usage' })
  })

  test('keeps independent status keys through reconnect and clear', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const tab = tabById(page, agentId)
    const leaf = sidebarLeaf(page, workspaceId, agentId)
    await expect(tab).toBeVisible()

    const set = async (key: string, text: string) => runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      text,
      '--key',
      key,
    ])
    const clear = async (key: string) => runCLI(cli, [
      'tab',
      'status',
      'clear',
      agentId,
      '--key',
      key,
    ])
    const list = async () => runCLI(cli, [
      'tab',
      'status',
      'list',
      agentId,
    ])

    await set('build', 'Compiling the project')
    await set('test', 'Running browser tests')
    expect(await list()).toEqual({
      id: agentId,
      statuses: [
        { key: 'test', text: 'Running browser tests', tone: 'neutral' },
        { key: 'build', text: 'Compiling the project', tone: 'neutral' },
      ],
    })
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tab.getByTestId('tab-status-text')).toHaveText('Running browser tests')

    await clear('test')
    for (const row of [tab, leaf])
      await expect(row.getByTestId('tab-status-text')).toHaveText('Compiling the project')
    expect(await list()).toEqual({
      id: agentId,
      statuses: [
        { key: 'build', text: 'Compiling the project', tone: 'neutral' },
      ],
    })
    await clear('build')
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    expect(await list()).toEqual({ id: agentId, statuses: [] })
  })
})
