import { expect } from '@playwright/test'
import { AgentInputKind, AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { domSamplesDuring } from './helpers/domSamples'
import { readNativeInputQueue } from './helpers/nativeInputQueueIdle'
import { gitRepositoryWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { uniqueMarker } from './helpers/shellArguments'
import {
  assistantBubbles,
  closeDraftTab,
  composerEditor,
  loginViaToken,
  openAgentLauncher,
  openPreferencesDialog,
  openWorkspace,
  PLATFORM_MOD,
  queuePauseButton,
  sendMessage,
  tabById,
  useQueuedSendByDefault,
  visibleOnly,
  waitForAgentIdle,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { openProviderAgent, withTestWorkspace } from './helpers/workspace'

interface UsageOverviewCLI {
  total_tokens: number
  uncached_input_tokens: number
  cache_read_tokens: number
  output_tokens: number
  turns: number
  sessions: number
  providers: Array<{
    provider: string
    total_tokens: number
    turns: number
  }>
}

interface UsageLimitsCLI {
  quotas: Array<{
    provider: string
    bucket_key: string
    utilization?: number
    status: string
    workers: string[]
  }>
}

interface UsageSessionsCLI {
  sessions: Array<{
    provider: string
    agent_id?: string
    is_live_tab?: boolean
    turns: number
    total_tokens: number
  }>
}

test('shows a loading circle before the first Usage overview arrives', async ({ page, emptyWorkspace, leapmuxServer }) => {
  await loginViaToken(page, leapmuxServer.adminToken)
  await openWorkspace(page, emptyWorkspace.workspaceId)
  const overview = visibleOnly(page.getByTestId('usage-overview-pane')).first()
  // The Worker can answer before the next Playwright action.
  const samples = await domSamplesDuring(page, () => {
    const message = document.querySelector('[data-testid="usage-overview-pane"] [role="status"]')
    return message?.textContent?.trim() === 'Loading usage overview…'
      && message.firstElementChild?.matches('svg.lucide-loader-circle')
  }, async () => {
    await visibleOnly(page.getByTestId('sidebar-open-usage-tab')).first().click()
    await expect(overview.getByTestId('usage-hero-value')).toBeVisible()
  })
  expect(samples).toContain(true)
  await expect(overview.getByText('Loading usage overview…')).toHaveCount(0)
})

test('covers Usage tab, sidebar strip, quick popover, launcher badge, operational control, preferences, reload, and CLI parity', async ({
  page,
  leapmuxServer,
  modelScript,
}) => {
  await withTestWorkspace(leapmuxServer, 'usage-view', async ({ workspaceId }) => {
    const { agentId } = await openProviderAgent(leapmuxServer, workspaceId, {
      provider: AgentProvider.CODEX,
      prefix: 'usage-view',
      workingDir: gitRepositoryWorkingDir,
    })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)

    await loginViaToken(page, leapmuxServer.adminToken)
    await useQueuedSendByDefault(page, leapmuxServer)
    await openWorkspace(page, workspaceId)
    await expect(composerEditor(page)).toBeVisible()

    // 1. Script an initial Codex turn with substantial cache-read tokens and a near-limit 5h quota window.
    const turn1Marker = uniqueMarker('USAGETURN1')
    const resetsAt = Math.floor(Date.now() / 1000) + 3600
    const turn1Start = await modelScript.queue({
      text: turn1Marker,
      usage: {
        inputTokens: 120_000,
        cacheReadTokens: 100_000,
        outputTokens: 8_000,
      },
      rateLimits: {
        type: 'five_hour',
        status: 'allowed_warning',
        utilization: 0.92,
        resetsAt,
      },
    })
    await sendMessage(page, modelScript.prompt('Record initial usage and rate limit.'))
    await modelScript.waitForSteps(turn1Start + 1)
    await waitForAgentIdle(page)
    await expect(assistantBubbles(page).filter({ hasText: turn1Marker }).first()).toBeVisible()

    // 2. View 2: Expanded sidebar footer quota strip + frosted quick popover.
    const sidebarFooter = visibleOnly(page.getByTestId('usage-sidebar-footer')).first()
    await expect(sidebarFooter).toBeVisible()
    const stripTrigger = visibleOnly(page.getByTestId('usage-sidebar-strip-trigger')).first()
    await expect(stripTrigger).toContainText('92%')

    await stripTrigger.click()
    const expandedPopover = visibleOnly(page.getByTestId('usage-quick-popover')).first()
    await expect(expandedPopover).toBeVisible()
    await expect(expandedPopover).toContainText('Codex')
    await expect(expandedPopover).toContainText('92%')
    await page.keyboard.press('Escape')
    await expect(expandedPopover).toHaveCount(0)

    // 3. View 2 (collapsed 45px rail pill) -> open frosted popover -> open Usage tab in Limits mode.
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+BracketLeft`)
    const railTrigger = visibleOnly(page.getByTestId('usage-sidebar-rail-trigger')).first()
    await expect(railTrigger).toBeVisible()
    await expect(railTrigger).toContainText('92%')

    await railTrigger.click()
    const railPopover = visibleOnly(page.getByTestId('usage-rail-quick-popover')).first()
    await expect(railPopover).toBeVisible()
    await expect(railPopover).toContainText('Codex')
    await railPopover.getByTestId('usage-popover-open-tab').click()

    const usageView = visibleOnly(page.getByTestId('usage-tab-view')).first()
    await expect(usageView).toBeVisible()
    await expect(usageView).toHaveAttribute('data-mode', 'limits')

    // Expand the left sidebar back to default desktop layout.
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+BracketLeft`)
    await expect(sidebarFooter).toBeVisible()

    // 4. Deduplicated $mod+u shortcut focuses the existing Usage tab without creating a second one.
    await tabById(page, agentId).click()
    await expect(composerEditor(page)).toBeVisible()
    await page.keyboard.press(`${PLATFORM_MOD}+u`)
    await expect(usageView).toBeVisible()
    await expect(page.getByTestId('usage-tab-view')).toHaveCount(1)

    // 5. View 1: Overview mode — tokens, API estimate, tightest limit card, pace tick, and chart rescaling.
    const modeGroup = usageView.getByRole('radiogroup', { name: 'Dashboard mode' })
    await modeGroup.getByRole('radio', { name: 'Overview' }).click()
    await expect(usageView).toHaveAttribute('data-mode', 'overview')

    const limitsStrip = usageView.getByTestId('usage-tightest-limits-strip')
    await expect(limitsStrip).toBeVisible()
    await expect(limitsStrip).toContainText('92%')
    await expect(limitsStrip.getByTestId('usage-pace-tick').first()).toBeVisible()

    const heroValue = usageView.getByTestId('usage-hero-value')
    await expect(heroValue).not.toHaveText('—')
    await expect(heroValue).not.toHaveText('0')
    await expect(usageView.getByTestId('usage-honest-note')).toContainText('API-equivalent estimate:')
    await expect(usageView.getByTestId('usage-breakdown-model')).toBeVisible()

    // The chart sets the height of the two-column layout, even with just one agent.
    await page.setViewportSize({ width: 1600, height: 900 })
    const hero = usageView.getByTestId('usage-hero-card')
    const chart = usageView.getByTestId('usage-stacked-chart')
    await expect(chart.getByTestId('usage-chart-svg')).toBeVisible()
    await expect.poll(async () => {
      const [left, right] = await Promise.all([hero.boundingBox(), chart.boundingBox()])
      return left && right && left.y === right.y && left.height === right.height
    }).toBe(true)

    await visibleOnly(page.getByTestId('sidebar-refresh-usage')).first().click()
    await expect(stripTrigger).toBeVisible()
    await expect(expandedPopover).toHaveCount(0)
    const refresh = usageView.getByRole('button', { name: 'Refresh Usage' })
    await refresh.click()
    await expect(refresh).toBeEnabled()

    const agentFilter = usageView.getByTestId('usage-filter-provider')
    await agentFilter.click()
    const codex = page.getByRole('menuitemcheckbox', { name: 'Codex', exact: true })
    await codex.click()
    await expect(codex).toBeChecked()
    const claude = page.getByRole('menuitemcheckbox', { name: 'Claude Code', exact: true })
    await claude.focus()
    await page.keyboard.press('Space')
    await expect(claude).toBeChecked()
    await expect(codex).toBeChecked()
    await page.keyboard.press('Escape')
    await expect(agentFilter).toContainText('2 agents')
    const rank = usageView.getByTestId('usage-provider-rank')
    await rank.getByRole('button', { name: /Codex/ }).click()
    await expect(usageView.getByText(/Click to reset/)).toBeVisible()
    await rank.getByRole('button', { name: /Codex/ }).click()
    await expect(agentFilter).toContainText('All agents')
    await expect(usageView.getByText(/Click to filter/)).toBeVisible()
    await expect(refresh).toBeEnabled()

    // Toggle Cache read legend chip and verify Y-axis rescales down, then restore.
    const yMaxEl = usageView.getByTestId('usage-chart-y-max')
    await expect(yMaxEl).toBeVisible()
    const yMaxBefore = (await yMaxEl.textContent()) ?? ''
    const cacheReadChip = usageView.locator('[data-series="cacheRead"]')
    await expect(cacheReadChip).toHaveAttribute('aria-pressed', 'true')
    await cacheReadChip.click()
    await expect(cacheReadChip).toHaveAttribute('aria-pressed', 'false')
    await expect(yMaxEl).not.toHaveText(yMaxBefore)
    await cacheReadChip.click()
    await expect(cacheReadChip).toHaveAttribute('aria-pressed', 'true')
    await expect(yMaxEl).toHaveText(yMaxBefore)

    // Keyboard focus on the stacked chart renders the Warm Precision frosted tooltip popover.
    const chartSvg = usageView.getByTestId('usage-chart-svg')
    await chartSvg.focus()
    await page.keyboard.press('ArrowRight')
    const chartTooltip = visibleOnly(page.getByTestId('usage-chart-tooltip')).first()
    await expect(chartTooltip).toBeVisible()
    await expect(chartTooltip).toContainText('Cache read')
    await page.keyboard.press('Escape')

    // Switch metric to Est. cost -> renders cost bars and hides token legend chips, then restore Tokens.
    const metricGroup = usageView.getByRole('radiogroup', { name: 'Primary metric' })
    await metricGroup.getByRole('radio', { name: 'Est. cost' }).click()
    await expect(usageView.locator('[data-series="cacheRead"]')).toHaveCount(0)
    await expect(chartSvg.locator('g.ts-chart__bar-y path[data-ts-key*="cost"]').first()).toBeVisible()
    await metricGroup.getByRole('radio', { name: 'Tokens' }).click()
    await expect(cacheReadChip).toBeVisible()

    // UsageHeatmap renders 56 focusable button cells with keyboard summary readout and frosted <Tooltip>.
    const heatmap = usageView.getByTestId('usage-heatmap')
    const heatmapButtons = heatmap.locator('button[data-heatmap-date]')
    await expect(heatmapButtons).toHaveCount(56)
    const activeCell = heatmap.locator('button[data-heatmap-state="active"]').first()
    await expect(activeCell).toBeVisible()
    await activeCell.focus()
    await expect(heatmap.getByTestId('usage-heatmap-hover')).toBeVisible()
    await expect(heatmap.getByTestId('usage-heatmap-hover')).toContainText('tokens')
    await expect(visibleOnly(page.getByRole('tooltip')).first()).toBeVisible()

    // Toggle All Activity <-> LeapMux Only.
    const scopeToggle = usageView.getByTestId('usage-scope-toggle')
    await expect(scopeToggle).toHaveAttribute('aria-pressed', 'false')
    await scopeToggle.click()
    await expect(scopeToggle).toHaveAttribute('aria-pressed', 'true')
    await expect(usageView.getByTestId('usage-hero-sessions')).toContainText('(LeapMux only)')
    await scopeToggle.click()
    await expect(scopeToggle).toHaveAttribute('aria-pressed', 'false')

    // 6. View 1: Sessions mode — inspect session list and expand turn breakdown.
    await modeGroup.getByRole('radio', { name: 'Sessions' }).click()
    await expect(usageView).toHaveAttribute('data-mode', 'sessions')
    await refresh.click()
    await expect(refresh).toBeEnabled()
    const firstSessionCard = usageView.locator('[data-testid^="usage-session-card-"]').first()
    await expect(firstSessionCard).toBeVisible()
    await expect(firstSessionCard).toContainText('Live tab')
    await firstSessionCard.locator('[data-testid^="usage-session-toggle-"]').click()
    const turnsWrap = firstSessionCard.locator('[data-testid^="usage-session-turns-"]')
    await expect(turnsWrap).toBeVisible()
    await expect(turnsWrap).toContainText('Turn #1 (Root)')

    // 7. View 3: Agent Launcher headroom badge shows constrained Codex quota.
    const launcher = await openAgentLauncher(page)
    const modelPickerTrigger = launcher.getByTestId('launcher-model-picker-trigger')
    await expect(modelPickerTrigger).toBeVisible()
    const currentPickerText = (await modelPickerTrigger.textContent()) ?? ''
    if (!/codex/i.test(currentPickerText)) {
      await modelPickerTrigger.click()
      const codexOption = page.locator(`[data-testid="agent-provider-option-${AgentProvider.CODEX}"]:visible`).first()
      await expect(codexOption).toBeVisible()
      await codexOption.click()
    }
    const launcherChip = launcher.getByTestId('usage-launcher-context-chip')
    await expect(launcherChip).toBeVisible()
    await expect(launcherChip).toContainText('Codex')
    await expect(launcherChip).toContainText('92%')
    await closeDraftTab(page)

    // 8. Operational Control: Focus Tab and two-click Interrupt on an active held turn.
    await tabById(page, agentId).click()
    await expect(composerEditor(page)).toBeVisible()
    modelScript.allowUnconsumed('Active held turn is interrupted from Usage Limits operational control.')
    const burnGate = 'usage-burn-gate'
    await modelScript.queue({
      gate: burnGate,
      text: 'This response is interrupted before completion.',
    })
    await sendMessage(page, modelScript.prompt('Start an active turn to interrupt from Usage Limits.'))
    await modelScript.waitForGate(burnGate)

    await page.keyboard.press(`${PLATFORM_MOD}+u`)
    await expect(usageView).toBeVisible()
    await modeGroup.getByRole('radio', { name: 'Limits' }).click()
    await expect(usageView).toHaveAttribute('data-mode', 'limits')

    const burningRow = usageView.getByTestId(`usage-burning-row-${agentId}`)
    await expect(burningRow).toBeVisible()
    await expect(burningRow).toContainText('Active turn')

    // Verify Focus Tab jumps back to the agent tab.
    await usageView.getByTestId(`usage-focus-tab-${agentId}`).click()
    await expect(composerEditor(page)).toBeVisible()

    // Return to Usage Limits and perform two-click Interrupt.
    await page.keyboard.press(`${PLATFORM_MOD}+u`)
    await expect(burningRow).toBeVisible()
    const interruptBtn = usageView.getByTestId(`usage-interrupt-tab-${agentId}`)
    await expect(interruptBtn).toHaveAccessibleName('Interrupt')
    await expect(interruptBtn).not.toHaveAttribute('data-armed')
    await interruptBtn.click()
    await expect(interruptBtn).toHaveAttribute('data-armed', 'true')
    await expect(interruptBtn).toHaveAccessibleName('Confirm Interrupt')
    await interruptBtn.click()
    await modelScript.releaseGateIfHeld(burnGate)
    await expect(interruptBtn).toHaveCount(0)

    // 9. Scheduled Usage-Limit Retry (429 with quotaResetAt) + Cancel Retry from Usage Limits.
    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
    const pauseBtn = queuePauseButton(page)
    if (await pauseBtn.isVisible() && (await pauseBtn.textContent())?.trim() === 'Resume Queue')
      await pauseBtn.click()

    const retryResetAt = Math.floor(Date.now() / 1000) + 3600
    const retryStep = await modelScript.queue({
      error: {
        status: 429,
        code: 'rate_limit_error',
        message: 'Individual quota reached. Resets in 1h.',
        quotaResetAt: retryResetAt,
      },
    })
    await sendMessage(page, modelScript.prompt('Trigger scheduled usage limit auto-retry.'))
    await modelScript.waitForSteps(retryStep + 1)

    await retryUntilPass(async () => {
      const queue = await readNativeInputQueue(leapmuxServer, agentId)
      expect(queue.items).toHaveLength(1)
      expect(queue.items[0]?.kind).toBe(AgentInputKind.AUTO_RETRY_USAGE_LIMIT)
    })

    await page.keyboard.press(`${PLATFORM_MOD}+u`)
    await expect(usageView).toHaveAttribute('data-mode', 'limits')
    const retryRow = usageView.locator('[data-testid^="usage-retry-row-"]').first()
    await expect(retryRow).toBeVisible()
    await expect(retryRow).toContainText('Auto-retry scheduled')
    await retryRow.locator('[data-testid^="usage-cancel-retry-"]').click()
    await expect(usageView.locator('[data-testid^="usage-retry-row-"]')).toHaveCount(0)
    await retryUntilPass(async () => {
      const queue = await readNativeInputQueue(leapmuxServer, agentId)
      expect(queue.items).toEqual([])
    })

    // 10. Narrow @container tiled monitor width (380px) stays usable without horizontal overflow.
    await modeGroup.getByRole('radio', { name: 'Overview' }).click()
    await page.setViewportSize({ width: 380, height: 720 })
    await expect(usageView).toBeVisible()
    await expect(usageView.getByTestId('usage-hero-value')).toBeVisible()
    const narrowOverflow = await usageView.evaluate(el => el.scrollWidth <= el.clientWidth + 2)
    expect(narrowOverflow).toBe(true)
    await page.setViewportSize({ width: 1280, height: 720 })
    await expect(sidebarFooter).toBeVisible()

    // 11. Views 4–5: Preferences -> Usage (strip toggle, retention save, and price override dialog).
    await openPreferencesDialog(page, 'usage')
    const prefsDialog = page.getByRole('dialog', { name: 'Preferences' })
    const stripSwitch = prefsDialog.getByRole('switch', { name: 'Usage section in the sidebar' })
    await expect(stripSwitch).toBeChecked()
    await stripSwitch.click()
    await expect(stripSwitch).not.toBeChecked()
    await expect(visibleOnly(page.getByTestId('usage-sidebar-footer'))).toHaveCount(0)
    await stripSwitch.click()
    await expect(stripSwitch).toBeChecked()
    await expect(visibleOnly(page.getByTestId('usage-sidebar-footer')).first()).toBeVisible()

    const retentionInput = prefsDialog.getByTestId('usage-settings-retention-input')
    await expect(retentionInput).toBeVisible()
    await retentionInput.fill('90')
    await prefsDialog.getByTestId('usage-settings-save-worker-btn').click()
    await expect(prefsDialog.getByTestId('usage-settings-config-status')).toContainText('Saved usage settings')

    const customPattern = 'e2e-usage-custom-model'
    await prefsDialog.getByTestId('usage-settings-add-override-btn').click()
    const overrideDialog = page.getByTestId('usage-price-override-dialog')
    await expect(overrideDialog).toBeVisible()
    await overrideDialog.getByTestId('usage-override-pattern-input').fill(customPattern)
    // The Workers of the tests never download the catalog, so the price comes from the build, and the dialog offers no check.
    const aliasTrigger = overrideDialog.getByTestId('usage-override-alias-trigger')
    await aliasTrigger.click()
    await page.getByTestId('usage-override-alias-filter').fill('opus 4.6')
    await page.getByTestId('usage-override-alias-option-claude-opus-4-6').click()
    await expect(aliasTrigger).toContainText(/claude-opus-4-6\s*\$\d/)
    await expect(overrideDialog.getByTestId('usage-price-list')).toBeVisible()
    await expect(overrideDialog.getByTestId('usage-check-prices-btn')).toHaveCount(0)
    await aliasTrigger.click()
    await page.getByTestId('usage-override-alias-option-').click()
    await expect(aliasTrigger).toContainText('None: use the prices below')
    await overrideDialog.getByTestId('usage-override-input-rate').fill('4.5')
    await overrideDialog.getByTestId('usage-override-output-rate').fill('12')
    await overrideDialog.getByTestId('usage-override-save-btn').click()
    await expect(overrideDialog).toHaveCount(0)

    const overrideRow = prefsDialog.getByTestId(`usage-settings-override-row-${customPattern}`)
    await expect(overrideRow).toBeVisible()
    await expect(overrideRow).toContainText('$4.50')

    // Clean up custom override and restore default retention on the shared dev Worker.
    const deleteOverrideBtn = prefsDialog.getByTestId(`usage-settings-override-delete-${customPattern}`)
    await expect(deleteOverrideBtn).toHaveAccessibleName('Remove')
    await deleteOverrideBtn.click()
    await expect(deleteOverrideBtn).toHaveAttribute('data-armed', 'true')
    await expect(deleteOverrideBtn).toHaveAccessibleName('Confirm Remove')
    await deleteOverrideBtn.click()
    await expect(overrideRow).toHaveCount(0)

    await retentionInput.fill('365')
    await prefsDialog.getByTestId('usage-settings-save-worker-btn').click()
    await expect(prefsDialog.getByTestId('usage-settings-config-status')).toContainText('Saved usage settings')

    await page.keyboard.press('Escape')
    await expect(prefsDialog).toHaveCount(0)

    // 12. Reload persistence: TAB_TYPE_USAGE and durable SQLite usage survive reload.
    await page.reload()
    const restoredUsageView = visibleOnly(page.getByTestId('usage-tab-view')).first()
    await expect(restoredUsageView).toBeVisible()
    await expect(restoredUsageView.getByTestId('usage-hero-value')).not.toHaveText('—')
    await expect(restoredUsageView.getByTestId('usage-hero-value')).not.toHaveText('0')
    await expect(visibleOnly(page.getByTestId('usage-sidebar-footer')).first()).toBeVisible()

    // 13. Control CLI JSON parity: `leapmux usage`, `usage overview`, `usage limits`, and `usage sessions`.
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    // Without a subcommand, `leapmux usage` runs `usage overview` over its default 7-day range.
    const defaultOverviewJson = await runCLI(cli, ['usage']) as UsageOverviewCLI
    expect(defaultOverviewJson.turns).toBeGreaterThanOrEqual(1)
    expect(defaultOverviewJson.providers.some(p => p.provider === 'Codex' && p.total_tokens >= 128_000)).toBe(true)

    const overviewJson = await runCLI(cli, ['usage', 'overview', '--range', '30d']) as UsageOverviewCLI
    expect(overviewJson.total_tokens).toBeGreaterThanOrEqual(128_000)
    expect(overviewJson.turns).toBeGreaterThanOrEqual(1)
    expect(overviewJson.providers.some(p => p.provider === 'Codex' && p.total_tokens >= 128_000)).toBe(true)

    const limitsJson = await runCLI(cli, ['usage', 'limits']) as UsageLimitsCLI
    const codexQuota = limitsJson.quotas.find(q => q.provider === 'Codex' && q.bucket_key === 'codex:five_hour')
    expect(codexQuota).toBeDefined()
    expect(codexQuota?.utilization ?? 0).toBeGreaterThanOrEqual(0.92)
    expect(codexQuota?.workers.length).toBeGreaterThanOrEqual(1)

    // The shared dev Worker also holds the Codex sessions of other specs, so a
    // generous limit keeps this tab's session in the newest-first list.
    const sessionsJson = await runCLI(cli, [
      'usage',
      'sessions',
      '--provider',
      'codex',
      '--limit',
      '1000',
    ]) as UsageSessionsCLI
    const liveSession = sessionsJson.sessions.find(s => s.agent_id === agentId)
    expect(liveSession).toMatchObject({ provider: 'Codex', is_live_tab: true })
    expect(liveSession?.turns).toBeGreaterThanOrEqual(1)
    expect(liveSession?.total_tokens).toBeGreaterThanOrEqual(128_000)
  })
})
