import type { Page } from '@playwright/test'
import type { ClipRect } from '../sitePageHelpers'
import type { ComputerSceneTheme } from './computerDesktop'
import process from 'node:process'
import { setSiteMediaSnapFilter, snap } from '../sitePageHelpers'

/**
 * The pictures of a Computer tab. tests/e2e/computer-site-media.spec.ts calls these functions, because
 * the E2E run already has a Worker, an agent, and a fake companion for the scene.
 */

/** Write only the pictures that the generator asks for. Return false in an E2E run without such a list. */
export function selectComputerMedia(): boolean {
  const names = process.env.LEAPMUX_COMPUTER_SITE_MEDIA
  if (!names)
    return false
  setSiteMediaSnapFilter(new Set(names.split(',')))
  return true
}

export function snapAgentControl(page: Page, theme: ComputerSceneTheme, clip: ClipRect): Promise<void> {
  return snap(page, 'computer-agent-control', theme, clip, {})
}

export function snapUserControl(page: Page, theme: ComputerSceneTheme, clip: ClipRect): Promise<void> {
  return snap(page, 'computer-user-control', theme, clip, {})
}

export function snapPickPopover(page: Page, theme: ComputerSceneTheme, clip: ClipRect): Promise<void> {
  return snap(page, 'computer-pick-popover', theme, clip, {})
}

export function snapRecordingPlayer(page: Page, theme: ComputerSceneTheme, clip: ClipRect): Promise<void> {
  return snap(page, 'computer-recording-player', theme, clip, {})
}

export function snapSetupCard(page: Page, theme: ComputerSceneTheme, clip: ClipRect): Promise<void> {
  return snap(page, 'computer-setup-card', theme, clip, {})
}
