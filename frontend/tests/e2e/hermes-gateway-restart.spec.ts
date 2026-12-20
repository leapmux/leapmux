import type { WebSocketRoute } from '@playwright/test'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { deferred } from '../../src/test-support/async'
import { test } from './fixtures'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { fixtureService, gatewayCommand, hasIsolatedGatewaySuite, withHermesGatewayFixture } from './helpers/hermesGatewayFixture'
import { gatewayShortcut, prepareGatewayFleet } from './helpers/hermesGatewayUI'
import { withExtraClients } from './helpers/multiClient'
import { readAllAgentMessages } from './helpers/nativeMessages'
import { selectedAgentTabId } from './helpers/nativeScenario'
import { composerRestart, restartDialog } from './helpers/restart'
import { tabIdSelector } from './helpers/tabSelectors'
import { clickContextMenuItem, expandWorkspaceRow, openWorkspace, sidebarLeaves, tabById, visibleOnly, waitForSettingsHydrated } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'

test('requires an explicit owner decision for the reviewed service', setupFixtureRequired, async ({ page, leapmuxServer, emptyWorkspace }) => {
  test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
  const service = fixtureService()
  await withHermesGatewayFixture(leapmuxServer, [
    { name: 'Harbor', service },
  ], async ([worker]) => {
    await prepareGatewayFleet(page, leapmuxServer, emptyWorkspace.workspaceId, [worker!])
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
    await expect(dialog).toContainText('Shared cleanup on Harbor')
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
    await primary.click()
    await expect(dialog.getByTestId('agent-restart-results')).toContainText('Skipped')
    expect(worker!.restarts).toBe(2)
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
    const history = await readAllAgentMessages(context, id)
    const row = visibleOnly(page.getByRole('menuitem', { name: 'Restart Hermes Gateway…' }))
    await clickContextMenuItem(current, row)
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
      await openWorkspace(page, other.workspaceId)
      await expandWorkspaceRow(page, workspaceId)
      const leaf = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id)))
      await clickContextMenuItem(leaf, row)
      await expect(dialog).toContainText('1 gateway on Studio')
      await dialog.getByRole('button', { name: 'Cancel' }).click()
      await expect(current).toBeHidden()
      await openWorkspace(page, workspaceId)
    })
    await current.click()
    await waitForSettingsHydrated(page, 'permissionMode')
    await composerRestart(page, true)
    await dialog.getByRole('button', { name: 'Restart Gateway' }).click()
    await expect(dialog).toContainText('Gateway ready.')
    await dialog.getByRole('button', { name: 'Done' }).click()
    expect(await selectedAgentTabId(page)).toBe(id)
    expect(await readAllAgentMessages(context, id)).toEqual(history)
    for (const profile of ['unmatched', 'failed']) {
      const agentId = await open(worker!, profile)
      await tabById(page, agentId).click()
      if (profile === 'failed')
        await visibleOnly(page.getByTestId('agent-startup-error')).getByRole('button', { name: 'Restart Hermes Gateway…' }).click()
      else
        await composerRestart(page, true)
      await expect(dialog).toContainText('Could not match this tab')
      await expect(dialog.getByRole('button', { name: 'Restart Gateway' })).toBeDisabled()
      await dialog.getByRole('button', { name: 'Cancel' }).click()
    }
    expect(worker!.restarts).toBe(1)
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
  ], async (workers) => {
    const open = await prepareGatewayFleet(page, leapmuxServer, emptyWorkspace.workspaceId, workers)
    for (const worker of workers)
      await open(worker, 'ops')
    await open(workers[0]!, 'work')
    await open(workers[2]!, 'unmatched')
    const dialog = await gatewayShortcut(page, workers[0]!)
    await dialog.getByRole('radio', { name: /All Workers/ }).click()
    await expect(dialog).toContainText('3 gateways selected · 9 profiles')
    await expect(dialog).toContainText(/Shared cleanup on Studio and Atlas/)
    const details = dialog.getByText('View affected gateways')
    await details.click()
    await expect(dialog.getByRole('checkbox')).toHaveCount(3)
    await expect(dialog).toContainText('Mirror shares this gateway')
    await expect(dialog).not.toContainText('Atlas unmatched')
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
    expect(workers.map(w => w.restarts)).toEqual([1, 0, 0, 1])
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
    expect(workers.map(w => w.restarts)).toEqual([2, 0, 0, 1])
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
    await expect(primary).toBeDisabled()
    await expect(dialog).toContainText('Review expired or changed.')
    await page.keyboard.press('Enter')
    expect(workers.map(w => w.reviews)).toEqual(reads)
    expect(workers.map(w => w.restarts)).toEqual([0, 0, 0])
    await dialog.getByRole('button', { name: 'Check Again' }).click()
    await select()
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
      for (const worker of workers)
        await open(worker)
      const dialog = await gatewayShortcut(client, workers[0]!)
      await dialog.getByRole('radio', { name: /All Workers/ }).click()
      const held = deferred<void>()
      service.pending = held.promise
      const results = dialog.getByTestId('agent-restart-results')
      let sockets = 0
      try {
        await dialog.getByRole('button', { name: 'Restart 2 Gateways' }).click()
        await expect.poll(() => workers[0]!.restarts).toBe(1)
        sockets = routes.size
        expect(sockets).toBeGreaterThan(0)
        await Promise.all([...routes].map(route => route.close({ code: 1012, reason: 'Discard the held reply' })))
        await expect(results).toContainText('Unconfirmed')
        await expect(results).toContainText('Not attempted')
      }
      finally {
        held.resolve()
      }
      await dialog.getByRole('button', { name: 'Done' }).click()
      await expect.poll(() => routes.size).toBeGreaterThan(sockets)
      await gatewayShortcut(client, workers[1]!)
      await expect(dialog.getByRole('button', { name: 'Restart Gateway' })).toBeEnabled()
      expect(routes.size).toBeGreaterThan(sockets)
      expect(workers.map(w => w.restarts)).toEqual([1, 0])
    })
  })
})
