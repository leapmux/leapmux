import type { Page } from '@playwright/test'
import type { LayoutCommand, LayoutCommandEnvelope } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutBridge } from '~/lib/layout'
import type { LayoutBaseline } from '~/lib/layout/layoutSync'
import { create, fromJson, toJson } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { expect } from '@playwright/test'
import { WS_USER_EVENTS_ROUTE } from '~/generated/contracts/wire'
import { ArtifactRepresentation, WorkerArtifactService } from '~/generated/proto/leapmux/v1/artifact_pb'
import {
  ExecuteLayoutCommandsRequestSchema,
  ExecuteLayoutCommandsResponseSchema,
  GetLayoutSnapshotResponseSchema,
  LayoutCommandEnvelopeSchema,
  LayoutService,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { layoutStateFromSnapshot } from '~/lib/layout'
import { applyLayoutRecords, decodeLayoutRecords } from '~/lib/layout/layoutSync'
import { procedureOf } from '~/lib/rpcProcedure'
import { generateId } from '~/lib/sync/id'
import { emitRemoveFloatingWindow } from '~/stores/floatingWindowOps'
import { getTestChannel } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { selectedAgentTabId } from './helpers/nativeScenario'
import { retryUntilPass } from './helpers/retryUntilPass'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { clearRecordedToasts, expectToastRecorded } from './helpers/toast'
import { assistantBubbles, selectedTabRow, tabById, tiles, visibleOnly } from './helpers/ui'
import { decodeUserEventsFrame } from './helpers/userEventsWatch'
import { ensureWorkerOnline, restartWorker, stopWorker, processTest as test, waitForWorkerOffline } from './process-control-fixtures'

const VIEWER_TITLE = 'CSV table'
const SOURCE = 'Task,Wait\nBuild,042'
const EXECUTE_LAYOUT_COMMANDS = procedureOf(LayoutService.method.executeLayoutCommands)
function closesViewer(env: LayoutCommandEnvelope, tabId: string) {
  const kind = env.command?.kind
  if (!kind)
    return false
  switch (kind.case) {
    case 'closeTabs':
      return kind.value.tabs.some(t => t.tabId === tabId)
    case 'closeTile':
    case 'replaceGridWithLeaf':
    case 'closeFloatingWindow':
      return kind.value.expectedPhysicalTabs.some(t => t.tabId === tabId)
        || kind.value.additionalCloseTabs.some(t => t.tabId === tabId)
    default:
      return false
  }
}

function viewer(page: Page) {
  return visibleOnly(page.getByRole('region', { name: VIEWER_TITLE, exact: true }))
}

async function openSample(page: Page, script: Parameters<typeof sendScriptedMarkdownTurn>[1]) {
  const agentId = await selectedAgentTabId(page)
  await sendScriptedMarkdownTurn(page, script, { prompt: 'Show the close fixture.', answer: `Saved close fixture\n\n\`\`\`csv\n${SOURCE}\n\`\`\`` })
  await assistantBubbles(page).filter({ hasText: 'Saved close fixture' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  await expect(viewer(page).getByRole('cell', { name: '042' })).toBeVisible()
  const tab = selectedTabRow(page, VIEWER_TITLE)
  const [viewerTabId, revisionId] = await Promise.all([
    tab.getAttribute('data-tab-id'),
    viewer(page).getAttribute('data-artifact-revision'),
  ])
  if (!viewerTabId || !revisionId)
    throw new Error('The reader needs a published tab and saved revision.')
  return { agentId, viewerTabId, revisionId }
}

async function closeWindowFixture(page: Page, cli: Parameters<typeof runCLI>[0], workspaceId: string, tabIds: string[]) {
  const window = await runCLI(cli, [
    'window',
    'create',
    workspaceId,
    '--width',
    '0.68',
    '--height',
    '0.7',
  ]) as { id: string, root_node_id: string }
  for (const id of tabIds) {
    await runCLI(cli, [
      'tab',
      'move',
      id,
      '--tile',
      window.root_node_id,
    ])
  }
  const frame = page.getByTestId('floating-window').filter({
    has: tabById(page, tabIds[tabIds.length - 1]!),
  })
  await expect(frame).toBeVisible()
  return { window, frame }
}

for (const shape of ['tile', 'grid', 'floating window'] as const) {
  test(`keeps the ${shape} and its artifact open when Close All rejects that viewer`, async ({ page, authenticatedWorkspace, separateHubWorker, modelScript }) => {
    const { workspaceId } = authenticatedWorkspace
    const { agentId, viewerTabId, revisionId } = await openSample(page, modelScript)
    const { hubUrl, adminToken, workerId } = separateHubWorker
    const cli = await mintCLITokenForAdmin(separateHubWorker)
    const readWorkspaceTabIds = async () => {
      const result = await runCLI(cli, [
        'tab',
        'list',
        '--workspace',
        workspaceId,
      ]) as { tabs: { id: string }[] }
      return result.tabs.map(tab => tab.id).sort()
    }
    expect(await readWorkspaceTabIds()).toEqual([agentId, viewerTabId].sort())

    let frame = tiles(page).filter({
      has: tabById(page, viewerTabId),
    })
    let close = frame.getByTestId('close-tile')
    let windowId: string | undefined
    if (shape === 'tile') {
      await frame.getByTestId('split-horizontal').click()
      await expect(tiles(page)).toHaveCount(2)
    }
    else if (shape === 'grid') {
      await frame.getByTestId('make-grid').click()
      await page.getByTestId('grid-size-cell-1-1').click()
      frame = page.getByTestId('tile-grid')
      close = frame.getByTestId('close-grid')
      await expect(frame).toBeVisible()
    }
    else {
      const windowFixture = await closeWindowFixture(page, cli, workspaceId, [agentId, viewerTabId])
      frame = windowFixture.frame
      windowId = windowFixture.window.id
      close = frame.getByTestId('floating-window-close')
    }

    let refusingCleanup = false
    let refused = 0
    const refusingViewer = (url: URL) => url.pathname === EXECUTE_LAYOUT_COMMANDS
    await page.route(refusingViewer, async (route) => {
      const request = fromJson(ExecuteLayoutCommandsRequestSchema, route.request().postDataJSON())
      const shouldRefuse = refusingCleanup
        ? request.commands.some(env => env.command?.kind.case === 'closeFloatingWindow' && env.command.kind.value.windowId === windowId)
        : request.commands.some(env => closesViewer(env, viewerTabId))
      if (!shouldRefuse) {
        await route.fallback()
        return
      }
      refused++
      await route.fulfill({
        status: 403,
        json: { code: 'permission_denied', message: 'The test refused this viewer close.' },
      })
    })
    await withCleanup(async () => {
      await close.click()
      const confirm = page.getByRole('dialog', { name: 'Close Tabs' })
      await confirm.getByRole('button', { name: 'Close 2 Tabs' }).click()
      await expectToastRecorded(page, 'The test refused this viewer close.')
      await expect(confirm).toHaveCount(0)
      // Multi-tab close flushes through opsSubmitter.enqueueAndWait, which retries
      // RPC exceptions up to MAX_TRANSPORT_RETRIES before surfacing the toast, so
      // an exact count of 1 is impossible here (unlike single-tab submitConfirmed below).
      expect(refused).toBeGreaterThanOrEqual(1)
      await expect(frame).toBeVisible()
      await expect(tabById(page, agentId)).toBeVisible()
      await expect(tabById(page, viewerTabId)).toBeVisible()
      await expect.poll(readWorkspaceTabIds).toEqual([agentId, viewerTabId].sort())
      const channel = await getTestChannel(hubUrl, adminToken)
      const readViewerPin = () => channel.callWorker(workerId, WorkerPrivateService.method.getTabPayload, { tabId: viewerTabId })
      const expectViewerPin = async () => {
        const saved = await readViewerPin()
        expect(saved.payload?.kind).toMatchObject({
          case: 'artifact',
          value: {
            ref: { revisionId },
            source: {
              reference: { case: 'tabId', value: viewerTabId },
            },
          },
        })
      }
      await expectViewerPin()

      if (windowId !== undefined) {
        // Close the sibling agent first so the artifact viewer is the last tab in the floating window.
        const agentTab = tabById(page, agentId)
        await agentTab.hover()
        await agentTab.getByTestId('tab-close').click()
        await expect(agentTab).toHaveCount(0)
        await expect.poll(readWorkspaceTabIds).toEqual([viewerTabId])

        const refusedBeforeSingle = refused
        const artifactTab = tabById(page, viewerTabId)
        const closeArtifactTab = artifactTab.getByTestId('tab-close')
        await clearRecordedToasts(page)
        await artifactTab.hover()
        await closeArtifactTab.focus()
        await closeArtifactTab.click()
        await expectToastRecorded(page, 'The test refused this viewer close.')
        await expect(closeArtifactTab).toBeFocused()
        expect(refused).toBe(refusedBeforeSingle + 1)
        await expect(frame).toBeVisible()
        await expect.poll(readWorkspaceTabIds).toEqual([viewerTabId])
        await expectViewerPin()

        const refusedBeforeCleanup = refused
        refusingCleanup = true
        await closeArtifactTab.click()
        await expect(artifactTab).toHaveCount(0)
        // Empty floating-window cleanup also flushes through opsSubmitter and
        // retries RPC errors in the background, so poll for at least one refusal.
        await expect.poll(() => refused).toBeGreaterThan(refusedBeforeCleanup)
        await expect.poll(readWorkspaceTabIds).toEqual([])
        const result = await runCLI(cli, ['window', 'list', workspaceId]) as { windows: { id: string }[] }
        expect(result.windows.map(window => window.id)).toContain(windowId)
        await retryUntilPass(async () => {
          await expect(readViewerPin()).rejects.toMatchObject({ source: 'rpc', code: Code.NotFound })
        })
      }
    }, () => page.unroute(refusingViewer))
  })
}

test('recovers a lost close reply and cleans up the window that held the moved viewer', async ({ page, authenticatedWorkspace, separateHubWorker, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const { workerId } = separateHubWorker
  const { viewerTabId } = await openSample(page, modelScript)
  const cli = await mintCLITokenForAdmin(separateHubWorker)
  const { window: original } = await closeWindowFixture(page, cli, workspaceId, [viewerTabId])
  let moved: { id: string, root_node_id: string } | undefined
  const artifact = tabById(page, viewerTabId)
  const close = artifact.getByTestId('tab-close')
  const endpoint = (url: URL) => url.pathname === EXECUTE_LAYOUT_COMMANDS
  const submitted: LayoutCommandEnvelope[] = []
  let recoveredTile: string | undefined
  await page.route(endpoint, async (route) => {
    const request = fromJson(ExecuteLayoutCommandsRequestSchema, route.request().postDataJSON())
    const env = request.commands.find(item => closesViewer(item, viewerTabId))
    if (!env) {
      await route.fallback()
      return
    }
    submitted.push(env)
    if (submitted.length === 1) {
      await expect(artifact).toBeVisible()
      moved = await runCLI(cli, [
        'window',
        'create',
        workspaceId,
        '--width',
        '0.64',
        '--height',
        '0.66',
      ]) as { id: string, root_node_id: string }
      await runCLI(cli, [
        'tab',
        'move',
        viewerTabId,
        '--tile',
        moved.root_node_id,
      ])
    }
    if (!moved)
      throw new Error('The move must commit before submitting the close.')
    const response = await route.fetch()
    await expect(response).toBeOK()
    const result = fromJson(ExecuteLayoutCommandsResponseSchema, await response.json()).results[0]
    expect(result?.outcome.case).toBe('committed')
    if (submitted.length === 1) {
      // Receive the confirmed close over UserEvents before losing the HTTP reply.
      await expect(artifact).toHaveCount(0)
      await route.abort()
      return
    }
    if (result?.outcome.case === 'committed') {
      const placement = result.outcome.value.closedArtifactPlacements[viewerTabId]
      expect(placement).toMatchObject({ workspaceId, workerId, tileId: moved.root_node_id })
      recoveredTile = placement?.tileId
    }
    await route.fulfill({ response })
  })
  await withCleanup(async () => {
    await artifact.hover()
    await close.focus()
    await close.click()
    await expect.poll(() => moved !== undefined && recoveredTile === moved.root_node_id).toBe(true)
    expect(submitted).toHaveLength(2)
    expect(submitted[1]).toEqual(submitted[0])
    await expect.poll(async () => {
      const result = await runCLI(cli, ['window', 'list', workspaceId]) as { windows: { id: string }[] }
      return result.windows.map(window => window.id)
    }).toEqual([original.id])
  }, () => page.unroute(endpoint))
})

async function submitWindowCloseFromStore(page: Page, workspaceId: string, workerId: string, windowId: string, tileId: string, viewerTabId: string) {
  const headers = { 'Connect-Protocol-Version': '1' }
  const snapshotRes = await page.request.post(procedureOf(LayoutService.method.getLayoutSnapshot), { headers, data: {} })
  await expect(snapshotRes).toBeOK()
  const { snapshot } = fromJson(GetLayoutSnapshotResponseSchema, await snapshotRes.json())
  if (!snapshot)
    throw new Error('The offline window close requires a Hub layout snapshot.')
  const state = layoutStateFromSnapshot(snapshot)
  const commands: LayoutCommand[] = []
  const stubBridge: LayoutBridge = {
    workspaceId: () => workspaceId,
    confirmedState: () => state,
    speculativeState: () => state,
    enqueue: (cmd) => {
      commands.push(cmd)
      return commands.length
    },
    commit: async () => ({
      kind: 'unknown',
      idempotencyKey: generateId(),
    }),
    submitConfirmed: async () => ({
      kind: 'unknown',
      idempotencyKey: generateId(),
    }),
    flushThrough: async () => {},
    flushNow: () => {},
    latestSeqForTile: () => 0,
  }
  emitRemoveFloatingWindow(stubBridge, windowId)
  expect(commands).toHaveLength(1)
  const response = await page.request.post(EXECUTE_LAYOUT_COMMANDS, {
    headers,
    data: toJson(ExecuteLayoutCommandsRequestSchema, create(ExecuteLayoutCommandsRequestSchema, {
      commands: commands.map((command, idx) => create(LayoutCommandEnvelopeSchema, {
        clientSeq: BigInt(idx + 1),
        idempotencyKey: generateId(),
        command,
      })),
    })),
  })
  await expect(response).toBeOK()
  const { results } = fromJson(ExecuteLayoutCommandsResponseSchema, await response.json())
  expect(results).toHaveLength(1)
  const outcome = results[0]?.outcome
  expect(outcome?.case).toBe('committed')
  if (outcome?.case === 'committed') {
    expect(outcome.value.closedArtifactPlacements[viewerTabId]).toMatchObject({
      workspaceId,
      workerId,
      tileId,
    })
  }
}

// Start before login so a reload can resume from any graph that this page saved.
const closeTest = test.extend<{ layoutHistory: { layouts: LayoutBaseline[], decoded: () => Promise<void> } }>({
  layoutHistory: async ({ page }, use) => {
    const layouts: LayoutBaseline[] = []
    let decoding = Promise.resolve()
    page.on('websocket', (socket) => {
      if (new URL(socket.url()).pathname !== WS_USER_EVENTS_ROUTE)
        return
      socket.on('framereceived', ({ payload }) => {
        const event = decodeUserEventsFrame(payload)?.event
        if (event?.case !== 'bootstrap' && event?.case !== 'delta')
          return
        const sync = event.value.layoutSync
        if (!sync)
          return
        decoding = decoding.then(async () => {
          const previous = layouts.findLast(layout => layout.id === sync.baseId)
          layouts.push(applyLayoutRecords(sync, await decodeLayoutRecords(sync), sync.userId, previous))
        })
      })
    })
    await use({ layouts, decoded: () => decoding })
    await decoding
  },
})

for (const source of ['CLI', 'browser store'] as const) {
  closeTest(`commits an offline mixed window close from the ${source} in one batch and applies the viewer proof on reconnect`, async ({ page, layoutHistory, authenticatedWorkspace, separateHubWorker, modelScript }) => {
    const { workspaceId } = authenticatedWorkspace
    const { hubUrl, adminToken, workerId } = separateHubWorker
    const { agentId, viewerTabId, revisionId } = await openSample(page, modelScript)
    const cli = await mintCLITokenForAdmin(separateHubWorker)
    const restricted = await mintCLITokenForAdmin(separateHubWorker, {
      scopes: [
        'workspace:read',
        'workspace:write',
        'worker:read',
        'agent:read',
        'file:read',
      ],
    })
    const { window, frame } = await closeWindowFixture(page, cli, workspaceId, [agentId, viewerTabId])
    const channel = await getTestChannel(hubUrl, adminToken)
    const payload = await channel.callWorker(workerId, WorkerPrivateService.method.getTabPayload, { tabId: viewerTabId })
    const ref = payload.payload?.kind.case === 'artifact'
      ? payload.payload.kind.value.ref
      : undefined
    expect(ref?.revisionId).toBe(revisionId)
    const readExactSource = async () => {
      const connected = await getTestChannel(hubUrl, adminToken)
      return connected.callWorker(workerId, WorkerArtifactService.method.getArtifact, {
        address: {
          ref,
          source: {
            reference: { case: 'tabId', value: viewerTabId },
          },
        },
        representation: ArtifactRepresentation.SOURCE,
      })
    }
    expect(new TextDecoder().decode((await readExactSource()).chunk)).toBe(SOURCE)

    const { layouts, decoded } = layoutHistory
    const presence = ({ state }: LayoutBaseline) => ({
      agent: Boolean(state.tabs[agentId]),
      viewer: Boolean(state.tabs[viewerTabId]),
      window: Boolean(state.floatingWindows[window.id]),
    })
    const open = { agent: true, viewer: true, window: true }
    const closed = { agent: false, viewer: false, window: false }
    await expect.poll(() => layouts.length && presence(layouts.at(-1)!)).toEqual(open)
    const initial = layouts.length
    const transitions = () => layouts.slice(initial).flatMap((layout, offset) => {
      const before = presence(layouts[initial + offset - 1]!)
      const after = presence(layout)
      return before.agent !== after.agent || before.viewer !== after.viewer || before.window !== after.window
        ? [{ before, after }]
        : []
    })
    await page.reload()
    await expect.poll(() => layouts.length).toBeGreaterThan(initial)
    await expect(frame).toBeVisible()
    await withCleanup(async () => {
      await stopWorker(separateHubWorker)
      await waitForWorkerOffline(separateHubWorker)
      const argv = [
        'window',
        'close',
        window.id,
        '--allow-busy',
      ]
      const denied = await runCLIText(restricted, argv, { allowNonZero: true })
      expect(denied.code).not.toBe(0)
      expect(denied.stdout + denied.stderr).toMatch(/permission|forbidden|denied|scope/iu)
      await expect(frame).toBeVisible()
      await expect(tabById(page, agentId)).toBeVisible()
      await expect(tabById(page, viewerTabId)).toBeVisible()
      await decoded()
      expect(transitions()).toEqual([])

      if (source === 'CLI')
        await runCLI(cli, argv)
      else
        await submitWindowCloseFromStore(page, workspaceId, workerId, window.id, window.root_node_id, viewerTabId)
      await expect(frame).toHaveCount(0)
      await expect(tabById(page, agentId)).toHaveCount(0)
      await expect(tabById(page, viewerTabId)).toHaveCount(0)
      await decoded()
      await expect.poll(transitions).toEqual([{ before: open, after: closed }])
      await restartWorker(separateHubWorker)
      await retryUntilPass(async () => {
        const session = await getTestChannel(hubUrl, adminToken)
        await expect(session.callWorker(workerId, WorkerPrivateService.method.getTabPayload, { tabId: viewerTabId }))
          .rejects
          .toMatchObject({ source: 'rpc', code: Code.NotFound })
      })
      await expect(readExactSource()).rejects.toMatchObject({ source: 'rpc', code: Code.NotFound })
    }, () => ensureWorkerOnline(separateHubWorker))
  })
}
