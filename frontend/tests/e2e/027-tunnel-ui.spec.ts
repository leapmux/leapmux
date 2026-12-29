import type { Locator, Page } from '@playwright/test'
import type { StorageAccount } from '../../src/lib/browserStorage'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { decodeProxyResponse } from '~/api/proxyResponse'
import { accountStorageKey, KEY_KEY_PINS, storageAccountFor } from '../../src/lib/browserStorage'
import { keyFingerprintHex } from '../../src/lib/fingerprint'
import { testKeyPinHex } from '../../src/test-support/keyPins'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { desktopTunnelCreates, failNextDesktopTunnelCreate, installDesktopTunnelMock, stopDesktopTunnel, WORKER_KEYS_HEX_LENGTH } from './helpers/desktopTunnelMock'
import { connectionResult, echoThroughPort, startEchoServer } from './helpers/echoServer'
import { readTextIfPresent } from './helpers/fileText'
import { createTestDirectory } from './helpers/runDirectory'
import { findFreePort, getGlobalState } from './helpers/server'
import { readEntry, writeEntry } from './helpers/storage'
import { expandSidebarSection, loginViaToken, openWorkspace, sidebarSectionHeader } from './helpers/ui'

// The tunnel feature requires desktop capabilities, which aren't available in
// normal browser E2E runs. These tests inject a mock desktop bridge before page
// load so the UI renders the tunnel entrypoints at initial render time.

interface StoredKeyPin {
  publicKeyHex: string
  firstSeen: number
}

async function readPin(page: Page, account: StorageAccount, workerId: string): Promise<StoredKeyPin | undefined> {
  const row = await readEntry(page, accountStorageKey(account, KEY_KEY_PINS))
  return (row?.v as Record<string, StoredKeyPin> | undefined)?.[workerId]
}

async function changePin(page: Page, account: StorageAccount, workerId: string, publicKeyHex?: string): Promise<void> {
  const key = accountStorageKey(account, KEY_KEY_PINS)
  const row = await readEntry(page, key)
  if (!row)
    throw new Error('The browser pin store is empty')
  const pins = { ...row.v as Record<string, StoredKeyPin> }
  if (publicKeyHex) {
    pins[workerId] = {
      publicKeyHex,
      firstSeen: Date.now(),
    }
  }
  else {
    delete pins[workerId]
  }
  await writeEntry(page, key, pins, row.e)
}

/** Open the worker context menu in the Workers sidebar section. */
async function openWorkerMenu(page: Page) {
  const workersSection = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(workersSection)

  const row = workersSection.getByTestId('worker-row').filter({ hasText: 'Local' })
  await expect(row).toBeVisible()
  // The row takes the pointer until the hover shows its menu button.
  await row.hover()
  await row.locator('[data-dropdown-trigger]').click()
  return workersSection
}

/** Open the "Add Tunnel" dialog via the worker context menu. */
async function openAddTunnelDialog(page: Page) {
  const workersSection = await openWorkerMenu(page)
  await page.getByRole('menuitem', { name: 'Add Tunnel…' }).click()
  const dialog = page.getByTestId('add-tunnel-dialog')
  await expect(dialog).toBeVisible()
  return { workersSection, dialog }
}

async function acceptWorkerKeyReview(prompt: Locator): Promise<void> {
  const accept = prompt.getByTestId('key-pin-accept')
  await expect(accept).toHaveAccessibleName('Accept')
  await accept.click()
  await expect(accept).toHaveAccessibleName('Confirm?')
  await accept.click()
  await expect(prompt).not.toBeVisible()
}

test.describe('Tunnel UI', () => {
  // Inject the desktop capability mock before navigation so the tunnel UI is
  // available on first render.
  test.beforeEach(async ({ page, workspace, leapmuxServer }) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await installDesktopTunnelMock(page, { expectedUserId: leapmuxServer.adminUserId })
    await openWorkspace(page, workspace.workspaceId)
  })

  test('shows the add-tunnel menu item when the tunnel API is available', async ({ page }) => {
    await openWorkerMenu(page)
    await expect(page.getByRole('menuitem', { name: 'Add Tunnel…' })).toBeVisible()
  })

  test('opens the add-tunnel dialog with its fields', async ({ page }) => {
    const { dialog } = await openAddTunnelDialog(page)

    await expect(dialog.getByTestId('target-addr')).toBeVisible()
    await expect(dialog.getByTestId('target-port')).toBeVisible()
    await expect(dialog.getByTestId('bind-addr')).toBeVisible()
    await expect(dialog.getByTestId('bind-port')).toBeVisible()
    await expect(dialog.getByTestId('tunnel-create')).toBeVisible()
    await expect(dialog.getByTestId('tunnel-cancel')).toBeVisible()
  })

  test('validates required fields in the add-tunnel dialog', async ({ page }) => {
    const { dialog } = await openAddTunnelDialog(page)

    await expect(dialog.getByTestId('tunnel-create')).toBeDisabled()
    await dialog.getByTestId('target-port').fill('3000')
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
  })

  test('proves first contact and submits the durable pin and native epoch', async ({ page, leapmuxServer }) => {
    const { adminUserId, hubUrl, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(hubUrl).origin, adminUserId)
    await expect.poll(() => readPin(page, account, workerId)).toBeDefined()
    await changePin(page, account, workerId)
    expect(await readPin(page, account, workerId)).toBeUndefined()

    const { workersSection, dialog } = await openAddTunnelDialog(page)
    await dialog.getByTestId('target-port').fill('3000')
    await dialog.getByTestId('tunnel-create').click()

    await expect(dialog).not.toBeVisible()
    await expect(workersSection.getByText(/127\.0\.0\.1:3000/)).toBeVisible()
    const trusted = await readPin(page, account, workerId)
    expect(trusted?.publicKeyHex).toHaveLength(WORKER_KEYS_HEX_LENGTH)
    expect(trusted?.publicKeyHex).toMatch(/^[a-f0-9]+$/)
    expect(await desktopTunnelCreates(page)).toEqual([
      {
        workerId,
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 3000,
        bindAddr: '127.0.0.1',
        bindPort: 3000,
        expectedWorkerKeysHex: trusted?.publicKeyHex,
        expectedUserId: adminUserId,
        channelEpoch: 'epoch-1',
      },
    ])
  })

  test('shows an ordinary create failure without closing the form', async ({ page }) => {
    await failNextDesktopTunnelCreate(page, 'bind 127.0.0.1:3000: address already in use')

    const replyBytes = await page.evaluate(async () => {
      const reply: number[] = await (window as any).__TAURI_INTERNALS__.invoke(
        'proxy_http',
        new TextEncoder().encode('{}'),
        {
          headers: {
            'method': 'POST',
            'path': '/leapmux.v1.SystemService/GetSystemInfo',
            'request-id': crypto.randomUUID(),
            'headers-b64': btoa(JSON.stringify({
              'Content-Type': 'application/json',
              'Connect-Protocol-Version': '1',
            })),
          },
        },
      )
      return reply
    })
    const reply = decodeProxyResponse(Uint8Array.from(replyBytes))
    expect(reply.status).toBe(200)
    expect(reply.headers['content-type']?.[0]).toContain('application/json')
    expect(JSON.parse(new TextDecoder().decode(reply.body))).toHaveProperty('build')

    const { dialog } = await openAddTunnelDialog(page)
    await dialog.getByTestId('target-port').fill('3000')
    await dialog.getByTestId('tunnel-create').click()

    await expect(dialog.getByTestId('tunnel-create-error')).toContainText('address already in use')
    await expect(dialog).toBeVisible()
  })

  test('keeps the footer reachable and reviews the key after a refused Create', async ({ page, leapmuxServer }, testInfo) => {
    const { adminUserId, hubUrl, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(hubUrl).origin, adminUserId)
    await expect.poll(() => readPin(page, account, workerId)).toBeDefined()
    const announced = (await readPin(page, account, workerId))!.publicKeyHex
    const expected = testKeyPinHex('10')
    await changePin(page, account, workerId, expected)
    await failNextDesktopTunnelCreate(page, {
      kind: 'workerKeyMismatch',
      keyMismatch: { expectedPublicKeyHex: expected, presentedPublicKeyHex: announced },
    })
    const { workersSection, dialog } = await openAddTunnelDialog(page)
    await dialog.getByTestId('target-port').fill('3000')
    await dialog.getByTestId('tunnel-create').click()

    await expect(dialog.getByTestId('tunnel-key-mismatch')).toContainText('The Hub reported a different Worker key.')
    await expect(dialog.getByTestId('tunnel-cancel')).toBeEnabled()
    await dialog.screenshot({
      path: testInfo.outputPath('add-tunnel-key-refusal-desktop.png'),
    })
    await page.setViewportSize({ width: 420, height: 430 })
    await expect(dialog.getByTestId('tunnel-cancel')).toBeInViewport({ ratio: 1 })
    await expect(dialog.getByTestId('tunnel-verify-key')).toBeInViewport({ ratio: 1 })
    const scrollable = dialog.locator('form > section')
    expect(await scrollable.evaluate(section => section.scrollHeight > section.clientHeight)).toBe(true)
    await expect(dialog.getByTestId('tunnel-create')).toHaveCount(0)
    await dialog.screenshot({
      path: testInfo.outputPath('add-tunnel-key-refusal.png'),
    })
    await expect(workersSection.getByText(/127\.0\.0\.1:3000/)).toHaveCount(0)
    const [refused] = await desktopTunnelCreates(page)
    expect(refused?.expectedWorkerKeysHex).toBe(expected)
    await changePin(page, account, workerId, announced)

    await dialog.getByTestId('tunnel-verify-key').click()
    const prompt = page.getByTestId('key-pin-mismatch-dialog')
    await expect(prompt.getByTestId('expected-public-key')).toHaveText(expected)
    await expect(prompt.getByTestId('actual-public-key')).toHaveText(announced)
    await acceptWorkerKeyReview(prompt)
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
    expect(await desktopTunnelCreates(page)).toEqual([refused])
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog).not.toBeVisible()
    expect(await desktopTunnelCreates(page)).toEqual([
      refused,
      { ...refused, expectedWorkerKeysHex: announced },
    ])
  })

  test('reviews a stopped tunnel and explicitly recreates its original config', async ({ page, leapmuxServer }, testInfo) => {
    const { adminUserId, hubUrl, workerId } = leapmuxServer
    const account = storageAccountFor(new URL(hubUrl).origin, adminUserId)
    await expect.poll(() => readPin(page, account, workerId)).toBeDefined()
    const liveKey = (await readPin(page, account, workerId))!.publicKeyHex
    const previousKey = testKeyPinHex('17')
    await changePin(page, account, workerId, previousKey)
    const { workersSection, dialog } = await openAddTunnelDialog(page)
    await dialog.getByTestId('target-addr').fill('internal.example')
    await dialog.getByTestId('target-port').fill('8443')
    await dialog.getByTestId('bind-addr').fill('::1')
    await dialog.getByTestId('bind-port').fill('9443')
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog).not.toBeVisible()

    const original = (await desktopTunnelCreates(page))[0]!
    expect(original.expectedWorkerKeysHex).toBe(previousKey)
    const recreated = {
      ...original,
      expectedWorkerKeysHex: liveKey,
      replacesTunnelId: 'tunnel-1',
    }
    const realFingerprint = keyFingerprintHex(liveKey)
    const firstMismatch = {
      expectedPublicKeyHex: previousKey,
      presentedPublicKeyHex: liveKey,
    }
    await changePin(page, account, workerId, liveKey)
    await stopDesktopTunnel(page, 'tunnel-1', firstMismatch)

    const stopped = workersSection.getByTestId('tunnel-stopped')
    const verify = stopped.getByTestId('tunnel-verify-key')
    const prompt = page.getByTestId('key-pin-mismatch-dialog')
    const compactMetrics = await stopped.evaluate((element) => {
      const reason = element.querySelector<HTMLElement>('[data-testid="tunnel-stopped-reason"]')!
      const action = element.querySelector<HTMLElement>('[data-testid="tunnel-verify-key"]')!
      return {
        actionFontSize: Number.parseFloat(getComputedStyle(action).fontSize),
        actionHeight: action.getBoundingClientRect().height,
        reasonFontSize: Number.parseFloat(getComputedStyle(reason).fontSize),
      }
    })
    expect(compactMetrics.actionFontSize).toBe(compactMetrics.reasonFontSize)
    expect(compactMetrics.actionHeight).toBeLessThanOrEqual(30)
    await stopped.screenshot({
      path: testInfo.outputPath('stopped-tunnel-compact.png'),
    })
    await verify.click()
    await expect(prompt).toBeVisible()
    await expect(prompt).toContainText('key expected by this tunnel operation')
    await expect(prompt.getByTestId('expected-public-key')).toHaveText(previousKey)
    await expect(prompt.getByTestId('actual-public-key')).toHaveText(liveKey)
    await expect(prompt.getByTestId('expected-fingerprint')).toHaveText(keyFingerprintHex(previousKey))
    await expect(prompt.getByTestId('actual-fingerprint')).toHaveText(realFingerprint)
    await prompt.getByTestId('key-pin-reject').click()
    await expect(stopped.getByTestId('tunnel-verify-error')).toContainText('key was rejected')
    await verify.click()
    await acceptWorkerKeyReview(prompt)

    await expect(dialog).toBeVisible()
    await expect(dialog.getByTestId('target-addr')).toHaveValue('internal.example')
    await expect(dialog.getByTestId('target-port')).toHaveValue('8443')
    await expect(dialog.getByTestId('bind-addr')).toHaveValue('::1')
    await expect(dialog.getByTestId('bind-port')).toHaveValue('9443')
    expect(await desktopTunnelCreates(page)).toEqual([original])
    expect((await readPin(page, account, workerId))?.publicKeyHex).toBe(liveKey)

    const changedAfterApproval = testKeyPinHex('18')
    await changePin(page, account, workerId, changedAfterApproval)
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog.getByTestId('tunnel-create-error')).toHaveText('The approved Worker key changed or was removed. Verify the Worker key again.')
    await expect(dialog.getByTestId('tunnel-create')).toHaveCount(0)
    expect(await desktopTunnelCreates(page)).toEqual([original])
    expect((await readPin(page, account, workerId))?.publicKeyHex).toBe(changedAfterApproval)

    await dialog.getByTestId('tunnel-verify-key').click()
    await expect(prompt.getByTestId('expected-fingerprint')).toHaveText(keyFingerprintHex(changedAfterApproval))
    await acceptWorkerKeyReview(prompt)
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
    expect(await desktopTunnelCreates(page)).toEqual([original])
    expect((await readPin(page, account, workerId))?.publicKeyHex).toBe(liveKey)
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog).not.toBeVisible()
    expect(await desktopTunnelCreates(page)).toEqual([original, recreated])
    await expect(workersSection.getByText('[::1]:9443 → internal.example:8443', { exact: true })).toHaveCount(1)

    const laterAnnouncedKey = testKeyPinHex('19')
    const laterMismatch = {
      expectedPublicKeyHex: liveKey,
      presentedPublicKeyHex: laterAnnouncedKey,
    }
    expect(laterMismatch.presentedPublicKeyHex).not.toBe(firstMismatch.presentedPublicKeyHex)
    await changePin(page, account, workerId, laterAnnouncedKey)
    await stopDesktopTunnel(page, 'tunnel-2', laterMismatch)
    const stoppedRows = workersSection.getByTestId('tunnel-stopped')
    await expect(stoppedRows).toHaveCount(1)
    const laterStopped = stoppedRows.first()
    await laterStopped.getByTestId('tunnel-verify-key').click()
    await expect(prompt).toContainText('key saved in this browser')
    await expect(prompt.getByTestId('expected-fingerprint')).toHaveText(keyFingerprintHex(laterMismatch.presentedPublicKeyHex))
    await expect(prompt.getByTestId('actual-fingerprint')).toHaveText(realFingerprint)
    await acceptWorkerKeyReview(prompt)
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
    expect(await desktopTunnelCreates(page)).toEqual([original, recreated])
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog).not.toBeVisible()
    await expect(stoppedRows).toHaveCount(0)
    await expect(workersSection.getByText('[::1]:9443 → internal.example:8443', { exact: true })).toHaveCount(1)
  })

  test('closes the dialog without creating a tunnel after cancellation', async ({ page }) => {
    const { workersSection, dialog } = await openAddTunnelDialog(page)

    await dialog.getByTestId('tunnel-cancel').click()
    await expect(dialog).not.toBeVisible()
    await expect(workersSection.getByText(/127\.0\.0\.1:\d+\s*\u2192/)).not.toBeVisible()
  })
})

// A process in a tab opens a tunnel through the tab's control socket. The
// browser lists it with no desktop capability, so this block installs no
// bridge mock.
test.describe('Tab tunnel UI', () => {
  test.beforeEach(async ({ page, workspace, leapmuxServer }) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspace.workspaceId)
  })

  test('lists a tab tunnel under its worker and stops it', async ({ page, workspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { binaryPath } = getGlobalState()
    const forwardOut = join(createTestDirectory('leapmux-tab-tunnel-ui-'), 'forward.out')
    const echo = await startEchoServer()
    try {
      // 1. A terminal tab runs `tunnel forward`, and the Workers section lists
      //    the tunnel under the Worker that it reaches.
      const terminal = await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        workspace.workspaceId,
        '--worker',
        leapmuxServer.workerId,
        '--title',
        'Tunnel host',
      ]) as { id: string }
      const localPort = await findFreePort('127.0.0.1')
      await runCLI(cli, [
        'terminal',
        'run',
        terminal.id,
        `${binaryPath} tunnel forward ${localPort}:127.0.0.1:${echo.port} > ${forwardOut} 2>&1`,
      ])
      const workersSection = sidebarSectionHeader(page, 'workers')
      await expandSidebarSection(workersSection)
      // The rows of one Worker are in the element that follows its own row.
      // The tunnel reaches the suite's Worker, so its row must be there, and
      // under no other Worker of the section.
      const suiteWorkerRow = workersSection
        .locator('[data-testid="worker-row"]:visible')
        .filter({
          has: page.getByTestId('worker-name').filter({ hasText: 'Local' }),
        })
        .first()
      const tunnelsOfSuiteWorker = suiteWorkerRow
        .locator('xpath=following-sibling::*[1]')
        .locator('[data-testid="tab-tunnel-row"]:visible')
      const row = tunnelsOfSuiteWorker.first()
      await expect(row).toContainText('Tunnel host')
      await expect(row).toContainText(`127.0.0.1:${echo.port}`)
      await expect(tunnelsOfSuiteWorker).toHaveCount(1)
      await expect(workersSection.locator('[data-testid="tab-tunnel-row"]:visible')).toHaveCount(1)

      // 2. The tunnel carries bytes.
      await expect.poll(() => readTextIfPresent(forwardOut)).toContain(String(localPort))
      expect(await echoThroughPort(localPort, 'UI_TUNNEL')).toContain('UI_TUNNEL')

      // 3. Stop... ends the tunnel, and the command reports why.
      await row.hover()
      await row.locator('[data-dropdown-trigger]').click()
      await page.getByRole('menuitem', { name: 'Stop…' }).click()
      const confirm = page.getByTestId('confirm-stop-tab-tunnel')
      await expect(confirm).toHaveAccessibleName('Stop')
      await confirm.click()
      await expect(confirm).toHaveAccessibleName('Confirm?')
      await confirm.click()

      await expect(workersSection.locator('[data-testid="tab-tunnel-row"]:visible')).toHaveCount(0)
      await expect.poll(() => readTextIfPresent(forwardOut)).toContain('stopped from the LeapMux UI')
      await expect.poll(() => connectionResult(localPort)).toBe('ECONNREFUSED')
    }
    finally {
      await echo.stop()
    }
  })
})
