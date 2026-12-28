import type { Page } from '@playwright/test'
import type { ClipRect } from '../sitePageHelpers'
import process from 'node:process'
import {
  centerCanvasClip,
  clampClip,
  requireBox,
  resetLeftSidebarScroll,
  snap,
  unionRects,
  VIEWPORT,
  waitFor,
  waitForTheme,
} from '../sitePageHelpers'

const PLATFORM_MOD = process.platform === 'darwin'
  ? 'Meta'
  : 'Control'

/**
 * Capture the dedicated Usage View documentation screenshots (light & dark):
 * - `usage-quick-popover`: collapsible left-sidebar Usage section with the frosted quick popover open.
 * - `usage-overview`: Usage tab in Overview mode (tightest limits, hero tokens/cost, chart, breakdown, heatmap).
 * - `usage-limits`: Usage tab in Limits mode (deduplicated rolling quota windows, credits/PAYG, live ops).
 * - `usage-sessions`: Usage tab in Sessions mode with the first session expanded to show turn-level metrics.
 *
 * Expects the caller's workspace to have completed Claude Code, Codex, and Antigravity turns with
 * passive rate-limit observations so every meter and chart renders real Worker telemetry.
 */
export async function captureUsageViews(
  page: Page,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  await waitForTheme(page, 'light')
  await resetLeftSidebarScroll(page)

  // Wait for Claude, Codex, and OpenCode quota meters to reach the sidebar strip.
  const stripTrigger = page.locator('[data-testid="usage-sidebar-strip-trigger"]:visible').first()
  await stripTrigger.waitFor({ state: 'visible', timeout: 15_000 })
  await waitFor('usage sidebar strip populated with Claude, Codex, and OpenCode meters', async () => {
    const text = await stripTrigger.textContent()
    return Boolean(text && text.includes('Claude') && text.includes('Codex') && text.includes('OpenCode'))
  }, 15_000)

  // 1. Sidebar Usage section + frosted quick popover (light & dark).
  await stripTrigger.click()
  const quickPopover = page.locator('[data-testid="usage-quick-popover"]:visible').first()
  await quickPopover.waitFor({ state: 'visible', timeout: 10_000 })
  await page.waitForTimeout(150)

  const popoverClip = async (): Promise<ClipRect> => {
    const workersHeader = page.locator('[data-testid="section-header-workers"]:visible').first()
    const usageFooter = page.locator('[data-testid="usage-sidebar-footer"]:visible').first()
    const [workersBox, footerBox, popBox] = await Promise.all([
      requireBox(workersHeader, 'workers section header'),
      requireBox(usageFooter, 'usage sidebar section'),
      requireBox(quickPopover, 'usage quick popover'),
    ])
    const union = unionRects(unionRects(workersBox, footerBox), popBox)
    return clampClip({
      x: 0,
      y: Math.max(0, union.y - 18),
      width: Math.min(VIEWPORT.width, union.x + union.width + 28),
      height: Math.min(VIEWPORT.height - Math.max(0, union.y - 18), union.height + 36),
    }, VIEWPORT)
  }

  for (const theme of ['light', 'dark'] as const) {
    await waitForTheme(page, theme)
    await snap(page, 'usage-quick-popover', theme, popoverClip, recorded)
  }
  await waitForTheme(page, 'light')
  await page.keyboard.press('Escape')
  await quickPopover.waitFor({ state: 'hidden', timeout: 5_000 }).catch(() => {})

  // 2. Open the Usage workspace tab in the full-width center tile.
  await page.keyboard.press(`${PLATFORM_MOD}+u`)
  const usageView = page.locator('[data-testid="usage-tab-view"]:visible').first()
  await usageView.waitFor({ state: 'visible', timeout: 15_000 })

  // Dismiss the first-open local CLI history scan consent banner so the dashboard reads cleanly.
  const leapMuxOnlyBtn = usageView.getByTestId('usage-consent-leapmux-only')
  if (await leapMuxOnlyBtn.isVisible().catch(() => false)) {
    await leapMuxOnlyBtn.click()
    await leapMuxOnlyBtn.waitFor({ state: 'hidden', timeout: 10_000 }).catch(() => {})
    // Let the confirmation toast fade out so it does not overlap the bottom-right Breakdown panel.
    await page.locator('[role="status"]:visible').waitFor({ state: 'hidden', timeout: 8_000 }).catch(() => {})
  }

  // Ensure Overview mode is active and populated.
  const modeGroup = usageView.getByRole('radiogroup', { name: 'Dashboard mode' })
  await modeGroup.getByRole('radio', { name: 'Overview' }).click()
  await waitFor('usage overview loaded', async () => {
    const hero = await usageView.getByTestId('usage-hero-value').textContent().catch(() => '')
    const hasLimits = await usageView.getByTestId('usage-tightest-limits-strip').isVisible().catch(() => false)
    const chartSvg = usageView.getByTestId('usage-chart-svg')
    const hasChart = await chartSvg.isVisible().catch(() => false)
    const motionState = hasChart ? await chartSvg.getAttribute('data-ts-motion-state').catch(() => null) : 'running'
    return Boolean(
      hero && hero.trim() !== '' && hero.trim() !== '—' && hero.trim() !== '0'
      && hasLimits
      && hasChart
      && motionState !== 'running',
    )
  }, 15_000)

  const usageClip = () => centerCanvasClip(page)

  // 3. Overview mode (light & dark).
  for (const theme of ['light', 'dark'] as const) {
    await waitForTheme(page, theme)
    const clipped = await usageView.getByTestId('usage-provider-rank').evaluate(list => list.scrollHeight - list.clientHeight)
    if (clipped > 1)
      throw new Error(`The Usage screenshot cuts off the agent list by ${clipped}px.`)
    await snap(page, 'usage-overview', theme, usageClip, recorded)
  }

  // 4. Limits mode (light & dark).
  await modeGroup.getByRole('radio', { name: 'Limits' }).click()
  await usageView.getByTestId('usage-rolling-windows-grid').waitFor({ state: 'visible', timeout: 10_000 })
  for (const theme of ['light', 'dark'] as const) {
    await waitForTheme(page, theme)
    await snap(page, 'usage-limits', theme, usageClip, recorded)
  }

  // 5. Sessions mode with the first session expanded to show turn-level metrics (light & dark).
  await modeGroup.getByRole('radio', { name: 'Sessions' }).click()
  const firstSessionToggle = usageView.locator('[data-testid^="usage-session-toggle-"]:visible').first()
  await firstSessionToggle.waitFor({ state: 'visible', timeout: 15_000 })
  await firstSessionToggle.click()
  await usageView.locator('[data-testid^="usage-session-turns-"]:visible table').first().waitFor({ state: 'visible', timeout: 15_000 })
  for (const theme of ['light', 'dark'] as const) {
    await waitForTheme(page, theme)
    await snap(page, 'usage-sessions', theme, usageClip, recorded)
  }

  // Restore light theme and close the Usage tab so subsequent workspace captures stay unchanged.
  await waitForTheme(page, 'light')
  const usageTab = page.locator('[data-testid="tab"]:visible').filter({ hasText: 'Usage' }).first()
  await usageTab.waitFor({ state: 'visible', timeout: 5_000 })
  await usageTab.locator('[data-testid="tab-close"]').click()
  await usageView.waitFor({ state: 'hidden', timeout: 10_000 })
}
