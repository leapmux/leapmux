import type { Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { TabType } from '../../src/generated/proto/leapmux/v1/common_pb'
import { WorkerGitService } from '../../src/generated/proto/leapmux/v1/git_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { fileTabPayload } from '../../src/lib/tabPayload'
import { test } from './fixtures'
import { createWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from './helpers/api'
import { getUserEventsSubscription } from './helpers/layoutSync'
import { retryUntilPass } from './helpers/retryUntilPass'
import { getRecordedToasts } from './helpers/toast'
import { branchGroupRow, clickBranchMenuItem, deleteWorkspaceViaUI, expectPrimaryDirectory, loginViaToken, openWorkspace, setWorkingDir, tabById, visibleLauncher } from './helpers/ui'
import { inspectLastTabCloseViaAPI, listTerminalsViaAPI, waitForAgentStartupViaAPI, waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { addWorktree, branchExists, commitFile, createGitRepo, createGitRepoWithRemote, waitForPathDeleted } from './helpers/worktree'

function checkout(dataDir: string, name: string) {
  const repo = createGitRepo(dataDir, `${name}-repo`)
  commitFile(repo, 'frontend/src/committed.txt', 'preserve me\n', 'Add committed contents')
  const branch = `${name}-branch`
  const worktree = addWorktree(repo, dataDir, `${name}-checkout`, branch)
  return {
    repo,
    worktree,
    branch,
    nested: join(worktree, 'frontend', 'src'),
  }
}

function expectPreserved(paths: ReturnType<typeof checkout>, content = 'preserve me\n') {
  expect(existsSync(paths.worktree)).toBe(true)
  const listing = execFileSync('git', ['worktree', 'list', '--porcelain'], { cwd: paths.repo, encoding: 'utf8' })
  expect(listing).toContain(`worktree ${paths.worktree.replaceAll('\\', '/')}\n`)
  expect(listing).not.toContain('locked')
  expect(branchExists(paths.repo, paths.branch)).toBe(true)
  expect(readFileSync(join(paths.nested, 'committed.txt'), 'utf8')).toBe(content)
}

function closeDialog(page: Page) {
  return page.getByRole('dialog').filter({
    has: page.getByRole('heading', { name: 'Close Last Tab' }),
  })
}

async function clickClose(page: Page, agentId: string) {
  const tab = tabById(page, agentId)
  await expect(tab).toBeVisible()
  await tab.getByTestId('tab-close').dispatchEvent('click')
}

test.describe('worktree close safety', () => {
  test('disables deletion for an untracked file-tab worktree', async ({ page, leapmuxServer }) => {
    const paths = checkout(leapmuxServer.dataDir, 'safety-untracked-file')
    const { hubUrl, adminToken: cookie, workerId } = leapmuxServer
    const userEvents = await getUserEventsSubscription(hubUrl, cookie)
    const workspaceId = await createWorkspaceViaAPI(hubUrl, cookie, 'Untracked file worktree')
    const channel = await getTestChannel(hubUrl, cookie)
    const tabId = `file-untracked-${workspaceId}`
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      payload: fileTabPayload(join(paths.nested, 'committed.txt'), paths.worktree),
    })
    await userEvents.awaitRootNodeId(workspaceId)
    await loginViaToken(page, cookie)
    await openWorkspace(page, workspaceId)
    await clickClose(page, tabId)
    const dialog = closeDialog(page)
    await expect(dialog).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Delete Worktree' })).toBeDisabled()
    await expect(dialog.getByText('LeapMux does not track this worktree.', { exact: false })).toBeVisible()
    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
    expectPreserved(paths)
  })

  test('allows root deletion when an unrelated tab directory is missing', async ({ page, leapmuxServer }) => {
    const unrelated = createGitRepo(leapmuxServer.dataDir, 'safety-unrelated-missing')
    const other = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Missing unrelated directory', { workingDir: unrelated })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, other.workspaceId)
    rmSync(unrelated, { recursive: true })
    const paths = checkout(leapmuxServer.dataDir, 'safety-valid-root')
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Valid root directory', { workingDir: paths.worktree })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await clickClose(page, agentIds[0]!)
    const dialog = closeDialog(page)
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Delete Worktree' }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()
    await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
    await waitForPathDeleted(paths.worktree)
    await expect.poll(() => branchExists(paths.repo, paths.branch)).toBe(false)
  })

  for (const dirty of [false, true]) {
    test(`closes a ${dirty ? 'dirty' : 'clean'} nested agent without Git confirmation`, async ({ page, leapmuxServer }) => {
      const paths = checkout(leapmuxServer.dataDir, dirty ? 'safety-dirty' : 'safety-clean')
      const content = dirty ? 'unsaved contents\n' : 'preserve me\n'
      if (dirty)
        writeFileSync(join(paths.nested, 'committed.txt'), content)
      const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Nested checkout', { workingDir: paths.nested })
      await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
      await loginViaToken(page, leapmuxServer.adminToken)
      await openWorkspace(page, workspaceId)
      await clickClose(page, agentIds[0]!)
      await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
      await expect(closeDialog(page)).not.toBeVisible()
      await expect(tabById(page, agentIds[0]!)).not.toBeVisible()
      expectPreserved(paths, content)
    })
  }

  test('preserves a tracked checkout when its root closes before its nested sibling', async ({ page, leapmuxServer }) => {
    const paths = checkout(leapmuxServer.dataDir, 'safety-siblings')
    // Open the nested tab first, before a root tab creates the tracking record.
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Nested sibling', { workingDir: paths.nested })
    const rootId = await openAgentViaAPI(leapmuxServer, workspaceId, paths.worktree)
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId, 2)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await clickClose(page, rootId)
    await waitForWorkerAgentsClosed({ leapmuxServer }, [rootId])
    await expect(closeDialog(page)).not.toBeVisible()
    expectPreserved(paths)
    // Tracking survives the root close. The remaining nested tab still cannot delete it.
    await clickClose(page, agentIds[0]!)
    await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
    await expect(closeDialog(page)).not.toBeVisible()
    expectPreserved(paths)
  })

  test('requires a confirmed root choice to delete an existing linked worktree', async ({ page, leapmuxServer }) => {
    const paths = checkout(leapmuxServer.dataDir, 'safety-confirm')
    const tip = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: paths.worktree, encoding: 'utf8' }).trim()
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Root confirmation', { workingDir: paths.worktree })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await clickClose(page, agentIds[0]!)
    const dialog = closeDialog(page)
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Delete Worktree' }).click()
    await expect(dialog.getByRole('button', { name: 'Confirm?' })).toBeVisible()
    expectPreserved(paths)
    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(dialog).not.toBeVisible()
    await expect(tabById(page, agentIds[0]!)).toBeVisible()
    const inspected = await inspectLastTabCloseViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, TabType.AGENT, agentIds[0]!)
    expect(inspected.shouldPrompt).toBe(true)
    expectPreserved(paths)
    await clickClose(page, agentIds[0]!)
    await dialog.getByRole('button', { name: 'Delete Worktree' }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()
    await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
    await waitForPathDeleted(paths.worktree)
    await expect.poll(() => branchExists(paths.repo, paths.branch)).toBe(false)
    await expect.poll(() => getRecordedToasts(page)).toContainEqual(expect.objectContaining({
      message: `Worktree and branch ${paths.branch} removed. The branch pointed at commit ${tip}.`,
      actionLabels: ['Copy Commit ID'],
    }))
  })

  test('reports a kept branch without a restore action', async ({ page, leapmuxServer }) => {
    const paths = checkout(leapmuxServer.dataDir, 'safety-kept')
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Shared branch', { workingDir: paths.worktree })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await clickClose(page, agentIds[0]!)
    const dialog = closeDialog(page)
    await dialog.getByRole('button', { name: 'Delete Worktree' }).click()
    const confirm = dialog.getByRole('button', { name: 'Confirm?' })
    await expect(confirm).toBeVisible()
    const sibling = `${paths.worktree}-sibling`
    execFileSync('git', ['worktree', 'add', '--force', sibling, paths.branch], { cwd: paths.repo })
    await confirm.click()
    await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
    await waitForPathDeleted(paths.worktree)
    const kept = `Kept branch ${paths.branch}. Another worktree has this branch checked out.`
    await expect.poll(async () => (await getRecordedToasts(page))
      .filter(({ message }) => message === 'Worktree removed' || message.startsWith('Worktree removed.') || message === kept)
      .map(({ message, actionLabels }) => ({ message, actionLabels }))).toEqual([
      { message: 'Worktree removed', actionLabels: [] },
      { message: kept, actionLabels: [] },
    ])
    expect(branchExists(paths.repo, paths.branch)).toBe(true)
    expect(readFileSync(join(sibling, 'frontend', 'src', 'committed.txt'), 'utf8')).toBe('preserve me\n')
  })

  test('closes a clean main working tree on an arbitrary branch without Git confirmation', async ({ page, leapmuxServer }) => {
    const repo = createGitRepo(leapmuxServer.dataDir, 'safety-main')
    execFileSync('git', ['branch', '-m', 'ordinary-branch'], { cwd: repo })
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Main working tree', { workingDir: repo })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await clickClose(page, agentIds[0]!)
    await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
    await expect(closeDialog(page)).not.toBeVisible()
    expect(existsSync(repo)).toBe(true)
    expect(branchExists(repo, 'ordinary-branch')).toBe(true)
    expect(readFileSync(join(repo, 'README.md'), 'utf8')).toBe('# Test\n')
  })

  test('launches from pinned main and linked checkouts and retains a missing pin after reviewed deletion', async ({ page, leapmuxServer }) => {
    const { hubUrl, adminToken: cookie, workerId, dataDir } = leapmuxServer
    const repoDir = realpathSync(createGitRepoWithRemote(dataDir, 'pinned-main-safety').repoDir)
    const branch = 'pinned-linked-branch'
    const worktree = addWorktree(repoDir, dataDir, 'pinned-linked-safety', branch)
    commitFile(worktree, 'changed.txt', 'Linked checkout contents\n', 'Change the linked checkout')
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Pinned checkout safety', { workingDir: worktree })
    const mainAgentId = await openAgentViaAPI(leapmuxServer, workspaceId, repoDir)
    await waitForAgentStartupViaAPI(hubUrl, cookie, workerId, workspaceId, 2)
    await loginViaToken(page, cookie)
    await openWorkspace(page, workspaceId)

    const groups = page.getByTestId('tab-tree-branch-group').filter({ visible: true })
    // The remote is a folder of this machine, so the row shows the name of the main checkout.
    const mainRow = groups.filter({
      has: page.getByText('pinned-main-safety · main', { exact: true }),
    })
    const linkedRow = groups.filter({
      has: page.getByText(`pinned-main-safety · ${branch}`, { exact: true }),
    })
    await clickBranchMenuItem(mainRow, 'Pin Checkout')
    await expect(mainRow.getByLabel('Pinned')).toBeVisible()
    await clickClose(page, mainAgentId)
    await expect(tabById(page, mainAgentId)).toHaveCount(0)
    await clickClose(page, agentIds[0]!)
    const keep = closeDialog(page)
    await keep.getByRole('checkbox', { name: 'Pin checkout in this workspace' }).check()
    await keep.getByRole('button', { name: 'Close Anyway' }).click()
    await keep.getByRole('button', { name: 'Confirm?' }).click()
    await expect(keep).toBeHidden()
    await waitForWorkerAgentsClosed({ leapmuxServer }, [...agentIds, mainAgentId])
    await expect(linkedRow.getByLabel('Pinned')).toBeVisible()
    expect(readFileSync(join(worktree, 'changed.txt'), 'utf8')).toBe('Linked checkout contents\n')

    const channel = await getTestChannel(hubUrl, cookie)
    for (const [row, path, selectFolder] of [
      [mainRow, repoDir, false],
      [linkedRow, worktree, true],
    ] as const) {
      await clickBranchMenuItem(row, 'New Tab Here')
      const launcher = visibleLauncher(page)
      await expectPrimaryDirectory(launcher, path)
      await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
      if (selectFolder)
        await setWorkingDir(page, path)
      await expect(launcher.getByTestId('git-mode-trigger')).toContainText('Use Current State')
      await launcher.getByTestId('launch-terminal').click()
      const terminals = () => listTerminalsViaAPI(hubUrl, cookie, workerId, workspaceId)
      const tabId = await retryUntilPass(async () => {
        const rows = await terminals()
        expect(rows).toHaveLength(1)
        return rows[0]!.id
      })
      const inspected = await channel.callWorker(workerId, WorkerGitService.method.inspectLastTabClose, {
        tab: { tabType: TabType.TERMINAL, tabId },
      })
      expect(inspected.workingDir).toBe(path)
      await clickClose(page, tabId)
      if (selectFolder) {
        await keep.getByRole('button', { name: 'Close Anyway' }).click()
        await keep.getByRole('button', { name: 'Confirm?' }).click()
      }
      await expect(tabById(page, tabId)).toHaveCount(0)
      await retryUntilPass(async () => expect(await terminals()).toHaveLength(0))
    }

    await clickBranchMenuItem(linkedRow, 'Delete Worktree…')
    const deleteDialog = page.getByRole('dialog', { name: 'Delete Worktree', exact: true })
    await expect(deleteDialog.getByText('Open a tab in this checkout to push changes.')).toBeVisible()
    await expect(deleteDialog.getByRole('button', { name: 'Push', exact: true })).toHaveCount(0)
    // No other branch and no remote holds the commit of the linked checkout.
    await expect(deleteDialog.getByText(`Branch "${branch}" has 1 commit that no other branch, tag, or remote holds`, { exact: true })).toBeVisible()
    await deleteDialog.getByRole('checkbox', { name: /^Force delete worktree/ }).check()
    await deleteDialog.getByRole('button', { name: 'Force Delete Worktree', exact: true }).click()
    await deleteDialog.getByRole('button', { name: 'Confirm Force Delete?' }).click()
    await waitForPathDeleted(worktree)
    await expect(linkedRow).toHaveCount(0)
    const missing = page.getByTestId('tab-tree-unavailable-pin').filter({ visible: true })
    await expect(missing).toContainText('Missing')
    await expect(missing.getByLabel('Pinned')).toBeVisible()
    await expect(branchGroupRow(page)).toContainText('main')
    expect(existsSync(repoDir)).toBe(true)
    expect(branchExists(repoDir, branch)).toBe(false)
  })

  test('preserves Git artifacts after workspace deletion completes Worker teardown', async ({ page, leapmuxServer }) => {
    const paths = checkout(leapmuxServer.dataDir, 'safety-workspace')
    const { workspaceId, agentIds } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Delete nested workspace', { workingDir: paths.nested })
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await deleteWorkspaceViaUI(page, workspaceId)
    await waitForWorkerAgentsClosed({ leapmuxServer }, agentIds)
    expectPreserved(paths)
  })
})
