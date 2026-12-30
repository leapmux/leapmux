import type { Locator, Page } from '@playwright/test'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { requireBox, setSiteMediaSnapFilter, snap } from '../sitePageHelpers'

export async function captureSnapshot(envVar: string, component: Locator, name: string) {
  const shots = process.env[envVar]
  if (!shots)
    return
  await mkdir(shots, { recursive: true })
  await component.screenshot({ path: join(shots, `${name}.png`), animations: 'disabled' })
}

export async function captureInBothThemes(
  page: Page,
  component: Locator,
  envVar: string,
  label: string,
  snapName: string,
) {
  const names = process.env[envVar]
  if (!names)
    return
  setSiteMediaSnapFilter(new Set(names.split(',')))
  try {
    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme })
      await snap(page, snapName, theme, await requireBox(component, label), {})
    }
  }
  finally {
    await page.emulateMedia({ colorScheme: 'light' })
    setSiteMediaSnapFilter(null)
  }
}
