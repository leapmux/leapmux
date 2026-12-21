import { execFileSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { existsSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { TabType, WorktreeAction } from '../../src/generated/proto/leapmux/v1/common_pb'
import { GitCommitComparisonBasis, GitCommitComparisonFailure } from '../../src/generated/proto/leapmux/v1/git_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import {
  WorkerTerminalService,
} from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { expectToastRecorded } from './helpers/toast'
import { agentTabs, branchGroupRow, chooseGitMode, clickBranchMenuItem, createWorkspaceAndOpenLauncherAt, loginViaToken, openWorkspace, waitForWorkspaceReady } from './helpers/ui'
import { closeAgentViaAPI, closeTerminalViaAPI, inspectLastTabCloseViaAPI, pushBranchViaAPI, waitForAgentStartupViaAPI, waitForSoleAgentViaAPI } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { addWorktree, branchExists, commitFile, createGitRepo, createGitRepoWithRemote, createWorkspaceWithWorktreeViaAPI, git, managedWorktreePath, waitForPathDeleted, waitForPathExists } from './helpers/worktree'

function createGitRepoWithSubmodule(dataDir: string, name: string): string {
  const subRepo = createGitRepo(dataDir, `${name}-sub`)
  const mainRepo = createGitRepo(dataDir, name)
  git(mainRepo, [
    '-c',
    'protocol.file.allow=always',
    'submodule',
    'add',
    subRepo,
    'vendor/lib',
  ])
  git(mainRepo, ['commit', '-m', 'add submodule'])
  return mainRepo
}

test.describe('Worktree Lifecycle', () => {
  test('create workspace with worktree via UI', async ({
    page,
    leapmuxServer,
  }) => {
    const { adminToken, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-create')

    await createWorkspaceAndOpenLauncherAt(page, adminToken, repoDir, 'Worktree Test WS')

    // Wait for git options to load, then select "Create new worktree"
    await chooseGitMode(page, 'Create New Worktree')

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    const branchInput = dialog.locator('input[type="text"][placeholder="feature-branch"]')
    await branchInput.clear()
    await branchInput.fill('e2e-test-branch')

    await expect(page.getByText('e2e-test-branch')).toBeVisible()

    // The creation reply and canonical tab complete the dialog submission.
    // Startup readiness has its own check below.
    await dialog.getByTestId('launch-agent').click()
    await expect(dialog).toBeHidden()
    await waitForWorkspaceReady(page)

    // Verify the worktree directory was created on disk. Polled, not read
    // once: the dialog closing means the RPC returned, and `git worktree add`
    // lands shortly after that. The path is where the Worker places a managed
    // worktree, with macOS symlinks (e.g. /var -> /private/var) resolved.
    await waitForPathExists(managedWorktreePath(repoDir, 'e2e-test-branch'))
  })

  test('clean worktree last tab prompts and can be scheduled for deletion', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-autoclean')

    // Create workspace with worktree via API. The helper returns once the
    // worktree exists on disk.
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Autoclean WS',
      repoDir,
      'autoclean-branch',
    )
    expect(worktreeDir).toContain('test-repo-autoclean-worktrees/autoclean-branch')

    // Get the initial agent that was auto-created with the workspace
    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)

    const inspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)
    expect(inspect.shouldPrompt).toBe(true)
    expect(inspect.worktreePath).toContain('test-repo-autoclean-worktrees/autoclean-branch')
    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id, WorktreeAction.REMOVE)

    await waitForPathDeleted(worktreeDir)
    await waitForPathDeleted(join(repoDir, '.git', 'refs', 'heads', 'autoclean-branch'))
    expect(branchExists(repoDir, 'autoclean-branch')).toBe(false)
  })

  test('worktree persists while other tabs still reference it', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-shared')

    // Create workspace with worktree
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Shared WS',
      repoDir,
      'shared-branch',
    )

    // Open a second terminal using the existing worktree (use-worktree mode, not create)
    const channel = await getTestChannel(hubUrl, adminToken)
    const termResp2 = await channel.callWorker(
      workerId,
      WorkerTerminalService.method.openTerminal,
      {
        target: {
          case: 'creation',
          value: {
            tabId: randomUUID(),
            placement: {
              workspaceId,
              destination: { case: 'firstLeaf', value: {} },
              insertion: TabInsertion.LAST,
            },
          },
        },
        cols: 80,
        rows: 24,
        workingDir: repoDir,
        gitSetup: {
          mode: {
            case: 'useWorktree',
            value: {
              selector: { case: 'path', value: worktreeDir },
            },
          },
        },
      },
    )
    const terminalId = termResp2.terminalId

    // Close the terminal — agent still holds reference, worktree should persist
    await closeTerminalViaAPI(hubUrl, adminToken, workerId, terminalId)
    expect(existsSync(worktreeDir)).toBe(true)

    // Now close the agent (last tab)
    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    const inspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)
    expect(inspect.shouldPrompt).toBe(true)
    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id, WorktreeAction.REMOVE)

    await waitForPathDeleted(worktreeDir)
    await waitForPathDeleted(join(repoDir, '.git', 'refs', 'heads', 'shared-branch'))
    expect(branchExists(repoDir, 'shared-branch')).toBe(false)
  })

  test('existing worktree (not created by us) can be scheduled for deletion', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-existing')

    // Create a worktree MANUALLY outside of LeapMux
    const manualWorktreeDir = addWorktree(repoDir, dataDir, 'manual-worktree', 'manual-branch')
    expect(existsSync(manualWorktreeDir)).toBe(true)

    // Create a workspace and open an agent directly in the manual worktree.
    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Existing WT WS', { workingDir: manualWorktreeDir })

    // Wait for the Worker to track the checkout before closing the agent.
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)

    const inspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)
    expect(inspect.shouldPrompt).toBe(true)
    expect(inspect.branchName).toBe('manual-branch')

    const close = await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id, WorktreeAction.REMOVE)
    expect(close).toMatchObject({ failureMessage: '', failureDetail: '' })
    await waitForPathDeleted(manualWorktreeDir)
    expect(branchExists(repoDir, 'manual-branch')).toBe(false)
  })

  test('last non-worktree tab prompts only when branch has pending git state', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-branch-prompt')

    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Branch Prompt WS', { workingDir: repoDir })

    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)

    const cleanInspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)
    expect(cleanInspect.shouldPrompt).toBe(false)

    writeFileSync(join(repoDir, 'dirty-branch.txt'), 'dirty\n')
    const dirtyInspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)
    expect(dirtyInspect.shouldPrompt).toBe(true)
    expect(dirtyInspect.hasUncommittedChanges).toBe(true)

    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id)
    expect(existsSync(join(repoDir, 'dirty-branch.txt'))).toBe(true)
  })

  test('dirty worktree with uncommitted changes triggers last-tab prompt', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-dirty')

    // Create workspace with worktree
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Dirty WS',
      repoDir,
      'dirty-branch',
    )

    // Make the worktree dirty: add an uncommitted file
    writeFileSync(join(worktreeDir, 'dirty.txt'), 'uncommitted change\n')

    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    const inspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)

    expect(inspect.shouldPrompt).toBe(true)
    expect(inspect.worktreePath).toContain('test-repo-dirty-worktrees/dirty-branch')
    expect(inspect.hasUncommittedChanges).toBe(true)

    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id)
    expect(existsSync(worktreeDir)).toBe(true)
  })

  test('worktree with local-only commits and no upstream triggers last-tab prompt', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    // Use a plain local repo (no remote configured) so branches have no upstream.
    const repoDir = createGitRepo(dataDir, 'test-repo-no-upstream')

    // Create workspace with worktree
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'No Upstream WS',
      repoDir,
      'no-upstream-branch',
    )

    // Make a local commit in the worktree (no upstream to push to). The
    // worktree reads the commit identity from its main repository's config.
    commitFile(worktreeDir, 'local-only.txt', 'would be lost\n', 'local only')

    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    const inspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)

    expect(inspect.shouldPrompt).toBe(true)
    expect(inspect.canPush).toBe(false)
    expect(inspect.comparison?.basis).toBe(GitCommitComparisonBasis.FETCHED_ORIGIN)
    expect(inspect.comparison?.result).toEqual({ case: 'unavailable', value: GitCommitComparisonFailure.NO_ORIGIN })
    expect(existsSync(worktreeDir)).toBe(true)

    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id)
    expect(existsSync(worktreeDir)).toBe(true)
  })

  test('dirty worktree with uncommitted changes can commit and push before close', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer

    // Create a bare "remote" and clone from it so there is an upstream. Both
    // repositories carry the pinned settings.
    const { repoDir, bareDir } = createGitRepoWithRemote(dataDir, 'test-repo-unpushed')

    // Create workspace with worktree
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Unpushed WS',
      repoDir,
      'unpushed-branch',
    )

    // Make an uncommitted change in the worktree; the close action should
    // create a WIP commit and push it.
    writeFileSync(join(worktreeDir, 'extra.txt'), 'local only\n')
    execFileSync('git', [
      'push',
      '-u',
      'origin',
      'unpushed-branch',
    ], { cwd: worktreeDir })

    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    const inspect = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, agent.id)
    expect(inspect.shouldPrompt).toBe(true)
    expect(inspect.hasUncommittedChanges).toBe(true)

    await pushBranchViaAPI(hubUrl, adminToken, workerId, agent.workingDir)
    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id)

    // Read the result from the BARE REMOTE, not from the worktree. Closing the
    // last tab of a worktree workspace removes the worktree directory, so these
    // reads raced the removal -- the first `git log` succeeded and the next
    // command died with "fatal: Unable to read current working directory".
    // The remote is also the stronger assertion: it proves the WIP commit was
    // both made AND pushed, which is what this test is named for.
    const remoteMessage = execFileSync('git', [
      'log',
      '-1',
      '--pretty=%s',
      'unpushed-branch',
    ], { cwd: bareDir, encoding: 'utf8' }).trim()
    expect(remoteMessage).toBe('WIP')
  })

  test('dirty worktree confirmation dialog: cancel keeps tab open', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-dialog-cancel')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Cancel Test WS',
      repoDir,
      'cancel-branch',
    )

    writeFileSync(join(worktreeDir, 'dirty.txt'), 'uncommitted\n')

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const closeDialog = page.getByRole('dialog').filter({
      has: page.getByRole('heading', { name: 'Close Last Tab' }),
    })

    // Close the agent tab via UI
    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    const agentCloseBtn = agentTab.locator('[data-testid="tab-close"]')
    await agentCloseBtn.dispatchEvent('click')

    // Confirmation dialog should appear BEFORE the tab is closed
    await expect(closeDialog).toBeVisible()

    // Dialog should show the branch name
    await expect(closeDialog.getByTestId('working-tree-name')).toHaveText('cancel-branch')

    // Dirty worktrees require force confirmation before arming deletion.
    const forceDeleteBtn = closeDialog.getByRole('button', { name: 'Force Delete Worktree' })
    await expect(forceDeleteBtn).toBeDisabled()
    await closeDialog.getByRole('checkbox', { name: /^Force delete worktree/ }).check()
    await expect(forceDeleteBtn).toBeEnabled()

    // Click "Force delete worktree" once — should arm the button (show "Confirm force delete?"),
    // not remove.
    await forceDeleteBtn.click()
    await expect(closeDialog.getByRole('button', { name: 'Confirm Force Delete?' })).toBeVisible()

    // Dialog should still be open, tab should still be present
    await expect(closeDialog).toBeVisible()
    await expect(agentTab).toBeVisible()

    // Let blur reset the confirmation label between pointer press and release.
    // Cancel must stay under the pointer throughout that reset.
    const cancelButton = closeDialog.getByRole('button', { name: 'Cancel' })
    const cancelRect = await cancelButton.boundingBox()
    expect(cancelRect).not.toBeNull()
    if (!cancelRect)
      throw new Error('Cancel has no visible rectangle.')
    await page.mouse.move(cancelRect.x + cancelRect.width / 2, cancelRect.y + cancelRect.height / 2)
    await page.mouse.down()
    await expect(closeDialog.getByRole('button', { name: 'Force Delete Worktree' })).toBeVisible()
    await page.mouse.up()

    // Dialog should close
    await expect(closeDialog).not.toBeVisible()

    // Tab should still be present (not closed)
    await expect(agentTab).toBeVisible()

    // Worktree should still exist
    expect(existsSync(worktreeDir)).toBe(true)
  })

  test('dirty worktree confirmation dialog: schedule deletion closes tab and deletes worktree', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-dialog')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Dialog Test WS',
      repoDir,
      'dialog-branch',
    )

    writeFileSync(join(worktreeDir, 'dirty.txt'), 'uncommitted\n')

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.locator('[data-testid="tab-close"]').dispatchEvent('click')

    // Dialog appears BEFORE tab closes
    await expect(page.getByRole('heading', { name: 'Close Last Tab' })).toBeVisible()
    // The path renders ONCE now, in the status block's Directory row. The lead
    // sentence used to print it too, raw and unabbreviated, so this locator
    // needed a `.first()` to survive strict mode.
    await expect(
      page.getByRole('dialog').getByTestId('working-tree-directory'),
    ).toHaveText(/test-repo-dialog-worktrees\/dialog-branch$/)
    // ...and the dialog says WHICH KIND of checkout it is about, which is the
    // difference between closing a tab and destroying a directory.
    await expect(page.getByRole('dialog').getByText('Worktree branch', { exact: true })).toBeVisible()

    // Dialog should show the branch name
    await expect(page.getByRole('dialog').getByTestId('working-tree-name')).toHaveText('dialog-branch')
    // ...and what Delete worktree does with the branch.
    await expect(page.getByRole('dialog').getByTestId('last-tab-delete-consequence'))
      .toHaveText('Delete worktree removes this directory and its branch. Commits that no other branch or remote holds are lost.')

    // Dirty worktrees require the force-delete acknowledgment checkbox before arming.
    const forceDeleteBtn = page.getByRole('button', { name: 'Force Delete Worktree' })
    await expect(forceDeleteBtn).toBeDisabled()
    await page.getByRole('dialog').getByRole('checkbox', { name: /^Force delete worktree/ }).check()
    await expect(forceDeleteBtn).toBeEnabled()

    // Click the dangerous action once — should arm the button (show "Confirm force delete?")
    await forceDeleteBtn.click()
    await expect(page.getByRole('button', { name: 'Confirm Force Delete?' })).toBeVisible()

    // Click "Confirm force delete?" to actually remove
    await page.getByRole('button', { name: 'Confirm Force Delete?' }).click()

    // Dialog closes and tab is removed
    await expect(page.getByRole('heading', { name: 'Close Last Tab' })).not.toBeVisible()
    await expect(agentTab).not.toBeVisible()

    // Worktree directory and branch are deleted in the background by the
    // worker once the last tab's REMOVE close ref-counts the worktree to
    // zero, so poll for completion.
    await expect(async () => {
      expect(existsSync(worktreeDir)).toBe(false)
      expect(branchExists(repoDir, 'dialog-branch')).toBe(false)
    }).toPass()
  })

  test('keeps the worktree and its branch when HEAD moves after the dialog opens', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-moved-head')
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Moved HEAD WS',
      repoDir,
      'moved-head',
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.locator('[data-testid="tab-close"]').dispatchEvent('click')
    const dialog = page.getByRole('dialog')
    await expect(page.getByRole('heading', { name: 'Close Last Tab' })).toBeVisible()

    // A commit lands after the dialog read HEAD, so the reviewed commit is stale.
    commitFile(worktreeDir, 'late.txt', 'late\n', 'late')

    await dialog.getByRole('button', { name: 'Delete Worktree' }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()

    await expect(agentTab).not.toBeVisible()
    await expectToastRecorded(page, 'Worktree kept: it changed after the review')
    expect(existsSync(worktreeDir)).toBe(true)
    expect(branchExists(repoDir, 'moved-head')).toBe(true)
  })

  test('deletes the worktree after Commit and Push in the dialog', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { repoDir, bareDir } = createGitRepoWithRemote(dataDir, 'test-repo-push-then-delete')
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Push Then Delete WS',
      repoDir,
      'push-then-delete',
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    writeFileSync(join(worktreeDir, 'extra.txt'), 'pushed work\n')

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.locator('[data-testid="tab-close"]').dispatchEvent('click')
    const dialog = page.getByRole('dialog')
    await expect(page.getByRole('heading', { name: 'Close Last Tab' })).toBeVisible()

    await dialog.getByRole('button', { name: 'Commit and Push' }).click()
    // The toast follows the refresh, so the dialog now pins the pushed commit.
    await expectToastRecorded(page, 'Branch pushed successfully')
    await expect(dialog.getByRole('button', { name: 'Commit and Push' })).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Delete Worktree' }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()

    await expect(agentTab).not.toBeVisible()
    await waitForPathDeleted(worktreeDir)
    await expect.poll(() => branchExists(repoDir, 'push-then-delete')).toBe(false)
    const remoteMessage = execFileSync('git', [
      'log',
      '-1',
      '--pretty=%s',
      'push-then-delete',
    ], { cwd: bareDir, encoding: 'utf8' }).trim()
    expect(remoteMessage).toBe('WIP')
  })

  test('dirty worktree confirmation dialog: close anyway closes tab but preserves worktree', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-dialog-keep')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Close Anyway Test WS',
      repoDir,
      'keep-branch',
    )

    writeFileSync(join(worktreeDir, 'dirty.txt'), 'uncommitted\n')

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.locator('[data-testid="tab-close"]').dispatchEvent('click')

    // Dialog appears
    await expect(page.getByRole('heading', { name: 'Close Last Tab' })).toBeVisible()

    // Dialog should show the branch name
    await expect(page.getByRole('dialog').getByTestId('working-tree-name')).toHaveText('keep-branch')

    // Click "Close anyway"
    await page.getByRole('dialog').getByRole('button', { name: 'Close Anyway', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Confirm?' })).toBeVisible()
    await page.getByRole('button', { name: 'Confirm?' }).click()

    // Dialog closes and tab is removed
    await expect(page.getByRole('heading', { name: 'Close Last Tab' })).not.toBeVisible()
    await expect(agentTab).not.toBeVisible()

    // Worktree should still exist
    expect(existsSync(worktreeDir)).toBe(true)

    // Branch should also still exist
    expect(branchExists(repoDir, 'keep-branch')).toBe(true)
  })

  test('delete branch (worktree variant) removes a worktree with an uninitialized submodule without force', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepoWithSubmodule(dataDir, 'test-repo-uninit-submod')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Uninit Submod WS',
      repoDir,
      'uninit-submod-branch',
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(page, branchGroupRow(page), 'Delete Worktree…')
    const dialog = page.getByRole('dialog', { name: 'Delete worktree', exact: true })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByRole('checkbox')).toHaveCount(0)

    const deleteBtn = dialog.getByRole('button', { name: 'Delete Worktree' })
    await expect(deleteBtn).toBeEnabled()
    await deleteBtn.click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()

    await expect(dialog).not.toBeVisible()
    await waitForPathDeleted(worktreeDir)
    await expect.poll(() => branchExists(repoDir, 'uninit-submod-branch')).toBe(false)
  })

  test('delete branch (worktree variant) requires force confirmation for an initialized submodule and removes it', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepoWithSubmodule(dataDir, 'test-repo-init-submod-branch')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Init Submod Branch WS',
      repoDir,
      'init-submod-branch',
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    git(worktreeDir, [
      '-c',
      'protocol.file.allow=always',
      'submodule',
      'update',
      '--init',
    ])

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(page, branchGroupRow(page), 'Delete Worktree…')
    const dialog = page.getByRole('dialog', { name: 'Delete worktree', exact: true })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(/vendor\/lib/)).toBeVisible()

    const forceDeleteBtn = dialog.getByRole('button', { name: 'Force Delete Worktree' })
    await expect(forceDeleteBtn).toBeDisabled()
    await dialog.getByRole('checkbox', { name: /^Force delete worktree/ }).check()
    await expect(forceDeleteBtn).toBeEnabled()

    await forceDeleteBtn.click()
    await dialog.getByRole('button', { name: 'Confirm Force Delete?' }).click()

    await expect(dialog).not.toBeVisible()
    await waitForPathDeleted(worktreeDir)
    await expect.poll(() => branchExists(repoDir, 'init-submod-branch')).toBe(false)
  })

  test('last tab close dialog requires force confirmation for an initialized submodule and removes it', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepoWithSubmodule(dataDir, 'test-repo-init-submod-last-tab')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Init Submod Last Tab WS',
      repoDir,
      'init-submod-last-tab',
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    git(worktreeDir, [
      '-c',
      'protocol.file.allow=always',
      'submodule',
      'update',
      '--init',
    ])

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.locator('[data-testid="tab-close"]').dispatchEvent('click')

    const dialog = page.getByRole('dialog', { name: 'Close Last Tab' })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(/vendor\/lib/)).toBeVisible()

    const forceDeleteBtn = dialog.getByRole('button', { name: 'Force Delete Worktree' })
    await expect(forceDeleteBtn).toBeDisabled()
    await dialog.getByRole('checkbox', { name: /^Force delete worktree/ }).check()
    await expect(forceDeleteBtn).toBeEnabled()

    await forceDeleteBtn.click()
    await dialog.getByRole('button', { name: 'Confirm Force Delete?' }).click()

    await expect(dialog).not.toBeVisible()
    await expect(agentTab).not.toBeVisible()
    await waitForPathDeleted(worktreeDir)
    await expect.poll(() => branchExists(repoDir, 'init-submod-last-tab')).toBe(false)
  })
})
