import type { Page, WebSocketRoute } from '@playwright/test'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { withExtraClients } from './helpers/multiClient'
import { activeWorkspaceId, archiveWorkspaceViaUI, clickWorkspaceMenuItem, createEmptyWorkspaceViaUI, expandSidebarSection, loginViaToken, openAppAs, openWorkspace, PLATFORM_MOD, sidebarSectionHeader, tiles, userBubbles, visibleLauncher, waitForActiveTabContext, waitForWorker, workspaceRow } from './helpers/ui'
import { listAgentsViaAPI, listTerminalsViaAPI } from './helpers/workerTabs'

test('keeps two local drafts independent of the underlying real selection', async ({ page, browser, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId } = leapmuxServer
  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await loginViaToken(peer, adminToken)
    await openWorkspace(peer, workspaceId)
    await page.locator('[data-testid="new-tab-button"]:visible').click()
    const prompt = visibleLauncher(page).getByTestId('launcher-prompt')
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
    await expect(prompt).toHaveValue('first private draft')
    await page.keyboard.press(`${PLATFORM_MOD}+w`)
    const dialog = page.getByRole('dialog', { name: 'Confirm draft change' })
    await dialog.getByRole('button', { name: 'Continue' }).click()
    await expect(prompt).toHaveValue('second private draft')
    await expect(page.getByTestId('draft-tab')).toHaveCount(1)
    expect((await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).map(agent => agent.id)).toEqual([agentId])
    expect(await listTerminalsViaAPI(hubUrl, adminToken, workerId, workspaceId)).toHaveLength(0)
  })
})

test('preserves text while a peer archives and unarchives an empty workspace', async ({ page, browser, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  const prompt = launcher.getByTestId('launcher-prompt')
  await waitForWorker(page)
  await prompt.fill('Keep text through archive')
  await launcher.getByRole('button', { name: 'Scratch', exact: true }).click()
  const send = launcher.getByTestId('launch-agent')
  await expect(send).toBeEnabled()
  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await loginViaToken(peer, leapmuxServer.adminToken)
    await openWorkspace(peer, workspaceId)
    await archiveWorkspaceViaUI(peer, workspaceId)
    await expect(send).toBeDisabled()
    await expect(prompt).toHaveValue('Keep text through archive')
    await expandSidebarSection(sidebarSectionHeader(peer, 'workspaces_archived'))
    await clickWorkspaceMenuItem(peer, workspaceId, 'Unarchive')
    await expect(send).toBeEnabled()
    await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(prompt).toHaveValue('Keep text through archive')
  })
})

// Leave Hub events connected so the real tab can arrive before its Worker receipt.
async function holdWorkerReplies(page: Page) {
  let holding = false
  const held: Array<() => void> = []
  const clients = new Set<WebSocketRoute>()
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (client) => {
    const server = client.connectToServer()
    server.onMessage((message) => {
      if (holding) {
        clients.add(client)
        held.push(() => client.send(message))
      }
      else {
        client.send(message)
      }
    })
  })
  return {
    hold() { holding = true },
    count: () => held.length,
    release() {
      holding = false
      for (const send of held.splice(0))
        send()
    },
    async disconnect() {
      holding = false
      held.length = 0
      await Promise.all(Array.from(clients, client => client.close({ code: 1011, reason: 'Lost Worker reply' })))
    },
  }
}

test('joins an early publication and retries the lost reply with one initial input', async ({ browser, page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const { adminToken, hubUrl, workerId } = leapmuxServer
  await withExtraClients(browser, leapmuxServer, 1, async ([owner]) => {
    const replies = await holdWorkerReplies(owner)
    await loginViaToken(owner, adminToken)
    await openWorkspace(owner, workspaceId)
    await waitForWorker(owner)
    const panel = visibleLauncher(owner)
    await panel.getByTestId('agent-provider-selector-trigger').click()
    await owner.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
    await panel.getByRole('button', { name: 'Scratch', exact: true }).click()
    await modelScript.queue({ text: 'One launch received.' })
    const prompt = panel.getByTestId('launcher-prompt')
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
      await replies.disconnect()
      const retry = panel.getByRole('button', { name: 'Retry same launch' })
      await expect(retry).toBeEnabled()
      await retry.press('Enter')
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
    await loginViaToken(owner, leapmuxServer.adminToken)
    await openWorkspace(owner, workspaceId)
    await waitForActiveTabContext(owner)
    const plus = owner.locator('[data-testid="new-tab-button"]:visible')
    await plus.click()
    const panel = visibleLauncher(owner)
    const text = 'Private draft from the first account'
    await panel.getByTestId('launcher-prompt').fill(text)
    await owner.keyboard.press(`${PLATFORM_MOD}+1`)
    await plus.click()
    await waitForWorker(owner)
    const path = await panel.getByTestId('primary-directory').textContent() ?? ''
    expect(path).toBeTruthy()
    const send = panel.getByTestId('launch-agent')
    await expect(send).toBeEnabled()
    replies.hold()
    try {
      await send.click()
      await expect.poll(replies.count).toBeGreaterThan(0)
      await expect(page.getByTestId('tab')).toHaveCount(2)
      await openAppAs(owner, leapmuxServer.newuserToken)
      await createEmptyWorkspaceViaUI(owner)
      const current = await activeWorkspaceId(owner)
      try {
        replies.release()
        await expect(panel.getByTestId('worker-setup-panel')).toBeVisible()
        await expect(panel.getByTestId('launcher-prompt')).toHaveValue('')
        await expect(owner.getByText(text)).toHaveCount(0)
        await expect(owner.getByText(path, { exact: true })).toHaveCount(0)
        await expect(owner.getByText('Pending launches')).toHaveCount(0)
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
    await panel.getByTestId('launcher-prompt').fill('Copy before discard')
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
    await expect(workspaceRow(page, other)).toHaveAttribute('data-active', 'true')
    await expect(panel.getByLabel('Recovered draft')).toHaveValue('Copy before discard')
    await expect(panel.getByTestId('launcher-prompt')).toHaveValue('')
    await panel.getByRole('button', { name: 'Discard', exact: true }).click()
    await expect(panel.getByLabel('Recovered draft')).toHaveCount(0)
    await expect(page.getByTestId('tab')).toHaveCount(0)
  }
  finally {
    if (await workspaceRow(page, workspaceId).count())
      await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
  }
})

test('keeps separate edits through split, promotion, grid replacement and floating window disposal', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedWorkspace
  const first = 'On the original leaf'
  const second = 'In a floating window'
  await waitForActiveTabContext(page)
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const prompt = page.getByTestId('launcher-prompt')
  await prompt.fill(first)
  await page.getByTestId('split-horizontal').first().click()
  await expect(tiles(page)).toHaveCount(2)
  await expect(tiles(page).first().getByTestId('launcher-prompt')).toHaveValue(first)
  await tiles(page).nth(1).getByTestId('close-tile').click()
  await expect(tiles(page)).toHaveCount(1)
  await expect(prompt).toHaveValue(first)
  await page.getByTestId('make-grid').first().click()
  await page.getByTestId('grid-size-cell-1-1').click()
  await expect(tiles(page)).toHaveCount(4)
  await expect(tiles(page).first().getByTestId('launcher-prompt')).toHaveValue(first)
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
  await frame.getByRole('button', { name: 'New tab', exact: true }).click()
  await frame.getByTestId('launcher-prompt').fill(second)
  await frame.getByTestId('floating-window-close').click()
  await page.getByRole('dialog', { name: 'Edited drafts in this layout' }).getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(frame.getByTestId('launcher-prompt')).toHaveValue(second)
  await frame.getByTestId('floating-window-close').click()
  await page.getByRole('button', { name: 'Move drafts to surviving tile' }).click()
  await expect(frame).toHaveCount(0)
  const rows = page.getByTestId('draft-tab')
  await expect(rows).toHaveCount(2)
  const values: string[] = []
  for (const row of await rows.all()) {
    await row.getByRole('tab').click()
    const tile = tiles(page).filter({ has: row })
    values.push(await tile.getByTestId('launcher-prompt').inputValue())
  }
  expect(new Set(values)).toEqual(new Set([first, second]))
  expect((await listAgentsViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)).map(a => a.id)).toEqual([authenticatedWorkspace.agentId])
})
