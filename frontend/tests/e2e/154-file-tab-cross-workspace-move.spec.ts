import { Code } from '@connectrpc/connect'
import { expect } from '@playwright/test'
import { fileTabPayload } from '~/lib/tabPayload'
import { TabType, WorktreeAction } from '../../src/generated/proto/leapmux/v1/common_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, getTestChannel } from './helpers/api'
import { dragSidebarLeafTo } from './helpers/drag'
import { openLocalDraft } from './helpers/localDraft'
import { tabIdSelector } from './helpers/tabSelectors'
import { gotoWorkspace, openWorkspace, sidebarLeaves, tabById, workspaceRow } from './helpers/ui'
import { closeTabViaAPI } from './helpers/workerTabs'

/**
 * File-tab path bookkeeping over the E2EE channel.
 *
 * File tabs are unique because the path lives only on the worker behind the
 * E2EE channel; the hub never sees it. The worker keys that row by
 * `(user_id, tab_id)` and nothing else -- there is no workspace column and no
 * Relocate RPC, because a cross-workspace move is now a pure CRDT tile write
 * with no worker leg at all. That is what makes the move work with the worker
 * offline; it is also why this spec asserts the row survives such a move
 * untouched rather than following it.
 *
 * The CRDT-side move-as-a-tile_id-write is exercised in the backend
 * cross_workspace_move_test.go integration test and in
 * frontend/src/components/shell/crossWorkspaceMove.test.ts.
 */

test.describe('file-tab E2EE worker round-trip', () => {
  test('register / get / revoke round-trip is keyed by tab id alone', async ({ leapmuxServer, page }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    // Publication chooses a workspace, while the private payload keeps only its tab identity.
    const channel = await getTestChannel(hubUrl, adminToken)

    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Private file publication')
    const tabId = `t-${Date.now()}`
    const filePath = '/repo/test-file.go'

    // Registration commits both the private payload and its canonical tab.
    await channel.callWorker(
      workerId,
      WorkerPrivateService.method.registerTabPayload,
      {
        creation: {
          tabId,
          placement: {
            workspaceId,
            destination: { case: 'firstLeaf', value: {} },
            insertion: TabInsertion.LAST,
          },
        },
        payload: fileTabPayload(filePath, ''),
      },
    )

    const destination = await createWorkspaceViaAPI(hubUrl, adminToken, 'Private file destination')
    await gotoWorkspace(page, adminToken, workspaceId)
    const file = tabById(page, tabId)
    await expect(file).toBeVisible()
    await expect(file).toContainText('test-file.go')
    const local = await openLocalDraft(page, 'Leave local text behind when the real file moves')
    // The row of the open workspace unfolds after the click, and that moves the destination down.
    await expect(sidebarLeaves(page, workspaceId)).toHaveCount(1)
    await dragSidebarLeafTo(sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(tabId))), workspaceRow(page, destination))
    await expect(file).toHaveCount(0)
    await expect(local).toHaveCount(1)
    await openWorkspace(page, destination)
    await expect(file).toBeVisible()
    await expect(page.locator('[data-workspace-active="true"]').locator(local)).toHaveCount(0)
    // The warm source workspace can keep the draft mounted off screen.
    await expect(local).toBeHidden()
    await openWorkspace(page, workspaceId)
    await expect(local).toBeVisible()
    await expect(file).toHaveCount(0)

    // Get by the same ID after the real file moves. The draft stays in the source workspace.
    const got = await channel.callWorker(
      workerId,
      WorkerPrivateService.method.getTabPayload,
      { tabId },
    )
    expect(got.payload?.kind.case === 'file' && got.payload.kind.value.filePath).toBe(filePath)

    // 3. Closing the tab removes the row, so a later Get is refused as NOT_FOUND. The
    //    check requires that refusal, so another failure, such as a channel
    //    fault, cannot pass for a revoked row. The Worker replies before the
    //    close runs, so the helper waits for the close's outcome.
    await closeTabViaAPI(hubUrl, adminToken, workerId, TabType.FILE, tabId, WorktreeAction.UNSPECIFIED)
    const afterRevoke = await channel.callWorker(
      workerId,
      WorkerPrivateService.method.getTabPayload,
      { tabId },
    ).then(() => null, (error: unknown) => error)
    expect(afterRevoke, 'the Get after the revoke is refused as not found')
      .toMatchObject({ name: 'ChannelError', source: 'rpc', code: Code.NotFound })
  })
})
