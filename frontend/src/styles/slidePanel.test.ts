import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import {
  SLIDE_PANEL_DURATION_MS,
  SLIDE_PANEL_EASING,
  SLIDE_PANEL_EDGE_SHADOW_BLUR_PX,
  SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX,
  SLIDE_PANEL_EDGE_SHADOW_REACH_PX,
  SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX,
  slideClosedTransform,
  slidePanelTransition,
  slideScrimTransition,
} from '~/styles/slidePanel'
import { extractStyleCallBlock } from '~/test-support/styleSource'

const stylesDir = dirname(fileURLToPath(import.meta.url))
const srcDir = dirname(stylesDir)

function readSrc(relativePath: string): string {
  return readFileSync(join(srcDir, relativePath), 'utf8')
}

function maxDownwardShadowReachPx(shadowCss: string): number {
  let maxReach = 0
  for (const layer of shadowCss.split(',')) {
    const lengths = [
      ...layer.matchAll(/(-?\d+(?:\.\d+)?)px/g),
    ].map(match => Number(match[1]))
    // CSS box-shadow: offset-x offset-y blur-radius spread-radius
    const offsetY = lengths[1] ?? 0
    const blur = lengths[2] ?? 0
    const spread = lengths[3] ?? 0
    maxReach = Math.max(maxReach, offsetY + blur + spread)
  }
  return maxReach
}

describe('slidePanel', () => {
  it('derives duration and easing from the design-tokens contract', () => {
    expect(SLIDE_PANEL_DURATION_MS).toBe(DESIGN_TOKENS.motion.drawerMs)
    expect(SLIDE_PANEL_EASING).toBe(DESIGN_TOKENS.motion.easingPanel)
    expect(slidePanelTransition()).toBe(`transform ${DESIGN_TOKENS.motion.drawerMs}ms ${DESIGN_TOKENS.motion.easingPanel}`)
    expect(slidePanelTransition('var(--quake-duration, 200ms)')).toBe(`transform var(--quake-duration, 200ms) ${DESIGN_TOKENS.motion.easingPanel}`)
    expect(slideScrimTransition()).toBe(`opacity ${DESIGN_TOKENS.motion.drawerMs}ms ${DESIGN_TOKENS.motion.easingPanel}`)
  })

  it('clears the downward shadow reach for both light and dark --shadow-medium tokens', () => {
    const lightReach = maxDownwardShadowReachPx(DESIGN_TOKENS.shadows.light.medium)
    const darkReach = maxDownwardShadowReachPx(DESIGN_TOKENS.shadows.dark.medium)
    expect(SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX).toBeGreaterThanOrEqual(Math.max(lightReach, darkReach))
    expect(SLIDE_PANEL_EDGE_SHADOW_REACH_PX).toBe(SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX + SLIDE_PANEL_EDGE_SHADOW_BLUR_PX)
  })

  it('computes closed transforms past 100% plus shadow reach for every edge', () => {
    expect(slideClosedTransform('top', 20)).toBe('translateY(calc(-100% - 20px))')
    expect(slideClosedTransform('bottom', 10)).toBe('translateY(calc(100% + 10px))')
    expect(slideClosedTransform('left', 10)).toBe('translateX(calc(-100% - 10px))')
    expect(slideClosedTransform('right', 10)).toBe('translateX(calc(100% + 10px))')
  })

  it('keeps mobile tab list, mobile transcript outline, quake terminal, and draft tab full view on one slide contract', () => {
    const tabBarCss = readSrc('components/shell/TabBar.css.ts')
    const appShellCss = readSrc('components/shell/AppShell.css.ts')
    const chatOutlineCss = readSrc('components/chat/timeline/ChatOutline.css.ts')
    const quakeCss = readSrc('components/shell/QuakeTerminalPanel.css.ts')
    const launcherOverlayCss = readSrc('components/shell/LauncherFullViewOverlay.css.ts')

    // 1. Mobile layout tab list (TabSheet)
    const sheetPanel = extractStyleCallBlock(tabBarCss, 'sheetPanel')
    const sheetPanelOpen = extractStyleCallBlock(tabBarCss, 'sheetPanelOpen')
    const sheetOverlay = extractStyleCallBlock(appShellCss, 'sheetOverlay')
    expect(sheetPanel).toContain('slidePanelTransition()')
    expect(sheetPanel).toContain(`slideClosedTransform('top', SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX)`)
    expect(sheetPanel).toContain('(prefers-reduced-motion: reduce)')
    expect(sheetPanelOpen).toMatch(/transform:\s*'none'/)
    expect(sheetOverlay).toContain(`'var(--scrim)'`)
    expect(sheetOverlay).toContain('slideScrimTransition()')
    expect(sheetOverlay).toContain('(prefers-reduced-motion: reduce)')

    // 2. Mobile layout transcript outline (ChatOutline sheet)
    const outlineSheet = extractStyleCallBlock(chatOutlineCss, 'sheet')
    const outlineScrim = extractStyleCallBlock(chatOutlineCss, 'sheetScrim')
    expect(outlineSheet).toContain('slidePanelTransition()')
    expect(outlineSheet).toContain(`'transform': 'none'`)
    expect(outlineSheet).toContain(`slideClosedTransform('top', SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX)`)
    expect(outlineSheet).toContain('(prefers-reduced-motion: reduce)')
    expect(outlineScrim).toContain(`'var(--scrim)'`)
    expect(outlineScrim).toContain('slideScrimTransition()')
    expect(outlineScrim).toContain('(prefers-reduced-motion: reduce)')

    // 3. Quake terminal
    const quakePanel = extractStyleCallBlock(quakeCss, 'quakePanel')
    expect(quakePanel).toContain('slidePanelTransition(')
    expect(quakePanel).toContain(`'transform': 'none'`)
    expect(quakePanel).toContain(`slideClosedTransform('top', SLIDE_PANEL_EDGE_SHADOW_REACH_PX)`)
    expect(quakePanel).toContain(`slideClosedTransform('bottom', SLIDE_PANEL_EDGE_SHADOW_REACH_PX)`)
    expect(quakePanel).toContain(`slideClosedTransform('left', SLIDE_PANEL_EDGE_SHADOW_REACH_PX)`)
    expect(quakePanel).toContain(`slideClosedTransform('right', SLIDE_PANEL_EDGE_SHADOW_REACH_PX)`)
    expect(quakePanel).toContain('(prefers-reduced-motion: reduce)')

    // 4. Draft tab full view (LauncherFullViewOverlay)
    const overlayPanel = extractStyleCallBlock(launcherOverlayCss, 'overlayPanel')
    expect(overlayPanel).toContain('slidePanelTransition()')
    expect(overlayPanel).toContain(`'transform': 'none'`)
    expect(overlayPanel).toContain(`slideClosedTransform('top', SLIDE_PANEL_EDGE_SHADOW_REACH_PX)`)
    expect(overlayPanel).toContain('(prefers-reduced-motion: reduce)')
  })
})
