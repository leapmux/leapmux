import { expect } from '@playwright/test'
import { WorkerAgentService } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { procedureOf } from '../../src/lib/rpcProcedure'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openPinnedModeAgentViaAPI } from './helpers/api'
import { sentRpcMethods } from './helpers/notificationCopy'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { installRpcListeners } from './helpers/timingFixture'
import { chatScrollContainer, expandWorkspaceRow, loginViaToken, openWorkspace, sidebarLeaves, waitForWorkspaceReady, workspaceRow } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

test.describe('chat workspace switch cleanup', () => {
  test('flushes a pending read position when a populated workspace disappears', async ({ page, leapmuxServer, modelScript }) => {
    const { hubUrl, adminToken } = leapmuxServer
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Reading history')
    await openPinnedModeAgentViaAPI(leapmuxServer, workspaceId)
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await sendScriptedTurn(page, modelScript)
    await installRpcListeners(page)
    const advance = procedureOf(WorkerAgentService.method.advanceAgentReadPosition)
    const reports = async () => (await sentRpcMethods(page)).filter(method => method === advance).length
    // Only the first input reports immediately. The second leaves a trailing
    // report for the cleanup of the mounted chat.
    await chatScrollContainer(page).evaluate((el) => {
      for (let i = 0; i < 2; i++)
        el.dispatchEvent(new WheelEvent('wheel', { bubbles: true, deltaY: 1 }))
    })
    await expect.poll(reports).toBe(1)
    const pageErrors: string[] = []
    page.on('pageerror', error => pageErrors.push(error.stack ?? error.message))
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
    await expect(workspaceRow(page, workspaceId)).toHaveCount(0)
    await expect(chatScrollContainer(page)).toHaveCount(0)
    expect(pageErrors).toEqual([])
    await expect.poll(reports).toBe(2)
  })

  test('switching from a sidebar agent tab does not throw during chat cleanup', async ({ page, leapmuxServer }) => {
    const { workspaceId: firstWorkspace } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Cleanup Source')
    const { workspaceId: secondWorkspace } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Cleanup Target')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, firstWorkspace)
    await expect(chatScrollContainer(page)).toBeVisible()

    await expandWorkspaceRow(page, secondWorkspace)
    const pageErrors: string[] = []
    page.on('pageerror', error => pageErrors.push(error.stack ?? error.message))

    // The click saves the source viewport and replaces its keyed workspace tree
    // in one Solid update. The old chat cleanup must use its cached inputs.
    // The click is dispatched on the leaf, because the workspace row above it covers it.
    await sidebarLeaves(page, secondWorkspace).first().dispatchEvent('click')
    await waitForWorkspaceReady(page)
    await expect(workspaceRow(page, secondWorkspace)).toHaveAttribute('data-active', 'true')
    await expect(chatScrollContainer(page)).toBeVisible()

    expect(pageErrors).toEqual([])
  })
})
