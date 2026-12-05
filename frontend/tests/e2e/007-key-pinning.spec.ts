import type { Page, Request } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { createHash } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { expect } from '@playwright/test'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PUBLIC_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '../../src/generated/contracts/wire'
import { ChannelService } from '../../src/generated/proto/leapmux/v1/channel_pb'
import { accountStorageKey, KEY_KEY_PINS, storageAccountFor } from '../../src/lib/browserStorage'
import { procedureOf } from '../../src/lib/rpcProcedure'
import { contrast, cssColor4ToSrgb } from '../../src/styles/colorMath'
import { testKeyPinHex } from '../../src/test-support/keyPins'
import { test } from './fixtures'
import { readEntry, writeEntry } from './helpers/storage'
import { loginViaToken, openNewTerminalDialog, openWorkspace, waitForWorkspaceReady } from './helpers/ui'

/**
 * The stored key-pins key for the signed-in account.
 *
 * Composed by `browserStorage`'s own builder rather than written out: the
 * layout is that module's to state, and a literal here is what went stale the
 * moment the layout changed. The account is the (hub, user) pair the app
 * stores under.
 */
function keyPinsStorageKey(account: string): string {
  return accountStorageKey(account, KEY_KEY_PINS)
}

/** One pinned worker key, as the store holds it. */
interface StoredKeyPin {
  publicKeyHex: string
  firstSeen: number
}

/** One worker's key pin, out of the consolidated key-pins map. */
async function getKeyPin(page: Page, account: string, workerId: string): Promise<StoredKeyPin | null> {
  const row = await readEntry(page, keyPinsStorageKey(account))
  const pins = row?.v as Record<string, StoredKeyPin> | undefined
  return pins?.[workerId] ?? null
}

/** Replace the pin with a different valid bundle and preserve the row's expiration. */
async function tamperKeyPin(page: Page, account: string, workerId: string): Promise<string> {
  const storedKey = keyPinsStorageKey(account)
  const row = await readEntry(page, storedKey)
  if (row === null)
    throw new Error('key-pin storage was not initialized')
  const pins = { ...row.v as Record<string, StoredKeyPin> }
  const existing = pins[workerId]
  if (existing === undefined)
    throw new Error('the Worker has no stored pin to tamper with')
  const publicKeyHex = testKeyPinHex('17')
  pins[workerId] = { ...existing, publicKeyHex }
  await writeEntry(page, storedKey, pins, row.e)
  return publicKeyHex
}

test.describe('Key Pinning', () => {
  test('first connection pins the worker public key in browser storage', async ({
    page,
    workspace,
    leapmuxServer,
  }) => {
    const { adminToken, adminUserId, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, adminUserId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace.workspaceId)

    // Verify the key was pinned in this account's consolidated key-pins map.
    await expect.poll(() => getKeyPin(page, account, workerId)).not.toBeNull()
    const pin = await getKeyPin(page, account, workerId)

    expect(pin).not.toBeNull()
    expect(pin!.publicKeyHex).toBeTruthy()
    expect(typeof pin!.publicKeyHex).toBe('string')
    expect(pin!.publicKeyHex).toHaveLength(2 * (P521_PUBLIC_KEY_SIZE + MLKEM_PUBLIC_KEY_SIZE + SLHDSA_PUBLIC_KEY_SIZE))
    expect(pin!.firstSeen).toBeGreaterThan(0)
  })

  /**
   * The Noise session of every channel runs in the channel session worker: the handshake, the SLH-DSA signature check
   * of a post-quantum open (about 26 ms of JavaScript), encryption and decryption. No main-thread fallback exists, so
   * the channel opens only when that worker runs; this proves that it loads and stays up in the built app.
   */
  test('runs the channel session, and its signature check, in a Web Worker', async ({
    page,
    workspace,
    leapmuxServer,
  }) => {
    const { adminToken, adminUserId, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, adminUserId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace.workspaceId)
    await expect.poll(() => getKeyPin(page, account, workerId)).not.toBeNull()

    await expect.poll(() => page.workers().some(worker => worker.url().includes('channelSessionWorker'))).toBe(true)
    await expect.poll(() => page.workers().some(worker => worker.url().includes('slhDsaVerifierWorker'))).toBe(true)
  })

  test('accept: key mismatch dialog appears, user accepts, workspace loads', async ({
    page,
    workspace,
    leapmuxServer,
  }) => {
    const { adminToken, adminUserId, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, adminUserId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace.workspaceId)

    // Capture the key from the initial verified channel before changing the pin.
    await expect.poll(() => getKeyPin(page, account, workerId)).not.toBeNull()
    const verifiedKeyHex = (await getKeyPin(page, account, workerId))?.publicKeyHex
    expect(verifiedKeyHex).toBeDefined()
    await expect(page.getByTestId('key-pin-mismatch-dialog')).toHaveCount(0)
    const workerKeyLog = (await readFile(leapmuxServer.serverLogPath, 'utf8')).split('\n').slice(0, -1).filter(line => line.startsWith('{')).map(line => JSON.parse(line) as { msg?: string, worker_id?: string, public_key_hex?: string, key_sha256?: string }).find(record => record.msg === 'worker initialized' && record.worker_id === workerId)
    expect(workerKeyLog?.public_key_hex).toBe(verifiedKeyHex)

    // Tamper with the pinned key to trigger a mismatch on next channel open.
    const oldPublicKey = await tamperKeyPin(page, account, workerId)

    // Reload the page to destroy the in-memory ChannelManager and force a new channel open.
    await page.reload()

    // The key pinning dialog should appear.
    const dialog = page.locator('[data-testid="key-pin-mismatch-dialog"]')
    await expect(dialog).toBeVisible()

    await expect(dialog).toContainText('Worker console')
    await expect(dialog).toContainText('key saved in this browser')
    await expect(dialog.getByTestId('expected-public-key')).toHaveText(oldPublicKey)
    await expect(dialog.getByTestId('expected-fingerprint')).toHaveText(createHash('sha256').update(Buffer.from(oldPublicKey, 'hex')).digest('hex'))
    await expect(dialog.getByTestId('actual-public-key')).toHaveText(workerKeyLog!.public_key_hex!)
    await expect(dialog.getByTestId('actual-fingerprint')).toHaveText(workerKeyLog!.key_sha256!)
    const displayedKey = await dialog.getByTestId('actual-public-key').evaluate((code) => {
      const groups = Array.from(code.querySelectorAll('span')).slice(0, 3).map((group) => {
        const style = getComputedStyle(group)
        return {
          color: style.color,
          gap: Number.parseFloat(style.marginInlineEnd),
          text: group.textContent,
        }
      })
      const selection = window.getSelection()!
      const range = document.createRange()
      range.selectNodeContents(code)
      selection.removeAllRanges()
      selection.addRange(range)
      const value = selection.toString()
      selection.removeAllRanges()
      return {
        background: getComputedStyle(code.parentElement!).backgroundColor,
        groups,
        selected: value,
      }
    })
    expect(displayedKey.selected).toBe(workerKeyLog!.public_key_hex)
    expect(displayedKey.groups.map(group => group.text)).toEqual(verifiedKeyHex!.slice(0, 12).match(/.{4}/g))
    for (const group of displayedKey.groups) {
      expect(group.gap).toBeGreaterThan(0)
    }
    expect(displayedKey.groups[0]!.color).not.toBe(displayedKey.groups[1]!.color)
    expect(displayedKey.groups[0]!.color).toBe(displayedKey.groups[2]!.color)
    const background = cssColor4ToSrgb(displayedKey.background) ?? displayedKey.background
    for (const group of displayedKey.groups) {
      const foreground = cssColor4ToSrgb(group.color) ?? group.color
      expect(contrast(foreground, background)).toBeGreaterThanOrEqual(4.5)
    }
    await page.setViewportSize({ width: 360, height: 780 })
    await expect(dialog).toBeVisible()
    expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)

    // Click "Accept" (ConfirmButton — requires two clicks).
    const acceptBtn = page.locator('[data-testid="key-pin-accept"]')
    await acceptBtn.click() // First click: arms the button
    await acceptBtn.click() // Second click: confirms

    // Dialog should dismiss.
    await expect(dialog).not.toBeVisible()

    // Workspace should load normally.
    await waitForWorkspaceReady(page)

    // The pin commits after verification, which can complete after the dialog closes.
    await expect.poll(async () => (await getKeyPin(page, account, workerId))?.publicKeyHex).toBe(verifiedKeyHex)
  })

  test('reject: key mismatch dialog appears, user rejects, channel not opened', async ({
    page,
    workspace,
    leapmuxServer,
  }) => {
    const { adminToken, adminUserId, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, adminUserId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace.workspaceId)

    await expect.poll(() => getKeyPin(page, account, workerId)).not.toBeNull()

    // Tamper with the pinned key to trigger a mismatch on next channel open.
    const tamperedKeyHex = await tamperKeyPin(page, account, workerId)

    const openRequests: Request[] = []
    const openPath = procedureOf(ChannelService.method.openChannel)
    page.on('request', (request) => {
      if (new URL(request.url()).pathname === openPath && request.postDataJSON()?.workerId === workerId)
        openRequests.push(request)
    })
    await page.reload()

    // The key pinning dialog should appear.
    const dialog = page.locator('[data-testid="key-pin-mismatch-dialog"]')
    await expect(dialog).toBeVisible()

    await expect(dialog).toContainText('Worker console')

    // Click "Reject".
    await page.locator('[data-testid="key-pin-reject"]').click()

    // Dialog should dismiss.
    await expect(dialog).not.toBeVisible()

    // The terminal dialog tries to load shells from the Worker.
    await openNewTerminalDialog(page)
    await expect(page.getByRole('dialog', { name: 'New terminal' })).toContainText('Worker public key rejected by user')
    expect(openRequests).toHaveLength(0)

    const unchangedPin = await getKeyPin(page, account, workerId)
    expect(unchangedPin).not.toBeNull()
    expect(unchangedPin!.publicKeyHex).toBe(tamperedKeyHex)
  })
})
