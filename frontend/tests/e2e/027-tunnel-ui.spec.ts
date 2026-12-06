import type { Locator, Page } from '@playwright/test'
import type { TunnelConfig, TunnelInfo, TunnelKeyMismatch } from '../../src/api/platformBridge'
import type { StorageAccount } from '../../src/lib/browserStorage'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { decodeProxyResponse } from '~/api/platformBridge'
import { TAURI_EVENT_TUNNELS_CHANGED } from '../../src/generated/contracts/desktop'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PUBLIC_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '../../src/generated/contracts/wire'
import { accountStorageKey, KEY_KEY_PINS, storageAccountFor } from '../../src/lib/browserStorage'
import { keyFingerprintHex } from '../../src/lib/fingerprint'
import { testKeyPinHex } from '../../src/test-support/keyPins'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { connectionResult, echoThroughPort, startEchoServer } from './helpers/echoServer'
import { readTextIfPresent } from './helpers/fileText'
import { createTestDirectory } from './helpers/runDirectory'
import { findFreePort, getGlobalState } from './helpers/server'
import { readEntry, writeEntry } from './helpers/storage'
import { expandSidebarSection, loginViaToken, openWorkspace, sidebarSectionHeader } from './helpers/ui'

// The tunnel feature requires desktop capabilities, which aren't available in
// normal browser E2E runs. These tests inject a mock desktop bridge before page
// load so the UI renders the tunnel entrypoints at initial render time.

type NativeCreate = TunnelConfig & { expectedWorkerKeysHex: string, expectedUserId: string, channelEpoch: string }
const EXPECTED_KEY_HEX_LENGTH = 2 * (P521_PUBLIC_KEY_SIZE + MLKEM_PUBLIC_KEY_SIZE + SLHDSA_PUBLIC_KEY_SIZE)

interface DesktopTunnelHarness {
  creates: NativeCreate[]
  failNextCreate: (failure: string | TunnelKeyMismatch) => void
  stopTunnel: (tunnelId: string, mismatch: TunnelKeyMismatch) => void
}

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

function createArguments(page: Page): Promise<NativeCreate[]> {
  return page.evaluate(() => (window as unknown as { __desktopTunnels: DesktopTunnelHarness }).__desktopTunnels.creates)
}

/**
 * Add a page.addInitScript that sets up a mock Tauri desktop environment.
 * The bridge answers the tunnel methods, `proxy_http` for hub RPC, and the
 * channel and user-events relays, because under Tauri the page routes hub
 * traffic through the bridge.
 */
async function addTunnelMockInitScript(page: Page, expectedUserId: string) {
  await installDesktopBridgeMock(page)
  return page.addInitScript(({ expectedKeyHexLength, expectedUserId, tunnelEvent }) => {
    const win = window as any
    const tunnels: Array<{ expectedUserId: string, info: TunnelInfo }> = []
    let epochNumber = 1
    let localWorkerEpoch = 1
    let nextCreateFailure: string | TunnelKeyMismatch | undefined
    const currentEpoch = () => `epoch-${epochNumber}`
    const disabledLocalWorkerStatus = () => ({
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      resetEpoch: localWorkerEpoch,
    })
    const harness: DesktopTunnelHarness = {
      creates: [],
      failNextCreate: (failure) => { nextCreateFailure = failure },
      stopTunnel: (tunnelId, mismatch) => {
        const entry = tunnels.find(tunnel => tunnel.info.id === tunnelId)
        if (!entry)
          throw new Error(`Unknown tunnel ${tunnelId}`)
        entry.info = { ...entry.info, keyMismatch: mismatch }
        win.__TAURI_INTERNALS__.emitEvent(tunnelEvent, null)
      },
    }
    win.__desktopTunnels = harness
    let nextId = 1

    win.__TAURI_INVOKE__ = (cmd: string, args?: any) => {
      switch (cmd) {
        case 'create_tunnel': {
          const config = args.config as NativeCreate
          harness.creates.push(config)
          if (config.expectedUserId !== expectedUserId || config.channelEpoch !== currentEpoch()
            || !new RegExp(`^[a-f0-9]{${expectedKeyHexLength}}$`).test(config.expectedWorkerKeysHex)) {
            return Promise.reject(new Error('invalid tunnel admission'))
          }
          const failure = nextCreateFailure
          nextCreateFailure = undefined
          if (typeof failure === 'string')
            return Promise.reject(failure)
          if (failure)
            return Promise.resolve({ kind: 'workerKeyMismatch', keyMismatch: failure })
          const info: TunnelInfo = {
            id: `tunnel-${nextId++}`,
            workerId: config.workerId,
            type: config.type,
            bindAddr: config.bindAddr,
            bindPort: config.bindPort,
            targetAddr: config.targetAddr,
            targetPort: config.targetPort,
          }
          if (config.replacesTunnelId) {
            const replaced = tunnels.findIndex(tunnel =>
              tunnel.info.id === config.replacesTunnelId
              && tunnel.expectedUserId === config.expectedUserId
              && tunnel.info.keyMismatch !== undefined)
            if (replaced < 0)
              return Promise.reject(new Error('invalid stopped tunnel replacement'))
            tunnels.splice(replaced, 1)
          }
          tunnels.push({ expectedUserId: config.expectedUserId, info })
          return Promise.resolve({ kind: 'created', info })
        }
        case 'delete_tunnel': {
          if (args.channelEpoch !== currentEpoch())
            return Promise.reject(new Error('stale tunnel epoch'))
          const idx = tunnels.findIndex(t => t.info.id === args.tunnelId)
          if (idx >= 0)
            tunnels.splice(idx, 1)
          return Promise.resolve()
        }
        case 'list_tunnels':
          if (!args.expectedUserId)
            return Promise.reject(new Error('missing tunnel account'))
          return Promise.resolve({
            tunnels: tunnels.filter(t => t.expectedUserId === args.expectedUserId).map(t => t.info),
            channelEpoch: currentEpoch(),
          })
        case 'reset_tunnels':
          if (args.channelEpoch === currentEpoch()) {
            tunnels.length = 0
            epochNumber++
          }
          return Promise.resolve()
        case 'get_local_worker_status':
        case 'reconcile_local_worker':
          if (!args?.expectedUserId)
            return Promise.reject(new Error('missing local worker account'))
          return Promise.resolve(disabledLocalWorkerStatus())
        case 'set_local_worker_enabled':
          return Promise.resolve(disabledLocalWorkerStatus())
        case 'reset_local_worker':
          if (args?.resetEpoch === localWorkerEpoch)
            localWorkerEpoch++
          return Promise.resolve({ resetEpoch: localWorkerEpoch })
        case 'inspect_local_busy_work':
          return Promise.resolve({ agents: [], terminals: [] })
        case 'check_full_disk_access':
          return Promise.resolve(true)
        case 'get_runtime_state':
          return Promise.resolve({
            shellMode: 'distributed',
            connected: true,
            hubUrl: window.location.origin,
            localWorkerRunning: false,
            localWorkerId: '',
            capabilities: {
              mode: 'tauri-desktop-distributed',
              tunnels: true,
              localWorker: true,
              appControl: true,
              windowControl: true,
              systemPermissions: true,
              localSolo: false,
              sshInteractiveAuth: true,
            },
          })
        default:
          return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
      }
    }
  }, {
    expectedKeyHexLength: EXPECTED_KEY_HEX_LENGTH,
    expectedUserId,
    tunnelEvent: TAURI_EVENT_TUNNELS_CHANGED,
  })
}

/** Open the worker context menu in the Workers sidebar section. */
async function openWorkerMenu(page: Page) {
  const workersSection = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(workersSection)

  await expect(workersSection.getByTestId('worker-name').filter({ hasText: 'Local' })).toBeVisible()

  const menuButton = workersSection.locator('[aria-expanded]').first()
  await menuButton.click()
  return workersSection
}

/** Open the "Add tunnel" dialog via the worker context menu. */
async function openAddTunnelDialog(page: Page) {
  const workersSection = await openWorkerMenu(page)
  await page.getByRole('menuitem', { name: 'Add tunnel...' }).click()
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
    await addTunnelMockInitScript(page, leapmuxServer.adminUserId)
    await openWorkspace(page, workspace.workspaceId)
  })

  test('shows the add-tunnel menu item when the tunnel API is available', async ({ page }) => {
    await openWorkerMenu(page)
    await expect(page.getByRole('menuitem', { name: 'Add tunnel...' })).toBeVisible()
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
    expect(trusted?.publicKeyHex).toHaveLength(EXPECTED_KEY_HEX_LENGTH)
    expect(trusted?.publicKeyHex).toMatch(/^[a-f0-9]+$/)
    expect(await createArguments(page)).toEqual([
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
    await page.evaluate(() => {
      const { __desktopTunnels } = window as unknown as { __desktopTunnels: DesktopTunnelHarness }
      __desktopTunnels.failNextCreate('bind 127.0.0.1:3000: address already in use')
    })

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
    await page.evaluate(({ expected, announced }) => {
      const { __desktopTunnels } = window as unknown as { __desktopTunnels: DesktopTunnelHarness }
      __desktopTunnels.failNextCreate({ expectedPublicKeyHex: expected, presentedPublicKeyHex: announced })
    }, { expected, announced })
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
    const [refused] = await createArguments(page)
    expect(refused?.expectedWorkerKeysHex).toBe(expected)
    await changePin(page, account, workerId, announced)

    await dialog.getByTestId('tunnel-verify-key').click()
    const prompt = page.getByTestId('key-pin-mismatch-dialog')
    await expect(prompt.getByTestId('expected-public-key')).toHaveText(expected)
    await expect(prompt.getByTestId('actual-public-key')).toHaveText(announced)
    await acceptWorkerKeyReview(prompt)
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
    expect(await createArguments(page)).toEqual([refused])
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog).not.toBeVisible()
    expect(await createArguments(page)).toEqual([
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

    const original = (await createArguments(page))[0]!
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
    await page.evaluate((mismatch) => {
      const { __desktopTunnels } = window as unknown as { __desktopTunnels: DesktopTunnelHarness }
      __desktopTunnels.stopTunnel('tunnel-1', mismatch)
    }, firstMismatch)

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
    expect(await createArguments(page)).toEqual([original])
    expect((await readPin(page, account, workerId))?.publicKeyHex).toBe(liveKey)

    const changedAfterApproval = testKeyPinHex('18')
    await changePin(page, account, workerId, changedAfterApproval)
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog.getByTestId('tunnel-create-error')).toHaveText('The approved Worker key changed or was removed. Verify the Worker key again.')
    await expect(dialog.getByTestId('tunnel-create')).toHaveCount(0)
    expect(await createArguments(page)).toEqual([original])
    expect((await readPin(page, account, workerId))?.publicKeyHex).toBe(changedAfterApproval)

    await dialog.getByTestId('tunnel-verify-key').click()
    await expect(prompt.getByTestId('expected-fingerprint')).toHaveText(keyFingerprintHex(changedAfterApproval))
    await acceptWorkerKeyReview(prompt)
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
    expect(await createArguments(page)).toEqual([original])
    expect((await readPin(page, account, workerId))?.publicKeyHex).toBe(liveKey)
    await dialog.getByTestId('tunnel-create').click()
    await expect(dialog).not.toBeVisible()
    expect(await createArguments(page)).toEqual([original, recreated])
    await expect(workersSection.getByText('[::1]:9443 → internal.example:8443', { exact: true })).toHaveCount(1)

    const laterAnnouncedKey = testKeyPinHex('19')
    const laterMismatch = {
      expectedPublicKeyHex: liveKey,
      presentedPublicKeyHex: laterAnnouncedKey,
    }
    expect(laterMismatch.presentedPublicKeyHex).not.toBe(firstMismatch.presentedPublicKeyHex)
    await changePin(page, account, workerId, laterAnnouncedKey)
    await page.evaluate((mismatch) => {
      const { __desktopTunnels } = window as unknown as { __desktopTunnels: DesktopTunnelHarness }
      __desktopTunnels.stopTunnel('tunnel-2', mismatch)
    }, laterMismatch)
    const stoppedRows = workersSection.getByTestId('tunnel-stopped')
    await expect(stoppedRows).toHaveCount(1)
    const laterStopped = stoppedRows.first()
    await laterStopped.getByTestId('tunnel-verify-key').click()
    await expect(prompt).toContainText('key saved in this browser')
    await expect(prompt.getByTestId('expected-fingerprint')).toHaveText(keyFingerprintHex(laterMismatch.presentedPublicKeyHex))
    await expect(prompt.getByTestId('actual-fingerprint')).toHaveText(realFingerprint)
    await acceptWorkerKeyReview(prompt)
    await expect(dialog.getByTestId('tunnel-create')).toBeEnabled()
    expect(await createArguments(page)).toEqual([original, recreated])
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
      await row.locator('[aria-expanded]').first().click()
      await page.getByRole('menuitem', { name: 'Stop...' }).click()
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
