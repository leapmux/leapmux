import type { JsonValue } from '@bufbuild/protobuf'
import type { Page, Request, TestInfo } from '@playwright/test'
import type { AgentServer } from './api'
import type { CLIConfigDir } from './cli'
import { fromBinary, fromJson, fromJsonString } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { ExecuteLayoutCommandsRequestSchema, ExecuteLayoutCommandsResponseSchema, GetLayoutSnapshotResponseSchema } from '../../../src/generated/proto/leapmux/v1/layout_pb'
import { callHub } from './api'
import { runCLI } from './cli'
import { protocolSummary } from './protocolMetrics'
import { sidebarLeafIds, workspaceChildren } from './ui'

// Each directory in these fixtures has one file. Compare every mounted
// slice to the expected order, including rows retained outside the viewport.
async function verifyDirectoryRows(page: Page, workspaceId: string, expected: string[]) {
  // One browser call avoids recording thousands of intermediate DOM snapshots
  // in a Playwright trace. Scope every sample to the visible workspace's tree.
  const sample = await workspaceChildren(page, workspaceId).getByTestId('workspace-tab-tree').evaluate(async (tree, order) => {
    const list = tree.closest<HTMLElement>('[data-testid="sidebar-section-scroll"]')
    if (!list || !list.clientHeight)
      throw new Error('The workspace list is not visible.')
    const index = new Map(order.map((id, i) => [id, i]))
    const seen = new Set<string>()
    let peak = 0
    try {
      list.scrollTop = 0
      const height = list.clientHeight
      const bottom = list.scrollHeight - height
      for (let top = 0; ; top += height) {
        list.scrollTop = Math.min(top, bottom)
        // Wait for the native scroll event to update the mounted range.
        await new Promise(requestAnimationFrame)
        const rows = tree.querySelectorAll<HTMLElement>('[data-testid="tab-tree-leaf"]')
        peak = Math.max(peak, rows.length)
        let previous = -1
        for (const row of rows) {
          const id = row.dataset.tabId!
          const ordinal = index.get(id)
          if (ordinal === undefined || ordinal <= previous)
            throw new Error('The drawer differs from the expected directory order.')
          previous = ordinal
          seen.add(id)
        }
        if (top >= bottom)
          break
      }
      return { total: seen.size, peak }
    }
    finally {
      list.scrollTop = 0
    }
  }, expected)
  expect(sample.total).toBe(expected.length)
  expect(sample.peak).toBeLessThan(60)
  return sample.peak
}

/** Record decoded HTTP body sizes and the stream frame independently for each single-workspace move. */
export async function measureLocationMoves(page: Page, info: TestInfo, server: AgentServer, workspaceId: string, cli: CLIConfigDir, ids: string[]) {
  const count = ids.length
  const snapshot = async () => {
    const data = await callHub<JsonValue>(server.hubUrl, 'LayoutService/GetLayoutSnapshot', { workspaceIds: [workspaceId] }, {
      cookie: server.adminToken,
      operation: 'verify the order of the workspace',
    })
    return fromJson(GetLayoutSnapshotResponseSchema, data).snapshot!
  }
  const ranks = async () => {
    const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as {
      root_node_id: string
      tabs_by_tile: Record<string, { id: string, position: string }[]>
    }
    const tabs = layout.tabs_by_tile[layout.root_node_id]!
    expect(tabs.map(tab => tab.id)).toEqual(ids)
    return tabs.map(tab => [tab.id, tab.position, layout.root_node_id])
  }
  const original = await ranks()
  const byId = (a: string[], b: string[]) => a[0]!.localeCompare(b[0]!)
  expect((await snapshot()).tabs.map(t => [t.tab!.tabId, t.position, t.tileId]).sort(byId)).toEqual(original.toSorted(byId))
  const toggle = page.getByRole('button', { name: 'Toggle Workspaces' })
  await toggle.tap()
  const headers = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
  await expect(headers.first().getByTestId('sidebar-location-drag-handle')).toBeInViewport()
  const before = (await sidebarLeafIds(page, workspaceId)).slice(0, 2)
  expect(before).toHaveLength(2)
  const expected = await page.evaluate(values => values
    .map((id, index) => ({ id, label: String(index) }))
    .sort((a, b) => a.label.localeCompare(b.label))
    .map(entry => entry.id), ids)
  expect(expected.slice(0, 2)).toEqual(before)
  const measurements = []
  let prior: Uint8Array[] = []
  const writes: Request[] = []
  const track = (request: Request) => {
    if (request.url().endsWith('.LayoutService/ExecuteLayoutCommands'))
      writes.push(request)
  }
  page.on('request', track)
  try {
    for (const [index, key] of ['ArrowUp', 'ArrowDown', 'ArrowUp'].entries()) {
      const row = headers.nth(index === 1 ? 0 : 1)
      const lookups = (await protocolSummary(page)).requests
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
      for (const method of ['ResolveSidebarLocations', 'ResolveCheckoutRoots', 'GetGitInfo'])
        expect(summary.requests[method]).toBe(lookups[method])
      const frame = summary.layouts.find(l => l.rev === rev)!
      expect(frame.encodingsMatch).toBe(true)
      if (frame.patch)
        expect(frame).toMatchObject({ tabs: 0, workspaces: 1, locations: count })
      const current = await ranks()
      expect(current).toEqual(original)
      const ranksMatch = await page.evaluate(({ workspaceId, rev, current }) =>
        window.matchesProtocolRanks(workspaceId, rev, current), { workspaceId, rev, current })
      expect(ranksMatch).toBe(true)
      expect((await snapshot()).workspaces[0]!.locationRanks.map(r => r.locationId)).toEqual(prior)
      expected.splice(0, 2, ...expected.slice(0, 2).toReversed())
      const mounted = await verifyDirectoryRows(page, workspaceId, expected)
      expect(writes).toHaveLength(index + 1)
      expect(writes[index]).toBe(http.request())
      measurements.push({
        requests: writes.length - index,
        requestBytes: body.length,
        responseBytes: data.length,
        movable: movableLocationIds.length,
        additions: inventory?.addedLocations.length ?? 0,
        candidates: inventory?.expectedRoots.length ?? 0,
        pairs: pairs.length,
        mounted,
        ranksMatch,
        frame,
      })
    }
  }
  finally {
    page.off('request', track)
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
