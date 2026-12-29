import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { generateId } from '~/lib/sync/id'
import { fileTabPayload } from '~/lib/tabPayload'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { getTestChannel, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { readAllAgentMessages } from './helpers/nativeMessages'
import { observeProtocol, protocolSummary } from './helpers/protocolMetrics'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import { assistantBubbles, loginViaToken, openWorkspace } from './helpers/ui'

test.use(COARSE_POINTER_METRICS)

for (const split of [false, true]) {
  test(`measures the full watch on a phone with ${split ? 'a split' : 'one agent'}`, async ({ page, emptyWorkspace, leapmuxServer }, info) => {
    const { workspaceId } = emptyWorkspace
    await openAgentViaAPI(leapmuxServer, workspaceId, undefined, { title: 'First' })
    if (split) {
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      const child = await openAgentViaAPI(leapmuxServer, workspaceId, undefined, { title: 'Second' })
      const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string }
      const result = await runCLI(cli, ['tile', 'split', layout.root_node_id, '--direction', 'horizontal']) as { leaf_tile_with_empty_tabs_id: string }
      await runCLI(cli, ['tab', 'move', child, '--tile', result.leaf_tile_with_empty_tabs_id])
    }
    await using _observer = await observeProtocol(page)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await expect(page.getByTestId('tab-chip-count')).toHaveText('1')
    await expect(page.getByTestId('tab-chip')).toContainText(/First|Second/u)
    await expect(page.locator('[role="tabpanel"]:visible')).toHaveCount(1)
    await expect.poll(async () => (await protocolSummary(page)).completions).toBeGreaterThan(0)
    await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(1)
    const metrics = await protocolSummary(page, info)
    expect(metrics.watches).toEqual([1])
    expect(metrics.initialPages).toBe(1)
    expect(metrics.requests.ListAgentMessages ?? 0).toBe(0)
  })
}

test('measures history replay after two turns', async ({ page, authenticatedWorkspace, modelScript, leapmuxServer }, info) => {
  expect(authenticatedWorkspace.agentId).toBeTruthy()
  await sendScriptedTurn(page, modelScript, sayExactly('Example measurement one.'))
  await sendScriptedTurn(page, modelScript, sayExactly('Example measurement two.'))
  const expected = (await readAllAgentMessages({ leapmuxServer }, authenticatedWorkspace.agentId)).map(row => row.id)
  expect(expected.length).toBeGreaterThanOrEqual(4)
  await using _observer = await observeProtocol(page, expected)
  await page.reload()
  await expect(assistantBubbles(page).filter({ hasText: 'Example measurement two.' })).toBeVisible()
  await expect.poll(async () => (await protocolSummary(page)).completions).toBe(1)
  await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(1)
  const metrics = await protocolSummary(page, info)
  expect(metrics.requests.ListAgentMessages ?? 0).toBe(0)
  expect(metrics.requests.ListAgents ?? 0).toBe(0)
  expect(metrics.requests.ListLandmarks).toBe(1)
  expect(metrics.initialPages).toBe(1)
  expect(metrics.matchingRows).toBe(expected.length)
  expect(metrics.pageRows).toBe(expected.length)
  expect(metrics.duplicateRows).toBe(0)
})

test('measures checkout discovery and compact layout across 64 directories', async ({ page, emptyWorkspace, leapmuxServer }, info) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = emptyWorkspace
  const channel = await getTestChannel(hubUrl, adminToken)
  const prefix = crypto.randomUUID()
  const ids = Array.from({ length: 64 }, (_, i) => i === 0 ? `${prefix}-0` : generateId())
  for (const [index, tabId] of ids.entries()) {
    const dir = join(leapmuxServer.agentEnv.HOME!, prefix, String(index))
    mkdirSync(dir, { recursive: true })
    const path = join(dir, `file-${index}.txt`)
    writeFileSync(path, 'test')
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      payload: fileTabPayload(path, dir),
    })
  }
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string, tabs_by_tile: Record<string, { id: string }[]> }
  expect(layout.tabs_by_tile[layout.root_node_id]?.map(row => row.id)).toEqual(ids)
  await using _observer = await observeProtocol(page, ids)
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expect(page.getByTestId('tab-chip-count')).toHaveText(String(ids.length))
  await expect(page.getByTestId('tab-chip')).toContainText('file-0.txt')
  await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(1)
  await expect.poll(async () => (await protocolSummary(page)).checkoutResults).toBe(ids.length)
  const metrics = await protocolSummary(page, info)
  expect(metrics.requests.GetGitInfo ?? 0).toBe(0)
  expect(metrics.layouts[0]?.matched).toBe(ids.length)
  expect(metrics.checkoutPaths).toBe(ids.length)
  expect(metrics.peakCheckoutRequests).toBe(1)
  // Priority delivery can precede the batch containing the other 63 directories.
  expect(metrics.requests.ResolveCheckoutRoots).toBeLessThanOrEqual(2)
})
