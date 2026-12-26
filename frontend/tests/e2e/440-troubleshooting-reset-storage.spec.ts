import { expect } from '@playwright/test'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PUBLIC_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '../../src/generated/contracts/wire'
import {
  accountStorageKey,
  KEY_BROWSER_PREFS,
  KEY_KEY_PINS,
  storageAccountFor,
} from '../../src/lib/browserStorage'
import { test } from './fixtures'
import { overrideThemeOnThisDevice } from './helpers/preferences'
import { readEntry, writeEntry } from './helpers/storage'
import { openAppAs } from './helpers/ui'

test.describe('troubleshooting reset local storage', () => {
  test('shows the whole reset button without scrolling in a 1280x800 window', async ({ page, leapmuxServer }) => {
    await page.setViewportSize({ width: 1280, height: 800 })
    await openAppAs(page, leapmuxServer.adminToken)
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Troubleshooting…' }).click()

    // The dialog body clips its overflow, so a partly hidden button has a ratio below 1.
    await expect(page.getByTestId('troubleshooting-reset-storage'), 'the reset button must not need scrolling')
      .toBeInViewport({ ratio: 1 })
  })

  test('clears leapmux-kv while preserving leapmux-trust by default, and clears leapmux-trust when opted in', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    const adminAccount = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, leapmuxServer.adminUserId)
    const prefsKey = accountStorageKey(adminAccount, KEY_BROWSER_PREFS)
    const pinsKey = accountStorageKey(adminAccount, KEY_KEY_PINS)

    // Write a device-tier preference override (leapmux-kv) and a synthetic Worker
    // key pin (leapmux-trust) so we can assert both databases before and after reset.
    await overrideThemeOnThisDevice(page, 'nord')
    const sentinelPin = {
      'sentinel-worker': {
        publicKeyHex: 'ab'.repeat(P521_PUBLIC_KEY_SIZE + MLKEM_PUBLIC_KEY_SIZE + SLHDSA_PUBLIC_KEY_SIZE),
        firstSeen: 1_700_000_000_000,
      },
    }
    await writeEntry(page, pinsKey, sentinelPin, Date.now() + 60 * 60 * 1000)

    await expect.poll(
      async () => ((await readEntry(page, prefsKey))?.v as { theme?: { name?: string } } | undefined)?.theme?.name ?? null,
      'device-tier theme override must reach leapmux-kv before reset',
    ).toBe('nord')
    // Compare the sentinel entry only. The app adds the pin of the local Worker when it first connects to it,
    // which can happen before or after the write above.
    await expect.poll(
      async () => ((await readEntry(page, pinsKey))?.v as Record<string, unknown> | undefined)?.['sentinel-worker'] ?? null,
      'sentinel key pin must be stored in leapmux-trust before reset',
    ).toEqual(sentinelPin['sentinel-worker'])

    // 1. Default reset: preserves leapmux-trust, clears leapmux-kv, and reloads cleanly.
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Troubleshooting…' }).click()
    const dialog = page.getByTestId('troubleshooting-dialog')
    await expect(dialog, 'Troubleshooting dialog must open from the application menu').toBeVisible()

    const includeTrust = page.getByTestId('troubleshooting-include-trust')
    await expect(includeTrust, 'trusted Worker keys checkbox must start unchecked').not.toBeChecked()

    const resetBtn = page.getByTestId('troubleshooting-reset-storage')
    const defaultReload = page.waitForEvent('load')
    await resetBtn.click()
    await resetBtn.click()
    await defaultReload

    await expect(page.getByTestId('app-menu-trigger'), 'app must reload cleanly after default reset').toBeVisible()
    await expect.poll(
      async () => ((await readEntry(page, prefsKey))?.v as { theme?: { name?: string } } | undefined)?.theme?.name ?? null,
      'device-tier theme override must be cleared after default reset',
    ).toBeNull()
    await expect.poll(
      async () => ((await readEntry(page, pinsKey))?.v as Record<string, unknown> | undefined)?.['sentinel-worker'] ?? null,
      'trusted Worker key pin must survive default reset',
    ).toEqual(sentinelPin['sentinel-worker'])

    // 2. Opt-in reset: also deletes leapmux-trust and reloads cleanly.
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Troubleshooting…' }).click()
    await expect(dialog, 'Troubleshooting dialog must reopen after reload').toBeVisible()

    await includeTrust.check()
    await expect(includeTrust, 'trusted Worker keys checkbox must be checked after opt-in').toBeChecked()

    const trustReload = page.waitForEvent('load')
    await resetBtn.click()
    await resetBtn.click()
    await trustReload

    await expect(page.getByTestId('app-menu-trigger'), 'app must reload cleanly after full reset').toBeVisible()
    await expect.poll(
      async () => ((await readEntry(page, pinsKey))?.v as Record<string, unknown> | undefined)?.['sentinel-worker'] ?? null,
      'sentinel trusted Worker key pin must be deleted when opted in',
    ).toBeNull()
  })
})
