/**
 * End-to-end verification for Part B (Phase 3):
 * 1. Persistent browser profiles: CLI CRUD, UI launcher/manage dialog, profile badge,
 *    cookie/localStorage persistence across a fresh browser process, and ephemeral isolation.
 * 2. Automation webhooks: UI Webhook event form, CLI secret set/rotate/clear,
 *    Doorbell & Sealed Mailbox `automation fire`, live `automation relay`, and delivery log.
 * 3. Notifications: per-Worker active `/push-sw.js` service workers on two Workers,
 *    deterministic push/notification-click same-origin tab routing, Web Push CLI + captured
 *    encrypted RFC 8291 delivery, Messaging Channels CLI + Preferences UI + loopback Telegram fixture.
 */

import type { IncomingMessage, ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'
import { Buffer } from 'node:buffer'
import { createECDH, createHmac, randomBytes } from 'node:crypto'
import { realpathSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { runInNewContext } from 'node:vm'
import { expect } from '@playwright/test'
import {
  captureAutomationWebhookMedia,
  captureBrowserProfilesMedia,
  capturePartB,
  capturePreferencesNotificationsMedia,
} from '../../scripts/site-media/phase3'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { AutomationWebhookMode } from '../../src/generated/proto/leapmux/v1/automation_pb'
import { WorkerNotificationChannelService } from '../../src/generated/proto/leapmux/v1/notification_channels_pb'
import { AutomationWebhookDeliveryStatus } from '../../src/generated/proto/leapmux/v1/storage_pb'
import { test } from './fixtures'
import { deregisterWorkerViaAPI, getTestChannel } from './helpers/api'
import { browserCLI, browserEval, browserPane, openNewBrowserTabMenu, waitForBrowserFrame } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLI, runCLIBinary, spawnCLILive } from './helpers/cli'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { createTestDirectory } from './helpers/runDirectory'
import { createServerOutput } from './helpers/serverOutput'
import { clickRowMenuItem, openAppAs, openSettingsAt, sidebarSectionHeader, tabById, visibleLauncher } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

test.use({ deviceScaleFactor: 2 })

interface BrowserProfileRow {
  id: string
  name: string
  active_tab_id?: string
}

interface CapturedPushRequest {
  path: string
  authorization: string
  contentEncoding: string
  bodyLength: number
}

interface CapturedTelegramRequest {
  method: string
  body: Record<string, unknown>
}

interface NotificationFixtureServer {
  baseUrl: string
  pushPrefix: string
  pushRequests: CapturedPushRequest[]
  telegramRequests: CapturedTelegramRequest[]
  close: () => Promise<void>
}

function indentBlock(text: string): string {
  return text.split('\n').map(line => `  ${line}`).join('\n')
}

async function readJSONBody(req: IncomingMessage): Promise<Record<string, unknown>> {
  const chunks: Buffer[] = []
  for await (const chunk of req)
    chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk))
  if (chunks.length === 0)
    return {}
  return JSON.parse(Buffer.concat(chunks).toString('utf8')) as Record<string, unknown>
}

async function readRawBody(req: IncomingMessage): Promise<Buffer> {
  const chunks: Buffer[] = []
  for await (const chunk of req)
    chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk))
  return Buffer.concat(chunks)
}

async function startNotificationFixtureServer(): Promise<NotificationFixtureServer> {
  const pushRequests: CapturedPushRequest[] = []
  const telegramRequests: CapturedTelegramRequest[] = []
  let nextMessageId = 100

  const server = createServer((req: IncomingMessage, res: ServerResponse) => {
    void (async () => {
      const urlPath = req.url ?? '/'
      if (urlPath.startsWith('/push/')) {
        const body = await readRawBody(req)
        pushRequests.push({
          path: urlPath,
          authorization: String(req.headers.authorization ?? ''),
          contentEncoding: String(req.headers['content-encoding'] ?? ''),
          bodyLength: body.length,
        })
        res.writeHead(201, { 'Content-Type': 'text/plain' })
        res.end('created')
        return
      }
      if (urlPath.startsWith('/bot')) {
        const slash = urlPath.indexOf('/', 4)
        const method = slash >= 0 ? urlPath.slice(slash + 1).split('?')[0]! : ''
        const body = req.method === 'POST' ? await readJSONBody(req) : {}
        telegramRequests.push({ method, body })
        res.writeHead(200, { 'Content-Type': 'application/json' })
        if (method === 'getMe') {
          res.end(JSON.stringify({ ok: true, result: { id: 9001, is_bot: true, username: 'leapmux_fixture_bot' } }))
          return
        }
        if (method === 'sendMessage') {
          nextMessageId += 1
          res.end(JSON.stringify({ ok: true, result: { message_id: nextMessageId } }))
          return
        }
        if (method === 'getUpdates') {
          res.end(JSON.stringify({ ok: true, result: [] }))
          return
        }
        res.end(JSON.stringify({ ok: true, result: true }))
        return
      }
      res.writeHead(404)
      res.end('not found')
    })()
  })

  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve())
  })
  const addr = server.address() as AddressInfo
  const baseUrl = `http://127.0.0.1:${addr.port}`
  return {
    baseUrl,
    pushPrefix: `${baseUrl}/push/`,
    pushRequests,
    telegramRequests,
    close: () => new Promise<void>(resolve => server.close(() => resolve())),
  }
}

test.describe('part b browser profiles, automation webhooks, and notification channels', () => {
  test('manages persistent browser profiles via CLI and UI and preserves cookies across restart', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    testPages,
  }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    // 1. CLI CRUD: create, list, rename, delete.
    const created = await browserCLI(cli, ['profile', 'create', 'Staging']) as BrowserProfileRow
    expect(created.id).toBeTruthy()
    expect(created.name).toBe('Staging')

    const listedAfterCreate = await browserCLI(cli, ['profile', 'list']) as { profiles: BrowserProfileRow[] }
    expect(listedAfterCreate.profiles.some(p => p.id === created.id && p.name === 'Staging')).toBe(true)

    const renamed = await browserCLI(cli, ['profile', 'rename', 'Staging', 'QA Staging']) as BrowserProfileRow
    expect(renamed.id).toBe(created.id)
    expect(renamed.name).toBe('QA Staging')

    // Create a second profile strictly to test delete immediately.
    const disposable = await browserCLI(cli, ['profile', 'create', 'Disposable']) as BrowserProfileRow
    await browserCLI(cli, ['profile', 'delete', disposable.id])
    const listedAfterDelete = await browserCLI(cli, ['profile', 'list']) as { profiles: BrowserProfileRow[] }
    expect(listedAfterDelete.profiles.some(p => p.id === disposable.id)).toBe(false)

    // 2. UI inspection & screenshots (desktop + mobile) for browser launcher & Manage Profiles dialog.
    await openNewBrowserTabMenu(page)
    const launcher = visibleLauncher(page)
    const manageProfilesButton = launcher.getByRole('button', { name: 'Manage Profiles…' })
    await expect(manageProfilesButton).toBeVisible()
    await capturePartB(launcher, 'b01-browser-launcher-desktop')

    await manageProfilesButton.click()
    const manageDialog = page.getByTestId('manage-browser-profiles')
    await expect(manageDialog).toBeVisible()
    await expect(manageDialog).toContainText('QA Staging')
    await capturePartB(manageDialog, 'b01b-manage-browser-profiles-desktop')
    await captureBrowserProfilesMedia(page, manageDialog)

    // Mobile layout screenshots for browser launcher and Manage Browser Profiles.
    await manageDialog.getByLabel('Close').click()
    await expect(manageDialog).toBeHidden()
    await page.keyboard.press('Escape')

    const desktopViewport = page.viewportSize()
    await page.setViewportSize({ width: 390, height: 844 })
    await openNewBrowserTabMenu(page)
    const mobileLauncher = visibleLauncher(page)
    const mobileManageBtn = mobileLauncher.getByRole('button', { name: 'Manage Profiles…' })
    await expect(mobileManageBtn).toBeVisible()
    await capturePartB(mobileLauncher, 'b01-browser-launcher-mobile')
    await mobileManageBtn.click()
    await expect(manageDialog).toBeVisible()
    await capturePartB(manageDialog, 'b01b-manage-browser-profiles-mobile')
    await manageDialog.getByLabel('Close').click()
    await expect(manageDialog).toBeHidden()
    await page.keyboard.press('Escape')
    if (desktopViewport)
      await page.setViewportSize(desktopViewport)

    // 3. Open with --profile, write cookie & localStorage, close tab (stops profile browser), reopen & verify persistence.
    const tileId = await page.getByTestId('tile').first().getAttribute('data-tile-id')
    expect(tileId).toBeTruthy()
    const firstTabRes = await browserCLI(cli, [
      'open',
      '--new',
      '--tile',
      tileId!,
      '--profile',
      'QA Staging',
      '--focus',
      testPages.url('form.html'),
    ]) as { target: { tab_id: string } }
    const firstTabId = firstTabRes.target.tab_id
    expect(firstTabId).toBeTruthy()
    await waitForBrowserFrame(page, firstTabId, 0)

    const pane = browserPane(page, firstTabId)
    const badge = pane.getByTestId('browser-profile-badge')
    await expect(badge).toBeVisible()
    await expect(badge).toHaveText('QA Staging')
    await capturePartB(pane.getByTestId('browser-toolbar'), 'b01c-browser-profile-badge-desktop')
    await capturePartB(pane, 'b01d-browser-profile-status-desktop')

    await browserEval(
      cli,
      firstTabId,
      `document.cookie = 'lm_profile_cookie=persisted-42; path=/; Max-Age=3600'; localStorage.setItem('lm_profile_key', 'persisted-42'); true`,
    )
    expect(await browserEval<string>(cli, firstTabId, 'document.cookie')).toContain('lm_profile_cookie=persisted-42')

    // Close the first tab so its dedicated Chromium process stops completely.
    await browserCLI(cli, ['close', '--tab', firstTabId])
    await expect(tabById(page, firstTabId)).toHaveCount(0)

    // Reopen a brand new browser tab using the same persistent profile and verify cookies & localStorage survived.
    const secondTabRes = await browserCLI(cli, [
      'open',
      '--new',
      '--tile',
      tileId!,
      '--profile',
      'QA Staging',
      testPages.url('form.html'),
    ]) as { target: { tab_id: string } }
    const secondTabId = secondTabRes.target.tab_id
    expect(secondTabId).toBeTruthy()
    expect(secondTabId).not.toBe(firstTabId)
    const persisted = await browserEval<{ cookie: string, storage: string | null }>(
      cli,
      secondTabId,
      `({ cookie: document.cookie, storage: localStorage.getItem('lm_profile_key') })`,
    )
    expect(persisted.cookie).toContain('lm_profile_cookie=persisted-42')
    expect(persisted.storage).toBe('persisted-42')

    // An ephemeral tab on the same page must not inherit the profile's cookies or storage.
    const ephemeralTabRes = await browserCLI(cli, [
      'open',
      '--new',
      '--tile',
      tileId!,
      testPages.url('form.html'),
    ]) as { target: { tab_id: string } }
    const ephemeralTabId = ephemeralTabRes.target.tab_id
    expect(ephemeralTabId).toBeTruthy()
    const ephemeralState = await browserEval<{ cookie: string, storage: string | null }>(
      cli,
      ephemeralTabId,
      `({ cookie: document.cookie, storage: localStorage.getItem('lm_profile_key') })`,
    )
    expect(ephemeralState.cookie).not.toContain('lm_profile_cookie=persisted-42')
    expect(ephemeralState.storage).toBeNull()

    await browserCLI(cli, ['close', '--tab', secondTabId])
    await browserCLI(cli, ['close', '--tab', ephemeralTabId])
    await browserCLI(cli, ['profile', 'delete', created.id])
  })

  test('exercises webhook secret lifecycle, doorbell and sealed fire, live relay, and webhook form UI', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const dir = createTestDirectory('phase3-webhook-')
    const repo = realpathSync(createGitRepo(dir, 'webhook-repo'))

    await modelScript.rule({
      name: 'phase3-webhook-run',
      priority: 'high',
      when: { body: 'PHASE3_WEBHOOK_MARKER' },
      respond: { text: 'Processed the webhook event cleanly.' },
    })

    // 1. Open New Automation dialog, verify a Webhook event can be added, then discard the draft.
    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    await clickRowMenuItem(
      null,
      section.getByTestId('sidebar-section-menu-workspaces_in_progress'),
      page.getByRole('menuitem', { name: 'New Automation…' }),
    )
    const autoDialog = page.getByTestId('automation-dialog')
    await expect(autoDialog).toBeVisible()
    await autoDialog.getByTestId('automation-add-event').click()
    await page.getByRole('menuitem', { name: 'Webhook' }).click()
    const webhookEvent = autoDialog.getByTestId('automation-event-webhook')
    await expect(webhookEvent).toBeVisible()
    await autoDialog.getByRole('button', { name: 'Cancel' }).click()
    const discardDialog = page.getByRole('dialog', { name: 'Discard Your Changes' })
    await expect(discardDialog).toBeVisible()
    await discardDialog.getByRole('button', { name: 'Discard' }).click()
    await expect(autoDialog).toBeHidden()

    // 2. Create an Automation with both a Doorbell and a Sealed Mailbox webhook event via CLI.
    const instruction = modelScript.prompt('Handle incoming webhook event (PHASE3_WEBHOOK_MARKER).')
    const yamlPath = join(dir, 'webhook-auto.yaml')
    writeFileSync(yamlPath, `name: Webhook E2E
agent:
  provider: ${AgentProvider.CLAUDE_CODE === 1 ? 'claude' : 'claude'}
  working_dir: ${repo}
  worktree: automation/webhook-e2e
  base_branch: main
events:
  - title: Deploy Doorbell
    webhook:
      mode: doorbell
      max_runs_per_hour: 30
  - title: Release Mailbox
    webhook:
      mode: mailbox
      signature_header: X-Hub-Signature-256
      max_runs_per_hour: 30
      dedup_window_seconds: 900
instruction: |
${indentBlock(instruction)}
stop_after: 15m
`)
    const created = await runCLI(cli, ['automation', 'create', yamlPath]) as { id: string }
    const got = await runCLI(cli, ['automation', 'get', created.id]) as {
      id: string
      events: Array<{
        id: string
        webhook?: string
      }>
    }
    const doorbellEvent = got.events.find(e => e.webhook === 'doorbell')
    const mailboxEvent = got.events.find(e => e.webhook === 'mailbox')
    expect(doorbellEvent?.id).toBeTruthy()
    expect(mailboxEvent?.id).toBeTruthy()

    // 3. automation webhook secret set | rotate (assert has_secret and never echo entered secret on set).
    const initialSecret = 'phase3-test-secret-0123456789abcdef'
    const setRes = await runCLIBinary(
      cli,
      ['automation', 'webhook', 'secret', 'set', created.id, '--event', mailboxEvent!.id, '--json'],
      Buffer.from(`${initialSecret}\n`, 'utf8'),
    )
    expect(setRes.code, setRes.stderr.toString('utf8')).toBe(0)
    const setStdout = setRes.stdout.toString('utf8')
    expect(setStdout).not.toContain(initialSecret)
    const setEnvelope = JSON.parse(setStdout.trim()) as {
      data?: { has_secret?: boolean, generated_secret?: string }
    }
    expect(setEnvelope.data?.has_secret).toBe(true)
    expect(setEnvelope.data?.generated_secret ?? '').toBe('')

    const rotated = await runCLI(cli, [
      'automation',
      'webhook',
      'secret',
      'rotate',
      created.id,
      '--event',
      mailboxEvent!.id,
    ]) as { generated_secret?: string, secret?: string, has_secret?: boolean }
    expect(rotated.has_secret).toBe(true)
    const rotatedSecret = rotated.generated_secret ?? rotated.secret ?? ''
    expect(rotatedSecret.length).toBeGreaterThanOrEqual(16)
    expect(rotatedSecret).not.toBe(initialSecret)

    // 3b. Open Edit Automation on the saved Webhook E2E automation with Release Mailbox expanded,
    // capturing the saved Sealed Mailbox endpoint URL, signature header, rate limit, and secret controls.
    const autoRow = page.locator('[data-testid^="workspace-item-"]:visible').filter({ hasText: 'Webhook E2E' }).first()
    await expect(autoRow).toBeVisible()
    await autoRow.click({ button: 'right' })
    await page.getByRole('menuitem', { name: 'Edit…' }).click()
    await expect(autoDialog).toBeVisible()
    const mailboxCard = autoDialog.getByRole('group', { name: 'Release Mailbox' })
    await expect(mailboxCard).toBeVisible()
    await mailboxCard.getByRole('button', { name: 'Edit Event' }).click()
    await expect(mailboxCard.getByRole('radio', { name: 'Webhook' })).toHaveAttribute('aria-checked', 'true')
    await expect(mailboxCard.getByRole('radio', { name: 'Sealed Mailbox' })).toHaveAttribute('aria-checked', 'true')
    const endpointBox = mailboxCard.getByRole('textbox', { name: 'Webhook endpoint URL' })
    await expect(endpointBox).toBeVisible()
    await expect(endpointBox).toHaveValue(new RegExp(`/automations/${created.id}/webhooks/${mailboxEvent!.id}/events$`))
    await expect(mailboxCard.getByLabel('Signature header')).toHaveValue('X-Hub-Signature-256')
    await expect(mailboxCard.getByLabel('Max runs per hour')).toHaveValue('30')
    await expect(mailboxCard.getByText('Signing secret configured')).toBeVisible()
    await expect(mailboxCard.getByRole('button', { name: 'Rotate Secret' })).toBeVisible()
    await expect(mailboxCard.getByRole('button', { name: 'Clear' })).toBeVisible()

    const desktopViewport = page.viewportSize()
    try {
      await page.setViewportSize({ width: 1280, height: 1120 })
      const startsOn = autoDialog.getByRole('group', { name: 'Starts on' })
      const footer = autoDialog.locator('footer').first()
      const [dialogBox, startsOnBox, footerBox] = await Promise.all([
        autoDialog.boundingBox(),
        startsOn.boundingBox(),
        footer.boundingBox(),
      ])
      if (dialogBox && startsOnBox && footerBox) {
        // Place the dialog section clip edge in the gap right below Starts on
        // so Each run starts does not clip mid-control above the footer.
        const bodyBottomPadding = 24
        const desiredDialogHeight = Math.ceil((startsOnBox.y + startsOnBox.height - dialogBox.y) + 8 + footerBox.height + bodyBottomPadding)
        if (desiredDialogHeight > 0 && desiredDialogHeight < 820)
          await page.setViewportSize({ width: 1280, height: Math.ceil(desiredDialogHeight / 0.88) })
      }
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      await capturePartB(autoDialog, 'b02-automation-webhook-desktop')
      await captureAutomationWebhookMedia(page, autoDialog)

      await page.setViewportSize({ width: 390, height: 844 })
      await capturePartB(autoDialog, 'b02-automation-webhook-mobile')
    }
    finally {
      if (desktopViewport)
        await page.setViewportSize(desktopViewport)
    }
    await autoDialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(autoDialog).toBeHidden()

    // 4. automation fire (Doorbell) and automation fire --seal (Mailbox with valid HMAC).
    const firedDoorbell = await runCLI(cli, [
      'automation',
      'fire',
      created.id,
      '--event',
      doorbellEvent!.id,
    ]) as { accepted: boolean, event_id: string }
    expect(firedDoorbell.accepted).toBe(true)
    expect(firedDoorbell.event_id).toBe(doorbellEvent!.id)

    const sealPayload = Buffer.from(JSON.stringify({ release: 'v3.0.0' }), 'utf8')
    const payloadFile = join(dir, 'release.json')
    writeFileSync(payloadFile, sealPayload)
    const sealSig = `sha256=${createHmac('sha256', rotatedSecret).update(sealPayload).digest('hex')}`
    const firedSealed = await runCLI(cli, [
      'automation',
      'fire',
      created.id,
      '--worker',
      leapmuxServer.workerId,
      '--event',
      mailboxEvent!.id,
      '--seal',
      '--payload',
      payloadFile,
      '--signature',
      sealSig,
      '--delivery-id',
      'delivery-fire-1',
    ]) as { accepted: boolean, event_id: string }
    expect(firedSealed.accepted).toBe(true)
    expect(firedSealed.event_id).toBe(mailboxEvent!.id)

    // 5. Start `automation relay` via spawnCLILive, send a signed fixture event, verify receipt, stop it.
    // `automation` disallows `--hub`, so pass `LEAPMUX_HUB` and `LEAPMUX_CONTROL_CONFIG_DIR` via env.
    const relay = spawnCLILive(null, [
      'automation',
      'relay',
      '--worker',
      leapmuxServer.workerId,
      '--automation',
      created.id,
      '--event',
      mailboxEvent!.id,
      '--listen',
      '127.0.0.1:0',
      '--signature-header',
      'X-Hub-Signature-256',
      '--delivery-id-header',
      'X-GitHub-Delivery',
    ], {
      env: {
        LEAPMUX_CONTROL_CONFIG_DIR: cli.path,
        LEAPMUX_HUB: cli.hubURL,
      },
    })
    try {
      await expect.poll(
        () => {
          if (relay.child.exitCode !== null)
            throw new Error(`automation relay exited (${relay.child.exitCode}):\n${relay.diagnostic()}`)
          return relay.stdout()
        },
        { message: 'automation relay prints its listening address' },
      ).toMatch(/Webhook relay listening on 127\.0\.0\.1:\d+/)
      const match = /Webhook relay listening on (127\.0\.0\.1:\d+)/.exec(relay.stdout())
      expect(match?.[1]).toBeTruthy()
      const relayPayload = JSON.stringify({ release: 'v3.0.1' })
      const relaySig = `sha256=${createHmac('sha256', rotatedSecret).update(relayPayload).digest('hex')}`
      const relayResp = await fetch(`http://${match![1]}/`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-Hub-Signature-256': relaySig,
          'X-GitHub-Delivery': 'delivery-relay-1',
        },
        body: relayPayload,
      })
      expect(relayResp.status).toBe(202)
    }
    finally {
      await relay.stop()
    }

    // 6. Verify `automation webhook deliveries` records the Doorbell and Sealed Mailbox deliveries
    // with accepted audit status, then clear the secret and verify has_secret is false.
    interface WebhookDeliveryRow {
      id?: string
      event_id?: string
      delivery_key?: string
      mode?: number
      status?: number
      detail?: string
      run_id?: string
    }
    let deliveries: WebhookDeliveryRow[] = []
    await expect.poll(async () => {
      const list = await runCLI(cli, ['automation', 'webhook', 'deliveries', created.id]) as {
        deliveries?: WebhookDeliveryRow[]
      }
      deliveries = list.deliveries ?? []
      const hasDoorbell = deliveries.some(d => d.event_id === doorbellEvent!.id && d.mode === AutomationWebhookMode.DOORBELL)
      const hasFire = deliveries.some(d => d.event_id === mailboxEvent!.id && d.delivery_key === 'delivery-fire-1')
      const hasRelay = deliveries.some(d => d.event_id === mailboxEvent!.id && d.delivery_key === 'delivery-relay-1')
      return hasDoorbell && hasFire && hasRelay
    }, { message: 'Worker records Doorbell, delivery-fire-1, and delivery-relay-1 deliveries' }).toBe(true)

    const doorbellDelivery = deliveries.find(d => d.event_id === doorbellEvent!.id && d.mode === AutomationWebhookMode.DOORBELL)
    expect(doorbellDelivery?.status).toBe(AutomationWebhookDeliveryStatus.STARTED)
    expect(doorbellDelivery?.run_id).toBeTruthy()

    const fireDelivery = deliveries.find(d => d.event_id === mailboxEvent!.id && d.delivery_key === 'delivery-fire-1')
    expect(fireDelivery?.mode).toBe(AutomationWebhookMode.MAILBOX)
    expect(fireDelivery?.status).toBe(AutomationWebhookDeliveryStatus.STARTED)
    expect(fireDelivery?.run_id).toBeTruthy()

    const relayDelivery = deliveries.find(d => d.event_id === mailboxEvent!.id && d.delivery_key === 'delivery-relay-1')
    expect(relayDelivery?.mode).toBe(AutomationWebhookMode.MAILBOX)
    expect([AutomationWebhookDeliveryStatus.STARTED, AutomationWebhookDeliveryStatus.SKIPPED]).toContain(relayDelivery?.status)
    if (relayDelivery?.status === AutomationWebhookDeliveryStatus.SKIPPED)
      expect(relayDelivery.detail).toContain('already in progress')

    const cleared = await runCLI(cli, [
      'automation',
      'webhook',
      'secret',
      'clear',
      created.id,
      '--event',
      mailboxEvent!.id,
    ]) as { has_secret?: boolean, generated_secret?: string }
    expect(cleared.has_secret ?? false).toBe(false)
    expect(cleared.generated_secret ?? '').toBe('')
    await runCLI(cli, ['automation', 'delete', created.id])
  })

  test('verifies per-Worker service workers, Web Push CLI, and Messaging Channels UI & CLI', setupFixtureRequired, async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    void authenticatedWorkspace
    let fixture: Awaited<ReturnType<typeof startNotificationFixtureServer>> | undefined
    let workerA: Awaited<ReturnType<typeof spawnRegisteredWorker>> | undefined
    let workerB: Awaited<ReturnType<typeof spawnRegisteredWorker>> | undefined
    let createdChannelId = ''
    let createdSubId = ''
    let cli: Awaited<ReturnType<typeof mintCLITokenForAdmin>> | undefined
    try {
      fixture = await startNotificationFixtureServer()
      const workerOutput = createServerOutput()
      const workerEnv: NodeJS.ProcessEnv = {
        LEAPMUX_E2E_WEBPUSH_ENDPOINT_PREFIX: fixture.pushPrefix,
        LEAPMUX_E2E_TELEGRAM_API_URL: fixture.baseUrl,
      }
      workerA = await spawnRegisteredWorker(leapmuxServer, {
        name: 'notify-alpha',
        dataDir: createTestDirectory('phase3-worker-alpha-'),
        env: workerEnv,
        output: workerOutput,
      })
      workerB = await spawnRegisteredWorker(leapmuxServer, {
        name: 'notify-beta',
        dataDir: createTestDirectory('phase3-worker-beta-'),
        env: workerEnv,
        output: workerOutput,
      })
      cli = await mintCLITokenForAdmin(leapmuxServer)

      // 1. Register actual active per-Worker `/push-sw.js` service workers on TWO distinct Workers,
      // and exercise deterministic push + notificationclick same-origin tab routing with zero vendor network calls.
      await openAppAs(page, leapmuxServer.adminToken)
      const swResult = await page.evaluate(async ({ workerIdA, workerIdB }) => {
        const scopeA = `/push-workers/${encodeURIComponent(workerIdA)}/`
        const scopeB = `/push-workers/${encodeURIComponent(workerIdB)}/`

        async function registerAndActivate(scope: string): Promise<{ scope: string, state: string }> {
          const reg = await navigator.serviceWorker.register('/push-sw.js', { scope })
          const sw = reg.active ?? reg.installing ?? reg.waiting
          if (!sw)
            throw new Error(`No service worker instance for ${scope}`)
          if (sw.state !== 'activated') {
            await new Promise<void>((resolve, reject) => {
              const onState = () => {
                if (sw.state === 'activated') {
                  sw.removeEventListener('statechange', onState)
                  resolve()
                }
                else if (sw.state === 'redundant') {
                  sw.removeEventListener('statechange', onState)
                  reject(new Error(`Service worker became redundant for ${scope}`))
                }
              }
              sw.addEventListener('statechange', onState)
            })
          }
          return { scope: reg.scope, state: reg.active?.state ?? sw.state }
        }

        const [regA, regB] = await Promise.all([registerAndActivate(scopeA), registerAndActivate(scopeB)])

        const regs = await navigator.serviceWorker.getRegistrations()
        for (const r of regs) {
          if (r.scope.includes('/push-workers/'))
            await r.unregister()
        }

        return { regA, regB }
      }, { workerIdA: workerA.workerId, workerIdB: workerB.workerId })

      expect(swResult.regA.state).toBe('activated')
      expect(swResult.regB.state).toBe('activated')
      expect(swResult.regA.scope).toContain(`/push-workers/${workerA.workerId}/`)
      expect(swResult.regB.scope).toContain(`/push-workers/${workerB.workerId}/`)
      expect(swResult.regA.scope).not.toBe(swResult.regB.scope)

      // Exercise the exact `/push-sw.js` served by the Hub in an isolated service-worker context
      // to assert deterministic push display and same-origin notificationclick routing.
      const origin = new URL(leapmuxServer.hubUrl).origin
      const swResponse = await fetch(`${origin}/push-sw.js`)
      expect(swResponse.status).toBe(200)
      expect(swResponse.headers.get('content-type') ?? '').toContain('javascript')
      const swSource = await swResponse.text()
      const listeners: Record<string, Array<(event: unknown) => void>> = {}
      const shown: Array<{ title: string, options: Record<string, unknown> }> = []
      const openedUrls: string[] = []
      const fakeSelf = {
        location: { origin },
        registration: {
          showNotification: async (title: string, options: Record<string, unknown>) => {
            shown.push({ title, options })
          },
        },
        clients: {
          matchAll: async () => [],
          openWindow: async (u: string) => {
            openedUrls.push(u)
            return null
          },
        },
        addEventListener: (type: string, fn: (event: unknown) => void) => {
          listeners[type] = [...(listeners[type] ?? []), fn]
        },
      }
      runInNewContext(swSource, { self: fakeSelf, URL })

      const pending: Promise<unknown>[] = []
      const tabPath = '/?tab=tab-demo-42'
      for (const fn of listeners.push ?? []) {
        fn({
          data: {
            json: () => ({
              title: 'Approval required',
              body: 'Claude Code wants to run npm test',
              url: tabPath,
              tag: 'prompt-42',
            }),
          },
          waitUntil: (p: Promise<unknown>) => pending.push(p),
        })
      }
      await Promise.all(pending)

      const clickPending: Promise<unknown>[] = []
      for (const fn of listeners.notificationclick ?? []) {
        fn({
          notification: { data: { url: tabPath }, close: () => {} },
          waitUntil: (p: Promise<unknown>) => clickPending.push(p),
        })
        fn({
          notification: { data: { url: '/oauth/authorize?client_id=evil' }, close: () => {} },
          waitUntil: (p: Promise<unknown>) => clickPending.push(p),
        })
        fn({
          notification: { data: { url: '/workspaces/ws-demo?tab=tab-demo-42' }, close: () => {} },
          waitUntil: (p: Promise<unknown>) => clickPending.push(p),
        })
        fn({
          notification: { data: { url: 'https://evil.example/phish' }, close: () => {} },
          waitUntil: (p: Promise<unknown>) => clickPending.push(p),
        })
      }
      await Promise.all(clickPending)

      expect(shown).toHaveLength(1)
      expect(shown[0]!.title).toBe('Approval required')
      expect(openedUrls).toEqual([`${origin}${tabPath}`, `${origin}/`, `${origin}/`, `${origin}/`])

      // 2. Web Push CLI: subscribe via RPC to loopback fixture, then list, test (capture encrypted send), remove.
      const ecdh = createECDH('prime256v1')
      ecdh.generateKeys()
      const p256dh = new Uint8Array(ecdh.getPublicKey())
      const authSecret = new Uint8Array(randomBytes(16))
      const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
      const subscribed = await channel.callWorker(
        workerA.workerId,
        WorkerNotificationChannelService.method.subscribeWebPush,
        {
          endpoint: `${fixture.pushPrefix}sub-alpha`,
          p256dh,
          auth: authSecret,
          label: 'Playwright Chromium',
        },
      )
      const subId = subscribed.subscription?.id ?? ''
      expect(subId).toBeTruthy()
      createdSubId = subId

      const pushList = await runCLI(cli, ['notification', 'push', 'list', '--worker', workerA.workerId]) as {
        subscriptions: Array<{ id: string, label: string }>
      }
      expect(pushList.subscriptions.some(s => s.id === subId && s.label === 'Playwright Chromium')).toBe(true)

      await runCLI(cli, ['notification', 'push', 'test', subId, '--worker', workerA.workerId])
      expect(fixture.pushRequests.length).toBeGreaterThanOrEqual(1)
      const sentPush = fixture.pushRequests.at(-1)!
      expect(sentPush.path).toBe('/push/sub-alpha')
      expect(sentPush.contentEncoding).toBe('aes128gcm')
      expect(sentPush.authorization).toMatch(/^vapid t=.+, k=.+$/)
      expect(sentPush.bodyLength).toBeGreaterThan(32)

      // 3. Messaging Channel CLI: create, list (redacted), update, test (loopback Telegram), delete.
      const secretBotToken = '999999:E2E_SECRET_TELEGRAM_TOKEN_DO_NOT_LEAK'
      const createdChannel = await runCLI(cli, [
        'notification',
        'channel',
        'create',
        '--worker',
        workerA.workerId,
        '--platform',
        'telegram',
        '--name',
        'Ops Alerts',
        '--target',
        '84729103',
        '--bot-token',
        secretBotToken,
        '--allowed-user',
        '42',
        '--preferred-worker',
        workerA.workerId,
      ]) as { id: string, name: string }
      expect(createdChannel.id).toBeTruthy()
      createdChannelId = createdChannel.id
      expect(createdChannel.name).toBe('Ops Alerts')

      const listedChannels = await runCLI(cli, ['notification', 'channel', 'list', '--worker', workerA.workerId]) as {
        channels: Array<{ id: string, name: string }>
      }
      expect(listedChannels.channels.some(c => c.id === createdChannel.id && c.name === 'Ops Alerts')).toBe(true)
      expect(JSON.stringify(listedChannels)).not.toContain(secretBotToken)

      await runCLI(cli, [
        'notification',
        'channel',
        'update',
        createdChannel.id,
        '--worker',
        workerA.workerId,
        '--name',
        'Ops Alerts Updated',
        '--preferred-worker',
        workerB.workerId,
      ])

      const beforeTelegramCount = fixture.telegramRequests.filter(r => r.method === 'sendMessage').length
      await runCLI(cli, ['notification', 'channel', 'test', createdChannel.id, '--worker', workerA.workerId])
      const sendMessages = fixture.telegramRequests.filter(r => r.method === 'sendMessage')
      expect(sendMessages.length).toBeGreaterThan(beforeTelegramCount)
      expect(String(sendMessages.at(-1)!.body.chat_id)).toBe('84729103')

      // 4. Preferences -> Notifications UI: verify live data & capture desktop/mobile + 2x site screenshots.
      // Grant notifications permission so Web Push shows the active device state without a blocked-permission warning.
      await page.context().grantPermissions(['notifications'])
      const desktopViewport = page.viewportSize()
      try {
        await page.setViewportSize({ width: 1280, height: 1120 })
        await openAppAs(page, leapmuxServer.adminToken)
        // Incognito Chromium contexts report Notification.permission === 'denied' even after grantPermissions;
        // override the getter on this document only so Preferences renders the granted Web Push state cleanly.
        await page.evaluate(() => {
          Object.defineProperty(Notification, 'permission', { configurable: true, get: () => 'granted' })
        })
        const prefsDialog = await openSettingsAt(page, 'notifications')
        expect(await page.evaluate(() => Notification.permission)).toBe('granted')
        const webPushSection = prefsDialog.getByTestId('web-push-control')
        const messagingSection = prefsDialog.getByTestId('messaging-channels-control')
        await expect(webPushSection).toBeVisible()
        await expect(webPushSection).not.toContainText('Notification permission is blocked')
        await expect(messagingSection).toBeVisible()
        await expect(messagingSection).toContainText('Ops Alerts Updated')
        await expect(messagingSection.getByTestId('messaging-channel-add-button')).toBeVisible()
        // Select notify-alpha so the active Playwright Chromium Web Push subscription row is shown.
        await webPushSection.getByRole('button', { name: 'Web Push Worker' }).click()
        await page.getByRole('menuitemradio', { name: /notify-alpha/ }).click()
        await expect(webPushSection).toContainText('Playwright Chromium')
        await messagingSection.scrollIntoViewIfNeeded()
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
        const [prefsBox, pushBox, msgBox] = await Promise.all([
          prefsDialog.boundingBox(),
          webPushSection.boundingBox(),
          messagingSection.boundingBox(),
        ])
        expect(prefsBox && pushBox && msgBox).toBeTruthy()
        expect(pushBox!.y).toBeGreaterThanOrEqual(prefsBox!.y)
        expect(msgBox!.y + msgBox!.height).toBeLessThanOrEqual(prefsBox!.y + prefsBox!.height)
        await capturePartB(prefsDialog, 'b03-preferences-notifications-desktop')
        await capturePreferencesNotificationsMedia(page, prefsDialog)

        await prefsDialog.getByTestId('messaging-channel-add-button').click()
        const channelDialog = page.getByTestId('messaging-channel-dialog')
        await expect(channelDialog).toBeVisible()
        await capturePartB(channelDialog, 'b03b-messaging-channel-dialog-desktop')

        await page.setViewportSize({ width: 390, height: 844 })
        await capturePartB(channelDialog, 'b03b-messaging-channel-dialog-mobile')
        await channelDialog.getByRole('button', { name: 'Cancel' }).click()
        await expect(channelDialog).toBeHidden()
        await capturePartB(prefsDialog, 'b03-preferences-notifications-mobile')
        await prefsDialog.getByLabel('Close').click()
      }
      finally {
        if (desktopViewport)
          await page.setViewportSize(desktopViewport)
      }

      // 5. Clean up Web Push subscription & Messaging Channel via CLI and confirm removal.
      await runCLI(cli, ['notification', 'push', 'remove', subId, '--worker', workerA.workerId])
      createdSubId = ''
      const pushAfterRemove = await runCLI(cli, ['notification', 'push', 'list', '--worker', workerA.workerId]) as {
        subscriptions: Array<{ id: string }>
      }
      expect(pushAfterRemove.subscriptions.some(s => s.id === subId)).toBe(false)

      await runCLI(cli, ['notification', 'channel', 'delete', createdChannel.id, '--worker', workerA.workerId])
      createdChannelId = ''
      const channelsAfterDelete = await runCLI(cli, ['notification', 'channel', 'list', '--worker', workerA.workerId]) as {
        channels: Array<{ id: string }>
      }
      expect(channelsAfterDelete.channels.some(c => c.id === createdChannel.id)).toBe(false)
    }
    finally {
      await page.evaluate(async () => {
        if (!('serviceWorker' in navigator))
          return
        const regs = await navigator.serviceWorker.getRegistrations()
        for (const r of regs) {
          if (r.scope.includes('/push-workers/'))
            await r.unregister()
        }
      }).catch(() => {})
      if (cli && workerA && createdChannelId)
        await runCLI(cli, ['notification', 'channel', 'delete', createdChannelId, '--worker', workerA.workerId]).catch(() => {})
      if (cli && workerA && createdSubId)
        await runCLI(cli, ['notification', 'push', 'remove', createdSubId, '--worker', workerA.workerId]).catch(() => {})
      if (workerA) {
        await stopProcess(workerA.proc)
        await deregisterWorkerViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, workerA.workerId).catch(() => {})
      }
      if (workerB) {
        await stopProcess(workerB.proc)
        await deregisterWorkerViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, workerB.workerId).catch(() => {})
      }
      if (fixture)
        await fixture.close()
    }
  })
})
