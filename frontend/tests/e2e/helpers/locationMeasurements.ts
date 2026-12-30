import type { JsonValue } from '@bufbuild/protobuf'
import type { Page, TestInfo } from '@playwright/test'
import type { AgentServer } from './api'
import { fromBinary, fromJson, fromJsonString } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { ExecuteLayoutCommandsRequestSchema, ExecuteLayoutCommandsResponseSchema, GetLayoutSnapshotResponseSchema } from '../../../src/generated/proto/leapmux/v1/layout_pb'
import { callHub } from './api'
import { protocolSummary } from './protocolMetrics'
import { sidebarLeafIds, workspaceChildren } from './ui'

/** Record decoded HTTP body sizes and the stream frame independently for each single-workspace move. */
export async function measureLocationMoves(page: Page, info: TestInfo, server: AgentServer, workspaceId: string, count: number) {
  const snapshot = async () => {
    const data = await callHub<JsonValue>(server.hubUrl, 'LayoutService/GetLayoutSnapshot', { workspaceIds: [workspaceId] }, {
      cookie: server.adminToken,
      operation: 'verify the order of the workspace',
    })
    return fromJson(GetLayoutSnapshotResponseSchema, data).snapshot!
  }
  const ranks = async () => (await snapshot()).tabs.map(t => [t.tab!.tabId, t.position, t.tileId]).sort()
  const original = await ranks()
  const toggle = page.getByRole('button', { name: 'Toggle Workspaces' })
  await toggle.tap()
  const headers = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
  await expect(headers.first().getByTestId('sidebar-location-drag-handle')).toBeInViewport()
  const before = (await sidebarLeafIds(page, workspaceId)).slice(0, 2)
  expect(before).toHaveLength(2)
  const measurements = []
  let prior: Uint8Array[] = []
  for (const [index, key] of ['ArrowUp', 'ArrowDown', 'ArrowUp'].entries()) {
    const row = headers.nth(index === 1 ? 0 : 1)
    const lookups = (await protocolSummary(page)).requests.ResolveSidebarLocations
    const response = page.waitForResponse(r => r.url().endsWith('.LayoutService/ExecuteLayoutCommands'))
    await row.getByTestId('sidebar-location-drag-handle').evaluate(el => el.parentElement!.querySelector('button')!.focus())
    await page.keyboard.press(`Alt+${key}`)
    const http = await response
    expect(http.ok()).toBe(true)
    const body = http.request().postDataBuffer()!
    const data = await http.body()
    const json = http.request().headers()['content-type']?.includes('json')
    const request = json ? fromJsonString(ExecuteLayoutCommandsRequestSchema, body.toString()) : fromBinary(ExecuteLayoutCommandsRequestSchema, body)
    const result = json ? fromJsonString(ExecuteLayoutCommandsResponseSchema, data.toString()) : fromBinary(ExecuteLayoutCommandsResponseSchema, data)
    expect(request.commands).toHaveLength(1)
    const envelope = request.commands[0]!
    const kind = envelope.command!.kind
    const outcome = result.results.find(r => r.clientSeq === envelope.clientSeq && r.idempotencyKey === envelope.idempotencyKey)?.outcome
    if (kind.case !== 'moveLocation' || outcome?.case !== 'committed')
      throw new Error('The Hub did not confirm the measured location move.')
    const { inventory, movableLocationIds } = kind.value
    expect(!!inventory).toBe(index === 0)
    expect(movableLocationIds).toHaveLength(count)
    if (inventory)
      prior = inventory.addedLocations.map(r => r.locationId)
    const pairs = outcome.value.effects!.locationOrder!.locations
    expect(pairs).toHaveLength(count)
    const order = pairs.map(r => r.locationId)
    expect(order).toEqual([prior[1], prior[0], ...prior.slice(2)])
    prior = order
    const rev = outcome.value.rev.toString()
    await expect.poll(async () => (await protocolSummary(page)).layouts.some(l => l.rev === rev)).toBe(true)
    const summary = await protocolSummary(page)
    expect(summary.requests.ResolveSidebarLocations).toBe(lookups)
    const frame = summary.layouts.find(l => l.rev === rev)!
    expect(frame.encodingsMatch).toBe(true)
    if (frame.patch)
      expect(frame).toMatchObject({ tabs: 0, workspaces: 1, locations: count })
    expect(await ranks()).toEqual(original)
    expect((await snapshot()).workspaces[0]!.locationRanks.map(r => r.locationId)).toEqual(prior)
    const mounted = await sidebarLeafIds(page, workspaceId)
    expect(mounted.length).toBeLessThan(60)
    expect(mounted.slice(0, 2)).toEqual(index === 1 ? before : before.toReversed())
    measurements.push({
      requestBytes: body.length,
      responseBytes: data.length,
      movable: movableLocationIds.length,
      additions: inventory?.addedLocations.length ?? 0,
      candidates: inventory?.expectedRoots.length ?? 0,
      pairs: pairs.length,
      mounted: mounted.length,
      frame,
    })
  }
  await info.attach('location moves', { body: JSON.stringify(measurements), contentType: 'application/json' })
  const total = (await protocolSummary(page)).layouts.length
  await page.evaluate(() => window.disconnectProtocol(false))
  await page.evaluate(() => window.releaseProtocol())
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBeGreaterThan(total)
  expect((await sidebarLeafIds(page, workspaceId)).slice(0, 2)).toEqual(before.toReversed())
  await toggle.tap()
  await page.reload()
  await page.getByTestId('tab-chip').tap()
  const sheet = page.getByTestId('tab-sheet-row')
  await expect.poll(() => sheet.evaluateAll(rows => rows.slice(0, 2).map(row => row.getAttribute('data-tab-id')))).toEqual(before.toReversed())
  const mountedSheetRows = await sheet.count()
  expect(mountedSheetRows).toBeLessThan(60)
  await info.attach('sheet after reload', { body: JSON.stringify({ mountedSheetRows }), contentType: 'application/json' })
}
