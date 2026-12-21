import type { WebSocketRoute } from '@playwright/test'
import type { RpcMark } from './helpers/timingFixture'
import { realpath, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerFileService } from '../../src/generated/proto/leapmux/v1/file_pb'
import { procedureOf } from '../../src/lib/rpcProcedure'
import { deferred } from '../../src/test-support/async'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { CODEX_AUTH_OTHER_ACCOUNT, withCodexAuthEnvironment } from './helpers/codexAuthEnvironment'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { fixtureService, gatewayCommand, hasIsolatedGatewaySuite, withHermesGatewayFixture } from './helpers/hermesGatewayFixture'
import { gatewayShortcut, gatewayWorkerRow, prepareGatewayFleet } from './helpers/hermesGatewayUI'
import { withExtraClients } from './helpers/multiClient'
import { sendNativeAnswer } from './helpers/nativeConversation'
import { readNativeQueueState } from './helpers/nativeInputQueueIdle'
import { readAllAgentMessages } from './helpers/nativeMessages'
import { managedNativeContext, nativeAgentById, selectedAgentTabId } from './helpers/nativeScenario'
import { withNativeWorker } from './helpers/nativeWorker'
import { composerRestart, observeRestartAttempts, restartDialog } from './helpers/restart'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { installRpcListeners } from './helpers/timingFixture'
import { expandSidebarSection, expandWorkspaceRow, openAppAs, openPlusMenu, openWorkspace, queuePauseButton, sendMessage, sidebarLeaves, sidebarSectionHeader, tabById, treeRow, visibleOnly, waitForAgentIdle, waitForSettingsHydrated, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { openProviderAgent, withTestWorkspace } from './helpers/workspace'

test('requires an explicit owner decision for the reviewed service', setupFixtureRequired, async ({ page, leapmuxServer, emptyWorkspace, modelScript }) => {
  test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
  const service = fixtureService()
  await withHermesGatewayFixture(leapmuxServer, [
    { name: 'Harbor', service },
  ], async ([worker]) => {
    const open = await prepareGatewayFleet(page, leapmuxServer, emptyWorkspace.workspaceId, [worker!])
    for (const [outcome, reason] of [
      ['BUSY', 'Gateway is busy.'],
      ['UNVERIFIED', 'Could not verify activity.'],
      ['UNSUPPORTED', 'A verified Hermes user service is required.'],
    ] as const) {
      service.review = outcome
      const dialog = await gatewayShortcut(page, worker!)
      await expect(dialog).toContainText(reason)
      await expect(dialog.getByRole('button', { name: 'Restart Gateway' })).toBeDisabled()
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
    }
    service.review = 'REVIEWED_SYSTEMD_SHARED'
    await page.clock.install()
    const dialog = await gatewayShortcut(page, worker!)
    await expect(dialog.getByRole('heading', { name: 'Restart Hermes gateway', exact: true })).toBeVisible()
    await expect(dialog).toContainText('Shared cleanup on Harbor')
    await expect(dialog.getByText('All profiles are affected. Chats, bots and jobs may stop, even outside LeapMux.')).toBeVisible()
    const primary = dialog.getByRole('button', { name: 'Restart Gateway' })
    await expect(primary).toBeEnabled()
    await expect(dialog.locator('input[type="checkbox"]')).toHaveCount(0)
    const details = dialog.getByText('View affected gateways')
    await details.press('Enter')
    await expect(dialog.getByText('No verified Hermes tabs here.')).toBeVisible()
    await details.press('Enter')
    await expect(dialog.locator('details')).not.toHaveAttribute('open')
    await page.clock.fastForward(61000)
    await expect(primary).toBeDisabled()
    expect(worker!.restarts).toBe(0)
    await dialog.getByRole('button', { name: 'Check Again' }).click()
    await expect(primary).toBeEnabled()
    await expect(dialog.locator('details')).not.toHaveAttribute('open')
    const held = deferred<void>()
    service.pending = held.promise
    try {
      await primary.click()
      await expect.poll(() => worker!.restarts).toBe(1)
      await dialog.getByRole('button', { name: 'Dismiss' }).click()
      await expect(dialog).toBeHidden()
      await page.setViewportSize({ width: 720, height: 480 })
      await page.getByRole('button', { name: 'Toggle workspaces' }).click()
    }
    finally {
      held.resolve()
    }
    await page.getByRole('button', { name: 'View Results' }).click()
    await expect(dialog).toContainText('Gateway ready.')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await page.setViewportSize({ width: 1280, height: 900 })
    service.review = 'REVIEWED_LAUNCH_AGENT'
    service.restart = 'STALE'
    await gatewayShortcut(page, worker!)
    await expect(primary).toBeEnabled()
    await expect(dialog).not.toContainText('Shared cleanup')
    await primary.press('Enter')
    await expect(dialog.getByTestId('agent-restart-results')).toContainText('Skipped')
    expect(worker!.restarts).toBe(2)
    await expect(dialog.getByRole('button', { name: 'Done' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(dialog).toBeHidden()
    service.restart = 'READY'
    await gatewayShortcut(page, worker!)
    await expect(dialog.getByText('All profiles are affected. Chats, bots and jobs may stop, even outside LeapMux.')).toBeVisible()
    await expect(dialog).not.toContainText('Shared cleanup')
    await primary.click()
    await expect(dialog).toContainText('Gateway ready.')
    await dialog.getByRole('button', { name: 'Done' }).click()
    expect(worker!.restarts).toBe(3)

    const workspaceId = emptyWorkspace.workspaceId
    await open(worker!, 'ops')
    const ordinary = await openAgentViaAPI(leapmuxServer, workspaceId, undefined, { title: 'Ordinary task' })
    await tabById(page, ordinary).click()
    const processReview = await composerRestart(page)
    await processReview.getByRole('radio', { name: /All Workers/ }).click()
    await expect(processReview).toContainText('1 Claude Code tab')
    await processReview.getByText('View affected tabs').click()
    await expect(processReview).not.toContainText('Harbor ops')
    await expect(processReview.getByText('View affected gateways')).toHaveCount(0)
    await processReview.getByRole('button', { name: 'Cancel' }).click()
    const reads = worker!.reviews
    await withCodexAuthEnvironment({
      mockModelURL: leapmuxServer.mockModelUrl,
      homeDir: createTestDirectory('gateway-login-review-'),
    }, async (auth) => {
      await withNativeWorker(leapmuxServer, {
        workerName: 'Codex login fixture',
        dataDirPrefix: 'gateway-login-review',
        env: auth.workerEnvironment,
      }, async ({ server }) => {
        const loginAgent = { provider: AgentProvider.CODEX, prefix: 'gateway-login' }
        const context = managedNativeContext({
          page,
          modelScript,
          leapmuxServer: server,
          workspaceId,
        }, loginAgent)
        const { agentId } = await openProviderAgent(server, workspaceId, loginAgent, { title: 'Codex login task' })
        await tabById(page, agentId).click()
        await sendNativeAnswer(context, 'Save the login conversation.', 'Saved.')
        auth.login(CODEX_AUTH_OTHER_ACCOUNT)
        await sendMessage(page, modelScript.prompt('Use the outdated login.'))
        await expect.poll(() => auth.contentGenerations()).toHaveLength(2)
        await waitForAgentIdle(page)
        await sendMessage(page, modelScript.prompt('Queue while signed out.'))
        await visibleOnly(page.getByTestId('queue-pause-banner')).getByRole('button', { name: 'Recover Login' }).click()
        const login = page.getByTestId('input-recovery-dialog')
        await login.getByRole('radio', { name: /All Workers/ }).click()
        await expect(login).toContainText('1 Codex tab')
        await login.getByText('View affected tabs').click()
        await expect(login).not.toContainText('Harbor ops')
        await expect(login.getByText('View affected gateways')).toHaveCount(0)
        await login.getByRole('button', { name: 'Cancel' }).click()
      })
    })
    expect(worker!.reviews).toBe(reads)
    expect(worker!.restarts).toBe(3)
  })
})

test('uses the same owner decision from every Hermes launch point', setupFixtureRequired, async ({ page, leapmuxServer, emptyWorkspace }) => {
  test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
  const { workspaceId } = emptyWorkspace
  await withHermesGatewayFixture(leapmuxServer, [
    {
      name: 'Studio',
      service: fixtureService(),
    },
  ], async ([worker]) => {
    const open = await prepareGatewayFleet(page, leapmuxServer, workspaceId, [worker!])
    const id = await open(worker!, 'ops')
    const current = tabById(page, id)
    await current.click()
    const context = {
      leapmuxServer: { ...leapmuxServer, workerId: worker!.workerId },
    }
    const attempts = await observeRestartAttempts(page)
    const menu = page.locator('menu:popover-open')
    const checkAction = async () => {
      const row = menu.getByRole('menuitem', { name: 'Restart Hermes Gateway…', exact: true })
      await expect(row).toHaveCount(1)
      await expect(menu.getByRole('menuitem', { name: 'Restart Agent…', exact: true })).toHaveCount(0)
      await row.click()
    }
    await current.click({ button: 'right' })
    await checkAction()
    const dialog = await restartDialog(page, true)
    await expect(dialog).toContainText('1 gateway on Studio')
    await expect(dialog.getByRole('radio', { name: /This Tab/ })).toHaveCount(0)
    const original = await dialog.elementHandle()
    await page.setViewportSize({ width: 720, height: 480 })
    await expect(page.getByTestId('mobile-swipe-band')).toBeVisible()
    expect(await original!.evaluate(node => node.isConnected && node.matches(':modal'))).toBe(true)
    await original!.dispose()
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
    await page.setViewportSize({ width: 1280, height: 900 })
    await withTestWorkspace(leapmuxServer, 'inactive-viewer', async (other) => {
      // Stay in this document so the RPC listener covers every launch point.
      await workspaceRowTitle(page, other.workspaceId).click()
      await expect(workspaceRow(page, other.workspaceId)).toHaveAttribute('data-active', 'true')
      await expandWorkspaceRow(page, workspaceId)
      const leaf = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id)))
      await leaf.click({ button: 'right' })
      await checkAction()
      await expect(dialog).toContainText('1 gateway on Studio')
      await dialog.getByRole('button', { name: 'Cancel' }).click()
      await expect(current).toBeHidden()
      await workspaceRowTitle(page, workspaceId).click()
      await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
    })
    await current.click()
    await waitForSettingsHydrated(page, 'permissionMode')
    await queuePauseButton(page).click()
    await expect(queuePauseButton(page)).toHaveAttribute('aria-label', 'Resume Queue')
    const unsent = 'Hold this input in the Hermes viewer.'
    await sendMessage(page, unsent)
    await expect(page.getByTestId('agent-input-queue')).toContainText(unsent)
    const queue = await readNativeQueueState(context.leapmuxServer, id)
    const viewer = await nativeAgentById(context, id)
    expect(viewer?.agentSessionId).toBeTruthy()
    const history = await readAllAgentMessages(context, id)
    await openPlusMenu(page)
    await checkAction()
    await dialog.getByRole('button', { name: 'Restart Gateway' }).click()
    await expect(dialog).toContainText('Gateway ready.')
    await dialog.getByRole('button', { name: 'Done' }).click()
    expect(await selectedAgentTabId(page)).toBe(id)
    expect(await readAllAgentMessages(context, id)).toEqual(history)
    expect((await nativeAgentById(context, id))?.agentSessionId).toBe(viewer!.agentSessionId)
    expect(await readNativeQueueState(context.leapmuxServer, id)).toEqual(queue)
    await expect(current).toBeVisible()
    expect(await attempts()).toBe(0)
    for (const profile of ['unmatched', 'failed']) {
      const agentId = await open(worker!, profile)
      await tabById(page, agentId).click()
      if (profile === 'failed') {
        const banner = visibleOnly(page.getByTestId('agent-startup-error'))
        await expect(banner.getByRole('button', { name: 'Restart Agent…', exact: true })).toHaveCount(0)
        const action = banner.getByRole('button', { name: 'Restart Hermes Gateway…', exact: true })
        await expect(action).toHaveCount(1)
        await action.click()
      }
      else {
        await openPlusMenu(page)
        await checkAction()
      }
      await expect(dialog).toContainText('Could not match this tab')
      await expect(dialog.getByRole('button', { name: 'Restart Gateway' })).toBeDisabled()
      await dialog.getByRole('button', { name: 'Cancel' }).click()
    }
    expect(worker!.restarts).toBe(1)
    expect(await attempts()).toBe(0)
    // Worker and tab inventory is private to the registrant. A different
    // account cannot reach any of the launch points for these viewers.
    await openAppAs(page, leapmuxServer.newuserToken)
    await expect(workspaceRow(page, workspaceId)).toHaveCount(0)
    await expect(gatewayWorkerRow(page, worker!)).toHaveCount(0)
    await expect(current).toHaveCount(0)
    await expect(visibleOnly(page.getByTestId('agent-startup-error'))).toHaveCount(0)
  })
})

test('restarts each verified gateway once across Worker aliases', setupFixtureRequired, async ({ page, leapmuxServer, emptyWorkspace }) => {
  test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
  const shared = fixtureService()
  const atlas = fixtureService()
  const laptop = fixtureService('REVIEWED_LAUNCH_AGENT')
  await withHermesGatewayFixture(leapmuxServer, [
    { name: 'Studio', service: shared },
    { name: 'Mirror', service: shared },
    { name: 'Atlas', service: atlas },
    { name: 'Laptop', service: laptop },
    {
      name: 'Offline',
      service: fixtureService(),
      disconnect: true,
    },
    {
      name: 'Tabless',
      service: fixtureService('REVIEWED_SYSTEMD_PRIVATE'),
    },
  ], async (workers) => {
    const open = await prepareGatewayFleet(page, leapmuxServer, emptyWorkspace.workspaceId, workers)
    await withTestWorkspace(leapmuxServer, 'other-gateway-viewers', async (other) => {
      for (const worker of workers.slice(0, 5))
        await open(worker, 'ops')
      const crossWorkspace = await open(workers[0]!, 'work', other.workspaceId)
      await openWorkspace(page, other.workspaceId)
      await expect(tabById(page, crossWorkspace)).toBeVisible()
      await openWorkspace(page, emptyWorkspace.workspaceId)
      await open(workers[2]!, 'unmatched')
      await workers[4]!.stop!()
      await expect(gatewayWorkerRow(page, workers[4]!).locator('[data-status="disconnected"]')).toBeVisible()
      const offlineReviews = workers[4]!.reviews
      const tabless = await gatewayShortcut(page, workers[5]!)
      await expect(tabless.getByRole('button', { name: 'Restart Gateway' })).toBeEnabled()
      await tabless.getByRole('radio', { name: /All Workers/ }).click()
      await expect(tabless).toContainText('3 gateways selected · 9 profiles')
      await expect(tabless).toContainText('Offline is offline and excluded.')
      await tabless.getByText('View affected gateways').click()
      await expect(tabless.getByRole('checkbox', { name: /Tabless|Offline/ })).toHaveCount(0)
      await tabless.getByRole('button', { name: 'Cancel' }).click()

      const dialog = await gatewayShortcut(page, workers[0]!)
      await dialog.getByRole('radio', { name: /All Workers/ }).click()
      await expect(dialog).toContainText('3 gateways selected · 9 profiles')
      await expect(dialog).toContainText(/Shared cleanup on Studio and Atlas/)
      const details = dialog.getByText('View affected gateways')
      await details.click()
      await expect(dialog.getByRole('checkbox')).toHaveCount(3)
      await expect(dialog).toContainText('Mirror shares this gateway')
      await expect(dialog).not.toContainText('Atlas unmatched')
      await expect(dialog.getByRole('checkbox', { name: /Offline|Tabless/ })).toHaveCount(0)
      await expect(dialog).toContainText('Studio work')
      for (const name of ['Studio', 'Atlas', 'Laptop']) {
        await expect(dialog.getByRole('checkbox', {
          name: new RegExp(name),
        })).toHaveAccessibleName(/default, ops, work/)
      }
      await dialog.getByRole('checkbox', { name: /Atlas/ }).uncheck()
      await details.click()
      await expect(dialog).toContainText('2 gateways selected · 6 profiles')
      await expect(dialog).toContainText('Shared cleanup on Studio can')
      await details.click()
      for (const box of await dialog.getByRole('checkbox').all())
        await box.uncheck()
      await expect(dialog.getByRole('button', { name: 'Restart Gateway' })).toBeDisabled()
      await dialog.getByRole('radio', { name: /This Worker/ }).click()
      await expect(dialog.locator('details')).toHaveAttribute('open')
      await dialog.getByRole('radio', { name: /All Workers/ }).click()
      await dialog.getByRole('checkbox', { name: /Atlas/ }).uncheck()
      shared.restart = 'BUSY'
      await dialog.getByRole('button', { name: 'Restart 2 Gateways' }).click()
      const results = dialog.getByTestId('agent-restart-results')
      await expect(results).toContainText('Busy')
      await expect(results).toContainText('Ready')
      expect(workers.map(w => w.restarts)).toEqual([1, 0, 0, 1, 0, 0])
      await dialog.getByRole('button', { name: 'Done' }).click()
      const held = deferred<void>()
      shared.pending = held.promise
      shared.restart = 'READY'
      await page.clock.install()
      await gatewayShortcut(page, workers[0]!)
      await dialog.getByRole('radio', { name: /All Workers/ }).click()
      try {
        await dialog.getByRole('button', { name: 'Restart 3 Gateways' }).click()
        await expect.poll(() => workers[0]!.restarts).toBe(2)
        await page.clock.fastForward(61000)
      }
      finally {
        held.resolve()
      }
      await expect(results.getByText('Not attempted')).toHaveCount(2)
      expect(workers.map(w => w.restarts)).toEqual([2, 0, 0, 1, 0, 0])
      expect(workers[4]!.reviews).toBe(offlineReviews)
    })
  })
})

test('requires a fresh review when the representative disconnects', setupFixtureRequired, async ({ page, leapmuxServer, emptyWorkspace }) => {
  test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
  const service = fixtureService()
  await withHermesGatewayFixture(leapmuxServer, [
    { name: 'Primary', service, disconnect: true },
    { name: 'Mirror', service, disconnect: true },
    {
      name: 'Origin',
      service: fixtureService(),
    },
  ], async (workers) => {
    const open = await prepareGatewayFleet(page, leapmuxServer, emptyWorkspace.workspaceId, workers)
    for (const worker of workers)
      await open(worker)
    const [first, second] = workers.slice(0, 2).sort((a, b) => a.workerId.localeCompare(b.workerId))
    const dialog = await gatewayShortcut(page, workers[2]!)
    const all = dialog.getByRole('radio', { name: /All Workers/ })
    const select = async () => {
      await all.click()
      await expect(dialog).toContainText('2 gateways selected')
      await dialog.getByText('View affected gateways').click()
      await dialog.getByRole('checkbox', { name: /Origin/ }).uncheck()
    }
    await select()
    const primary = dialog.getByRole('button', { name: 'Restart Gateway' })
    await expect(primary).toBeEnabled()
    await expect(dialog.getByRole('checkbox', { name: /Mirror/ })).toHaveAccessibleName(/Primary/)
    await dialog.getByText('View affected gateways').click()
    const reads = workers.map(w => w.reviews)
    await first!.stop!()
    await expect(gatewayWorkerRow(page, first!).locator('[data-status="disconnected"]')).toBeVisible()
    await expect(gatewayWorkerRow(page, second!).locator('[data-status="connected"]')).toBeVisible()
    await expect(primary).toBeDisabled()
    await expect(dialog).toContainText('Review expired or changed.')
    await page.keyboard.press('Enter')
    expect(workers.map(w => w.reviews)).toEqual(reads)
    expect(workers.map(w => w.restarts)).toEqual([0, 0, 0])
    await expect(dialog.locator('details')).toHaveAttribute('open')
    const stale = dialog.getByRole('checkbox', { name: /Mirror/ })
    await stale.uncheck()
    await expect(stale).toBeDisabled()
    await expect(primary).toBeDisabled()
    await dialog.getByRole('checkbox', { name: /Origin/ }).check()
    await expect(primary).toBeEnabled()
    await expect(stale).not.toBeChecked()
    expect(workers.map(w => w.restarts)).toEqual([0, 0, 0])
    await dialog.getByRole('button', { name: 'Check Again' }).click()
    await select()
    await expect.poll(() => second!.reviews).toBe(reads[workers.indexOf(second!)]! + 1)
    expect(first!.reviews).toBe(reads[workers.indexOf(first!)])
    await expect(dialog).toContainText(`Shared cleanup on ${second!.name} can`)
    expect(workers.map(w => w.restarts)).toEqual([0, 0, 0])
    await primary.click()
    await expect(dialog).toContainText('Gateway ready.')
    expect(first!.restarts).toBe(0)
    expect(second!.restarts).toBe(1)
  })
})

test('stops after a lost gateway reply without retrying on reconnect', setupFixtureRequired, async ({ browser, leapmuxServer, emptyWorkspace }) => {
  test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
  const service = fixtureService()
  await withHermesGatewayFixture(leapmuxServer, [
    { name: 'Studio', service },
    {
      name: 'Harbor',
      service: fixtureService(),
    },
  ], async (workers) => {
    await withExtraClients(browser, leapmuxServer, 1, async ([client]) => {
      const routes = new Set<WebSocketRoute>()
      await client.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (route) => {
        routes.add(route)
        route.connectToServer()
      })
      const open = await prepareGatewayFleet(client, leapmuxServer, emptyWorkspace.workspaceId, workers)
      const [studio, harbor] = workers
      await open(studio!)
      const harborViewer = await open(harbor!)
      const harborDirectory = await realpath(join(harbor!.dataDir, 'views', 'default'))
      await tabById(client, harborViewer).click()
      const files = sidebarSectionHeader(client, 'files')
      await expandSidebarSection(files)
      const refresh = files.getByTestId('files-refresh')
      await expect(visibleOnly(client.locator('[data-working-dir]'))).toHaveAttribute('data-working-dir', harborDirectory)
      await expect(refresh).toBeEnabled()
      const dialog = await gatewayShortcut(client, studio!)
      await dialog.getByRole('radio', { name: /All Workers/ }).click()
      const held = deferred<void>()
      service.pending = held.promise
      const results = dialog.getByTestId('agent-restart-results')
      const assertResults = async () => {
        await expect(results.getByRole('listitem')).toHaveCount(2)
        await expect(results.getByRole('listitem').filter({ hasText: 'Studio' })).toContainText('Unconfirmed')
        await expect(results.getByRole('listitem').filter({ hasText: 'Harbor' })).toContainText('Not attempted')
      }
      let sockets = 0
      try {
        await dialog.getByRole('button', { name: 'Restart 2 Gateways' }).click()
        await expect.poll(() => studio!.restarts).toBe(1)
        await dialog.getByRole('button', { name: 'Dismiss' }).click()
        await expect(dialog).toBeHidden()
        sockets = routes.size
        expect(sockets).toBeGreaterThan(0)
        await Promise.all([...routes].map(route => route.close({ code: 1012, reason: 'Discard the held reply' })))
        await expect(client.getByText(/Batch \d+ · 1 unconfirmed, 1 not attempted/)).toBeVisible()
      }
      finally {
        held.resolve()
      }
      await expect.poll(() => routes.size).toBeGreaterThan(sockets)
      const marker = 'gateway-reconnect.txt'
      await writeFile(join(harborDirectory, marker), 'The Harbor Worker answered a directory read.\n')
      await expect(visibleOnly(client.locator('[data-working-dir]'))).toHaveAttribute('data-working-dir', harborDirectory)
      await installRpcListeners(client)
      await refresh.click()
      await expect.poll(() => client.evaluate((method) => {
        const browser = window as Window & { __rpcMarks?: RpcMark[] }
        return browser.__rpcMarks!.some(mark => mark.type === 'rpc-recv' && mark.method === method && mark.ok === true)
      }, procedureOf(WorkerFileService.method.listDirectory))).toBe(true)
      await expect(treeRow(client, marker, { exact: true })).toBeVisible()
      await client.getByRole('button', { name: 'View Results' }).click()
      await assertResults()
      expect(workers.map(w => w.restarts)).toEqual([1, 0])
      await dialog.getByRole('button', { name: 'Done' }).click()
    })
  })
})
