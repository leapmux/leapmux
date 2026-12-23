import type { Locator, Page, WebSocketRoute } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { readFile } from 'node:fs/promises'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '~/generated/contracts/wire'
import { ArtifactKind, WorkerArtifactService } from '~/generated/proto/leapmux/v1/artifact_pb'
import { WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { settleFrames } from './helpers/frames'
import { withExtraClients } from './helpers/multiClient'
import { nativeAgentById, selectedAgentTabId } from './helpers/nativeScenario'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, csvBaseRevisionOption, loginViaToken, openWorkspace, readAttached, selectedTabRow, tabById, tiles, visibleOnly, waitForAgentStarted } from './helpers/ui'
import { waitForAgentStartupViaAPI, waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { createGitRepo, createWorkspaceWithWorktreeViaAPI, waitForPathDeleted } from './helpers/worktree'

function artifactViewer(page: Page, name: string): Locator {
  return visibleOnly(page.getByRole('region', { name, exact: true }))
}

async function readViewerId(viewer: Locator): Promise<string> {
  await expect(viewer).toHaveAttribute('data-artifact-revision', /.+/u)
  return (await viewer.getAttribute('data-artifact-revision'))!
}

async function readSelectedTabId(page: Page, name: string): Promise<string> {
  const tab = selectedTabRow(page, name)
  await expect(tab).toHaveAttribute('data-tab-id', /.+/u)
  return (await tab.getAttribute('data-tab-id'))!
}

async function exactDownload(viewer: Locator, bytes: string, suffix: RegExp): Promise<void> {
  const saved = viewer.page().waitForEvent('download')
  await viewer.getByRole('button', { name: 'Download Original' }).click()
  const download = await saved
  expect(download.suggestedFilename()).toMatch(suffix)
  expect(await readFile(await download.path())).toEqual(Buffer.from(bytes))
}

function csvBlock(source: string): string {
  return `\`\`\`csv\n${source}\n\`\`\``
}

test('coalesces concurrent opens and exports the exact CSV and TSV revisions', async ({ page, authenticatedWorkspace, modelScript, leapmuxServer }) => {
  const samples = [
    {
      fence: 'csv',
      title: 'CSV table',
      bytes: 'Job,Wait\n"Lint | format",0006',
      cell: '0006',
      markdown: '| Job | Wait |\n| --- | --- |\n| Lint \\| format | 0006 |',
    },
    {
      fence: 'tsv',
      title: 'TSV table',
      bytes: 'Étape\tDurée\nRévision\t0007',
      cell: '0007',
      markdown: '| Étape | Durée |\n| --- | --- |\n| Révision | 0007 |',
    },
  ]
  const answer = [
    'Saved timing samples',
    ...samples.map(sample => `\`\`\`${sample.fence}\n${sample.bytes}\n\`\`\``),
  ].join('\n\n')
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the exact timing samples.', answer })
  const reply = assistantBubbles(page).filter({ hasText: 'Saved timing samples' })
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const readArtifactTabs = async () => {
    const listing = await runCLI(cli, [
      'tab',
      'list',
      '--workspace',
      authenticatedWorkspace.workspaceId,
    ]) as {
      tabs: { id: string, type: string }[]
    }
    return listing.tabs.filter(tab => tab.type === 'artifact').map(tab => tab.id).sort()
  }
  const tileCount = await tiles(page).count()
  const tabIds: string[] = []
  for (const sample of samples) {
    const inline = reply.locator(`[data-artifact-title="${sample.title}"]`)
    const trigger = inline.getByRole('button', { name: 'Turn into Artifact' })
    await expect(inline.getByRole('cell', { name: sample.cell, exact: true })).toBeVisible()
    // Dispatch both user actions before the first registration can return.
    await readAttached(trigger, 'the Turn into artifact button', (buttons) => {
      const target = buttons.find(button => button.isConnected)
      if (target === undefined)
        return null
      if (!(target instanceof HTMLButtonElement))
        throw new TypeError('The artifact open control must be a button.')
      target.click()
      target.click()
      // A non-null result ends the retry, so the two clicks happen once.
      return true
    })
    const viewer = artifactViewer(page, sample.title)
    const revisionId = await readViewerId(viewer)
    const tabId = await readSelectedTabId(page, sample.title)
    tabIds.push(tabId)
    await expect(tiles(page)).toHaveCount(tileCount)
    await expect.poll(readArtifactTabs).toEqual([...tabIds].sort())
    await expect(viewer.getByRole('cell', { name: sample.cell, exact: true })).toBeVisible()
    expect(await captureClipboardText(page, () => viewer.getByRole('button', { name: 'Copy as Markdown' }).click())).toBe(sample.markdown)
    await exactDownload(viewer, sample.bytes, sample.fence === 'csv'
      ? /-v1\.csv$/u
      : /-v1\.tsv$/u)
    await viewer.getByRole('radio', { name: 'Source' }).click()
    const source = viewer.locator('pre')
    await expect(source).toBeVisible()
    expect(await source.textContent()).toBe(sample.bytes)
    await agentTabs(page).first().click()
    await inline.getByRole('button', { name: 'Open in Tab' }).click()
    await expect(viewer).toHaveAttribute('data-artifact-revision', revisionId)
    await expect(tabById(page, tabId)).toHaveAttribute('aria-selected', 'true')
    await expect.poll(readArtifactTabs).toEqual([...tabIds].sort())
    await agentTabs(page).first().click()
  }
})

test('filters library choices in Add as Version… after turning a table into an artifact', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const tables = Array.from({ length: 3 }, (_, index) => csvBlock(`Job,Wait\nTask ${index + 1},${index + 1}`))
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show each task sample.',
    answer: ['Timing samples by task', ...tables].join('\n\n'),
  })
  const reply = assistantBubbles(page).filter({ hasText: 'Timing samples by task' })
  await expect(reply.getByRole('button', { name: 'Add as Version…' })).toHaveCount(3)

  const first = reply.locator('[data-artifact-title="CSV table"]').filter({
    has: page.getByRole('cell', { name: '1', exact: true }),
  })
  await first.getByRole('button', { name: 'Turn into Artifact' }).click()
  const firstViewer = artifactViewer(page, 'CSV table')
  await expect(firstViewer.getByRole('cell', { name: '1', exact: true })).toBeVisible()
  const firstRevisionId = await readViewerId(firstViewer)
  await agentTabs(page).first().click()

  const last = reply.locator('[data-artifact-title="CSV table"]').filter({
    has: page.getByRole('cell', { name: '3', exact: true }),
  })
  await last.getByRole('button', { name: 'Add as Version…' }).click()
  const picker = page.getByRole('dialog', { name: 'Save as Version' })
  await picker.getByRole('button', { name: 'Choose a base version' }).click()
  await picker.getByRole('combobox', { name: 'Filter versions' }).fill('CSV table v1')
  await csvBaseRevisionOption(picker, firstRevisionId).click()
  await picker.getByRole('button', { name: 'Save Version', exact: true }).click()
  await last.getByRole('button', { name: 'Open Saved Version 2' }).click()
  await expect(artifactViewer(page, 'CSV table').getByRole('cell', {
    name: '3',
    exact: true,
  })).toBeVisible()
})

test('preserves viewer position in a pinned CSV table and its source across reconnect', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const csv = (value: string) => [
    'Task,Wait',
    ...Array.from({ length: 90 }, (_, i) => `Package ${i},${value}-${i}`),
  ].join('\n')
  const original = csv('0006')
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the first build sample.', answer: `First build sample\n\n${csvBlock(original)}` })
  await assistantBubbles(page).filter({ hasText: 'First build sample' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const viewer = artifactViewer(page, 'CSV table')
  await expect(viewer.getByRole('cell', { name: '0006-0', exact: true })).toBeVisible()
  const oldRevisionId = await readViewerId(viewer)
  const oldTabId = await readSelectedTabId(page, 'CSV table')

  await withExtraClients(browser, leapmuxServer, 1, async ([second]) => {
    let cannotConnect = false
    let relay: WebSocketRoute | undefined
    let connectionCount = 0
    let rejectedConnections = 0
    await second.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, async (route) => {
      if (cannotConnect) {
        rejectedConnections++
        await route.close({ code: 1012, reason: 'Revision fixture paused the Worker connection' })
        return
      }
      route.connectToServer()
      relay = route
      connectionCount++
    })
    await loginViaToken(second, leapmuxServer.adminToken)
    await openWorkspace(second, authenticatedWorkspace.workspaceId)
    const olderTab = tabById(second, oldTabId)
    await olderTab.click()
    const pinned = artifactViewer(second, 'CSV table')
    await expect(pinned).toHaveAttribute('data-artifact-revision', oldRevisionId)
    await expect(pinned.getByRole('cell', { name: '0006-0', exact: true })).toBeVisible()
    await expect(tabById(second, oldTabId)).toHaveAttribute('aria-selected', 'true')
    const history = pinned.getByTestId('artifact-version-trigger')
    await expect(history).toHaveText('Version 1')
    await history.click()
    const currentRevisionOption = pinned.getByRole('menuitemradio', { name: /^Version 1\b/u })
    await expect(currentRevisionOption).toBeDisabled()
    await expect(currentRevisionOption).not.toContainText('CSV table')
    await history.click()
    if (!relay)
      throw new Error('The second browser never connected to the Worker.')
    const table = pinned.getByRole('table').locator('..')
    const source = pinned.locator('pre')
    async function scroll(pane: Locator, top: number, set = false) {
      await expect.poll(() => pane.evaluate(el => el.scrollHeight - el.clientHeight)).toBeGreaterThan(top)
      if (set)
        await pane.evaluate((el, value) => el.scrollTop = value, top)
      await settleFrames(second)
      const actual = await pane.evaluate(el => el.scrollTop)
      await test.info().attach('CSV offset', {
        body: JSON.stringify({ top, actual }),
        contentType: 'application/json',
      })
      expect(Math.abs(top - actual)).toBeLessThanOrEqual(1)
    }
    async function publish(n: number, marker: string, baseId: string) {
      await agentTabs(page).first().click()
      const label = `Build sample ${n}`
      await sendScriptedMarkdownTurn(page, modelScript, { prompt: `Show build sample ${n}.`, answer: `${label}\n\n${csvBlock(csv(marker))}` })
      const candidate = assistantBubbles(page).filter({ hasText: label })
      await candidate.getByRole('button', { name: 'Add as Version…' }).click()
      const picker = page.getByRole('dialog', { name: 'Save as Version' })
      await picker.getByRole('button', { name: 'Choose a base version' }).click()
      await csvBaseRevisionOption(picker, baseId, n - 1).click()
      await picker.getByRole('button', { name: 'Save Version', exact: true }).click()
      await expect(candidate.getByRole('button', { name: `Open Saved Version ${n}` })).toBeVisible()
    }

    async function verifyPinned() {
      await expect(pinned).toHaveAttribute('data-artifact-revision', oldRevisionId)
      await expect(history).toHaveText('Version 1')
      await expect(pinned.getByRole('cell', { name: '0006-0', exact: true })).toBeVisible()
      await scroll(table, 540)
      expect(await readSelectedTabId(second, 'CSV table')).toBe(oldTabId)
      await exactDownload(pinned, original, /-v1\.csv$/u)
    }

    const openRevision = (n: number) => pinned.getByRole('button', { name: `View Version ${n}` })
    async function switchAndReturn(n: number, marker: string) {
      const openNew = openRevision(n)
      await expect(openNew).toBeVisible()
      await verifyPinned()
      await expect(pinned.getByRole('cell', { name: `${marker}-0`, exact: true })).toHaveCount(0)
      await pinned.getByRole('radio', { name: 'Source' }).click()
      await expect(source).toContainText('0006-0')
      await scroll(source, 280)
      await openNew.click()
      await expect(source).toContainText(`${marker}-0`)
      await scroll(source, 280)
      await pinned.getByRole('radio', { name: 'Preview' }).click()
      await expect(pinned.getByRole('cell', { name: `${marker}-0`, exact: true })).toBeVisible()
      await scroll(table, 540)
      const revisionId = await readViewerId(pinned)
      expect(revisionId).not.toBe(oldRevisionId)
      expect(await readSelectedTabId(second, 'CSV table')).toBe(oldTabId)
      await expect(history).toHaveText(`Version ${n}`)
      await exactDownload(pinned, csv(marker), new RegExp(`-v${n}\\.csv$`, 'u'))
      await history.click()
      await pinned.getByRole('menuitemradio', { name: /^Version 1\b/u }).click()
      await verifyPinned()
      return revisionId
    }

    await scroll(table, 540, true)
    await pinned.getByRole('radio', { name: 'Source' }).click()
    await scroll(source, 280, true)
    await pinned.getByRole('radio', { name: 'Preview' }).click()
    await scroll(table, 540)
    const initialConnectionCount = connectionCount
    await publish(2, '0042', oldRevisionId)
    const secondRevisionId = await switchAndReturn(2, '0042')
    expect(connectionCount).toBe(initialConnectionCount)

    cannotConnect = true
    await relay.close({ code: 1012, reason: 'Revision fixture paused the Worker connection' })
    await expect.poll(() => rejectedConnections).toBeGreaterThan(0)
    await publish(3, '0084', secondRevisionId)
    await expect(openRevision(3)).toHaveCount(0)
    await expect(olderTab).toHaveAttribute('aria-selected', 'true')
    await expect(pinned.getByRole('cell', { name: '0006-0', exact: true })).toBeVisible()
    await scroll(table, 540)
    cannotConnect = false
    await expect.poll(() => connectionCount).toBeGreaterThan(initialConnectionCount)
    await switchAndReturn(3, '0084')
  })
})

test('refreshes revision history after a second browser reconnects without changing its pinned version', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const original = 'Task,Wait\nPackage,0006'
  const newer = 'Task,Wait\nPackage,0042'
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the first build sample.', answer: `First build sample\n\n${csvBlock(original)}` })
  await assistantBubbles(page).filter({ hasText: 'First build sample' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const viewer = artifactViewer(page, 'CSV table')
  await expect(viewer.getByRole('cell', { name: '0006' })).toBeVisible()
  const oldRevisionId = await readViewerId(viewer)
  const oldTabId = await readSelectedTabId(page, 'CSV table')
  const link = await captureClipboardText(page, () => viewer.getByRole('button', { name: 'Copy Version Link' }).click())

  await withExtraClients(browser, leapmuxServer, 1, async ([second]) => {
    let cannotConnect = false
    let relay: WebSocketRoute | undefined
    let connectionCount = 0
    await second.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, async (route) => {
      if (cannotConnect) {
        await route.close({ code: 1012, reason: 'Revision fixture paused the Worker connection' })
        return
      }
      route.connectToServer()
      relay = route
      connectionCount++
    })
    await loginViaToken(second, leapmuxServer.adminToken)
    await openWorkspace(second, authenticatedWorkspace.workspaceId)
    const olderTab = tabById(second, oldTabId)
    await olderTab.click()
    const pinned = artifactViewer(second, 'CSV table')
    await expect(pinned).toHaveAttribute('data-artifact-revision', oldRevisionId)
    await expect(pinned.getByRole('cell', { name: '0006' })).toBeVisible()
    await expect(tabById(second, oldTabId)).toHaveAttribute('aria-selected', 'true')
    const history = pinned.getByTestId('artifact-version-trigger')
    await expect(history).toHaveText('Version 1')
    await history.click()
    const currentRevisionOption = pinned.getByRole('menuitemradio', { name: /^Version 1\b/u })
    await expect(currentRevisionOption).toBeDisabled()
    await expect(currentRevisionOption).not.toContainText('CSV table')
    await history.click()
    if (!relay)
      throw new Error('The second browser never connected to the Worker.')
    cannotConnect = true
    const initialConnectionCount = connectionCount
    await relay.close({ code: 1012, reason: 'Revision fixture paused the Worker connection' })

    await agentTabs(page).first().click()
    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the revised build sample.', answer: `Updated build sample\n\n${csvBlock(newer)}` })
    const candidate = assistantBubbles(page).filter({ hasText: 'Updated build sample' })
    await candidate.getByRole('button', { name: 'Add as Version…' }).click()
    const picker = page.getByRole('dialog', { name: 'Save as Version' })
    await picker.getByRole('button', { name: 'Choose a base version' }).click()
    await csvBaseRevisionOption(picker, oldRevisionId).click()
    await picker.getByRole('button', { name: 'Save Version', exact: true }).click()
    await expect(candidate.getByRole('button', { name: 'Open Saved Version 2' })).toBeVisible()

    await expect(pinned.getByRole('button', { name: 'View Version 2' })).toHaveCount(0)
    await expect(tabById(second, oldTabId)).toHaveAttribute('aria-selected', 'true')
    cannotConnect = false
    await expect.poll(() => connectionCount).toBeGreaterThan(initialConnectionCount)
    const openNew = pinned.getByRole('button', { name: 'View Version 2' })
    await expect(openNew).toBeVisible()
    await expect(pinned).toHaveAttribute('data-artifact-revision', oldRevisionId)
    await expect(pinned.getByRole('cell', { name: '0006' })).toBeVisible()
    await openNew.click()
    await expect(pinned.getByRole('cell', { name: '0042' })).toBeVisible()
    const newRevisionId = await readViewerId(pinned)
    expect(newRevisionId).not.toBe(oldRevisionId)
    expect(await readSelectedTabId(second, 'CSV table')).toBe(oldTabId)
    const versionTrigger = pinned.getByTestId('artifact-version-trigger')
    await expect(versionTrigger).toHaveText('Version 2')
    await versionTrigger.click()
    await pinned.getByRole('menuitemradio', { name: /^Version 1\b/u }).click()
    await expect(pinned).toHaveAttribute('data-artifact-revision', oldRevisionId)
    expect(await readSelectedTabId(second, 'CSV table')).toBe(oldTabId)
    await exactDownload(pinned, original, /-v1\.csv$/u)
  })

  // Reuse a real saved address with a different committed family to check that
  // access to this workspace and Worker does not authorize an unrelated source.
  const wrongLink = new URL(link)
  const originalFields: unknown = JSON.parse(Buffer.from(wrongLink.hash.slice('#artifact='.length), 'base64url').toString('utf8'))
  if (!Array.isArray(originalFields))
    throw new TypeError('The copied artifact link has no fields.')
  await agentTabs(page).first().click()
  const foreign = assistantBubbles(page).filter({ hasText: 'Updated build sample' }).locator('[data-artifact-title="CSV table"]')
  await foreign.getByRole('button', { name: 'Open in Tab' }).click()
  await expect(viewer.getByRole('cell', { name: '0042' })).toBeVisible()
  const other = await captureClipboardText(page, () => viewer.getByRole('button', { name: 'Copy Version Link' }).click())
  const otherFields: unknown = JSON.parse(Buffer.from(new URL(other).hash.slice('#artifact='.length), 'base64url').toString('utf8'))
  if (!Array.isArray(otherFields))
    throw new TypeError('The copied candidate link has no fields.')
  expect(otherFields[3]).not.toBe(originalFields[3])
  expect(otherFields[5]).toBe('tab')
  expect(otherFields[6]).not.toBe(originalFields[6])
  originalFields[5] = otherFields[5]
  originalFields[6] = otherFields[6]
  wrongLink.hash = `artifact=${Buffer.from(JSON.stringify(originalFields)).toString('base64url')}`
  await withExtraClients(browser, leapmuxServer, 1, async ([denied]) => {
    await loginViaToken(denied, leapmuxServer.adminToken)
    await openWorkspace(denied, authenticatedWorkspace.workspaceId)
    const chat = agentTabs(denied).first()
    await chat.click()
    await expect(chat).toHaveAttribute('aria-selected', 'true')
    await expect(tabById(denied, oldTabId)).toHaveAttribute('aria-selected', 'false')
    await denied.evaluate((hash) => {
      window.location.hash = hash
    }, wrongLink.hash)
    await expect(denied.getByRole('dialog', { name: 'Cannot open the artifact link' })).toBeVisible()
    await expect(chat).toHaveAttribute('aria-selected', 'true')
    await expect(tabById(denied, oldTabId)).toHaveAttribute('aria-selected', 'false')
  })
  await expect(tabById(page, oldTabId)).toBeVisible()
  expect(authenticatedWorkspace.workspaceId).toBe(originalFields[1])
})

test('titles an artifact tab in a browser that never showed it, and follows a version switch', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = authenticatedWorkspace
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the build sample.', answer: `First build sample\n\n${csvBlock('Task,Wait\nPackage,0006')}` })
  await assistantBubbles(page).filter({ hasText: 'First build sample' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const tabId = await readSelectedTabId(page, 'CSV table')
  await agentTabs(page).first().click()

  await withExtraClients(browser, leapmuxServer, 1, async ([second]) => {
    await loginViaToken(second, adminToken)
    await openWorkspace(second, workspaceId)
    const unseen = tabById(second, tabId)
    await expect(unseen).toContainText('CSV table')
    await expect(unseen).toHaveAttribute('aria-selected', 'false')

    // A third client saves a version with a new title and switches the tab to it.
    const channel = await getTestChannel(hubUrl, adminToken)
    const { payload, artifactDetails } = await channel.callWorker(workerId, WorkerPrivateService.method.getTabPayload, { tabId })
    if (payload?.kind.case !== 'artifact')
      throw new TypeError('The Worker holds no artifact payload for the tab.')
    expect(artifactDetails).toMatchObject({ title: 'CSV table', ordinal: 1n })
    const saved = await channel.callWorker(workerId, WorkerArtifactService.method.publishArtifact, {
      requestId: 'retitled-version',
      kind: ArtifactKind.CSV,
      title: 'Final wait times',
      source: new TextEncoder().encode('Task,Wait\nPackage,0042'),
      base: payload.kind.value,
    })
    await channel.callWorker(workerId, WorkerArtifactService.method.updateArtifactTabRevision, {
      tabId,
      address: {
        ref: saved.revision!.ref!,
        source: saved.source!,
      },
    })

    for (const client of [page, second]) {
      await expect(tabById(client, tabId)).toContainText('Final wait times')
      await expect(tabById(client, tabId)).toHaveAttribute('aria-selected', 'false')
    }
  })

  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const listing = await runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as {
    tabs: { id: string, title: string }[]
  }
  expect(listing.tabs.find(tab => tab.id === tabId)?.title).toBe('Final wait times')
})

test('keeps the same artifact bytes through resume, tab move, and worktree deletion', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const repo = createGitRepo(dataDir, 'artifact-lifetime')
  const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(hubUrl, adminToken, workerId, 'Artifact source', repo, 'artifact-source')
  const destination = await createWorkspaceViaAPI(hubUrl, adminToken, 'Artifact destination')
  const source = 'Task,Wait\nPackage,0006'
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await waitForAgentStarted(page)
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the worktree sample.', answer: `Worktree sample\n\n${csvBlock(source)}` })
  await assistantBubbles(page).filter({ hasText: 'Worktree sample' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const viewer = artifactViewer(page, 'CSV table')
  await expect(viewer.getByRole('cell', { name: '0006' })).toBeVisible()
  const revisionId = await readViewerId(viewer)
  const tabId = await readSelectedTabId(page, 'CSV table')

  await agentTabs(page).first().click()
  const sourceAgentId = await selectedAgentTabId(page)
  const sourceAgent = await nativeAgentById({ leapmuxServer }, sourceAgentId)
  if (!sourceAgent?.agentSessionId)
    throw new Error('The worktree turn did not produce a resumable provider session.')
  await tabById(page, sourceAgentId).getByTestId('tab-close').click()
  const keep = page.getByRole('dialog', { name: 'Close Last Tab' })
  await keep.getByRole('button', { name: 'Close Anyway' }).click()
  await keep.getByRole('button', { name: 'Confirm?' }).click()
  await waitForWorkerAgentsClosed({ leapmuxServer }, [sourceAgentId])
  const resumedAgentId = await openAgentViaAPI(leapmuxServer, workspaceId, worktreeDir, {
    agentSessionId: sourceAgent.agentSessionId,
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  expect(resumedAgentId).not.toBe(sourceAgentId)
  await tabById(page, resumedAgentId).click()
  const resumedCard = assistantBubbles(page).filter({ hasText: 'Worktree sample' }).locator('[data-artifact-title="CSV table"]')
  await expect(resumedCard).toHaveAttribute('data-artifact-revision', revisionId)
  await expect(resumedCard.getByRole('cell', { name: '0006' })).toBeVisible()
  await resumedCard.getByRole('button', { name: 'Open in Tab' }).click()
  await expect(tabById(page, tabId)).toHaveAttribute('aria-selected', 'true')

  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, [
    'tab',
    'move',
    tabId,
    '--workspace',
    destination,
  ])
  await expect(tabById(page, tabId)).toHaveCount(0)
  await openWorkspace(page, destination)
  await tabById(page, tabId).click()
  await expect(viewer).toHaveAttribute('data-artifact-revision', revisionId)
  await expect(viewer.getByRole('cell', { name: '0006' })).toBeVisible()

  await openWorkspace(page, workspaceId)
  await agentTabs(page).first().getByTestId('tab-close').click()
  const close = page.getByRole('dialog', { name: 'Close Last Tab' })
  await expect(close.getByTestId('working-tree-name')).toHaveText('artifact-source')
  await close.getByRole('button', { name: 'Delete Worktree' }).click()
  await close.getByRole('button', { name: 'Confirm?' }).click()
  await waitForPathDeleted(worktreeDir)
  await openWorkspace(page, destination)
  await page.reload()
  await tabById(page, tabId).click()
  await expect(viewer).toHaveAttribute('data-artifact-revision', revisionId)
  await expect(viewer.getByRole('cell', { name: '0006' })).toBeVisible()
  await exactDownload(viewer, source, /-v1\.csv$/u)
})
