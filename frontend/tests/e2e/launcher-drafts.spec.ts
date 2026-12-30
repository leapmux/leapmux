import type { Request } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { create, fromBinary, fromJsonString, toBinary, toJsonString } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { procedureOf } from '~/lib/rpcProcedure'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import {
  ExecuteLayoutCommandsRequestSchema,
  ExecuteLayoutCommandsResponseSchema,
  LayoutCommandRejectionReason,
  LayoutCommandResultSchema,
  LayoutService,
} from '../../src/generated/proto/leapmux/v1/layout_pb'
import { deferred } from '../../src/test-support/async'
import { test } from './fixtures'
import { callHub, createWorkspaceViaAPI, deleteWorkspaceViaAPI, loginViaAPI, TEST_ADMIN_PASSWORD, TEST_ADMIN_USERNAME } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { holdWorkerReplies } from './helpers/holdWorkerReplies'
import { openLocalDraft } from './helpers/localDraft'
import { withExtraClients } from './helpers/multiClient'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { installRpcListeners } from './helpers/timingFixture'
import { activeWorkspaceId, appMenuTrigger, archiveWorkspaceViaUI, clickWorkspaceMenuItem, createEmptyWorkspace, launcherForTile, loginViaToken, logoutViaUI, openWorkspace, PLATFORM_MOD, primaryDirectoryPath, queuePauseButton, selectScratchFolder, sendMessage, submitLoginForm, tabById, tiles, userBubbles, visibleLauncher, waitForActiveTabContext, waitForWorker, workspaceRow } from './helpers/ui'
import { listAgentsViaAPI, listTerminalsViaAPI } from './helpers/workerTabs'

const executeLayoutPath = procedureOf(LayoutService.method.executeLayoutCommands)

test('keeps two local drafts independent of a paused real agent', async ({ page, browser, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId } = leapmuxServer
  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await loginViaToken(peer, adminToken)
    await openWorkspace(peer, workspaceId)
    await queuePauseButton(page).click()
    await expect(queuePauseButton(page)).toHaveText('Resume Queue')
    await sendMessage(page, 'Keep this input paused')
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const readQueue = () => runCLI(cli, ['agent', 'queue', 'list', agentId]) as Promise<{ paused: boolean, items: { text: string }[] }>
    const readTabs = () => callHub<{ snapshot?: { tabs?: unknown } }>(hubUrl, 'LayoutService/GetLayoutSnapshot', {}, { cookie: adminToken, operation: 'read confirmed tabs' })
    const before = await readTabs()
    const queued = await readQueue()
    expect(queued.paused).toBe(true)
    expect(queued.items).toMatchObject([
      { text: 'Keep this input paused' },
    ])
    const writes: Request[] = []
    const recordWrite = (request: Request) => {
      if (new URL(request.url()).pathname === executeLayoutPath)
        writes.push(request)
    }
    page.on('request', recordWrite)
    await page.locator('[data-testid="new-tab-button"]:visible').click()
    const prompt = visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')
    await prompt.fill('first private draft')
    await page.keyboard.press(`${PLATFORM_MOD}+1`)
    await expect(page.getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
    await expect(visibleLauncher(page)).toHaveCount(0)
    await page.locator('[data-testid="new-tab-button"]:visible').click()
    await prompt.fill('second private draft')
    await expect(page.getByTestId('draft-tab')).toHaveCount(2)
    await expect(peer.getByTestId('draft-tab')).toHaveCount(0)
    await expect(peer.getByText('first private draft')).toHaveCount(0)
    await page.getByTestId('draft-tab').getByRole('tab', { selected: false }).click()
    await expect(prompt).toHaveText('first private draft')
    const draftTab = page.getByRole('tab', { name: 'first private draft', selected: true })
    await draftTab.focus()
    await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
    await expect(draftTab).toBeFocused()
    await page.keyboard.press(`${PLATFORM_MOD}+BracketLeft`)
    await expect(prompt).toHaveText('second private draft')
    await page.keyboard.press(`${PLATFORM_MOD}+BracketRight`)
    await expect(prompt).toHaveText('first private draft')
    await page.keyboard.press(`${PLATFORM_MOD}+w`)
    await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
    await expect(prompt).toHaveText('second private draft')
    await expect(page.getByTestId('draft-tab')).toHaveCount(1)
    expect((await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).map(agent => agent.id)).toEqual([agentId])
    expect(await listTerminalsViaAPI(hubUrl, adminToken, workerId, workspaceId)).toHaveLength(0)
    expect(await readQueue()).toMatchObject({ paused: true, items: queued.items })
    expect((await readTabs()).snapshot?.tabs).toEqual(before.snapshot?.tabs)
    await expect(peer.getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
    expect(writes).toHaveLength(0)
    page.off('request', recordWrite)
  })
})

test('associates two local drafts and inactive terminal panels in the mobile sheet', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  for (const title of ['First shell', 'Second shell']) {
    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--title',
      title,
    ])
  }
  await expect(page.getByTestId('tab')).toHaveCount(3)
  await openLocalDraft(page, 'First local form')
  await openLocalDraft(page, 'Second local form')
  const viewport = page.viewportSize()
  if (!viewport)
    throw new Error('The browser does not have a configured viewport.')
  try {
    await page.setViewportSize({ width: 410, height: 850 })
    await page.getByTestId('tab-chip').click()
    const sheet = page.getByRole('dialog', { name: 'Switch tab' })
    await expect(sheet.getByTestId('tab-sheet-title')).toHaveText('5 tabs')
    await expect(sheet.getByRole('tab')).toHaveCount(5)
    const inspected = [
      sheet.getByRole('tab', { name: 'Second local form', selected: true }),
      sheet.getByRole('tab', { name: 'First local form', selected: false }),
      sheet.getByRole('tab', { name: 'First shell' }),
      sheet.getByRole('tab', { name: 'Second shell' }),
    ]
    for (const [index, row] of inspected.entries()) {
      const id = await row.getAttribute('aria-controls')
      expect(id).toBeTruthy()
      const panel = page.locator(`[role="tabpanel"][id="${id}"]`)
      await expect(panel).toHaveCount(1)
      if (index === 0)
        await expect(panel).toBeVisible()
      else
        await expect(panel).toBeHidden()
    }
  }
  finally {
    await page.setViewportSize(viewport)
  }
})

test('preserves text while a peer archives and unarchives an empty workspace', async ({ page, browser, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
  await waitForWorker(page)
  await prompt.fill('Keep text through archive')
  await selectScratchFolder(launcher)
  const send = launcher.getByTestId('launch-agent')
  await expect(send).toBeEnabled()
  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await loginViaToken(peer, leapmuxServer.adminToken)
    await openWorkspace(peer, workspaceId)
    await archiveWorkspaceViaUI(peer, workspaceId)
    await expect(send).toBeDisabled()
    await expect(prompt).toHaveText('Keep text through archive')
    await clickWorkspaceMenuItem(peer, workspaceId, 'Unarchive')
    await expect(send).toBeEnabled()
    await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(prompt).toHaveText('Keep text through archive')
  })
})

test('joins an early publication and retries the lost reply with one initial input', async ({ browser, page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const { adminToken, hubUrl, workerId } = leapmuxServer
  await withExtraClients(browser, leapmuxServer, 1, async ([owner]) => {
    const replies = await holdWorkerReplies(owner)
    await loginViaToken(owner, adminToken)
    await openWorkspace(owner, workspaceId)
    await waitForWorker(owner)
    const panel = visibleLauncher(owner)
    await panel.getByTestId('launcher-model-picker-trigger').click()
    await owner.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
    await selectScratchFolder(panel)
    await modelScript.queue({ text: 'One launch received.' })
    const prompt = panel.locator('[data-testid="launcher-editor"] .ProseMirror')
    await prompt.fill(modelScript.prompt('Only one initial input.'))
    const send = panel.getByTestId('launch-agent')
    await expect(send).toBeEnabled()
    replies.hold()
    try {
      await send.click()
      await expect.poll(replies.count).toBeGreaterThan(0)
      await expect(page.getByTestId('tab')).toHaveCount(1)
      await expect(owner.getByTestId('tab')).toHaveCount(1)
      await expect(owner.getByTestId('draft-tab')).toHaveCount(0)
      const original = await page.getByTestId('tab').getAttribute('data-tab-id')
      await expect(tabById(owner, original!)).toHaveAttribute('aria-selected', 'true')
      await expect(owner.locator(`[id="panel-${original}"]`)).toBeVisible()
      await expect(panel).toHaveCount(0)
      await replies.disconnect()
      await owner.locator('[data-testid="new-tab-button"]:visible').first().click()
      const retry = panel.getByRole('button', { name: 'Retry Same Launch' })
      await expect(retry).toBeEnabled()
      await retry.press('Enter')
      await expect(panel.getByRole('region', { name: 'Pending launches' })).toHaveCount(0)
      await tabById(owner, original!).click()
      await expect(panel).toHaveCount(0)
      await modelScript.waitForSteps(1)
      await expect(page.getByText('One launch received.', { exact: true }).first()).toBeVisible()
      expect((await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).map(a => a.id)).toEqual([original])
      await expect(userBubbles(page).filter({ hasText: 'Only one initial input.' })).toHaveCount(1)
    }
    finally { replies.release() }
  })
})

test('does not restore edited text or a delayed launch after the account changes', async ({ page, authenticatedWorkspace, browser, leapmuxServer }) => {
  const { workspaceId } = authenticatedWorkspace
  await withExtraClients(browser, leapmuxServer, 1, async ([owner]) => {
    const replies = await holdWorkerReplies(owner)
    const session = await loginViaAPI(leapmuxServer.hubUrl, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD)
    await loginViaToken(owner, session)
    await openWorkspace(owner, workspaceId)
    await waitForActiveTabContext(owner)
    const plus = owner.locator('[data-testid="new-tab-button"]:visible')
    await plus.click()
    const panel = visibleLauncher(owner)
    const text = 'Private draft from the first account'
    await panel.locator('[data-testid="launcher-editor"] .ProseMirror').fill(text)
    await owner.keyboard.press(`${PLATFORM_MOD}+1`)
    await plus.click()
    await waitForWorker(owner)
    const path = await primaryDirectoryPath(panel)
    expect(path).toBeTruthy()
    const send = panel.getByTestId('launch-agent')
    await expect(send).toBeEnabled()
    replies.hold()
    try {
      await send.click()
      await expect.poll(replies.count).toBeGreaterThan(0)
      await expect(page.getByTestId('tab')).toHaveCount(2)
      const documentStart = await owner.evaluate(() => performance.timeOrigin)
      await logoutViaUI(owner)
      await submitLoginForm(owner, 'newuser', 'password123')
      await expect(appMenuTrigger(owner)).toBeVisible()
      await createEmptyWorkspace(owner)
      expect(await owner.evaluate(() => performance.timeOrigin)).toBe(documentStart)
      const current = await activeWorkspaceId(owner)
      try {
        replies.release()
        await expect(panel.getByTestId('worker-setup-panel')).toBeVisible()
        await expect(panel.locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('')
        await expect(owner.getByText(text)).toHaveCount(0)
        await expect(owner.getByText(path, { exact: true })).toHaveCount(0)
        await expect(owner.getByRole('region', { name: 'Pending launches' })).toHaveCount(0)
        await expect(owner.getByTestId('draft-tab')).toHaveCount(0)
        expect(await activeWorkspaceId(owner)).toBe(current)
      }
      finally { await deleteWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.newuserToken, current) }
    }
    finally { replies.release() }
  })
})

test('keeps only copyable text after a peer deletes the draft workspace', async ({ page, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const { workspaceId: other } = authenticatedEmptyWorkspace
  const { hubUrl, adminToken } = leapmuxServer
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Draft to delete')
  await workspaceRow(page, workspaceId).getByTestId('workspace-title').click()
  await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
  try {
    await expect(workspaceRow(page, other)).toBeVisible()
    const panel = visibleLauncher(page)
    await panel.locator('[data-testid="launcher-editor"] .ProseMirror').fill('Copy before discard')
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
    await expect(workspaceRow(page, other)).toHaveAttribute('data-active', 'true')
    const recovery = page.getByRole('region', { name: 'Recovered drafts' })
    await expect(recovery.getByLabel('Recovered draft')).toHaveValue('Copy before discard')
    await expect(panel.locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('')
    await recovery.getByRole('button', { name: 'Discard', exact: true }).click()
    await expect(recovery).toHaveCount(0)
    await expect(page.getByTestId('tab')).toHaveCount(0)
  }
  finally {
    if (await workspaceRow(page, workspaceId).count())
      await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
  }
})

test('offers Copy text and Discard after deleting the last workspace', async ({ page, authenticatedEmptyWorkspace }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const text = 'Recover this draft without creating a workspace'
  await visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror').fill(text)

  await clickWorkspaceMenuItem(page, workspaceId, 'Delete')
  const dialog = page.getByRole('dialog', { name: 'Delete Workspace' })
  await dialog.getByRole('button', { name: 'Delete', exact: true }).click()
  await dialog.getByRole('button', { name: 'Confirm?' }).click()

  await expect(page.getByTestId('no-workspace-empty-state')).toBeVisible()
  const recovered = page.getByRole('textbox', { name: 'Recovered draft', exact: true })
  await expect(recovered).toHaveValue(text)
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.getByRole('button', { name: 'Copy Text' }).click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(text)
  await page.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(recovered).toHaveCount(0)
  await expect(page.getByTestId('no-workspace-empty-state')).toBeVisible()
})

test('restores keyboard focus to the File tab after closing the launcher', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const directory = createTestDirectory('leapmux-draft-focus-')
  const path = join(directory, 'next-tab.txt')
  writeFileSync(path, 'This File tab has no composer.')
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const file = await runCLI(cli, [
    'file',
    'open',
    path,
    '--workspace',
    workspaceId,
    '--worker',
    leapmuxServer.workerId,
    '--dir',
    directory,
  ]) as { id: string }
  const fileTab = tabById(page, file.id).getByRole('tab')
  await fileTab.click()

  const newTab = page.locator('[data-testid="new-tab-button"]:visible').first()
  await newTab.click()
  const launcher = visibleLauncher(page)
  const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
  await expect(prompt).toBeVisible()
  await prompt.press('Escape')
  await expect(fileTab).toBeFocused()

  await newTab.click()
  await prompt.fill('An edited draft')
  await prompt.press('Escape')
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
  await expect(fileTab).toBeFocused()
})

test('keeps separate edits through split, promotion, grid replacement and floating window disposal', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedWorkspace
  const first = 'On the original leaf'
  const second = 'In a floating window'
  await page.setViewportSize({ width: 1500, height: 1000 })
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const prompt = page.locator('[data-testid="launcher-editor"] .ProseMirror')
  await prompt.fill(first)
  await page.getByTestId('split-horizontal').first().click()
  await expect(tiles(page)).toHaveCount(2)
  await expect((await launcherForTile(tiles(page).first())).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(first)
  await tiles(page).nth(1).getByTestId('close-tile').click()
  await expect(tiles(page)).toHaveCount(1)
  await expect(prompt).toHaveText(first)
  await page.getByTestId('make-grid').first().click()
  await page.getByTestId('grid-size-cell-1-1').click()
  await expect(tiles(page)).toHaveCount(4)
  await expect((await launcherForTile(tiles(page).first())).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(first)
  await page.getByTestId('close-grid').click()
  await page.getByRole('button', { name: 'Move Drafts to Surviving Tile' }).click()
  await page.getByRole('dialog', { name: 'Close Tabs' }).getByRole('button', { name: 'Move Tabs' }).click()
  await expect(tiles(page)).toHaveCount(1)
  await expect((await launcherForTile(tiles(page).first())).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(first)
  await expect(tiles(page).first().getByTestId('tab')).toHaveAttribute('data-tab-id', authenticatedWorkspace.agentId)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, [
    'window',
    'create',
    workspaceId,
    '--width',
    '0.65',
    '--height',
    '0.8',
  ])
  const frame = page.getByTestId('floating-window')
  await frame.locator('[data-testid="new-tab-button"]:visible').first().click()
  await frame.locator('[data-testid="launcher-editor"] .ProseMirror').fill(second)
  await frame.getByTestId('floating-window-close').click()
  await page.getByRole('dialog', { name: 'Edited drafts in this layout' }).getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(frame.locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(second)
  await frame.getByTestId('floating-window-close').click()
  await page.getByRole('button', { name: 'Move Drafts to Surviving Tile' }).click()
  await expect(frame).toHaveCount(0)
  const rows = page.getByTestId('draft-tab')
  await expect(rows).toHaveCount(2)
  const values: string[] = []
  for (const row of await rows.all()) {
    await row.getByRole('tab').click()
    const tile = tiles(page).filter({ has: row })
    values.push(((await (await launcherForTile(tile)).locator('[data-testid="launcher-editor"] .ProseMirror').textContent()) ?? '').trim())
  }
  expect(new Set(values)).toEqual(new Set([first, second]))
  expect((await listAgentsViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)).map(a => a.id)).toEqual([authenticatedWorkspace.agentId])
})

test('restores a draft and its selection when the Hub rejects a speculative split', async ({ page, authenticatedWorkspace }) => {
  const { agentId } = authenticatedWorkspace
  const originalTileId = await tiles(page).first().getAttribute('data-tile-id')
  await page.setViewportSize({ width: 1700, height: 1300 })
  const text = 'Preserve the original tile and selection'
  const local = await openLocalDraft(page, text)
  const blocked = deferred<void>()
  const release = deferred<void>()
  await page.route(url => url.pathname === executeLayoutPath, async (route) => {
    const request = route.request()
    const body = request.postDataBuffer()
    if (!body)
      throw new Error('The split request has no command body.')
    const contentType = request.headers()['content-type'] ?? 'application/proto'
    const json = contentType.includes('json')
    const message = json
      ? fromJsonString(ExecuteLayoutCommandsRequestSchema, body.toString('utf8'))
      : fromBinary(ExecuteLayoutCommandsRequestSchema, body)
    blocked.resolve()
    await release.promise
    const response = create(ExecuteLayoutCommandsResponseSchema, {
      results: message.commands.map(env => create(LayoutCommandResultSchema, {
        clientSeq: env.clientSeq,
        idempotencyKey: env.idempotencyKey,
        outcome: {
          case: 'rejected',
          value: { reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE },
        },
      })),
    })
    await route.fulfill({
      status: 200,
      contentType,
      body: json
        ? toJsonString(ExecuteLayoutCommandsResponseSchema, response)
        : Buffer.from(toBinary(ExecuteLayoutCommandsResponseSchema, response)),
    })
  }, { times: 1 })
  try {
    await page.getByTestId('split-horizontal').click()
    await blocked.promise
    await expect(tiles(page)).toHaveCount(2)
    await expect((await launcherForTile(tiles(page).filter({ has: local }))).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(text)
    release.resolve()
    await expect(tiles(page)).toHaveCount(1)
    await expect(tiles(page).first()).toHaveAttribute('data-tile-id', originalTileId!)
    await expect(local.getByRole('tab')).toHaveAttribute('aria-selected', 'true')
    await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(text)
    await expect(tabById(page, agentId)).toBeVisible()
  }
  finally {
    release.resolve()
  }
})

test('persists local draft text across immediate page.reload without blocking beforeunload', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const prompt = visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')
  const greeting = visibleLauncher(page).getByTestId('draft-greeting')
  await expect(greeting).toBeVisible()
  const before = await greeting.textContent()
  await prompt.fill('Persist across reload')
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)

  // Immediate reload must not trigger a beforeunload prompt and must restore the draft.
  const dialogs: string[] = []
  page.on('dialog', (dialog) => {
    dialogs.push(dialog.type())
    void dialog.accept()
  })
  await page.reload()
  expect(dialogs).toEqual([])
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Persist across reload')
  await expect(greeting).toHaveText(before!)
})

test('discards a dirty draft immediately with dynamic TabBar label, dirty dot, middle-click close, and reopen via $mod+Shift+t, toast button, and reload', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const prompt = visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')
  await prompt.fill('Undo this draft')

  const draftRow = page.getByTestId('draft-tab').first()
  await expect(draftRow).toContainText('Undo this draft')
  await expect(draftRow.getByTestId('draft-dirty-dot')).toBeVisible()

  // Middle-click closes immediately with zero confirmation dialog and shows Undo toast.
  await draftRow.getByRole('tab').click({ button: 'middle' })
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
  await expect(page.getByTestId('draft-tab')).toHaveCount(0)
  const undoToast = page.locator('output:not([data-exiting])').filter({ hasText: 'Closed Undo this draft' })
  await expect(undoToast).toBeVisible()

  // Reopen via $mod+Shift+t and confirm the Undo toast dismisses immediately.
  await page.keyboard.press(`${PLATFORM_MOD}+Shift+t`)
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Undo this draft')
  await expect(undoToast).toHaveCount(0)

  // Close again via $mod+w and restore via the Undo toast action button.
  await page.keyboard.press(`${PLATFORM_MOD}+w`)
  await expect(page.getByTestId('draft-tab')).toHaveCount(0)
  await page.locator('output:not([data-exiting]) [data-toast-action]').filter({ hasText: 'Undo' }).click()
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Undo this draft')

  // Move pointer away from bottom-right toast area so oat's hover-pause does not block auto-dismiss.
  await page.mouse.move(0, 0)

  // Closing again and waiting past the 5s Undo toast expiry still allows reopen via $mod+Shift+t.
  await page.keyboard.press(`${PLATFORM_MOD}+w`)
  await expect(page.getByTestId('draft-tab')).toHaveCount(0)
  const undoToastAction = page.locator('output:not([data-exiting]) [data-toast-action]').filter({ hasText: 'Undo' })
  await expect(undoToastAction).toBeVisible()
  await expect(undoToastAction).toHaveCount(0)
  await page.keyboard.press(`${PLATFORM_MOD}+Shift+t`)
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Undo this draft')

  // Discarded draft persists in the closed-tab stack across page reload and reopens from the menu.
  await page.keyboard.press(`${PLATFORM_MOD}+w`)
  await expect(page.getByTestId('draft-tab')).toHaveCount(0)
  await page.reload()
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
  const openMenu = page.locator('menu[popover]:visible')
  const reopenItem = openMenu.getByTestId('menu-reopen-closed-tab')
  await expect(reopenItem).toBeEnabled()
  await reopenItem.click()
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Undo this draft')
})

test('delivers a pre-launch image attachment atomically with the initial message', async ({ page, authenticatedEmptyWorkspace, modelScript }) => {
  void authenticatedEmptyWorkspace
  await waitForWorker(page)
  const launcher = visibleLauncher(page)
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await selectScratchFolder(launcher)

  // Minimal valid 1x1 PNG buffer.
  const pngBytes = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII=', 'base64')
  await launcher.getByTestId('launcher-attach-input').setInputFiles({
    name: 'prelaunch-shot.png',
    mimeType: 'image/png',
    buffer: pngBytes,
  })
  await expect(launcher.getByTestId('attachment-pill').getByText('prelaunch-shot.png')).toBeVisible()

  await modelScript.queue({ text: 'Image received in first turn.' })
  await launcher.locator('[data-testid="launcher-editor"] .ProseMirror').fill(modelScript.prompt('Inspect this screenshot'))
  await launcher.getByTestId('launch-agent').click()
  await expect(page.getByTestId('tab')).toHaveCount(1)
  const sentBubble = userBubbles(page).filter({ hasText: 'Inspect this screenshot' })
  await expect(sentBubble).toHaveCount(1)
  await expect(sentBubble).toContainText('prelaunch-shot.png')
  await expect(page.getByText('Image received in first turn.', { exact: true }).first()).toBeVisible()
})

test('launches tabs in background with Keep Draft while keeping the draft open and reset', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId } = leapmuxServer
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const launcher = visibleLauncher(page)
  await waitForWorker(page)
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  const keepDraft = launcher.getByRole('checkbox', { name: 'Keep Draft' })
  await keepDraft.check()
  await expect(keepDraft).toBeChecked()

  await modelScript.queue({ text: 'Background reply 1.' })
  await modelScript.queue({ text: 'Background reply 2.' })
  const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
  await prompt.fill(modelScript.prompt('First background task'))
  await launcher.getByTestId('launch-agent').click()

  // Draft stays open and focused with cleared prompt while tab 1 spawns in background.
  await expect(launcher).toBeVisible()
  await expect(prompt).toHaveText('')
  await retryUntilPass(async () => {
    expect((await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).length).toBe(2)
  })

  // Launch a second tab in background from the same open draft.
  await prompt.fill(modelScript.prompt('Second background task'))
  await launcher.getByTestId('launch-agent').click()
  await expect(launcher).toBeVisible()
  await expect(prompt).toHaveText('')
  await retryUntilPass(async () => {
    expect((await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).length).toBe(3)
  })
  await modelScript.waitForSteps(2)
})

test('persists pre-launch Model, Effort, and Mode selections onto the spawned live agent ComposerStatusBar', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  // Open the unified Model picker and select a non-default Claude model that supports effort.
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  await expect(page.getByRole('menu', { name: 'Agent and model' })).toBeVisible()
  const claudeModels = page.locator(`[role="menuitemradio"][data-testid^="launcher-model-option-${AgentProvider.CLAUDE_CODE}-"]`)
  // The menu can open before the Worker supplies the Claude catalog.
  const toggle = page.getByTestId(`launcher-provider-toggle-${AgentProvider.CLAUDE_CODE}`)
  await expect(claudeModels.first().or(toggle).first()).toBeVisible()
  if (!await claudeModels.first().isVisible() && await toggle.getAttribute('aria-expanded') === 'false')
    await toggle.click()
  await expect(claudeModels.first()).toBeVisible()
  const modelCount = await claudeModels.count()
  let targetModel = claudeModels.first()
  for (let i = 0; i < modelCount; i++) {
    const candidate = claudeModels.nth(i)
    const testId = (await candidate.getAttribute('data-testid')) ?? ''
    if (testId.endsWith('-default') || testId.toLowerCase().includes('haiku'))
      continue
    if ((await candidate.getAttribute('aria-checked')) !== 'true') {
      targetModel = candidate
      break
    }
    targetModel = candidate
  }
  const chosenModelLabel = ((await targetModel.textContent()) ?? '').trim().split('\n')[0]!.trim()
  await targetModel.click()

  // Pick a non-default Effort (High) and Mode (Plan) pre-launch.
  const effortTrigger = launcher.getByTestId('launcher-effort-trigger')
  await expect(effortTrigger).toBeVisible()
  await effortTrigger.click()
  await page.getByTestId('launcher-effort-high').click()
  await expect(effortTrigger).toContainText('High')

  const modeTrigger = launcher.getByTestId('launcher-mode-trigger')
  await expect(modeTrigger).toBeVisible()
  await modeTrigger.click()
  await page.getByTestId('launcher-mode-plan').click()
  await expect(modeTrigger).toContainText('Plan')

  await modelScript.queue({ text: 'Launched with pre-selected options.' })
  await launcher.locator('[data-testid="launcher-editor"] .ProseMirror').fill(modelScript.prompt('Verify pre-launch options'))
  await launcher.getByTestId('launch-agent').click()

  await expect(page.getByTestId('tab')).toHaveCount(2)
  await expect(page.getByText('Launched with pre-selected options.', { exact: true }).first()).toBeVisible()
  const statusBar = page.locator('[data-testid="composer-status-bar"]:visible')
  await expect(statusBar.getByTestId('composer-model-trigger')).toContainText(chosenModelLabel)
  await expect(statusBar.getByTestId('composer-effort-trigger')).toContainText('High')
  await expect(statusBar.getByTestId('composer-mode-trigger')).toContainText('Plan')
})

for (const accepted of [false, true]) {
  test(`checks placement before a dependent terminal launch when the promotion is ${accepted ? 'confirmed' : 'refused'}`, async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await page.setViewportSize({ width: 1800, height: 1300 })
    const endpoint = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'
    const split = page.waitForResponse(endpoint)
    await tiles(page).first().getByTestId('split-horizontal').click()
    await split
    const top = tiles(page).first()
    await top.getByTestId('new-tab-button').filter({ visible: true }).click()
    const form = await launcherForTile(top)
    await form.getByRole('radio', { name: 'Terminal', exact: true }).click()
    const initial = 'pwd'
    await form.getByTestId('terminal-initial-command').fill(initial)
    await expect(form.getByTestId('launch-terminal')).toBeEnabled()
    const blocked = deferred<void>()
    const release = deferred<void>()
    await page.route(endpoint, async (route) => {
      blocked.resolve()
      await release.promise
      if (accepted)
        await route.continue()
      else
        await route.fulfill({ status: 400, json: { code: 'failed_precondition', message: 'Layout changed' } })
    }, { times: 1 })
    await installRpcListeners(page)
    const sends = () => page.evaluate(() => {
      const events = Reflect.get(window, '__rpcMarks') as { type: string, method: string }[]
      return events.filter(event => event.type === 'rpc-send' && event.method.endsWith('/OpenTerminal')).length
    })
    try {
      await tiles(page).nth(1).getByTestId('close-tile').click()
      await blocked.promise
      await expect(tiles(page)).toHaveCount(1)
      const preview = await launcherForTile(top)
      const edited = 'pwd -P'
      await preview.getByTestId('terminal-initial-command').fill(edited)
      await preview.getByTestId('launch-terminal').evaluate((button: HTMLButtonElement) => {
        button.click()
        button.click()
      })
      await expect(preview.getByTestId('terminal-initial-command')).toBeEditable()
      expect(await sends()).toBe(0)
      const result = page.waitForResponse(endpoint)
      release.resolve()
      await result
      if (accepted) {
        await expect(top.locator('[data-testid="tab"][data-tab-type="terminal"]')).toHaveCount(1)
        expect(await sends()).toBe(1)
      }
      else {
        await expect(tiles(page)).toHaveCount(2)
        const restored = await launcherForTile(top)
        await expect(restored.getByRole('button', { name: 'Use This Tile' })).toBeVisible()
        await expect(restored.getByTestId('terminal-initial-command')).toHaveValue(edited)
        expect(await sends()).toBe(0)
        await page.reload()
        await top.getByTestId('draft-tab').getByRole('tab').click()
        await expect((await launcherForTile(top)).getByTestId('terminal-initial-command')).toHaveValue(edited)
        await expect(page.locator('[data-testid="tab"][data-tab-type="terminal"]')).toHaveCount(0)
      }
    }
    finally {
      release.resolve()
    }
  })
}

test('launches on an independent tile and protects a draft when a peer splits its predicted destination', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await page.setViewportSize({ width: 2200, height: 1500 })
  const endpoint = `**${executeLayoutPath}`
  for (const direction of ['vertical', 'horizontal']) {
    const saved = page.waitForResponse(endpoint)
    await tiles(page).first().getByTestId(`split-${direction}`).click()
    await saved
  }
  await expect(tiles(page)).toHaveCount(3)
  const top = tiles(page).first()
  const survivor = await top.getAttribute('data-tile-id')
  const independent = await tiles(page).last().getAttribute('data-tile-id')
  await top.getByTestId('new-tab-button').filter({ visible: true }).click()
  const form = await launcherForTile(top)
  await form.getByRole('radio', { name: 'Terminal', exact: true }).click()
  const initial = 'echo preserved'
  await form.getByTestId('terminal-initial-command').fill(initial)
  const blocked = deferred<void>()
  const release = deferred<void>()
  await page.route(endpoint, async (route) => {
    blocked.resolve()
    await release.promise
    await route.continue()
  }, { times: 1 })
  await installRpcListeners(page)
  const sends = () => page.evaluate(() => {
    const events = Reflect.get(window, '__rpcMarks') as { type: string, method: string }[]
    return events.filter(event => event.type === 'rpc-send' && event.method.endsWith('/OpenTerminal')).length
  })
  try {
    await tiles(page).nth(1).getByTestId('close-tile').click()
    await blocked.promise
    await expect(tiles(page)).toHaveCount(2)
    const other = tiles(page).last()
    await expect(other).toHaveAttribute('data-tile-id', independent!)
    await other.getByTestId('new-tab-button').filter({ visible: true }).click()
    const launcher = await launcherForTile(other)
    await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
    await launcher.getByTestId('launch-terminal').click()
    await expect(other.locator('[data-testid="tab"][data-tab-type="terminal"]')).toHaveCount(1)
    expect(await sends()).toBe(1)
    const promoted = await launcherForTile(top)
    await promoted.getByTestId('launch-terminal').click()
    expect(await sends()).toBe(1)
    await runCLI(cli, ['tile', 'split', survivor!, '--direction', 'vertical'])
    const reply = page.waitForResponse(endpoint)
    release.resolve()
    await reply
    await expect(page.getByRole('button', { name: 'Use This Tile' })).toBeVisible()
    await expect(page.getByTestId('terminal-initial-command').filter({ visible: true })).toHaveValue(initial)
    await expect(tabById(page, authenticatedWorkspace.agentId)).toHaveCount(1)
    expect(await sends()).toBe(1)
  }
  finally {
    release.resolve()
  }
})
